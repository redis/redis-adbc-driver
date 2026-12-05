// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// A complete Flex candidate read (completeSnapshotSearch) of a large key
// union runs as batches of its terms on parallel Search workers. On the
// TPC-H SF1 Flex shard (4x QPF, 6 Search workers), a sparse 10,664-key
// `l_partkey` union, the size of TPC-H Q9's demand, took 122 s as one
// FT.SEARCH and 105 s as 42 serial batches of 256 terms, but 26 s with 6
// batches at a time. 16 at a time took no less, and 11 batches of 1,024
// terms balanced worse (34 s).
//
// Search's cost per matched row is not even across a union, so a union is
// read as about flexUnionRounds batches per worker (flexUnionBatchSize): a
// costly part of the key range is then spread over the workers. On the EC2
// TPC-H SF1 Flex fixtures (#636), Q5's 1,608 ASIA supplier ranges on
// `l_suppkey` (1,201,113 rows) as 7 batches of 256 ranges took 3.4-3.6 s on
// a clean load and 15.6 s where `lineitem`'s index had a 20,000-row rewrite,
// where they cost 18 µs per matched row at the lowest keys and 122 µs at the
// highest. As 48 batches of 34, they took 2.5-2.6 s and 9.8 s.
//
// Each batch also costs Search a fixed share, and evaluates the rest of the
// query again. So batches are not smaller than needed for that many: Q9's
// 10,037 `l_partkey` ranges took 2.4 s as 40 batches of 256 on the clean
// load, 2.45 s as 48 of 210 and 2.8 s as 314 of 32. TPC-H Q2's EUROPE
// supplier union on `partsupp` (1,599 ranges) is intersected with a union of
// 743 part ranges: as 50 batches of 32 its read took 3.0 s, with 16.6 s of
// Search in all, against 0.9 s and 3.4 s as 7 of 256, and Q2 took 2.0 s
// longer.
//
// These sizes were measured on NUMERIC range unions, which a Flex index
// created before TAG key mirrors, and a demand of long key runs, still use.
// A TAG key mirror union (keyTagUnionQuery) is sized by flexTagUnionParts
// within Search's result limit instead: the rest of its query is often a
// costly NUMERIC range that holds no `|`, which flexUnionBatchSize's floor
// does not see.
const (
	// flexUnionBatchTerms is the most ranges one batch holds; a union within
	// Search's result limit is split from twice as many.
	flexUnionBatchTerms = 256
	// flexUnionMinBatchTerms is the fewest ranges a batch holds
	// (flexUnionBatchSize), unless the read's result limit needs smaller
	// batches.
	flexUnionMinBatchTerms = 32
	// flexUnionWorkers is how many batches are read at once.
	flexUnionWorkers = 6
	// flexUnionRounds is how many batches each worker is meant to read.
	flexUnionRounds = 8
)

// flexUnionBatchSize is how many of n ranges one batch of a split range union
// holds, where rest is the rest of the query, which every batch repeats:
// enough for flexUnionRounds batches per worker, but at least
// flexUnionMinBatchTerms and at least rest's own alternatives (its `|`
// operators), so that repeating rest at most doubles the union's terms, and
// at most flexUnionBatchTerms.
func flexUnionBatchSize(n int, rest string) int {
	even := (n + flexUnionRounds*flexUnionWorkers - 1) / (flexUnionRounds * flexUnionWorkers)
	return min(flexUnionBatchTerms, max(flexUnionMinBatchTerms, flexUnionOperators(rest), even))
}

// flexUnionOperators counts query's `|` operators. A backslash escapes the
// next byte, and quoted text is skipped.
func flexUnionOperators(query string) int {
	n, quoted := 0, false
	for i := 0; i < len(query); i++ {
		switch c := query[i]; {
		case c == '\\':
			i++
		case quoted:
			quoted = c != '"'
		case c == '"':
			quoted = true
		case c == '|':
			n++
		}
	}
	return n
}

