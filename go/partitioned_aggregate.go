// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Large simple aggregates use bounded server tuple partitions, then an
// external exact merge. LIMIT is applied only after every partition has been
// reduced. Small queries and unsupported SQL keep their established plans.
const aggregatePartitionRows int64 = 65536

const (
	aggregateMergeShards = 16
	aggregateSpillFanIn  = 512
)

func aggregateSpillShard(key string) int {
	// Deterministic FNV-1a keeps equal group keys in the same final merge while
	// spreading unrelated keys without adding per-row hasher allocations.
	var hash uint64 = 14695981039346656037
	for i := 0; i < len(key); i++ {
		hash ^= uint64(key[i])
		hash *= 1099511628211
	}
	return int(hash % aggregateMergeShards)
}

type tupleAggregatePlan struct {
	preparedLayout  *aggregateTupleLayout
	visibilityReady bool
	visibility      []snapshotIndexQuery
	cols, distinct  []columnMeta
	groupExprs      []Expr
	argExprs        map[int]Expr
	args            []int
	types           []ColType
	countAlias      string
	server          bool
	compactRows     bool
	countGroups     bool
	partialGroups   bool
	functions       []*Func
	groupKeyMask    []bool
	// decimalSums marks SUM/AVG partial states carried as exact unscaled
	// decimals with an explicit scale (see decimalPartial).
	decimalSums []bool
}

// exactDecimalSumInput admits decimal SUM/AVG inputs whose exact value the
// driver computes itself: decimal/integer columns and non-NULL literals
// combined with +, - and *. Their evaluation errors (such as precision
// overflow) still surface: partitioned errors rerun the serial aggregate.
func exactDecimalSumInput(x Expr, types map[string]ColType) bool {
	switch v := x.(type) {
	case *ColumnRef:
		t, ok := types[v.Name]
		return ok && v.Outer == 0 && v.whole == nil && (t.Kind == KindDecimal || t.Kind.isInteger())
	case *Literal:
		return !v.Unknown && !v.V.Null && (v.V.T.Kind == KindDecimal || v.V.T.Kind.isInteger())
	case *Binary:
		if v.Op != "+" && v.Op != "-" && v.Op != "*" {
			return false
		}
		if !exactDecimalSumInput(v.L, types) || !exactDecimalSumInput(v.R, types) {
			return false
		}
		t, err := inferType(x, types, nil)
		return err == nil && (t.Kind == KindDecimal || t.Kind.isInteger())
	}
	return false
}

// partialInputColumn is distinctColumn, plus decimal columns for exact
// decimal partial sums. Those are only read by client partition scans, never
// from rounded Search sorting vectors.
func partialInputColumn(meta *tableMeta, x Expr, decimal bool) (columnMeta, bool) {
	if c, ok := distinctColumn(meta, x); ok || !decimal {
		return c, ok
	}
	c, ok := x.(*ColumnRef)
	if !ok || c.Outer != 0 || isSystemColumn(c.Name) {
		return columnMeta{}, false
	}
	col, ok := meta.column(c.Name)
	if !ok || !col.Indexed || !simpleName(col.field()) || col.MissingThrough > 0 || col.Type.Kind != KindDecimal {
		return columnMeta{}, false
	}
	return col, true
}

func (p *tupleAggregatePlan) decimalSum(i int) bool {
	return i < len(p.decimalSums) && p.decimalSums[i]
}

// decimalPartial encodes an exact decimal partial sum as "unscaled:scale".
func decimalPartial(unscaled *big.Int, scale int32) string {
	return unscaled.String() + ":" + strconv.FormatInt(int64(scale), 10)
}

func parseDecimalPartial(s string) (*big.Int, int32, error) {
	digits, scaleText, found := strings.Cut(s, ":")
	scale := int64(0)
	if found {
		var err error
		if scale, err = strconv.ParseInt(scaleText, 10, 32); err != nil {
			return nil, 0, fmt.Errorf("invalid partial decimal scale")
		}
	}
	n, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return nil, 0, fmt.Errorf("invalid partial decimal sum")
	}
	return n, int32(scale), nil
}

// addDecimalPartials adds two exact partial sums at the larger scale.
func addDecimalPartials(a, b string) (string, error) {
	x, xs, err := parseDecimalPartial(a)
	if err != nil {
		return "", err
	}
	y, ys, err := parseDecimalPartial(b)
	if err != nil {
		return "", err
	}
	if xs < ys {
		x, xs, y, ys = y, ys, x, xs
	}
	if xs > ys {
		y.Mul(y, pow10(xs-ys))
	}
	return decimalPartial(x.Add(x, y), xs), nil
}

