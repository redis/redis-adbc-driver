// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func keyUnion(field string, keys []int64) string {
	terms := make([]string, len(keys))
	for i, k := range keys {
		terms[i] = fmt.Sprintf("@%s:[%d %d]", field, k, k)
	}
	return "(" + strings.Join(terms, " | ") + ")"
}

func sparseKeys(n int) []int64 {
	keys := make([]int64, n)
	for i := range keys {
		keys[i] = int64(3*i + 1)
	}
	return keys
}

// A complete Flex candidate query is split into batches of its key union
// only where the batches match exactly its rows, each once: a top-level
// conjunct of disjoint integer ranges on one field, in a query whose top
// level is an intersection. TPC-H Q9's 10,664-term l_partkey demand took
// 122 s as one FT.SEARCH on SF1 Flex. 600 terms make 19 batches of at most
// 32 (flexUnionMinBatchTerms).
func TestFlexUnionBatchesSplitsOnlyExactKeyUnions(t *testing.T) {
	keys := sparseKeys(600)
	union := keyUnion("k", keys)
	pre, post := "@a:[1 5] ", ` @t:{x | y\)} -@b:[0 0] "p | q"`
	batches := flexUnionBatches(pre+union+post, flexUnionBatchTerms)
	if len(batches) != 19 {
		t.Fatalf("600 terms: %d batches, want 19", len(batches))
	}
	var got []int64
	term := regexp.MustCompile(`@k:\[(-?\d+) (-?\d+)\]`)
	for _, b := range batches {
		inner, ok := strings.CutPrefix(b, pre+"(")
		if !ok {
			t.Fatalf("batch lost its prefix: %.80s", b)
		}
		if inner, ok = strings.CutSuffix(inner, ")"+post); !ok {
			t.Fatalf("batch lost its suffix: %.80s", b)
		}
		terms := strings.Split(inner, " | ")
		if len(terms) > flexUnionMinBatchTerms {
			t.Fatalf("batch of %d terms", len(terms))
		}
		for _, x := range terms {
			m := term.FindStringSubmatch(x)
			if m == nil || m[1] != m[2] {
				t.Fatalf("batch term %q", x)
			}
			k, _ := strconv.ParseInt(m[1], 10, 64)
			got = append(got, k)
		}
	}
	if !slices.Equal(got, keys) {
		t.Fatalf("batches hold %d keys, want the union's %d once each", len(got), len(keys))
	}

	// Identical terms are dropped; ranges and unsorted input are fine.
	shuffled := slices.Clone(keys)
	slices.Reverse(shuffled)
	dup := keyUnion("k", append(shuffled, keys...))
	if b := flexUnionBatches(dup, flexUnionBatchTerms); len(b) != 19 {
		t.Fatalf("duplicated terms: %d batches, want 19", len(b))
	}
	var runs []string
	for i := int64(0); i < 600; i++ {
		runs = append(runs, fmt.Sprintf("@k:[%d %d]", 10*i, 10*i+4))
	}
	if b := flexUnionBatches("("+strings.Join(runs, " | ")+")", flexUnionBatchTerms); len(b) != 19 {
		t.Fatalf("disjoint ranges: %d batches, want 19", len(b))
	}
	// The larger of two qualifying unions is split; the other is kept whole,
	// in every batch, so batches hold at least its 520 alternatives, up to
	// flexUnionBatchTerms.
	small := keyUnion("j", sparseKeys(520))
	if b := flexUnionBatches(small+" "+union, flexUnionBatchTerms); len(b) != 3 || !strings.HasPrefix(b[0], small+" (") {
		t.Fatalf("two unions: %d batches, want 3 of 200", len(b))
	}
	if b := flexUnionBatches(keyUnion("j", sparseKeys(40))+" "+union, flexUnionBatchTerms); len(b) != 16 {
		t.Fatalf("with a 40-term union: %d batches, want 16 of 37-38", len(b))
	}
	// Quoted and escaped bars are not operators.
	if n := flexUnionOperators(`@t:{x | y\|} "p | q" (@a:[1 1] | @a:[3 3])`); n != 2 {
		t.Fatalf("%d operators, want 2", n)
	}
	// A large union is read as flexUnionRounds batches per worker.
	if b := flexUnionBatches(keyUnion("k", sparseKeys(4800)), flexUnionBatchTerms); len(b) != flexUnionRounds*flexUnionWorkers {
		t.Fatalf("4,800 terms: %d batches, want %d of 100", len(b), flexUnionRounds*flexUnionWorkers)
	}

	with := func(extra string) string {
		return "(" + strings.Join(append(strings.Split(union[1:len(union)-1], " | "), extra), " | ") + ")"
	}
	for name, q := range map[string]string{
		"too few terms":   keyUnion("k", sparseKeys(2*flexUnionBatchTerms-1)),
		"top-level OR":    union + " | @a:[1 1]",
		"negated":         "-" + union,
		"optional":        "~" + union,
		"optional term":   union + " ~@a:[1 1]",
		"field scoped":    "@k:" + union,
		"not standalone":  union + "@a:[1 1]",
		"widened missing": "(" + union + " | @__rowid:[-inf 5])",
		"two fields":      with("@j:[5000 5000]"),
		"overlap":         with("@k:[1 4]"),
		"decimal bound":   with("@k:[2.5 2.5]"),
		"infinite bound":  with("@k:[-inf -1]"),
		"exclusive bound": with("@k:[(5000 5001]"),
		"inexact bound":   with("@k:[9007199254740993 9007199254740993]"),
		"reversed range":  with("@k:[5001 5000]"),
		"unbalanced":      "(" + union,
		"mismatched":      "[" + union[1:],
		"unclosed quote":  union + ` "a`,
		"tag union":       "@t:{" + strings.Repeat("a | ", 600) + "b}",
	} {
		if b := flexUnionBatches(q, flexUnionBatchTerms); b != nil {
			t.Errorf("%s: split into %d batches", name, len(b))
		}
	}
}