// flexTagUnionBatchTerms is the most keys one batch of a TAG key mirror
// union holds (keyTagUnionQuery). A TAG term costs about 40 us of Search, so
// a batch about 0.3 s, and its query text at most about 180 KB. Tests may
// lower it.
var flexTagUnionBatchTerms = 8192

// flexTagUnionMinBatchTerms is the fewest keys a batch of a TAG key mirror
// union holds when flexTagUnionParts spreads it over more batches than its
// size needs; a union of fewer than twice as many keys that fits one batch
// is one query. TPC-H Q2's 1,987-supplier `partsupp` demand reads in 76 ms
// as one query. Tests may lower it.
var flexTagUnionMinBatchTerms = 1024

// flexTagUnionParts cuts a TAG key mirror union's sorted keys into its
// batches within Search's result limit, in order, each of at most
// flexTagUnionBatchTerms keys:
//   - **At least one batch per worker.** A union that flexTagUnionBatchTerms
//     keys at a time reads as fewer than flexUnionWorkers batches is cut into
//     flexUnionWorkers even batches instead, or fewer where they would hold
//     under flexTagUnionMinBatchTerms keys. On the EC2 TPC-H SF1 Flex
//     fixture with mirrors (#636), Q7's 12,008 FRANCE and GERMANY customers
//     on `orders` took 0.90-0.96 s as one query and 0.35 s as 6 batches, and
//     Q7 0.6 s less; Q8's 29,952 AMERICA customers 0.79-0.83 s as 4 and
//     0.72-0.74 s as 6, and Q8 0.2 s less.
//   - **Otherwise flexTagUnionBatchTerms keys each, the last holding the
//     rest**, as before. The rest of the query, which every batch repeats,
//     can cost as much as the keys: Q8's `orders` demand repeats a two-year
//     `o_orderdate` range, and as 48 batches it took 2.9 s.
//
// One part: the union is read as one query. A read over the result limit
// keeps its own batches (flexUnionBatchesFor).
func flexTagUnionParts(alts []flexUnionAlt) [][]flexUnionAlt {
	n, size := len(alts), max(1, flexTagUnionBatchTerms)
	batches := (n + size - 1) / size
	if batches >= flexUnionWorkers {
		return flexUnionChunks(alts, flexTagUnionBatchTerms)
	}
	batches = max(batches, min(flexUnionWorkers, n/max(1, flexTagUnionMinBatchTerms)))
	parts := make([][]flexUnionAlt, 0, batches)
	for b := range batches {
		parts = append(parts, alts[b*n/batches:(b+1)*n/batches])
	}
	return parts
}

// flexUnionChunks cuts alts into batches of size, in order, the last holding
// the rest.
func flexUnionChunks(alts []flexUnionAlt, size int) [][]flexUnionAlt {
	size = max(1, size)
	parts := make([][]flexUnionAlt, 0, (len(alts)+size-1)/size)
	for b := 0; b < len(alts); b += size {
		parts = append(parts, alts[b:min(b+size, len(alts))])
	}
	return parts
}

// flexTagUnionWidest is the most bytes the keys of any k consecutive
// alternatives of a TAG key mirror union take in its query text, with their
// k-1 separators.
func flexTagUnionWidest(alts []flexUnionAlt, k int) int {
	k = min(max(1, k), len(alts))
	width := func(a flexUnionAlt) int { return len(escapeTag(strconv.FormatInt(a.lo, 10))) }
	sum := 0
	for _, a := range alts[:k] {
		sum += width(a)
	}
	most := sum
	for i := k; i < len(alts); i++ {
		sum += width(alts[i]) - width(alts[i-k])
		most = max(most, sum)
	}
	return most + k - 1
}

// snapshotQueryBytes bounds the text of one complete-candidate Search query.
// A longer query is read only as batches that each fit (snapshotQueryFits),
// up to flexSplitQueryBytes in all: TPC-H Q3's 147,126-order demand on
// lineitem is about 1.2 MB.
const (
	snapshotQueryBytes  = 1 << 20
	flexSplitQueryBytes = 8 << 20
)

