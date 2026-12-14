// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
)

const roundedDecimalProjectionOption = "REDIS_ROUNDED_DECIMAL_MEMO"
const roundedDecimalProjectionTrial = 64
const roundedDecimalProjectionEntries = 512

type roundedDecimalSite struct {
	call        *Func
	left, right string
	digits      int32
}

type roundedDecimalKey struct {
	left, right                                                  int64
	leftPrecision, leftScale, rightPrecision, rightScale, digits int32
}

type roundedDecimalResult struct {
	coefficient      *big.Int
	precision, scale int32
}

// roundedDecimalProjection belongs to one serial output evaluation. It never
// carries input rows, evaluator state or errors across expressions or runs.
type roundedDecimalProjection struct {
	sites          []roundedDecimalSite
	values         map[roundedDecimalKey]roundedDecimalResult
	attempts, hits int
	disabled       bool
}

func bindRoundedDecimalProjection(items []planItem, types map[string]ColType) *roundedDecimalProjection {
	if len(items) > 32 {
		return nil
	}
	var sites []roundedDecimalSite
	count := 0
	for i, item := range items {
		site, ok := bindRoundedDecimalSite(item.expr, types)
		if !ok {
			continue
		}
		if count == 16 {
			return nil
		}
		if sites == nil {
			sites = make([]roundedDecimalSite, len(items))
		}
		sites[i] = site
		count++
	}
	if sites == nil {
		return nil
	}
	return &roundedDecimalProjection{sites: sites}
}

func bindRoundedDecimalSite(expr Expr, types map[string]ColType) (roundedDecimalSite, bool) {
	var none roundedDecimalSite
	call, ok := expr.(*Func)
	if !ok || call.Name != "ROUND" || len(call.Args) != 2 || checkArity(call) != nil {
		return none, false
	}
	def, ok := callee(call)
	if !ok || def.kind != scalarKind || def.impl != implScalar || len(call.OrderBy) != 0 ||
		call.WithinGroup || call.Filter != nil || call.Nulls != NullsUnspecified || call.JSON != nil {
		return none, false
	}
	div, ok := call.Args[0].(*Binary)
	if !ok || div.Op != "/" || div.nested {
		return none, false
	}
	digits, ok := call.Args[1].(*Literal)
	if !ok || digits.Unknown || digits.V.Null || !digits.V.T.Kind.isInteger() ||
		digits.V.T.Alias != "" || digits.V.I < -18 || digits.V.I > 18 {
		return none, false
	}
	left, right := roundedDecimalColumn(div.L, types), roundedDecimalColumn(div.R, types)
	if left == "" || right == "" {
		return none, false
	}
	return roundedDecimalSite{call: call, left: left, right: right, digits: int32(digits.V.I)}, true
}

func roundedDecimalColumn(expr Expr, types map[string]ColType) string {
	ref, ok := expr.(*ColumnRef)
	if !ok || ref.Outer != 0 || ref.whole != nil || ref.outerAgg != nil {
		return ""
	}
	t := types[ref.Name]
	if t != decimalType(t.Precision, t.Scale) {
		return ""
	}
	return ref.Name
}

func boundedRoundedDecimal(v Value) bool {
	t := v.T
	return !v.Null && t == decimalType(t.Precision, t.Scale) &&
		t.Scale >= 0 && t.Scale <= 18 && t.Precision >= 1 && t.Precision <= 76 &&
		v.D != nil && v.D.IsInt64()
}

func (p *roundedDecimalProjection) evaluate(env *evalEnv, items []planItem) ([]Value, error) {
	row := make([]Value, len(items))
	for i, it := range items {
		site := p.sites[i]
		var v Value
		var err error
		if !p.disabled && site.call != nil && site.call == it.expr && env.setValues == nil {
			v, err = p.value(env, site)
		} else {
			v, err = env.eval(it.expr)
		}
		if err != nil {
			return nil, invalidArg(err)
		}
		row[i] = v
	}
	return row, nil
}

func (p *roundedDecimalProjection) value(env *evalEnv, site roundedDecimalSite) (Value, error) {
	a, aOK := env.row[site.left]
	b, bOK := env.row[site.right]
	if !aOK || !bOK || !boundedRoundedDecimal(a) || !boundedRoundedDecimal(b) || b.D.Sign() == 0 {
		return env.eval(site.call)
	}
	key := roundedDecimalKey{a.D.Int64(), b.D.Int64(), a.T.Precision, a.T.Scale, b.T.Precision, b.T.Scale, site.digits}
	p.attempts++
	if known, ok := p.values[key]; ok {
		p.hits++
		return decimalValue(known.coefficient, known.precision, known.scale), nil
	}
	if p.attempts == roundedDecimalProjectionTrial && p.hits == 0 {
		p.values = nil
		p.disabled = true
		return env.eval(site.call)
	}

	v, err := env.eval(site.call)
	if err == nil && len(p.values) < roundedDecimalProjectionEntries && boundedRoundedDecimal(v) {
		if p.values == nil {
			p.values = make(map[roundedDecimalKey]roundedDecimalResult, roundedDecimalProjectionTrial)
		}
		// ROUND makes an immutable Decimal coefficient that is legal to
		// retain and share, just like a Decimal literal or materialized row.
		p.values[key] = roundedDecimalResult{v.D, v.T.Precision, v.T.Scale}
	}
	return v, err
}

func (p *roundedDecimalProjection) report(ctx context.Context) {
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil || p.attempts == 0 {
		return
	}
	m.roundedDecimalProjectionPlans.Add(1)
	m.roundedDecimalProjectionHits.Add(int64(p.hits))
	m.roundedDecimalProjectionEntries.Add(int64(len(p.values)))
	if p.disabled {
		m.roundedDecimalProjectionStops.Add(1)
	}
}