// unionSearchReplies answers FT.INFO and FT.SEARCH for a fake segment whose
// row i has k = i % 1700 and a = i % 5. Its FT.SEARCH evaluates the query
// literally: top-level conjuncts, each a range or a union of ranges.
type unionSearchReplies struct {
	seg               snapshotSegment
	searches, maxTerm atomic.Int64
	inFlight, maxLive atomic.Int64
	// fail, when set, gives a batch containing a key its error or warning.
	fail func(query string) (error, bool)
	// maxResults, when nonzero, is Search's result limit: a larger LIMIT
	// gets its native refusal.
	maxResults int
	mu         sync.Mutex
}

var unionRange = regexp.MustCompile(`^@(\w+):\[(-?\d+) (-?\d+)\]$`)

func (h *unionSearchReplies) matches(query string, row int64) bool {
	vals := map[string]int64{"k": row % 1700, "a": row % 5}
	// Top-level conjuncts are separated by spaces outside brackets.
	depth, start := 0, 0
	var conjs []string
	for i := 0; i <= len(query); i++ {
		if i == len(query) || query[i] == ' ' && depth == 0 {
			if i > start {
				conjs = append(conjs, query[start:i])
			}
			start = i + 1
			continue
		}
		switch query[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		}
	}
	for _, c := range conjs {
		alts := []string{c}
		if strings.HasPrefix(c, "(") {
			alts = strings.Split(c[1:len(c)-1], " | ")
		}
		hit := false
		for _, a := range alts {
			m := unionRange.FindStringSubmatch(a)
			lo, _ := strconv.ParseInt(m[2], 10, 64)
			hi, _ := strconv.ParseInt(m[3], 10, 64)
			v := vals[m[1]]
			hit = hit || v >= lo && v <= hi
		}
		if !hit {
			return false
		}
	}
	return true
}

func (h *unionSearchReplies) reply(c goredis.Cmder) error {
	switch c.Name() {
	case "ft.info":
		c.(onceCmd).SetVal(pageReadyInfo(h.seg))
	case "ft.search":
		h.searches.Add(1)
		live := h.inFlight.Add(1)
		defer h.inFlight.Add(-1)
		for {
			m := h.maxLive.Load()
			if live <= m || h.maxLive.CompareAndSwap(m, live) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond) // let batches overlap
		q, n := fmt.Sprint(c.Args()[2]), c.Args()[6].(int)
		if h.maxResults > 0 && n > h.maxResults {
			return completeLimitError(fmt.Sprintf("LIMIT exceeds maximum of %d", h.maxResults))
		}
		terms := int64(strings.Count(q, "|") + 1)
		for {
			m := h.maxTerm.Load()
			if terms <= m || h.maxTerm.CompareAndSwap(m, terms) {
				break
			}
		}
		if h.fail != nil {
			if err, warn := h.fail(q); err != nil {
				return err
			} else if warn {
				c.(onceCmd).SetVal(map[string]any{"total_results": int64(0), "results": []any{}, "warning": []any{"Timeout limit was reached"}})
				return nil
			}
		}
		var results []any
		total := int64(0)
		for i := int64(1); i <= h.seg.Rows; i++ {
			if h.matches(q, i) {
				total++
				if len(results) < n {
					results = append(results, map[string]any{"id": h.seg.Prefix + strconv.FormatInt(i, 10)})
				}
			}
		}
		c.(onceCmd).SetVal(map[string]any{"total_results": total, "results": results, "warning": []any{}})
	default:
		return fmt.Errorf("unexpected %s", c.Name())
	}
	return nil
}