// snapshotQueryFits reports whether completeSnapshotSearch can read query:
// it fits snapshotQueryBytes, or it is at most flexSplitQueryBytes and its
// key union splits into batches (flexUnionBatches) that each fit. A read
// over Search's result limit (flexUnionBatchesFor) cuts a range union into
// batches of at most as many ranges. It cuts a TAG key mirror union into at
// least 3 batches (2 if the limit is 1) of at most flexTagUnionBatchTerms
// keys, which can be more than its batches within the limit hold, so every
// run of that many keys must fit too.
func snapshotQueryFits(query string) bool {
	if len(query) <= snapshotQueryBytes {
		return true
	}
	if len(query) > flexSplitQueryBytes {
		return false
	}
	batches := flexUnionBatches(query, flexUnionBatchTerms)
	for _, b := range batches {
		if len(b) > snapshotQueryBytes {
			return false
		}
	}
	if batches == nil {
		return false
	}
	if pre, post, alts := flexUnionSplit(query); alts[0].tag {
		half := max(1, flexSearchResultLimit/2)
		fewest := (flexSearchResultLimit + half) / half // over the limit
		k := min(flexTagUnionBatchTerms, (len(alts)+fewest-1)/fewest)
		return len(pre)+len("@"+alts[0].field+":{}")+flexTagUnionWidest(alts, k)+len(post) <= snapshotQueryBytes
	}
	return true
}

// flexSearchResultLimit is Search's default result limit
// (search-max-search-results): one FT.SEARCH returns at most this many keys,
// and refuses a larger LIMIT. A batch of a read over it is sized for half of
// it, so a batch holding twice its share still fits. Tests may lower it.
var flexSearchResultLimit = 1_000_000

// flexUnionRange is one alternative of a key union, `@field:[lo hi]` with
// integer bounds, as unionQuery and integerRunUnionQuery write it.
var flexUnionRange = regexp.MustCompile(`^@([A-Za-z0-9_]+):\[(-?[0-9]+) (-?[0-9]+)\]$`)

// flexTagUnionField is the field of a TAG key mirror union,
// `@<keyTagPrefix>name:{k1|k2|…}` as keyTagUnionQuery writes it: the text
// before its `{`, from its `@`.
var flexTagUnionField = regexp.MustCompile(`^@(` + keyTagPrefix + `[A-Za-z0-9_]+):$`)

// flexUnionBatches splits query into queries over batches of at most size
// alternatives of its key union, or returns nil: a range union's batches
// hold flexUnionBatchSize ranges. The rest of the query is kept around each
// batch. The batches together match exactly the rows query
// matches, each in one batch, when:
//   - **The query is an intersection.** It has no `|` or `~` outside a
//     bracket, and the union is one top-level `( … )` group standing alone
//     between spaces. So the query is pre ∩ (r1 ∪ … ∪ rn) ∩ post, which is
//     the union over batches B of pre ∩ (∪B) ∩ post.
//   - **The alternatives are disjoint ranges on one field.** Each is
//     `@field:[lo hi]` with integer bounds within ±2^53, so exact as
//     doubles, and disjoint once identical ones are dropped. A row's HASH
//     holds one value of the field, so it matches at most one range, and so
//     at most one batch.
//   - **Or they are distinct keys of one TAG key mirror.** The union is a
//     top-level `@field:{k1|k2|…}` conjunct on a keyTagPrefix attribute,
//     which only an integer column's mirror has (column names cannot start
//     with "__"), and each key is canonical decimal text, a negative one's
//     minus escaped. The mirrored HASH field holds one canonical integer, so
//     a row has one tag and matches at most one key. Its batches are
//     flexTagUnionParts instead of batches of size.
//
// Every other query, a range union of fewer than twice size alternatives,
// and a TAG union that flexTagUnionParts reads as one query, isn't split. A
// backslash escapes the next byte, and quoted text is skipped.
func flexUnionBatches(query string, size int) []string {
	pre, post, alts := flexUnionSplit(query)
	if len(alts) > 0 && alts[0].tag {
		if parts := flexTagUnionParts(alts); len(parts) > 1 {
			return flexUnionJoin(pre, post, parts)
		}
		return nil
	}
	if len(alts) < 2*size {
		return nil
	}
	return flexUnionJoin(pre, post, flexUnionEven(alts, min(size, flexUnionBatchSize(len(alts), pre+post))))
}

