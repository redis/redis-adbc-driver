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
// 122 s as one FT.SEARCH on SF1 Flex.
func TestFlexUnionBatchesSplitsOnlyExactKeyUnions(t *testing.T) {
	keys := sparseKeys(600)
	union := keyUnion("k", keys)
	pre, post := "@a:[1 5] ", ` @t:{x | y\)} -@b:[0 0] "p | q"`
	batches := flexUnionBatches(pre+union+post, flexUnionBatchTerms)
	if len(batches) != 3 {
		t.Fatalf("600 terms: %d batches, want 3", len(batches))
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
		if len(terms) > flexUnionBatchTerms {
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
	if b := flexUnionBatches(dup, flexUnionBatchTerms); len(b) != 3 {
		t.Fatalf("duplicated terms: %d batches, want 3", len(b))
	}
	var runs []string
	for i := int64(0); i < 600; i++ {
		runs = append(runs, fmt.Sprintf("@k:[%d %d]", 10*i, 10*i+4))
	}
	if b := flexUnionBatches("("+strings.Join(runs, " | ")+")", flexUnionBatchTerms); len(b) != 3 {
		t.Fatalf("disjoint ranges: %d batches, want 3", len(b))
	}
	// The larger of two qualifying unions is split; the other is kept whole.
	small := keyUnion("j", sparseKeys(520))
	if b := flexUnionBatches(small+" "+union, flexUnionBatchTerms); len(b) != 3 || !strings.HasPrefix(b[0], small+" (") {
		t.Fatalf("two unions: %d batches", len(b))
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
	mu   sync.Mutex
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
	if n := h.searches.Load(); n != 5 {
		t.Errorf("%d FT.SEARCH calls, want 5 batches", n)
	}
	if m := h.maxTerm.Load(); m > flexUnionBatchTerms {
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
	// Any other error comes before Search's result-limit refusal.
	limit := completeLimitError("LIMIT exceeds maximum of 10")
	h.fail = func(q string) (error, bool) {
		if strings.Contains(q, "@k:[1 1]") {
			return limit, false
		}
		if strings.Contains(q, "@k:[3061 3061]") {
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