func (h *unionSearchReplies) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *unionSearchReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, c goredis.Cmder) error {
		err := h.reply(c)
		if err != nil {
			c.SetErr(err)
		}
		return err
	}
}
func (h *unionSearchReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cs []goredis.Cmder) error {
		var es []error
		for _, c := range cs {
			if err := h.reply(c); err != nil {
				c.SetErr(err)
				es = append(es, err)
			}
		}
		if len(es) == 1 {
			return es[0] // a direct native refusal, as Redis replies
		}
		return errors.Join(es...)
	}
}

func searchReplyKeys(t *testing.T, reply any) (int64, []string) {
	t.Helper()
	count, err := parseSearchCount(reply)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := parseSearchKeys(reply)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(keys)
	return count, keys
}

// A split union's batches run on parallel workers and reply as the one query
// would: the same count, and the same keys whenever they fit LIMIT n.
func TestCompleteSnapshotSearchBatchesMatchOneQuery(t *testing.T) {
	ctx := context.Background()
	h := &unionSearchReplies{seg: snapshotSegment{Prefix: "p:", Index: "idx", Rows: 5000}}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	t.Cleanup(func() { _ = c.Close() })
	c.AddHook(h)
	s := &store{client: c, flex: true}
	q := "@a:[0 2] " + keyUnion("k", sparseKeys(1200))

	h.searches.Store(0)
	once, err := completeSnapshotSearchOnce(ctx, s, h.seg, q, 5000)
	if err != nil {
		t.Fatal(err)
	}
	wantCount, wantKeys := searchReplyKeys(t, once)
	if wantCount == 0 || wantCount != int64(len(wantKeys)) {
		t.Fatalf("fixture: %d candidates, %d keys", wantCount, len(wantKeys))
	}

	h.searches.Store(0)
	h.maxTerm.Store(0)
	h.maxLive.Store(0)
	reply, err := completeSnapshotSearch(ctx, s, h.seg, q, 5000)
	if err != nil {
		t.Fatal(err)
	}
	count, keys := searchReplyKeys(t, reply)
	if count != wantCount || !slices.Equal(keys, wantKeys) {
		t.Fatalf("batches: %d candidates (%d keys), one query: %d", count, len(keys), wantCount)
	}
	if n := h.searches.Load(); n != 38 {
		t.Errorf("%d FT.SEARCH calls, want 38 batches of at most 32 terms", n)
	}
	if m := h.maxTerm.Load(); m > flexUnionMinBatchTerms {
		t.Errorf("a batch of %d terms", m)
	}
	if m := h.maxLive.Load(); m < 2 || m > flexUnionWorkers {
		t.Errorf("%d batches at once, want 2..%d", m, flexUnionWorkers)
	}

	// The count probe, and a fetch whose LIMIT the count exceeds.
	if reply, err = completeSnapshotSearch(ctx, s, h.seg, q, 0); err != nil {
		t.Fatal(err)
	}
	if count, keys = searchReplyKeys(t, reply); count != wantCount || len(keys) != 0 {
		t.Fatalf("count probe: %d candidates, %d keys", count, len(keys))
	}
	if reply, err = completeSnapshotSearch(ctx, s, h.seg, q, int(wantCount-1)); err != nil {
		t.Fatal(err)
	}
	if count, keys = searchReplyKeys(t, reply); count != wantCount || len(keys) != 0 {
		t.Fatalf("over LIMIT: %d candidates, %d keys", count, len(keys))
	}
	if _, err := completeSnapshotIDsWithin(reply, h.seg, count, 5000); err == nil {
		t.Fatal("an over-LIMIT batched reply materialized")
	}

	// A warning in any batch is returned; callers reject it.
	h.fail = func(q string) (error, bool) { return nil, strings.Contains(q, "@k:[1201 1201]") }
	if reply, err = completeSnapshotSearch(ctx, s, h.seg, q, 5000); err != nil || !snapshotReplyWarning(reply) {
		t.Fatalf("warning: %v %v", snapshotReplyWarning(reply), err)
	}
	// Any other error comes before Search's result-limit refusal. Batches not
	// started once one has failed don't run, so both are in the first round:
	// key 211 is in the third batch, and the first batch's refusal waits for
	// that batch to be sent.
	limit := completeLimitError("LIMIT exceeds maximum of 10")
	lost := make(chan struct{})
	h.fail = func(q string) (error, bool) {
		if strings.Contains(q, "@k:[1 1]") {
			select {
			case <-lost:
			case <-time.After(10 * time.Second):
			}
			return limit, false
		}
		if strings.Contains(q, "@k:[211 211]") {
			close(lost)
			return errors.New("reply lost"), false
		}
		return nil, false
	}
	if _, err := completeSnapshotSearch(ctx, s, h.seg, q, 5000); err == nil || err == errCompleteSnapshotLimit {
		t.Fatalf("lost reply with a limit refusal: %v", err)
	}
	h.fail = func(string) (error, bool) { return limit, false }
	if _, err := completeSnapshotSearch(ctx, s, h.seg, q, 5000); err != errCompleteSnapshotLimit {
		t.Fatalf("every batch refused its LIMIT: %v", err)
	}
}