func tupleAggregateShape(plan *selectPlan, aggs []*Func) (*tupleAggregatePlan, bool) {
	meta := plan.meta
	if meta.isMem || meta.Adopted || meta.KeyRows || meta.AppIndex || len(plan.extraNeed) > 0 || len(plan.outerAggs) > 0 || plan.windowed() || plan.distinct || len(plan.distinctOn) > 0 || plan.qualify != nil || len(aggs) == 0 {
		return nil, false
	}
	if len(plan.sel.GroupBy) == 0 {
		distinct := false
		for _, f := range aggs {
			distinct = distinct || f.Distinct
		}
		if !distinct {
			return nil, false
		}
	}
	p := &tupleAggregatePlan{server: true, groupExprs: plan.sel.GroupBy, argExprs: map[int]Expr{}, functions: aggs}
	// An integer expression of columns already present as direct group keys
	// cannot refine their equality. Still evaluate every expression in SQL
	// order on every row: this only shortens the encoded key, never suppresses
	// an overflow or rewrites the projected expression (including NULLs).
	direct := map[string]bool{}
	for _, x := range p.groupExprs {
		if c, ok := x.(*ColumnRef); ok {
			direct[c.Name] = true
		}
	}
	for _, x := range p.groupExprs {
		keep := true
		if _, binary := x.(*Binary); binary && tupleInputExpr(x, meta.types()) {
			need := map[string]bool{}
			columnRefs(x, need)
			keep = false
			for name := range need {
				keep = keep || !direct[name]
			}
		}
		p.groupKeyMask = append(p.groupKeyMask, keep)
	}
	add := func(c columnMeta) int {
		for i, old := range p.cols {
			if old.Name == c.Name {
				return i
			}
		}
		p.cols = append(p.cols, c)
		return len(p.cols) - 1
	}
	for _, x := range plan.sel.GroupBy {
		if !tupleInputExpr(x, meta.types()) {
			return nil, false
		}
		need := map[string]bool{}
		columnRefs(x, need)
		for _, c := range meta.Columns {
			if need[c.Name] {
				if _, ok := distinctColumn(meta, &ColumnRef{Name: c.Name}); !ok {
					return nil, false
				}
				add(c)
			}
		}
	}
	// A single DISTINCT tuple (possibly requested under multiple aliases) is
	// sorted immediately after the group key, so equality needs no set.
	var distinctArgs []Expr
	for _, f := range aggs {
		if f.Filter != nil || len(f.OrderBy) > 0 || f.WithinGroup {
			return nil, false
		}
		if f.Distinct {
			if f.Name != "COUNT" || f.Star || len(f.Args) == 0 {
				return nil, false
			}
			if distinctArgs != nil {
				if len(distinctArgs) != len(f.Args) {
					return nil, false
				}
				for i, x := range f.Args {
					if !exprEqual(x, distinctArgs[i]) {
						return nil, false
					}
				}
			} else {
				distinctArgs = f.Args
				for _, x := range f.Args {
					c, ok := distinctColumn(meta, x)
					if !ok {
						return nil, false
					}
					p.distinct = append(p.distinct, c)
					add(c)
				}
			}
		}
	}
	decimalSums := make([]bool, len(aggs))
	for _, f := range aggs {
		switch f.Name {
		case "COUNT", "SUM", "AVG", "MIN", "MAX":
		default:
			return nil, false
		}
		arg := -1
		if f.Star {
			if f.Name != "COUNT" {
				return nil, false
			}
		} else if !f.Distinct {
			if len(f.Args) != 1 {
				return nil, false
			}
			x := f.Args[0]
			typ, err := inferType(x, meta.types(), nil)
			if err != nil {
				return nil, false
			}
			decimal := (f.Name == "SUM" || f.Name == "AVG") && typ.Kind == KindDecimal
			if decimal {
				// Exact decimal state exists only as client partial groups,
				// which read source values through the exact row reader.
				if !exactDecimalSumInput(x, meta.types()) {
					return nil, false
				}
			} else if !tupleInputExpr(x, meta.types()) || ((f.Name == "SUM" || f.Name == "AVG") && !typ.Kind.isInteger()) {
				return nil, false
			}
			decimalSums[len(p.args)] = decimal
			if c, ok := partialInputColumn(meta, x, decimal); ok {
				arg = add(c)
			} else {
				p.argExprs[len(p.args)] = x
				need := map[string]bool{}
				columnRefs(x, need)
				for _, c := range meta.Columns {
					if need[c.Name] {
						if _, ok := partialInputColumn(meta, &ColumnRef{Name: c.Name}, decimal); !ok {
							return nil, false
						}
						add(c)
					}
				}
			}
		}
		p.args = append(p.args, arg)
		typ, err := inferType(f, meta.types(), nil)
		if err != nil {
			return nil, false
		}
		p.types = append(p.types, typ)
	}
	// Output expressions are deliberately simple: pruning final groups to
	// top-K must not evaluate volatile functions early or more than once.
	simple := func(x Expr) bool {
		for _, g := range plan.sel.GroupBy {
			if exprEqual(x, g) {
				return true
			}
		}
		switch x := x.(type) {
		case *Literal:
			return true
		case *ColumnRef:
			return x.Outer == 0 && groupedColumn(plan.sel.GroupBy, x.Name)
		case *Func:
			for _, f := range aggs {
				if x == f {
					return true
				}
			}
		}
		return false
	}
	for _, it := range plan.items {
		if !simple(it.expr) {
			return nil, false
		}
	}
	for _, o := range plan.order {
		if !simple(o.expr) {
			return nil, false
		}
	}
	p.countGroups = len(plan.sel.GroupBy) > 0
	for _, f := range aggs {
		p.countGroups = p.countGroups && f.Name == "COUNT" && f.Star && !f.Distinct
	}
	if p.countGroups {
		for _, x := range p.groupExprs {
			if _, column := x.(*ColumnRef); !column {
				// Exact source-tuple grouping requires LOAD * and TOLIST checks
				// before minute reduction. A narrow row scan avoids that work.
				p.server = false
				break
			}
		}
	}
	// Mixed integer SUM/AVG and string/integer MIN/MAX merge exact state by the
	// final SQL key. Reading just their inputs avoids LOAD * and source-tuple
	// TOLIST/existence checks on wide tables (including ClickBench Q32/Q33).
	p.partialGroups = !p.countGroups && len(p.distinct) == 0 && len(p.groupExprs) > 0
	anyDecimal := false
	for i, f := range aggs {
		if f.Star {
			p.partialGroups = p.partialGroups && f.Name == "COUNT"
			continue
		}
		anyDecimal = anyDecimal || decimalSums[i]
		typ, err := inferType(f.Args[0], meta.types(), nil)
		p.partialGroups = p.partialGroups && err == nil &&
			((f.Name == "SUM" || f.Name == "AVG") && (typ.Kind.isInteger() || decimalSums[i]) ||
				(f.Name == "MIN" || f.Name == "MAX") && (typ.Kind.isInteger() || typ.Kind == KindString))
	}
	if anyDecimal {
		if !p.partialGroups {
			// Server tuples and weighted integer merges cannot carry decimals.
			return nil, false
		}
		p.decimalSums = decimalSums
	}
	if p.partialGroups {
		p.server = false
	}
	if !tupleHavingExpr(plan.having, aggs) {
		return nil, false
	}
	p.countAlias = "__partition_count"
	for {
		found := false
		for _, c := range meta.Columns {
			found = found || c.field() == p.countAlias
		}
		if !found {
			break
		}
		p.countAlias += "_"
	}
	p.prepareTupleLayout()
	return p, true
}

func aggregateGroupLimit(err error) bool {
	// Only the documented cardinality failure is retryable; authentication,
	// timeouts, protocol errors and cancellation must remain visible.
	return err != nil && strings.Contains(err.Error(), "MAX_AGGREGATE_GROUPS") && strings.Contains(err.Error(), "GROUPBY")
}

// flexDirectoryWhere is wp for an exact-directory read with Flex: no Search
// query, and the complete original predicate as the residual.
// A plan without its original predicate keeps its Search query.
func flexDirectoryWhere(wp wherePlan) wherePlan {
	if wp.original == nil {
		if wp.query != "*" {
			return wp
		}
		return wherePlan{query: "*", residual: wp.residual, none: wp.none}
	}
	return wherePlan{query: "*", residual: wp.original, original: wp.original, none: wp.none}
}

func partitionWhere(wp wherePlan, lo, hi int64, tail bool) wherePlan {
	upper := strconv.FormatInt(hi, 10)
	if tail {
		upper = "+inf"
	}
	part := wp
	part.query = fmt.Sprintf("@%s:[%d %s]", rowIDField, lo, upper)
	if wp.query != "*" {
		part.query = fmt.Sprintf("(%s) %s", wp.query, part.query)
	}
	return part
}

