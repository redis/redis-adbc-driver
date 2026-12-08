// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func assertGroupScratchClear(t *testing.T, c *typedPartialGroups) {
	t.Helper()
	if len(c.groupValues) != 0 {
		t.Fatal("group scratch retained live slots")
	}
	for _, v := range c.groupValues[:cap(c.groupValues)] {
		if !reflect.DeepEqual(v, Value{}) {
			t.Fatal("group scratch retained a value reference")
		}
	}
}

func TestTypedPartialGroupScratchMatchesFreshStorage(t *testing.T) {
	binary := string([]byte{'a', 0, 'b'})
	if !strings.ContainsRune(binary, 0) {
		t.Fatal("fixture missing zero byte")
	}
	for _, limit := range []int{1, 2, 4096} {
		for _, byteLimit := range []int{256, spillBufferBytes} {
			t.Run(fmt.Sprintf("groups=%d/bytes=%d", limit, byteLimit), func(t *testing.T) {
				p, env := typedPartialFixture()
				p.cols = append(p.cols, columnMeta{Name: "f", Type: typeFloat64}, columnMeta{Name: "s", Type: typeString})
				env.types["f"], env.types["s"] = typeFloat64, typeString
				p.groupExprs = []Expr{&ColumnRef{Name: "f"}, &ColumnRef{Name: "d"}, &ColumnRef{Name: "s"}}
				c := newTypedPartialGroups(p, env, limit)
				c.maxBytes = byteLimit
				fresh := newTypedPartialGroups(p, &evalEnv{ctx: context.Background(), types: env.types}, limit)
				fresh.maxBytes = byteLimit
				firstSlot := &c.groupValues[:cap(c.groupValues)][0]
				want, got := map[string]*spillTuple{}, map[string]*spillTuple{}
				merge := func(dst map[string]*spillTuple, row spillTuple) error {
					if old := dst[row.key]; old != nil {
						return p.combine(old, row)
					}
					dst[row.key] = &row
					return nil
				}
				visit := func(row spillTuple) error {
					assertGroupScratchClear(t, c)
					return merge(got, row)
				}
				for i := 0; i < 160; i++ {
					f := []float64{0, math.Copysign(0, -1), math.NaN(), math.Float64frombits(0x7ff8000000000001)}[i%4]
					d := decimalValue(big.NewInt(10), 30, 1)
					if i%2 != 0 {
						d = decimalValue(big.NewInt(100), 30, 2)
					}
					if i%7 == 0 {
						d.Null = true
					}
					vals := []Value{intValue(typeInt64, int64(i%3)), d, intValue(typeInt64, int64(i)), floatValue(typeFloat64, f), {T: typeString, S: binary}}
					if i%11 == 0 {
						vals[4].Null = true
					}
					// Nil storage forces the pre-optimization owning append
					// behavior without changing any typed aggregation logic.
					fresh.groupValues = nil
					if err := fresh.add(context.Background(), vals, func(row spillTuple) error { return merge(want, row) }); err != nil {
						t.Fatal(err)
					}
					if err := c.add(context.Background(), vals, visit); err != nil {
						t.Fatal(err)
					}
					assertGroupScratchClear(t, c)
					if &c.groupValues[:cap(c.groupValues)][0] != firstSlot {
						t.Fatal("combiner did not reuse its group storage")
					}
					if len(c.groups) > limit || c.bytes >= byteLimit {
						t.Fatal("group/byte admission changed")
					}
					// Input slots are scanner-owned; emitted/retained state must
					// remain valid after those slots and the group scratch change.
					clear(vals)
				}
				if err := c.flush(context.Background(), visit); err != nil {
					t.Fatal(err)
				}
				if err := fresh.flush(context.Background(), func(row spillTuple) error { return merge(want, row) }); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					for key, row := range want {
						if !reflect.DeepEqual(got[key], row) {
							t.Fatalf("scratch changed encoded group %q: got %+v want %+v", key, got[key], row)
						}
					}
					t.Fatal("scratch changed group cardinality")
				}
			})
		}
	}
}