// A complete read over Search's result limit can't be one FT.SEARCH. At SSB
// SF1, Q3.1's lineorder filter is 72 monthly date ranges and 350 ASIA
// supplier ranges, which keep 1.23M rows: the larger union splits into 5
// batches of 70 ranges, as many as the date union every batch keeps, and
// holds every supplier range once. A smaller union splits into as many
// batches as the result limit needs. Within the limit, the query keeps its
// batching by terms alone.
func TestFlexUnionBatchesForSplitsOverResultLimit(t *testing.T) {
	var dates []string
	for m := 0; m < 72; m++ {
		d := (1992+m/12)*10000 + (m%12+1)*100
		dates = append(dates, fmt.Sprintf("@lo_orderdate:[%d %d]", d+1, d+31))
	}
	pre, post := "("+strings.Join(dates, " | ")+") ", ` -@b:[0 0]`
	keys := sparseKeys(350)
	q := pre + keyUnion("lo_suppkey", keys) + post
	if !flexUnionSplittable(q) {
		t.Fatal("Q3.1's filter is not splittable")
	}
	if b := flexUnionBatchesFor(q, flexSearchResultLimit); b != nil {
		t.Fatalf("within the limit: %d batches, want one query", len(b))
	}
	term := regexp.MustCompile(`@lo_suppkey:\[(-?\d+) (-?\d+)\]`)
	for _, c := range []struct{ ranges, n, batches int }{
		{350, 1_227_000, 5}, {350, 2_000_000, 5}, {350, flexSearchResultLimit + 1, 5},
		{90, 1_227_000, 3}, {90, 2_000_000, 4}, {90, flexSearchResultLimit + 1, 3},
	} {
		keys := sparseKeys(c.ranges)
		q := pre + keyUnion("lo_suppkey", keys) + post
		b := flexUnionBatchesFor(q, c.n)
		if len(b) != c.batches {
			t.Fatalf("%d ranges, %d keys: %d batches, want %d", c.ranges, c.n, len(b), c.batches)
		}
		var got []int64
		for _, x := range b {
			if !strings.HasPrefix(x, pre+"(") || !strings.HasSuffix(x, ")"+post) {
				t.Fatalf("a batch lost the rest of the query: %.120s", x)
			}
			ms := term.FindAllStringSubmatch(x, -1)
			if len(ms) > (len(keys)+c.batches-1)/c.batches {
				t.Fatalf("a batch of %d of %d ranges", len(ms), len(keys))
			}
			for _, m := range ms {
				k, _ := strconv.ParseInt(m[1], 10, 64)
				got = append(got, k)
			}
		}
		if !slices.Equal(got, keys) {
			t.Fatalf("%d keys: batches hold %d ranges, want the union's %d once each", c.n, len(got), len(keys))
		}
	}
	// A large union alone is read as about flexUnionRounds batches per worker.
	if b := flexUnionBatchesFor(keyUnion("k", sparseKeys(1924)), 2_000_000); len(b) != 47 {
		t.Fatalf("1,924 terms over the limit: %d batches, want 47 of 40-41", len(b))
	}
	// One alternative, or no exact union, can't be split under the limit.
	for name, x := range map[string]string{
		"one range":    "@a:[1 5] (@lo_suppkey:[1 400])" + post,
		"top-level OR": keyUnion("k", keys) + " | @a:[1 1]",
		"no union":     "@a:[1 5]",
	} {
		if flexUnionSplittable(x) || flexUnionBatchesFor(x, 2_000_000) != nil {
			t.Errorf("%s: split over the limit", name)
		}
	}
}