// flexUnionBatchesFor is flexUnionBatches for a read of up to n keys. A read
// over flexSearchResultLimit can't be one FT.SEARCH, so a union of two or
// more alternatives is then split into about n/(flexSearchResultLimit/2)
// batches, each expected to fit the limit: a demand's keys are sorted, and a
// foreign key's rows spread over them (SSB SF1 Q3.1's lineorder budget,
// 2,000,000 rows, needs 4), or more where flexUnionBatchSize is smaller
// (Q3.1's 350 supplier ranges, with 72 monthly date ranges in the rest of
// the query, make 5, of 1.23M rows in all). A TAG key mirror union's batches
// hold at most flexTagUnionBatchTerms keys, the last holding the rest, as
// before: not flexTagUnionParts' batch per worker. TPC-H Q9's 10,664 parts
// on `lineitem`, read alone, took 1.05-1.07 s as the 4 batches its limit
// needs and 0.91 s as 6, but Q9 took 0.5 s longer with the 6 (#636). The
// batches are exact either way; completeSnapshotSearch refuses a batch over
// the limit.
func flexUnionBatchesFor(query string, n int) []string {
	if n <= flexSearchResultLimit {
		return flexUnionBatches(query, flexUnionBatchTerms)
	}
	pre, post, alts := flexUnionSplit(query)
	if len(alts) < 2 {
		return nil
	}
	half := max(1, flexSearchResultLimit/2)
	batches := (n + half - 1) / half
	need := (len(alts) + batches - 1) / batches
	if alts[0].tag {
		return flexUnionJoin(pre, post, flexUnionChunks(alts, min(flexTagUnionBatchTerms, need)))
	}
	return flexUnionJoin(pre, post, flexUnionEven(alts, min(flexUnionBatchSize(len(alts), pre+post), need)))
}

// flexUnionSplittable reports whether completeSnapshotSearch can split
// query's complete read under Search's result limit (flexUnionBatchesFor).
func flexUnionSplittable(query string) bool {
	_, _, alts := flexUnionSplit(query)
	return len(alts) >= 2
}

// flexUnionSplit finds query's largest key union that flexUnionBatches may
// split: query is pre (alts) post, or pre @field:{alts} post for a TAG key
// mirror union. No alternatives: there is none. A range's bounds are not
// parsed: an exclusive one, `[(lo hi]`, stays in pre or post as it is.
func flexUnionSplit(query string) (pre, post string, alts []flexUnionAlt) {
	type group struct {
		start, end int
		tag        bool // a `{ … }` group
	}
	var groups []group
	var stack []byte // the open brackets
	open, quoted := -1, false
	for i := 0; i < len(query); i++ {
		c := query[i]
		switch {
		case c == '\\':
			i++
		case quoted:
			quoted = c != '"'
		case c == '"':
			quoted = true
		case len(stack) > 0 && stack[len(stack)-1] == '[':
			// A range's bounds, such as an exclusive `[(9204 +inf]`, hold
			// no groups: only its `]` ends it.
			if c == ']' {
				stack = stack[:len(stack)-1]
			}
		case c == '(' || c == '[' || c == '{':
			if len(stack) == 0 && c != '[' {
				open = i
			}
			stack = append(stack, c)
		case c == ')' || c == ']' || c == '}':
			if len(stack) == 0 || stack[len(stack)-1] != map[byte]byte{')': '(', ']': '[', '}': '{'}[c] {
				return "", "", nil
			}
			if stack = stack[:len(stack)-1]; len(stack) == 0 && c != ']' {
				groups = append(groups, group{open, i, c == '}'})
			}
		case len(stack) == 0 && (c == '|' || c == '~'):
			return "", "", nil
		}
	}
	if len(stack) != 0 || quoted {
		return "", "", nil
	}
	var best []flexUnionAlt
	from, to := -1, -1
	for _, g := range groups {
		start := g.start
		var alts []flexUnionAlt
		if g.tag {
			// The field before the group: `@field:{`. Only a key mirror's.
			at := strings.LastIndexByte(query[:g.start], '@')
			m := flexTagUnionField.FindStringSubmatch(query[max(at, 0):g.start])
			if at < 0 || m == nil {
				continue
			}
			start, alts = at, flexTagUnionAlts(m[1], query[g.start+1:g.end])
		} else {
			alts = flexUnionAlts(query[g.start+1 : g.end])
		}
		if start > 0 && query[start-1] != ' ' || g.end+1 < len(query) && query[g.end+1] != ' ' {
			continue // negated, optional or field-scoped: not a conjunct
		}
		if len(alts) > len(best) {
			best, from, to = alts, start, g.end
		}
	}
	if best == nil {
		return "", "", nil
	}
	return query[:from], query[to+1:], best
}