// Sort by evaluated group and DISTINCT keys before other source values.
// Source values remain in the record so final projection uses a representative
// row with the driver's timestamp, string and NULL semantics.
func (p *tupleAggregatePlan) tuple(env *evalEnv, vals []Value, count int64) (spillTuple, error) {
	var keys []Value
	var err error
	layout := p.preparedLayout
	if layout != nil && layout.directGroups && (env.exec == nil || env.exec.retained == nil) {
		if env.ctx != nil {
			if err := cancelled(env.ctx); err != nil {
				return spillTuple{}, err
			}
		}
		keys = make([]Value, len(layout.groupSlots))
		for i, index := range layout.groupSlots {
			keys[i] = vals[index]
		}
	} else {
		env.row = p.row(vals)
		keys, err = p.groupValues(env)
		if err != nil {
			return spillTuple{}, err
		}
	}
	groupKey := rowKey(keys)
	if len(p.groupKeyMask) > 0 {
		compact := keys[:0]
		for i, v := range keys {
			if p.groupKeyMask[i] {
				compact = append(compact, v)
			}
		}
		keys = compact
	}
	key := ""
	if layout := p.preparedLayout; layout != nil {
		for _, index := range layout.distinctSlots {
			keys = append(keys, vals[index])
		}
		for _, index := range layout.suffixSlots {
			keys = append(keys, vals[index])
		}
		if layout.reuseGroupKey {
			key = groupKey
		} else {
			key = rowKey(keys)
		}
		if env.ctx != nil {
			if metrics, _ := env.ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
				metrics.preparedAggregateTuples.Add(1)
				if layout.reuseGroupKey {
					metrics.reusedAggregateGroupKeys.Add(1)
				}
			}
		}
	} else {
		prefixCols := map[string]bool{}
		for _, x := range p.groupExprs {
			if c, ok := x.(*ColumnRef); ok {
				prefixCols[c.Name] = true
			}
		}
		for _, c := range p.distinct {
			keys = append(keys, env.row[c.Name])
			prefixCols[c.Name] = true
		}
		if !p.countGroups && !p.partialGroups {
			for i, c := range p.cols {
				if !prefixCols[c.Name] {
					keys = append(keys, vals[i])
				}
			}
		}
		key = rowKey(keys)
	}
	row := spillTuple{key: key, groupKey: groupKey, raw: make([]string, len(vals)), null: make([]bool, len(vals)), count: count}
	for i, v := range vals {
		row.null[i] = v.Null
		if !v.Null {
			row.raw[i] = encodeStored(v)
		}
	}
	if p.partialGroups {
		for i, f := range p.functions {
			if f.Star {
				continue // COUNT(*) uses row.count
			}
			var v Value
			if p.args[i] >= 0 {
				v = vals[p.args[i]]
			} else {
				v, err = env.eval(p.argExprs[i])
				if err != nil {
					return spillTuple{}, invalidArg(err)
				}
			}
			n, sum := int64(0), "0"
			if !v.Null {
				n = count
				if p.decimalSum(i) {
					unscaled, scale := big.NewInt(v.I), int32(0)
					if v.T.Kind == KindDecimal {
						unscaled, scale = new(big.Int).Set(v.D), v.T.Scale
					} else if !v.T.Kind.isInteger() {
						return spillTuple{}, fmt.Errorf("unexpected %v decimal aggregate input", v.T.Kind)
					}
					sum = decimalPartial(unscaled.Mul(unscaled, big.NewInt(n)), scale)
				} else if f.Name == "SUM" || f.Name == "AVG" {
					sum = new(big.Int).Mul(big.NewInt(v.I), big.NewInt(n)).String()
				} else {
					sum = encodeStored(v)
				}
			}
			row.raw = append(row.raw, strconv.FormatInt(n, 10), sum)
			row.null = append(row.null, false, false)
		}
	}
	return row, nil
}
func (p *tupleAggregatePlan) row(vals []Value) map[string]Value {
	row := make(map[string]Value, len(vals))
	for i, c := range p.cols {
		row[c.Name] = vals[i]
	}
	return row
}

func (p *tupleAggregatePlan) partialOffset(aggregate int) int {
	offset := len(p.cols)
	for _, f := range p.functions[:aggregate] {
		if !f.Star {
			offset += 2
		}
	}
	return offset
}

// Partial sums are arbitrary-precision integer strings in the run. Counts
// preserve the AVG denominator and distinguish an all-NULL group from zero.
func (p *tupleAggregatePlan) combine(dst *spillTuple, src spillTuple) error {
	if p.partialGroups {
		i := len(p.cols)
		for fn, f := range p.functions {
			if f.Star {
				continue
			}
			n, err := strconv.ParseInt(dst.raw[i], 10, 64)
			m, otherErr := strconv.ParseInt(src.raw[i], 10, 64)
			if err != nil || otherErr != nil {
				return fmt.Errorf("invalid partial aggregate state")
			}
			if p.decimalSum(fn) {
				sum, err := addDecimalPartials(dst.raw[i+1], src.raw[i+1])
				if err != nil {
					return err
				}
				dst.raw[i+1] = sum
			} else if f.Name == "SUM" || f.Name == "AVG" {
				var a, b big.Int
				_, aok := a.SetString(dst.raw[i+1], 10)
				_, bok := b.SetString(src.raw[i+1], 10)
				if !aok || !bok {
					return fmt.Errorf("invalid partial sum")
				}
				dst.raw[i+1] = a.Add(&a, &b).String()
			} else if m > 0 {
				if n == 0 {
					dst.raw[i+1] = src.raw[i+1]
				} else {
					a, err := decodeStored(dst.raw[i+1], p.types[fn])
					if err != nil {
						return err
					}
					b, err := decodeStored(src.raw[i+1], p.types[fn])
					if err != nil {
						return err
					}
					cmp, _ := compareValues(b, a)
					if f.Name == "MIN" && cmp < 0 || f.Name == "MAX" && cmp > 0 {
						dst.raw[i+1] = src.raw[i+1]
					}
				}
			}
			dst.raw[i] = strconv.FormatInt(n+m, 10)
			i += 2
		}
	}
	dst.count += src.count
	return nil
}
func (p *tupleAggregatePlan) groupValues(env *evalEnv) ([]Value, error) {
	vals, err := p.groupValuesInto(env, nil)
	if err != nil {
		return nil, err
	}
	return vals, nil
}

// groupValuesInto evaluates in the same order as groupValues, but lets a
// short-lived consumer reuse its own storage. On failure, return the partial
// values too so that owner can clear references before retaining the buffer.
// Callers that retain/append/compact group values keep using groupValues.
func (p *tupleAggregatePlan) groupValuesInto(env *evalEnv, vals []Value) ([]Value, error) {
	vals = vals[:0]
	for _, x := range p.groupExprs {
		v, err := env.eval(x)
		if err != nil {
			return vals, invalidArg(err)
		}
		vals = append(vals, v)
	}
	return vals, nil
}

// Keep eligibility narrow: typed checked integer arithmetic, regex replacement,
// minute and character-length expressions admit no volatility or subqueries.
func tupleInputExpr(x Expr, types map[string]ColType) bool {
	switch x := x.(type) {
	case *ColumnRef:
		return x.Outer == 0
	case *Literal:
		return true
	case *Binary:
		inputs := compileAggregateInputs([]*Func{{Name: "SUM", Args: []Expr{x}}}, types)
		return inputs.roots[0] >= 0
	case *Func:
		if x.Name != "LENGTH" && x.Name != "DATE_PART" && x.Name != "__EXTRACT" && x.Name != "REGEXP_REPLACE" {
			return false
		}
		for _, a := range x.Args {
			if !tupleInputExpr(a, types) {
				return false
			}
		}
		return true
	}
	return false
}