// Over Search's result limit, a union's batches each ask at most the limit
// and reply together as one unlimited query would. A batch whose count still
// exceeds the limit gets Search's own result-limit refusal, as one query
// does, so callers keep their directory fallback, never a short set. Within
// the limit nothing changes: one query.
func TestCompleteSnapshotSearchSplitsOverResultLimit(t *testing.T) {
	limit := flexSearchResultLimit
	flexSearchResultLimit = 200
	t.Cleanup(func() { flexSearchResultLimit = limit })
	ctx := context.Background()
	h := &unionSearchReplies{seg: snapshotSegment{Prefix: "p:", Index: "idx", Rows: 5000}}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	t.Cleanup(func() { _ = c.Close() })
	c.AddHook(h)
	s := &store{client: c, flex: true}
	q := "@a:[0 2] " + keyUnion("k", sparseKeys(300))
	all, err := completeSnapshotSearchOnce(ctx, s, h.seg, q, 5000)
	if err != nil {
		t.Fatal(err)
	}
	wantCount, wantKeys := searchReplyKeys(t, all)
	if wantCount <= 2*200 || wantCount != int64(len(wantKeys)) {
		t.Fatalf("fixture: %d candidates, %d keys", wantCount, len(wantKeys))
	}

	h.maxResults = flexSearchResultLimit
	if _, err := completeSnapshotSearchOnce(ctx, s, h.seg, q, int(wantCount)); err != errCompleteSnapshotLimit {
		t.Fatalf("one query over the limit: %v", err)
	}
	h.searches.Store(0)
	reply, err := completeSnapshotSearch(ctx, s, h.seg, q, int(wantCount))
	if err != nil {
		t.Fatal(err)
	}
	count, keys := searchReplyKeys(t, reply)
	if count != wantCount || !slices.Equal(keys, wantKeys) {
		t.Fatalf("batches: %d candidates (%d keys), one unlimited query: %d", count, len(keys), wantCount)
	}
	if want := int64(len(flexUnionBatchesFor(q, int(wantCount)))); want < 3 || h.searches.Load() != want {
		t.Fatalf("%d FT.SEARCH calls, want %d batches", h.searches.Load(), want)
	}
	if _, err := completeSnapshotIDsWithin(reply, h.seg, count, wantCount); err != nil {
		t.Fatalf("batched reply did not materialize: %v", err)
	}

	// Within the limit: one query, as before.
	small := "@a:[0 2] " + keyUnion("k", sparseKeys(30))
	h.searches.Store(0)
	if reply, err = completeSnapshotSearch(ctx, s, h.seg, small, flexSearchResultLimit); err != nil {
		t.Fatal(err)
	}
	if n, _ := searchReplyKeys(t, reply); n == 0 || n > 200 || h.searches.Load() != 1 {
		t.Fatalf("within the limit: %d candidates in %d FT.SEARCH calls", n, h.searches.Load())
	}

	// A batch still over the limit: k = 0..999 is most of the rows.
	skew := "@a:[0 4] (@k:[0 999] | @k:[1000 1000])"
	h.maxResults = 0
	all, err = completeSnapshotSearchOnce(ctx, s, h.seg, skew, 5000)
	if err != nil {
		t.Fatal(err)
	}
	skewCount, _ := searchReplyKeys(t, all)
	h.maxResults = flexSearchResultLimit
	if _, err := completeSnapshotSearch(ctx, s, h.seg, skew, int(skewCount)); err != errCompleteSnapshotLimit {
		t.Fatalf("a batch over the limit: %v, want Search's result-limit refusal", err)
	}
	// Over n, the reply keeps no keys and callers refuse it, as before.
	if reply, err = completeSnapshotSearch(ctx, s, h.seg, q, int(wantCount)-1); err != nil {
		t.Fatal(err)
	}
	if n, k := searchReplyKeys(t, reply); n != wantCount || len(k) != 0 {
		t.Fatalf("over n: %d candidates, %d keys", n, len(k))
	}
}