// flexUnionEven cuts a range union's alternatives into batches of at most
// size, in order: as few batches as that allows, their sizes differing by at
// most one.
func flexUnionEven(alts []flexUnionAlt, size int) [][]flexUnionAlt {
	size = max(1, size)
	batches := (len(alts) + size - 1) / size
	parts := make([][]flexUnionAlt, 0, batches)
	for b := range batches {
		parts = append(parts, alts[b*len(alts)/batches:(b+1)*len(alts)/batches])
	}
	return parts
}

// flexUnionJoin writes pre (part) post, or pre @field:{part} post for a TAG
// key mirror union, for each part of a union's alternatives, in order.
func flexUnionJoin(pre, post string, parts [][]flexUnionAlt) []string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part[0].tag {
			terms := make([]string, 0, len(part))
			for _, a := range part {
				terms = append(terms, escapeTag(strconv.FormatInt(a.lo, 10)))
			}
			out = append(out, pre+"@"+part[0].field+":{"+strings.Join(terms, "|")+"}"+post)
			continue
		}
		terms := make([]string, 0, len(part))
		for _, a := range part {
			terms = append(terms, fmt.Sprintf("@%s:[%d %d]", a.field, a.lo, a.hi))
		}
		out = append(out, pre+"("+strings.Join(terms, " | ")+")"+post)
	}
	return out
}

type flexUnionAlt struct {
	field  string
	lo, hi int64
	tag    bool // a key of a TAG key mirror union: lo == hi
}

// flexTagUnionAlts parses a TAG key mirror union's content on field into
// sorted, distinct keys (see flexUnionBatches), or returns nil. Each key must
// be canonical decimal text, as keyTagUnionQuery writes it: no sign but an
// escaped minus, no leading zero, no "-0".
func flexTagUnionAlts(field, content string) []flexUnionAlt {
	var alts []flexUnionAlt
	for _, term := range strings.Split(content, "|") {
		text := term
		if digits, neg := strings.CutPrefix(term, `\-`); neg {
			text = "-" + digits
		}
		k, err := strconv.ParseInt(text, 10, 64)
		if err != nil || strconv.FormatInt(k, 10) != text || escapeTag(text) != term {
			return nil
		}
		alts = append(alts, flexUnionAlt{field: field, lo: k, hi: k, tag: true})
	}
	slices.SortFunc(alts, func(a, b flexUnionAlt) int { return cmp.Compare(a.lo, b.lo) })
	return slices.Compact(alts)
}