// havingSubqueryValues copies a HAVING that tupleHavingExpr admits, with each
// uncorrelated scalar subquery replaced by its value. Aggregates keep their
// nodes, which the merge's groups map to their results.
func (e *executor) havingSubqueryValues(ctx context.Context, x Expr, types map[string]ColType, params []Value) (Expr, error) {
	switch x := x.(type) {
	case *Binary:
		l, err := e.havingSubqueryValues(ctx, x.L, types, params)
		if err != nil {
			return nil, err
		}
		r, err := e.havingSubqueryValues(ctx, x.R, types, params)
		if err != nil {
			return nil, err
		}
		c := *x
		c.L, c.R = l, r
		return &c, nil
	case *Unary:
		inner, err := e.havingSubqueryValues(ctx, x.X, types, params)
		if err != nil {
			return nil, err
		}
		c := *x
		c.X = inner
		return &c, nil
	case *Subquery:
		v, err := e.newEnv(ctx, types, params).eval(x)
		if err != nil {
			return nil, err
		}
		return &Literal{V: v}, nil
	}
	return x, nil
}

// flexAggregateCandidateRows is a partitioned aggregate's candidate chunk:
// TPC-DS Q44's 480k candidates in store_sales make about 117 chunks for its
// 32 workers.
const flexAggregateCandidateRows = 4096

// flexAggregateCandidates returns, with Flex, the complete Search candidates
// of a partitioned or parallel (ungrouped) aggregate's filter and their row-ID
// chunks, when they fit the table's shared candidate budget (flexSharedFor):
// the partitions then read only those rows, where exact directory partitions
// read every row of the table (TPC-DS Q44's ss_store_sk = 4, a sixth of
// store_sales; ClickBench Q2's AdvEngineID <> 0, 2% of hits). The filter is
// counted first, so
// one that selects most of a large table costs a count, not a refused fetch
// of the budget's rows. Row-ID windows of the count may prove the refusal
// first (flexCandidatesOverBudget): TPC-H Q1's count of 5.9M lineitem rows
// took 21.5 s. nil keeps the directory partitions: no filter, no plain index,
// a count Search refuses, or a set over the budget. windows is the windowed
// count's outcome, for diagnostics; last bounds the table's row IDs.
func (e *executor) flexAggregateCandidates(ctx context.Context, meta *tableMeta, query string, last int64) (cands *snapshotCandidateScan, bounds [][2]string, windows flexWindowOutcome, err error) {
	if query == "" || query == "*" {
		return nil, nil, windows, nil
	}
	budget := flexSharedFor(meta)
	if windows, err = e.store.flexCandidatesOverBudget(ctx, meta, query, budget, last); err != nil || windows.over {
		return nil, nil, windows, err
	}
	counts, err := e.store.completeFlexCandidateCounts(ctx, meta, query)
	if err != nil || counts == nil || counts.refused(budget) {
		return nil, nil, windows, err
	}
	if cands, err = openFlexSnapshotCandidatesCounted(ctx, e.store, meta, query, nil, nil, budget, counts); err != nil || cands == nil {
		return nil, nil, windows, err
	}
	return cands, cands.chunkBounds(flexAggregateCandidateRows), windows, nil
}

// tupleHavingExpr reports whether HAVING may filter merged groups: it holds
// only the plan's aggregates, constants, comparisons, logic and arithmetic,
// and uncorrelated scalar subqueries. The merge evaluates it once per final
// group, as the serial aggregate does, and a statement evaluates an
// uncorrelated subquery once (TPC-DS Q44's `avg(ss_net_profit) > 0.9 *
// (SELECT avg(ss_net_profit) …)`). An evaluation error re-runs the serial
// aggregate, which reports it in scan order.
func tupleHavingExpr(x Expr, aggs []*Func) bool {
	if x == nil {
		return true
	}
	for _, f := range aggs {
		if x == f {
			return true
		}
	}
	switch x := x.(type) {
	case *Literal:
		return true
	case *Binary:
		switch x.Op {
		case "AND", "OR", "=", "!=", "<>", "<", "<=", ">", ">=", "+", "-", "*", "/":
			return tupleHavingExpr(x.L, aggs) && tupleHavingExpr(x.R, aggs)
		}
	case *Unary:
		return (x.Op == "-" || x.Op == "+" || x.Op == "NOT") && tupleHavingExpr(x.X, aggs)
	case *Subquery:
		return x.Kind == SubqueryScalar && !x.correlated && x.semi == nil && !x.Not
	}
	return false
}

func (p *tupleAggregatePlan) values(row spillTuple) ([]Value, error) {
	vals := make([]Value, len(p.cols))
	for i, c := range p.cols {
		if row.null[i] {
			vals[i] = nullValue(c.Type)
			continue
		}
		v, err := decodeStored(row.raw[i], c.Type)
		if err != nil {
			return nil, err
		}
		vals[i] = v
	}
	return vals, nil
}

// Prepare immutable visibility once before a coordinator starts its workers.
func (e *executor) prepareTupleVisibility(ctx context.Context, meta *tableMeta, p *tupleAggregatePlan) error {
	if meta.SnapshotOverlay {
		visibility, ok, err := e.snapshotIndexQueries(ctx, meta)
		if err != nil {
			return err
		}
		if !ok {
			p.server = false
		} else {
			p.visibility = visibility
			if p.visibility == nil {
				p.visibility = []snapshotIndexQuery{}
			}
		}
	}
	p.visibilityReady = true
	return nil
}

// flexPartitionGroups bounds the groups one Flex partition combines in
// memory before handing them to its spill shards.
const flexPartitionGroups = 4096

// partialGroupCombiner combines a partition's partial tuples by key, with the
// plan's exact combine, before they reach the spill: each group is passed on
// once instead of one tuple per row. At most limit groups are held; adding a
// new key beyond that first hands the held groups on.
type partialGroupCombiner struct {
	combine func(*spillTuple, spillTuple) error
	limit   int
	groups  map[string]*spillTuple
	order   []string
}

func newPartialGroupCombiner(combine func(*spillTuple, spillTuple) error, limit int) *partialGroupCombiner {
	return &partialGroupCombiner{combine: combine, limit: max(1, limit), groups: make(map[string]*spillTuple)}
}

func (c *partialGroupCombiner) add(tuple spillTuple, visit func(spillTuple) error) error {
	if group := c.groups[tuple.key]; group != nil {
		return combineSpillTuple(c.combine, group, tuple)
	}
	if len(c.groups) >= c.limit {
		if err := c.flush(visit); err != nil {
			return err
		}
	}
	c.groups[tuple.key] = &tuple
	c.order = append(c.order, tuple.key)
	return nil
}

// flush passes every held group on, in first-seen order, and empties.
func (c *partialGroupCombiner) flush(visit func(spillTuple) error) error {
	for _, key := range c.order {
		if err := visit(*c.groups[key]); err != nil {
			return err
		}
	}
	clear(c.groups)
	c.order = c.order[:0]
	return nil
}