// tagUnion is a TAG key mirror union of keys on field's mirror, as
// keyTagUnionQuery writes it.
func tagUnion(field string, keys []int64) string {
	terms := make([]string, len(keys))
	for i, k := range keys {
		terms[i] = escapeTag(strconv.FormatInt(k, 10))
	}
	return "@" + keyTagPrefix + field + ":{" + strings.Join(terms, "|") + "}"
}

// A TAG key mirror union within Search's result limit is read as at least
// one batch per Search worker (flexTagUnionParts), in batches of at least
// flexTagUnionMinBatchTerms keys, or as before where its size already gives
// that many. Over the limit, its batches are as before. The cases are the
// TPC-H SF1 Flex reads measured with mirrors (#636): their key counts, the
// rest of the query they repeat, and the row budget the read passes
// (flexSharedSplitFor: 2,000,000 for lineitem, 750,000 for orders and
// 524,288 for partsupp).
func TestFlexTagUnionPartsMeasuredShapes(t *testing.T) {
	date := "@o_orderdate:[9131 9861] "
	for _, c := range []struct {
		name      string
		keys      int
		pre, post string
		n         int
		want      []int // batch sizes; nil: one query
	}{
		{"Q2 partsupp suppliers", 1987, tagUnion("ps_partkey", sparseKeys(747)) + " ", "", 524_288, nil},
		{"under twice the minimum", 2047, "", "", 750_000, nil},
		{"twice the minimum", 2048, "", "", 750_000, []int{1024, 1024}},
		{"Q7 orders customers", 12008, "", "", 750_000, []int{2001, 2001, 2002, 2001, 2001, 2002}},
		{"Q8 orders customers", 29952, date, "", 750_000, []int{4992, 4992, 4992, 4992, 4992, 4992}},
		{"Q3 orders customers", 30142, "@o_orderdate:[-inf (9204] ", "", 750_000, []int{5023, 5024, 5024, 5023, 5024, 5024}},
		{"Q9 lineitem parts, over the limit", 10664, "", "", 2_000_000, []int{2666, 2666, 2666, 2666}},
		{"Q9's parts within the limit", 10664, "", "", 750_000, []int{1777, 1777, 1778, 1777, 1777, 1778}},
		{"Q5 lineitem orders", 46008, "", " " + tagUnion("l_suppkey", sparseKeys(2003)), 2_000_000,
			[]int{8192, 8192, 8192, 8192, 8192, 5048}},
		{"Q8 lineitem orders", 91179, tagUnion("l_partkey", sparseKeys(1451)) + " ", "", 2_000_000,
			[]int{8192, 8192, 8192, 8192, 8192, 8192, 8192, 8192, 8192, 8192, 8192, 1067}},
		{"within the limit, 8 batches", 60000, "", "", 750_000,
			[]int{8192, 8192, 8192, 8192, 8192, 8192, 8192, 2656}},
	} {
		keys := sparseKeys(c.keys)
		q := c.pre + tagUnion("k", keys) + c.post
		batches := flexUnionBatchesFor(q, c.n)
		if c.want == nil {
			if batches != nil {
				t.Fatalf("%s: %d batches, want one query", c.name, len(batches))
			}
			continue
		}
		var got []int
		for _, b := range batches {
			if !strings.HasPrefix(b, c.pre+"@"+keyTagPrefix+"k:{") || !strings.HasSuffix(b, "}"+c.post) {
				t.Fatalf("%s: batch %.80s", c.name, b)
			}
			inner := strings.TrimSuffix(strings.TrimPrefix(b, c.pre+"@"+keyTagPrefix+"k:{"), "}"+c.post)
			got = append(got, strings.Count(inner, "|")+1)
		}
		if !slices.Equal(got, c.want) {
			t.Fatalf("%s: batches %v, want %v", c.name, got, c.want)
		}
		// Each key once, in order, across the batches.
		var once []int64
		for _, b := range batches {
			inner := strings.TrimSuffix(strings.TrimPrefix(b, c.pre+"@"+keyTagPrefix+"k:{"), "}"+c.post)
			for _, term := range strings.Split(inner, "|") {
				k, _ := strconv.ParseInt(term, 10, 64)
				once = append(once, k)
			}
		}
		if !slices.Equal(once, keys) {
			t.Fatalf("%s: the batches do not hold each key once, in order", c.name)
		}
	}
}