// flexUnionAlts parses a union group's content into sorted, disjoint
// alternatives on one field (see flexUnionBatches), or returns nil.
func flexUnionAlts(content string) []flexUnionAlt {
	const exact = 1 << 53
	var alts []flexUnionAlt
	for _, term := range strings.Split(content, " | ") {
		m := flexUnionRange.FindStringSubmatch(term)
		if m == nil || len(alts) > 0 && m[1] != alts[0].field {
			return nil
		}
		lo, err1 := strconv.ParseInt(m[2], 10, 64)
		hi, err2 := strconv.ParseInt(m[3], 10, 64)
		if err1 != nil || err2 != nil || lo > hi || lo < -exact || hi > exact {
			return nil
		}
		alts = append(alts, flexUnionAlt{field: m[1], lo: lo, hi: hi})
	}
	slices.SortFunc(alts, func(a, b flexUnionAlt) int { return cmp.Or(cmp.Compare(a.lo, b.lo), cmp.Compare(a.hi, b.hi)) })
	alts = slices.Compact(alts)
	for i := 1; i < len(alts); i++ {
		if alts[i].lo <= alts[i-1].hi {
			return nil
		}
	}
	return alts
}

// completeSnapshotSearch is completeSnapshotSearchOnce, except that a query
// flexUnionBatchesFor splits runs as its batches, flexUnionWorkers at a time.
// Each batch is an ordinary complete read with its own index proofs and
// LIMIT 0 min(n, flexSearchResultLimit). Their rows are disjoint, so the
// merged reply's count is the sum of theirs, exactly the query's count. Its
// keys are theirs, unless that count exceeds n: then every caller refuses or
// rejects the read, as with one query, and no keys are kept. A batch that
// finishes after the counts so far exceed n drops its keys at once, so at
// most n keys and the replies in flight are held. A batch's warning is
// returned as its reply, which callers reject. Any other error fails the
// read, before Search's own result-limit refusal, which is returned only when
// no batch failed otherwise. Batches not yet started don't run once one has
// failed. A batch whose count exceeds its own LIMIT, while the merged count
// fits n, is that same refusal: Search can't return its keys in one reply.
func completeSnapshotSearch(ctx context.Context, s *store, seg snapshotSegment, query string, n int) (any, error) {
	batches := flexUnionBatchesFor(query, n)
	if batches == nil {
		return completeSnapshotSearchOnce(ctx, s, seg, query, n)
	}
	limit := min(n, flexSearchResultLimit)
	type outcome struct {
		count   int64
		keys    []string
		warning any
		err     error
	}
	results := make([]outcome, len(batches))
	var failed atomic.Bool
	var seen atomic.Int64
	var wg sync.WaitGroup
	slots := make(chan struct{}, flexUnionWorkers)
	for i, q := range batches {
		slots <- struct{}{}
		if failed.Load() {
			<-slots
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			r := &results[i]
			reply, err := completeSnapshotSearchOnce(ctx, s, seg, q, limit)
			if err == nil && snapshotReplyWarning(reply) {
				r.warning = reply
			} else if err == nil {
				if r.count, err = parseSearchCount(reply); err == nil {
					r.keys, err = parseSearchKeys(reply)
				}
				if seen.Add(r.count) > int64(n) {
					r.keys = nil
				}
			}
			if r.err = err; err != nil {
				failed.Store(true)
			}
		}()
	}
	wg.Wait()
	limited := false
	for _, r := range results {
		switch {
		case r.err == errCompleteSnapshotLimit:
			limited = true
		case r.err != nil:
			return nil, r.err
		case r.warning != nil:
			return r.warning, nil
		}
	}
	if limited {
		return nil, errCompleteSnapshotLimit
	}
	total, over := int64(0), false
	for _, r := range results {
		total += r.count
		over = over || r.count > int64(limit)
	}
	if over && total <= int64(n) {
		return nil, errCompleteSnapshotLimit
	}
	keys := make([]any, 0)
	if total <= int64(n) {
		keys = make([]any, 0, total)
		for _, r := range results {
			for _, k := range r.keys {
				keys = append(keys, map[string]any{"id": k})
			}
		}
	}
	return map[string]any{"total_results": total, "results": keys}, nil
}
