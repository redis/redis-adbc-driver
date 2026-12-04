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
const (
	// flexUnionSplitTerms: a union within Search's result limit is split
	// from twice as many alternatives, and a batch holds at most this many.
	flexUnionSplitTerms = 256
	// flexUnionBatchTerms is the fewest alternatives a batch holds, unless
	// the read's result limit needs smaller batches.
	flexUnionBatchTerms = 32
	// flexUnionWorkers is how many batches are read at once.
	flexUnionWorkers = 6
	// flexUnionRounds is how many batches each worker is meant to read.
	flexUnionRounds = 8
)

// flexUnionBatchSize is how many of n alternatives one batch of a split union
// holds, where rest is the rest of the query, which every batch repeats:
// enough for flexUnionRounds batches per worker, but at least
// flexUnionBatchTerms and at least rest's own alternatives (its `|`
// operators), so that repeating rest at most doubles the union's terms, and
// at most flexUnionSplitTerms.
func flexUnionBatchSize(n int, rest string) int {
	even := (n + flexUnionRounds*flexUnionWorkers - 1) / (flexUnionRounds * flexUnionWorkers)
	return min(flexUnionSplitTerms, max(flexUnionBatchTerms, flexUnionOperators(rest), even))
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

// flexSearchResultLimit is Search's default result limit
// (search-max-search-results): one FT.SEARCH returns at most this many keys,
// and refuses a larger LIMIT. A batch of a read over it is sized for half of
// it, so a batch holding twice its share still fits. Tests may lower it.
var flexSearchResultLimit = 1_000_000

// flexUnionRange is one alternative of a key union, `@field:[lo hi]` with
// integer bounds, as unionQuery and integerRunUnionQuery write it.
var flexUnionRange = regexp.MustCompile(`^@([A-Za-z0-9_]+):\[(-?[0-9]+) (-?[0-9]+)\]$`)

// flexUnionBatches splits query into queries over batches of its key union,
// of flexUnionBatchSize alternatives, or returns nil. The rest of the query
// is kept around each batch. The batches together match exactly the rows query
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
//
// Every other query, and a union of fewer than 2*flexUnionSplitTerms
// alternatives, isn't split. A backslash escapes the next byte, and quoted
// text is skipped.
func flexUnionBatches(query string) []string {
	pre, post, alts := flexUnionSplit(query)
	if len(alts) < 2*flexUnionSplitTerms {
		return nil
	}
	return flexUnionJoin(pre, post, alts, flexUnionBatchSize(len(alts), pre+post))
}

// flexUnionBatchesFor is flexUnionBatches for a read of up to n keys. A read
// over flexSearchResultLimit can't be one FT.SEARCH, so a union of two or
// more alternatives is then split into about n/(flexSearchResultLimit/2)
// batches, each expected to fit the limit: a demand's keys are sorted, and a
// foreign key's rows spread over them (SSB SF1 Q3.1's lineorder budget,
// 2,000,000 rows, needs 4), or more where flexUnionBatchSize is smaller
// (Q3.1's 350 supplier ranges, with 72 monthly date ranges in the rest of
// the query, make 5, of 1.23M rows in all). The batches are exact either
// way; completeSnapshotSearch refuses a batch over the limit.
func flexUnionBatchesFor(query string, n int) []string {
	if n <= flexSearchResultLimit {
		return flexUnionBatches(query)
	}
	pre, post, alts := flexUnionSplit(query)
	if len(alts) < 2 {
		return nil
	}
	half := max(1, flexSearchResultLimit/2)
	batches := (n + half - 1) / half
	size := min(flexUnionBatchSize(len(alts), pre+post), (len(alts)+batches-1)/batches)
	return flexUnionJoin(pre, post, alts, size)
}

// flexUnionSplittable reports whether completeSnapshotSearch can split
// query's complete read under Search's result limit (flexUnionBatchesFor).
func flexUnionSplittable(query string) bool {
	_, _, alts := flexUnionSplit(query)
	return len(alts) >= 2
}

// flexUnionSplit finds query's largest key union that flexUnionBatches may
// split: query is pre (alts) post. No alternatives: there is none.
func flexUnionSplit(query string) (pre, post string, alts []flexUnionAlt) {
	type group struct{ start, end int }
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
		case c == '(' || c == '[' || c == '{':
			if len(stack) == 0 && c == '(' {
				open = i
			}
			stack = append(stack, c)
		case c == ')' || c == ']' || c == '}':
			if len(stack) == 0 || stack[len(stack)-1] != map[byte]byte{')': '(', ']': '[', '}': '{'}[c] {
				return "", "", nil
			}
			if stack = stack[:len(stack)-1]; len(stack) == 0 && c == ')' {
				groups = append(groups, group{open, i})
			}
		case len(stack) == 0 && (c == '|' || c == '~'):
			return "", "", nil
		}
	}
	if len(stack) != 0 || quoted {
		return "", "", nil
	}
	var best []flexUnionAlt
	at := group{-1, -1}
	for _, g := range groups {
		if g.start > 0 && query[g.start-1] != ' ' || g.end+1 < len(query) && query[g.end+1] != ' ' {
			continue // negated, optional or field-scoped: not a conjunct
		}
		if alts := flexUnionAlts(query[g.start+1 : g.end]); len(alts) > len(best) {
			best, at = alts, g
		}
	}
	if best == nil {
		return "", "", nil
	}
	return query[:at.start], query[at.end+1:], best
}

// flexUnionJoin writes pre (alts) post as batches of at most size of alts:
// as few batches as that allows, in order, their sizes differing by at most
// one.
func flexUnionJoin(pre, post string, alts []flexUnionAlt, size int) []string {
	size = max(1, size)
	batches := (len(alts) + size - 1) / size
	out := make([]string, 0, batches)
	for b := range batches {
		part := alts[b*len(alts)/batches : (b+1)*len(alts)/batches]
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
		alts = append(alts, flexUnionAlt{m[1], lo, hi})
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