func TestTypedPartialGroupScratchErrorsAndZeroKeys(t *testing.T) {
	p, env := typedPartialFixture()
	p.groupExprs = []Expr{&ColumnRef{Name: "d"}, &Binary{Op: "/", L: &Literal{V: intValue(typeInt64, 1)}, R: &Literal{V: intValue(typeInt64, 0)}}, &ColumnRef{Name: "missing"}}
	c := newTypedPartialGroups(p, env, 2)
	vals := []Value{intValue(typeInt64, 1), decimalValue(big.NewInt(123), 30, 2), intValue(typeInt64, 5)}
	env.row = p.row(vals)
	owned, wantErr := p.groupValues(env)
	if wantErr == nil || owned != nil || !strings.Contains(wantErr.Error(), "division by zero") {
		t.Fatalf("unexpected owning baseline: %v/%v", owned, wantErr)
	}
	err := c.add(context.Background(), vals, func(spillTuple) error { t.Fatal("emitted failed row"); return nil })
	if err == nil || err.Error() != wantErr.Error() || sqlState(err) != sqlState(wantErr) || len(c.groups) != 0 {
		t.Fatalf("evaluation order/error changed: %v / %v", err, wantErr)
	}
	assertGroupScratchClear(t, c)

	p.groupExprs = []Expr{&ColumnRef{Name: "d"}}
	if err := c.add(context.Background(), vals, func(spillTuple) error { return nil }); err != nil {
		t.Fatal(err)
	}
	assertGroupScratchClear(t, c)
	sentinel := errors.New("visitor failure")
	if err := c.flush(context.Background(), func(spillTuple) error { assertGroupScratchClear(t, c); return sentinel }); !errors.Is(err, sentinel) {
		t.Fatal("flush error lost", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.add(ctx, vals, func(spillTuple) error { t.Fatal("emitted canceled row"); return nil }); !isStatus(err, adbc.StatusCancelled) || sqlState(err) != stateQueryCanceled {
		t.Fatal("cancellation changed", err)
	}
	assertGroupScratchClear(t, c)

	p, env = typedPartialFixture()
	p.groupExprs = nil
	c = newTypedPartialGroups(p, env, 2)
	for range 3 {
		if err := c.add(context.Background(), vals, func(spillTuple) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.groups) != 1 || cap(c.groupValues) != 0 {
		t.Fatal("zero grouping columns allocated group storage or split a group")
	}
	if err := c.flush(context.Background(), func(row spillTuple) error {
		if row.count != 3 {
			t.Fatal("zero-key group lost rows")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGroupValuesOwningConsumerUnaffected(t *testing.T) {
	p, env := typedPartialFixture()
	p.groupExprs = []Expr{&ColumnRef{Name: "g"}, &ColumnRef{Name: "d"}}
	p.groupKeyMask = []bool{false, true}
	vals := []Value{intValue(typeInt64, 1), decimalValue(big.NewInt(123), 30, 2), intValue(typeInt64, 5)}
	env.row = p.row(vals)
	first, err := p.groupValues(env)
	if err != nil {
		t.Fatal(err)
	}
	firstKey := rowKey(first)
	if _, err := p.tuple(env, vals, 1); err != nil {
		t.Fatal(err)
	}
	vals[0] = intValue(typeInt64, 99)
	env.row = p.row(vals)
	second, err := p.groupValues(env)
	if err != nil {
		t.Fatal(err)
	}
	clear(second)
	if first[0].I != 1 || first[1].D.Int64() != 123 || rowKey(first) != firstKey {
		t.Fatal("owning group values were reused by another consumer")
	}
}

func TestTypedPartialGroupScratchPartitionLocal(t *testing.T) {
	p, _ := typedPartialFixture()
	combiners := make([]*typedPartialGroups, 2)
	for i := range combiners {
		_, env := typedPartialFixture()
		combiners[i] = newTypedPartialGroups(p, env, 4096)
	}
	if &combiners[0].groupValues[:1][0] == &combiners[1].groupValues[:1][0] {
		t.Fatal("shared plan also shares group scratch")
	}
	var wg sync.WaitGroup
	for worker, c := range combiners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				vals := []Value{intValue(typeInt64, int64(worker)), decimalValue(big.NewInt(int64(i)), 30, 2), intValue(typeInt64, 1)}
				if err := c.add(context.Background(), vals, func(spillTuple) error { return nil }); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	for worker, c := range combiners {
		assertGroupScratchClear(t, c)
		if err := c.flush(context.Background(), func(row spillTuple) error {
			if row.count != 100 || row.raw[0] != fmt.Sprint(worker) || row.raw[4] != "4950:2" {
				t.Fatal("partition group state was overwritten", row)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

var groupStorageBenchmarkKey string

// One operation evaluates/encodes group keys for one already-decoded row.
// Identical same-binary consumers isolate owning slice growth versus reusable
// combiner scratch. Transport, SQL planning and full query time are excluded.
func BenchmarkGroupValueStorage(b *testing.B) {
	for _, tc := range []struct {
		name        string
		cardinality int
		keys        int
		nulls       bool
	}{{"low-cardinality", 4, 2, false}, {"high-cardinality", 100000, 2, false}, {"zero-keys", 1, 0, false}, {"multiple-expressions", 16, 3, false}, {"null-keys", 4, 2, true}} {
		b.Run(tc.name, func(b *testing.B) {
			for _, reuse := range []bool{false, true} {
				name := "owning"
				if reuse {
					name = "reused"
				}
				b.Run(name, func(b *testing.B) {
					p, env := typedPartialFixture()
					p.groupExprs = []Expr{&ColumnRef{Name: "g"}, &ColumnRef{Name: "d"}, &Binary{Op: "+", L: &ColumnRef{Name: "g"}, R: &Literal{V: intValue(typeInt64, 1)}}}
					p.groupExprs = p.groupExprs[:tc.keys]
					env.row = map[string]Value{"d": decimalValue(big.NewInt(12345), 30, 2)}
					scratch := make([]Value, 0, tc.keys)
					var key string
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						g := intValue(typeInt64, int64(i%tc.cardinality))
						g.Null = tc.nulls && i%3 == 0
						env.row["g"] = g
						var keys []Value
						var err error
						if reuse {
							keys, err = p.groupValuesInto(env, scratch[:0])
						} else {
							keys, err = p.groupValues(env)
						}
						if err != nil {
							b.Fatal(err)
						}
						key = rowKey(keys)
						if reuse {
							clear(keys)
							scratch = keys[:0]
						}
					}
					groupStorageBenchmarkKey = key
				})
			}
		})
	}
}