// scanFlexPartialGroups is a Flex partition's row scan for partial groups.
// Q1's four groups no longer fill the spill buffers with one tuple per row
// that are later sorted and combined. Metrics count the same rows and value
// bytes, reusing the tuple's encoded values instead of encoding them again.
func (e *executor) scanFlexPartialGroups(ctx context.Context, req scanRequest, params []Value, p *tupleAggregatePlan, env *evalEnv, visit func(spillTuple) error) error {
	groups := newPartialGroupCombiner(p.combine, flexPartitionGroups)
	vals := make([]Value, len(p.cols)) // the tuple keeps encoded copies only
	err := e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
		for _, row := range rows {
			for i, c := range p.cols {
				v, ok := row[c.Name]
				if !ok {
					v = nullValue(c.Type)
				}
				vals[i] = v
			}
			tuple, err := p.tuple(env, vals, 1)
			if err != nil {
				return err
			}
			if e.aggregateMetrics != nil {
				e.aggregateMetrics.tuples.Add(1)
				for i := range p.cols {
					if !tuple.null[i] {
						e.aggregateMetrics.valueBytes.Add(int64(len(p.cols[i].field()) + len(tuple.raw[i])))
					}
				}
			}
			if err := groups.add(tuple, visit); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return groups.flush(visit)
}

// Read an entire partition before accepting it. A group-limit error can
// occur on a later cursor page: discard that attempt before splitting or
// scanning, otherwise partial rows would be counted twice.
func (e *executor) aggregateTuplePartition(ctx context.Context, plan *selectPlan, p *tupleAggregatePlan, wp wherePlan, params []Value, lo, hi int64, tail bool, visit func(spillTuple) error) error {
	return e.aggregateTupleSource(ctx, plan, p, wp, params, lo, hi, tail, nil, visit)
}

// aggregateTupleSource is aggregateTuplePartition. With Flex, a non-nil cands
// replaces the exact directory range with that slice of the query's complete
// Search candidates (partitionedAggregate), each still checked against the
// complete predicate with the same newest-version visibility.
func (e *executor) aggregateTupleSource(ctx context.Context, plan *selectPlan, p *tupleAggregatePlan, wp wherePlan, params []Value, lo, hi int64, tail bool, cands *snapshotCandidateScan, visit func(spillTuple) error) error {
	flex := e.store.flexSnapshotTable(plan.meta)
	if plan.meta.SnapshotOverlay && !p.visibilityReady && !flex {
		// Coordinators prepare once before starting workers. Independently
		// invoked partitions must establish the same proof, without mutating a
		// shape that another worker may share.
		local := *p
		p = &local
		if err := e.prepareTupleVisibility(ctx, plan.meta, p); err != nil {
			return err
		}
	}
	part := partitionWhere(wp, lo, hi, tail)
	boundHi := hi
	if tail {
		boundHi = math.MaxInt64
	}
	if e.aggregateMetrics != nil {
		e.aggregateMetrics.partitions.Add(1)
	}
	env := e.newEnv(ctx, plan.meta.types(), params)
	emit := func(vals []Value, count int64) error {
		row, err := p.tuple(env, vals, count)
		if err != nil {
			return err
		}
		return visit(row)
	}
	scan := func() error {
		if e.aggregateMetrics != nil {
			e.aggregateMetrics.rowScans.Add(1)
			if p.server {
				e.aggregateMetrics.fallbacks.Add(1)
			}
		}
		need := map[string]bool{}
		for _, c := range p.cols {
			need[c.Name] = true
		}
		local := *e
		local.telemetry = nil
		if e.telemetry != nil {
			stats := &scanTelemetry{}
			local.telemetry = stats
			defer func() { e.telemetry.fetch.Add(stats.fetch.Load()) }()
		}
		req := scanRequest{meta: plan.meta, where: part, need: need}
		if flex {
			// Exact directory range, or a candidate slice, and the complete
			// predicate on every row.
			req.where = flexDirectoryWhere(wp)
			if cands != nil {
				req.flexCandidates = cands
			} else {
				req.ranges = &rowIDRangeScan{lo: lo, hi: boundHi}
			}
		} else if plan.meta.SnapshotOverlay {
			req.ranges = &rowIDRangeScan{lo: lo, hi: boundHi}
		}
		if !flex && p.partialGroups && len(p.distinct) == 0 {
			return local.scanTypedPartialGroups(ctx, req, params, p, env, visit)
		}
		if flex && p.partialGroups && len(p.distinct) == 0 {
			return local.scanFlexPartialGroups(ctx, req, params, p, env, visit)
		}
		return local.scanPages(ctx, req, params, func(rows []map[string]Value) error {
			for _, row := range rows {
				vals := make([]Value, len(p.cols))
				for i, c := range p.cols {
					v, ok := row[c.Name]
					if !ok {
						v = nullValue(c.Type)
					}
					vals[i] = v
				}
				if e.aggregateMetrics != nil {
					e.aggregateMetrics.tuples.Add(1)
					for i, v := range vals {
						if !v.Null {
							e.aggregateMetrics.valueBytes.Add(int64(len(p.cols[i].field()) + len(encodeStored(v))))
						}
					}
				}
				if err := emit(vals, 1); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if flex {
		return scan()
	}
	if p.compactRows {
		return e.compactIntegerTuplePartition(ctx, plan, p, part, params, lo, boundHi, emit)
	}
	if !p.server {
		return scan()
	}
	req := distinctRequest(plan.meta, part, p.cols, nil)
	req.visibility = p.visibility
	req.groupBy = append(req.groupBy, "REDUCE", "COUNT", 0, "AS", p.countAlias)
	req.width++
	started := time.Now()
	var endFetch func()
	if e.aggregateMetrics != nil {
		e.aggregateMetrics.pushdowns.Add(1)
		endFetch = e.aggregateMetrics.fetch.start()
	}
	raw, err := e.store.aggregate(ctx, req)
	if endFetch != nil {
		endFetch()
	}
	if e.telemetry != nil {
		e.telemetry.fetch.Add(int64(time.Since(started)))
	}
	if e.aggregateMetrics != nil {
		e.aggregateMetrics.redisNanos.Add(int64(time.Since(started)))
		e.aggregateMetrics.tuples.Add(int64(len(raw)))
		for _, row := range raw {
			for k, v := range row {
				e.aggregateMetrics.valueBytes.Add(int64(len(k) + len(v)))
			}
		}
	}
	if aggregateGroupLimit(err) {
		if e.aggregateMetrics != nil {
			e.aggregateMetrics.retries.Add(1)
		}
		if tail || hi <= lo {
			return scan()
		}
		mid := lo + (hi-lo)/2
		if err = e.aggregateTuplePartition(ctx, plan, p, wp, params, lo, mid, false, visit); err != nil {
			return err
		}
		return e.aggregateTuplePartition(ctx, plan, p, wp, params, mid+1, hi, false, visit)
	}
	if err != nil {
		return err
	}
	// Validate before emitting any tuples, including tuple-dependent residuals.
	for _, row := range raw {
		_, ok := distinctValues(row, p.cols)
		count, err := strconv.ParseInt(row[p.countAlias], 10, 64)
		if !ok || !req.distinctTuple(row) || err != nil || count <= 0 {
			return scan()
		}
	}
	env.row = map[string]Value{}
	for _, row := range raw {
		if err := cancelled(ctx); err != nil {
			return err
		}
		vals, _ := distinctValues(row, p.cols)
		if part.residual != nil {
			for i, c := range p.cols {
				env.row[c.Name] = vals[i]
			}
			v, err := env.eval(part.residual)
			if err != nil {
				return invalidArg(err)
			}
			if b, ok := truthy(v); !ok || !b {
				continue
			}
		}
		count, _ := strconv.ParseInt(row[p.countAlias], 10, 64)
		if err := emit(vals, count); err != nil {
			return err
		}
	}
	return nil
}

func addWeightedInteger(a *accumulator, v Value, n int64) {
	if a.fn.Star {
		a.count += n
		return
	}
	if v.Null {
		return
	}
	switch a.fn.Name {
	case "SUM", "AVG":
		// Canonical integer inputs, so the sum has scale=exp=0. Multiply in
		// arbitrary precision instead of rounding to double or overflowing int64.
		var product, multiplicity big.Int
		product.SetInt64(v.I)
		multiplicity.SetInt64(n)
		product.Mul(&product, &multiplicity)
		a.sum.sum.Add(&a.sum.sum, &product)
		a.sum.n += n
	case "MIN", "MAX":
		a.add(v)
		n--
	}
	a.count += n
}

func (e *executor) partitionedAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value, force bool) (groups []aggGroup, handled bool, resultErr error) {
	// With Flex, managed partitions read exact directories (see
	// aggregateTuplePartition); other Flex sources keep the serial aggregate.
	flex := e.store.flexSnapshotTable(plan.meta)
	if e.store.flexEnabled() && !flex || e.gpu != nil {
		return nil, false, nil
	}
	if len(plan.meta.PendingCleanup) > 0 {
		return nil, false, nil
	}
	p, ok := tupleAggregateShape(plan, aggs)
	if !ok || wp.none || wp.keys != nil {
		return nil, false, nil
	}
	query := wp.query
	if flex {
		if wp.original == nil && wp.query != "*" {
			return nil, false, nil
		}
		wp = flexDirectoryWhere(wp)
	}
	parentCtx, original := ctx, e
	defer func() {
		var sqlErr adbc.Error
		if handled && parentCtx.Err() == nil && errors.As(resultErr, &sqlErr) && (sqlErr.Code == adbc.StatusInvalidArgument || sqlErr.Code == adbc.StatusInvalidData) {
			// Deterministic expressions can still fail. Re-evaluate in the
			// original scan and argument order instead of reporting whichever
			// partition happened to finish first.
			groups, resultErr = original.serialDriverAggregate(parentCtx, plan, wp, aggs, params)
		}
	}()
	// Residual-only inputs must be retained in the server tuple before
	// filtering. With Flex there are no server tuples: each partition's row
	// scan checks the complete predicate on the row itself.
	if !flex {
		need := map[string]bool{}
		columnRefs(wp.residual, need)
		for _, c := range plan.meta.Columns {
			if !need[c.Name] {
				continue
			}
			found := false
			for _, old := range p.cols {
				found = found || old.Name == c.Name
			}
			if !found {
				if _, ok := distinctColumn(plan.meta, &ColumnRef{Name: c.Name}); !ok {
					return nil, false, nil
				}
				p.cols = append(p.cols, c)
			}
		}
		if !distinctResidual(wp.residual, p.cols, nil) {
			return nil, false, nil
		}
	}
	last, err := e.store.rowSequence(ctx, plan.meta)
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, wrapRedis(err, "reading aggregate row sequence failed")
	}
	if (!force && last < aggregatePartitionRows) || last >= exactDoubleLimit {
		return nil, false, nil
	}
	var cands *snapshotCandidateScan
	var candBounds [][2]string
	var windows flexWindowOutcome
	if flex {
		// No Search tuples, compact probes or visibility queries: exact
		// directories resolve visibility in every partition.
		p.server, p.visibilityReady = false, true
		cands, candBounds, windows, err = e.flexAggregateCandidates(ctx, plan.meta, query, last)
		e.diagnostics.addWindows(windows)
		if err != nil {
			return nil, true, err
		}
	} else if err := e.prepareTupleVisibility(ctx, plan.meta, p); err != nil {
		return nil, true, err
	}
	if e.pushdown == PushdownNone {
		p.server = false
	}
	for _, c := range p.cols {
		if c.Type.Kind == KindString && !c.sortsExactly() && !e.binaryDistinctSupported(ctx) {
			p.server = false
			break
		}
	}
	var compactRTT time.Duration
	if !flex && (!plan.meta.SnapshotOverlay || e.snapshotIndexable(ctx, plan.meta)) && compactIntegerTupleShape(plan.meta, p, wp) {
		p.compactRows, compactRTT = e.compactIntegerTupleRTT(ctx)
		if p.compactRows {
			p.server = false
		}
	}
	dir, err := os.MkdirTemp("", "redis-adbc-aggregate-*")
	if err != nil {
		return nil, true, wrapRedis(err, "creating aggregate spill directory failed")
	}
	defer os.RemoveAll(dir)
	// releaseWorkers returns the worker grant once the partitions are read:
	// the merge runs on this goroutine, and a HAVING subquery it evaluates
	// may need workers of its own (a partitioned aggregate of its own).
	releaseWorkers := func() {}
	workers := min(effectiveQueryWorkers(e.queryWorkers), int((last+aggregatePartitionRows-1)/aggregatePartitionRows))
	if cands != nil {
		workers = max(1, min(effectiveQueryWorkers(e.queryWorkers), len(candBounds)))
	}
	if e.workerBudget != nil {
		grant, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, workers)
		if err != nil {
			return nil, true, cancelled(ctx)
		}
		workers = grant
		budget := e.workerBudget
		var once sync.Once
		releaseWorkers = func() { once.Do(func() { budget.release(grant) }) }
		defer releaseWorkers()
	}
	if e.workerGrant != nil {
		e.workerGrant.Store(int64(workers))
	}
	if e.aggregateMetrics != nil {
		e.aggregateMetrics.used.Store(true)
		e.aggregateMetrics.workers.Store(int64(workers))
	}
	e.diagnostics.setPhase("partition_fetch")
	e.diagnostics.setPlan(map[string]any{"kind": "partitioned_exact", "server_source_tuples": p.server,
		"client_compact_tuples": p.compactRows, "compact_probe_max_seconds": compactRTT.Seconds(),
		"partial_groups": p.partialGroups, "count_groups": p.countGroups, "group_expressions": p.groupExprs,
		"encoded_group_key_mask": p.groupKeyMask, "prepared_tuple_layout": p.preparedLayout != nil,
		"input_columns": p.cols, "residual": wp.residual, "search_query": wp.query, "partition_rows": aggregatePartitionRows,
		"complete_flex_candidates": cands != nil, "candidate_chunks": len(candBounds),
		"candidate_window_counts": windows.counted, "candidate_windows_over_budget": windows.over})
	if e.workerBudget != nil && (e.queryWorkers == 0 || e.workerBudget.automatic()) {
		stats := &scanTelemetry{}
		local := *e
		local.telemetry = stats
		e = &local
		key := plan.meta.Schema + "." + plan.meta.Name + ":tuple:" + wp.query + fmt.Sprint(len(p.groupExprs))
		for _, c := range p.cols {
			key += ":" + c.Name
		}
		for _, f := range aggs {
			key += ":" + f.Name + strconv.FormatBool(f.Distinct)
		}
		start := e.workerBudget.begin(key)
		defer func() { e.workerBudget.finish(start, stats, resultErr != nil) }()
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var tuples atomic.Int64
	jobs := make(chan int64)
	spills := make([][]tupleSpill, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := range workers {
		spills[w] = make([]tupleSpill, aggregateMergeShards)
		for shard := range aggregateMergeShards {
			spills[w][shard] = tupleSpill{dir: dir, prefix: fmt.Sprintf("%d-%d", w, shard), metrics: e.aggregateMetrics,
				combine: p.combine, fanIn: aggregateSpillFanIn}
		}
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := *e
			local.cache = newExecCache()
			for lo := range jobs {
				hi := min(last, lo+aggregatePartitionRows-1)
				var slice *snapshotCandidateScan
				if cands != nil {
					// lo is a candidate chunk's position.
					slice, lo, hi = cands.split(candBounds[lo][0], candBounds[lo][1], nil), 0, 0
				}
				started := time.Now()
				errs[w] = local.aggregateTupleSource(ctx, plan, p, wp, params, lo, hi, cands == nil && hi == last, slice, func(row spillTuple) error {
					if local.telemetry != nil {
						local.telemetry.rows.Add(row.count)
					}
					if local.aggregateMetrics != nil {
						local.aggregateMetrics.rows.Add(row.count)
					}
					tuples.Add(1)
					return spills[w][aggregateSpillShard(row.groupKey)].add(ctx, row)
				})
				if local.aggregateMetrics != nil {
					local.aggregateMetrics.partitionNanos.Add(int64(time.Since(started)))
				}
				if errs[w] != nil {
					cancel(errs[w])
					return
				}
			}
			for shard := range aggregateMergeShards {
				errs[w] = spills[w][shard].flush(ctx)
				if errs[w] != nil {
					cancel(errs[w])
					return
				}
			}
		}(w)
	}
	first, step, end := int64(1), aggregatePartitionRows, last
	if cands != nil {
		first, step, end = 0, 1, int64(len(candBounds))-1
	}
dispatch:
	for lo := first; lo <= end; lo += step {
		select {
		case jobs <- lo:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	releaseWorkers()
	if cands != nil && ctx.Err() == nil {
		// Candidate slices resolve visibility under the statement's pin, as
		// a streamed join's do (scanParallelStarCandidates).
		if scope := snapshotOf(ctx); scope != nil && scope.pin != nil {
			if err := scope.pin.valid(ctx); err != nil {
				return nil, true, err
			}
		}
	}
	if ctx.Err() != nil {
		cause := context.Cause(ctx)
		if cause != ctx.Err() {
			return nil, true, wrapRedis(cause, "partitioned aggregate failed")
		}
		return nil, true, cancelled(ctx)
	}
	// The merge shards evaluate HAVING concurrently, each with a statement
	// cache of its own (mergeAggregateShards): its uncorrelated subqueries are
	// evaluated here once, on this statement's cache, as values, when the
	// serial aggregate would evaluate HAVING at all (a group exists). Shards
	// have runs only when a tuple was spilled, so they see no subquery.
	mergePlan := plan
	if containsSubquery(plan.having) && (len(plan.sel.GroupBy) == 0 || tuples.Load() > 0) {
		having, err := e.havingSubqueryValues(ctx, plan.having, plan.meta.types(), params)
		if err != nil {
			return nil, true, err
		}
		copy := *plan
		copy.having = having
		mergePlan = &copy
	}
	started := time.Now()
	e.diagnostics.setPhase("aggregate_merge")
	var endMerge func()
	if e.aggregateMetrics != nil {
		endMerge = e.aggregateMetrics.merge.start()
	}
	shardGroups, shardErrs := e.mergeAggregateShards(ctx, cancel, mergePlan, p, aggs, params, dir, spills)
	if endMerge != nil {
		endMerge()
	}
	if e.aggregateMetrics != nil {
		e.aggregateMetrics.mergeNanos.Add(int64(time.Since(started)))
	}
	var out []aggGroup
	for shard := range aggregateMergeShards {
		if shardErrs[shard] != nil {
			return nil, true, wrapRedis(shardErrs[shard], "exact aggregate merge failed")
		}
		out = append(out, shardGroups[shard]...)
	}
	// Hash sharding deliberately destroys the old globally sorted merge order.
	// Restore SQL group-key order so stable ORDER BY ties retain the established
	// deterministic result and so per-shard top-K pruning composes globally.
	if err := sortSlice(ctx, out, func(i, j int) bool { return out[i].mergeKey < out[j].mergeKey }); err != nil {
		return nil, true, err
	}
	limit := aggregateTopLimit(plan, math.MaxInt)
	if len(plan.order) == 0 && plan.sel.Limit != nil && *plan.sel.Limit > 0 {
		off := int64(0)
		if plan.sel.Offset != nil {
			off = *plan.sel.Offset
		}
		if off >= 0 && off < math.MaxInt && *plan.sel.Limit < math.MaxInt-off {
			limit = int(off + *plan.sel.Limit)
		}
	}
	if limit > 0 && len(out) > limit {
		if len(plan.order) == 0 {
			out = out[:limit]
		} else {
			type rankedGroup struct {
				group aggGroup
				rank  aggregateOutput
			}
			env := e.newEnv(ctx, plan.meta.types(), params)
			ranked := make([]rankedGroup, len(out))
			for i, group := range out {
				env.row, env.aggs = group.rep, group.results
				ranked[i] = rankedGroup{group: group, rank: aggregateOutput{ordinal: i}}
				for _, order := range plan.order {
					value, err := env.eval(order.expr)
					if err != nil {
						return nil, true, invalidArg(err)
					}
					ranked[i].rank.keys = append(ranked[i].rank.keys, value)
				}
			}
			top := aggregateTopK{order: plan.order}
			if err := sortSlice(ctx, ranked, func(i, j int) bool { return top.better(ranked[i].rank, ranked[j].rank) }); err != nil {
				return nil, true, err
			}
			out = out[:limit]
			for i := range out {
				out[i] = ranked[i].group
			}
		}
	}
	return out, true, nil
}

// mergeAggregateShards reduces each merge shard's runs (spills[worker][shard])
// on a goroutine of its own, and returns each shard's groups and error. A
// shard's error cancels the others.
//
// Each shard reduces with a copy of e that has a statement cache of its own,
// as each partition worker reads with; the copies are made here, before the
// shards start. HAVING fills the cache as it is evaluated: every OR chain is recorded in
// inLists on first use (with a long list's hash set and type checks built
// lazily), and an untyped literal operand of arithmetic in literalTypes.
// Shards sharing e's cache wrote those maps at once ("concurrent map
// writes"), and a shard could drop groups by reading a half-built hash set.
// The copy holds nothing else the merge needs from the cache: plan.having's
// uncorrelated subqueries are values by then (havingSubqueryValues), and
// tupleHavingExpr, tupleInputExpr and the simple output expressions admit no
// other subquery, CASE or relation.
func (e *executor) mergeAggregateShards(ctx context.Context, cancel context.CancelCauseFunc, plan *selectPlan, p *tupleAggregatePlan, aggs []*Func, params []Value, dir string, spills [][]tupleSpill) ([][]aggGroup, []error) {
	shardGroups := make([][]aggGroup, aggregateMergeShards)
	shardErrs := make([]error, aggregateMergeShards)
	locals := make([]*executor, aggregateMergeShards)
	for shard := range locals {
		local := *e
		local.cache = newExecCache()
		locals[shard] = &local
	}
	var mergeWG sync.WaitGroup
	for shard := range aggregateMergeShards {
		mergeWG.Add(1)
		go func(shard int) {
			defer mergeWG.Done()
			combined := tupleSpill{dir: dir, prefix: fmt.Sprintf("merge-%d", shard), metrics: e.aggregateMetrics,
				combine: p.combine, fanIn: aggregateSpillFanIn}
			for w := range spills {
				combined.runs = append(combined.runs, spills[w][shard].runs...)
			}
			if len(combined.runs) == 0 {
				return
			}
			shardGroups[shard], shardErrs[shard] = locals[shard].reduceTupleRuns(ctx, plan, p, aggs, params, &combined)
			if shardErrs[shard] != nil {
				cancel(shardErrs[shard])
			}
		}(shard)
	}
	mergeWG.Wait()
	return shardGroups, shardErrs
}

func (e *executor) reduceTupleRuns(ctx context.Context, plan *selectPlan, p *tupleAggregatePlan, aggs []*Func, params []Value, spill *tupleSpill) ([]aggGroup, error) {
	if groups, handled, err := e.reduceCountGroups(ctx, plan, p, aggs, params, spill); handled {
		return groups, err
	}
	env := e.newEnv(ctx, plan.meta.types(), params)
	var out []aggGroup
	// Keep only final top-K groups for the simple supported projection. Ties
	// use the deterministic merge order; SQL does not define their order.
	limit := aggregateTopLimit(plan, math.MaxInt)
	if len(plan.order) == 0 && plan.sel.Limit != nil && *plan.sel.Limit > 0 {
		off := int64(0)
		if plan.sel.Offset != nil {
			off = *plan.sel.Offset
		}
		if off >= 0 && off < math.MaxInt && *plan.sel.Limit < math.MaxInt-off {
			limit = int(off + *plan.sel.Limit)
		}
	}
	top := aggregateTopK{order: plan.order}
	topGroups := map[int]aggGroup{}
	ordinal := 0
	var groupKey, distinctKey string
	haveGroup, haveDistinct := false, false
	var rep map[string]Value
	var accs []*accumulator
	emit := func() error {
		if !haveGroup {
			return nil
		}
		g := aggGroup{rep: rep, results: map[*Func]Value{}, mergeKey: groupKey}
		for i, f := range aggs {
			v, err := accs[i].result(env, p.types[i])
			if err != nil {
				return invalidArg(err)
			}
			g.results[f] = v
		}
		env.row, env.aggs = g.rep, g.results
		if plan.having != nil {
			v, err := env.eval(plan.having)
			if err != nil {
				return invalidArg(err)
			}
			if b, ok := truthy(v); !ok || !b {
				return nil
			}
		}
		if limit == 0 {
			out = append(out, g)
			return nil
		}
		env.row, env.aggs = g.rep, g.results
		row := aggregateOutput{ordinal: ordinal}
		ordinal++
		for _, o := range plan.order {
			v, err := env.eval(o.expr)
			if err != nil {
				return invalidArg(err)
			}
			row.keys = append(row.keys, v)
		}
		if len(top.rows) < limit {
			// Only projected final state is retained. No per-group distinct sets.
			topGroups[row.ordinal] = g
			heap.Push(&top, row)
		} else if top.better(row, top.rows[0]) {
			delete(topGroups, top.rows[0].ordinal)
			topGroups[row.ordinal] = g
			top.rows[0] = row
			heap.Fix(&top, 0)
		}
		return nil
	}
	stop := errors.New("unordered aggregate output complete")
	err := spill.merge(ctx, func(row spillTuple) error {
		vals, err := p.values(row)
		if err != nil {
			return err
		}
		env.row = p.row(vals)
		groupVals, err := p.groupValues(env)
		if err != nil {
			return err
		}
		key := rowKey(groupVals)
		if !haveGroup || key != groupKey {
			if err := emit(); err != nil {
				return err
			}
			// Runs contain the entire input and are sorted by SQL group key.
			// The previous group's count is now complete in every run. An
			// unordered LIMIT permits returning these first complete groups.
			if limit > 0 && len(plan.order) == 0 && len(top.rows) == limit {
				return stop
			}
			haveGroup, groupKey, haveDistinct = true, key, false
			rep = p.row(vals)
			accs = make([]*accumulator, len(aggs))
			for i, f := range aggs {
				accs[i] = newAccumulator(f)
			}
		}
		env.row = p.row(vals)
		var dvals []Value
		valid := true
		for _, c := range p.distinct {
			for i, col := range p.cols {
				if col.Name == c.Name {
					dvals = append(dvals, vals[i])
					valid = valid && !vals[i].Null
					break
				}
			}
		}
		dkey := rowKey(dvals)
		fresh := valid && (!haveDistinct || distinctKey != dkey)
		if valid {
			distinctKey, haveDistinct = dkey, true
		}
		for i, f := range aggs {
			if p.partialGroups {
				if f.Star {
					accs[i].count += row.count
				} else {
					offset := p.partialOffset(i)
					n, err := strconv.ParseInt(row.raw[offset], 10, 64)
					if err != nil {
						return fmt.Errorf("invalid partial aggregate state")
					}
					if p.decimalSum(i) {
						unscaled, scale, err := parseDecimalPartial(row.raw[offset+1])
						if err != nil {
							return err
						}
						accs[i].count += n
						if n > 0 {
							// One exact decimal value carries the partial sum
							// through the serial accumulator's own rounding.
							accs[i].sum.add(decimalValue(unscaled, 0, scale))
							accs[i].sum.n += n - 1
						}
					} else if f.Name == "SUM" || f.Name == "AVG" {
						var sum big.Int
						if _, ok := sum.SetString(row.raw[offset+1], 10); !ok {
							return fmt.Errorf("invalid partial sum")
						}
						accs[i].count += n
						accs[i].sum.n += n
						accs[i].sum.sum.Add(&accs[i].sum.sum, &sum)
					} else if n > 0 {
						v, err := decodeStored(row.raw[offset+1], p.types[i])
						if err != nil {
							return err
						}
						accs[i].add(v)
						accs[i].count += n - 1
					}
				}
				continue
			}
			if f.Distinct {
				if fresh {
					accs[i].count++
				}
				continue
			}
			var v Value
			if p.args[i] >= 0 {
				v = vals[p.args[i]]
			}
			if x := p.argExprs[i]; x != nil {
				v, err = env.eval(x)
				if err != nil {
					return invalidArg(err)
				}
			}
			addWeightedInteger(accs[i], v, row.count)
		}
		return nil
	})
	stopped := errors.Is(err, stop)
	if err != nil && !stopped {
		return nil, err
	}
	if !haveGroup && len(p.groupExprs) == 0 {
		haveGroup = true
		rep = map[string]Value{}
		for _, f := range aggs {
			accs = append(accs, newAccumulator(f))
		}
	}
	if !stopped {
		if err := emit(); err != nil {
			return nil, err
		}
	}
	if limit > 0 {
		for _, row := range top.rows {
			out = append(out, topGroups[row.ordinal])
		}
	}
	return out, nil
}
