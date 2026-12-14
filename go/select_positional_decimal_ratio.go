// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"os"
)

const positionalDecimalRatioOption = "REDIS_POSITIONAL_DECIMAL_RATIO"
const positionalStandaloneDecimalRatioOption = "REDIS_POSITIONAL_STANDALONE_DECIMAL_RATIO"
const positionalRatioMaxScale = 18
const positionalRatioMaxBits = 72

var positionalRatioPowers = func() [positionalRatioMaxScale + 1]*big.Int {
	var powers [positionalRatioMaxScale + 1]*big.Int
	for scale := range powers {
		powers[scale] = pow10(int32(scale))
	}
	return powers
}()
var positionalRatioFive = big.NewInt(5)

type positionalDecimalRatio struct {
	prefix, comparison                Expr
	sales, average                    string
	difference, denominator, halfStep big.Int
	accepted, rejected, fallback      int64
}

func positionalRatioBinary(expr Expr, op string) (*Binary, bool) {
	b, ok := expr.(*Binary)
	return b, ok && !b.nested && b.Op == op
}

func bindPositionalDecimalRatio(plan *selectPlan, meta *tableMeta, residual Expr) *positionalDecimalRatio {
	conjunction, hasPrefix := positionalRatioBinary(residual, "AND")
	option := positionalStandaloneDecimalRatioOption
	if hasPrefix {
		option = positionalDecimalRatioOption
	}
	if os.Getenv(option) != "1" || plan.aggregate || plan.windowed() ||
		plan.grouping != nil || plan.hasCorrelated() {
		return nil
	}
	var prefix Expr
	comparisonExpr := residual
	if hasPrefix {
		prefix, comparisonExpr = conjunction.L, conjunction.R
	}
	comparison, ok := positionalRatioBinary(comparisonExpr, ">")
	if !ok {
		return nil
	}
	threshold, ok := comparison.R.(*Literal)
	if !ok || threshold.Unknown || threshold.V.Null || threshold.V.T.Kind != KindDecimal ||
		threshold.V.T.Alias != "" || threshold.V.T.Scale != 1 ||
		threshold.V.D == nil || !threshold.V.D.IsInt64() || threshold.V.D.Int64() != 1 {
		return nil
	}
	guarded, ok := comparison.L.(*Case)
	if !ok || guarded.Operand != nil || len(guarded.Whens) != 1 {
		return nil
	}
	if guarded.Else != nil {
		fallback, ok := guarded.Else.(*Literal)
		if !ok || !fallback.V.Null || fallback.V.T.Kind != KindNull {
			return nil
		}
	}
	guard, ok := positionalRatioBinary(guarded.Whens[0].When, ">")
	if !ok {
		return nil
	}
	zero, ok := guard.R.(*Literal)
	if !ok || zero.Unknown || zero.V.Null || !zero.V.T.Kind.isInteger() || zero.V.I != 0 {
		return nil
	}
	div, ok := positionalRatioBinary(guarded.Whens[0].Then, "/")
	if !ok {
		return nil
	}
	abs, ok := div.L.(*Func)
	if !ok || len(abs.Args) != 1 || abs.Star || abs.Distinct || abs.WithinGroup ||
		len(abs.OrderBy) != 0 || abs.Filter != nil || abs.Nulls != NullsUnspecified || abs.JSON != nil {
		return nil
	}
	if fn, ok := callee(abs); !ok || fn.name != "ABS" {
		return nil
	}
	diff, ok := positionalRatioBinary(abs.Args[0], "-")
	if !ok {
		return nil
	}
	column := func(expr Expr) (columnMeta, bool) {
		ref, ok := arrowComputeColumn(expr)
		if !ok {
			return columnMeta{}, false
		}
		col, ok := meta.column(ref.Name)
		return col, ok && col.Name == ref.Name && col.Type.Kind == KindDecimal && col.Type.Alias == ""
	}
	sales, salesOK := column(diff.L)
	average, averageOK := column(div.R)
	subtracted, subtractOK := column(diff.R)
	positive, positiveOK := column(guard.L)
	if !salesOK || !averageOK || !subtractOK || !positiveOK || sales.Name == average.Name ||
		average.Name != subtracted.Name || average.Name != positive.Name {
		return nil
	}
	return &positionalDecimalRatio{
		prefix: prefix, comparison: comparison, sales: sales.Name, average: average.Name,
	}
}

func positionalRatioCoefficient(v Value) bool {
	return !v.Null && v.T.Kind == KindDecimal && v.T.Alias == "" && v.T.Scale >= 0 &&
		v.T.Scale <= positionalRatioMaxScale && v.D != nil && v.D.BitLen() <= positionalRatioMaxBits
}

// With N and D aligned at scale s, a ratio of abs(N-D)/D exceeds 0.1
// exactly when delta=10*abs(N-D)-D is positive. Division retains at least
// scale s, and 0.1 is on that grid. Above it by at least half a step, even
// the coarsest rounding is strictly above 0.1. Defer the intervening band
// to the normal dynamic scale and rounding. The checked sizes bound all
// scratch arithmetic and the result stays well within the numeric range.
func (p *positionalDecimalRatio) prove(sales, average Value) (pass, used bool) {
	if !positionalRatioCoefficient(sales) || !positionalRatioCoefficient(average) || average.D.Sign() <= 0 {
		return false, false
	}
	scale := max(sales.T.Scale, average.T.Scale)
	if scale == 0 {
		return false, false
	}
	n, d := &p.difference, &p.denominator
	if sales.T.Scale == scale {
		n.Set(sales.D)
	} else {
		n.Mul(sales.D, positionalRatioPowers[scale-sales.T.Scale])
	}
	if average.T.Scale == scale {
		d.Set(average.D)
	} else {
		d.Mul(average.D, positionalRatioPowers[scale-average.T.Scale])
	}
	n.Sub(n, d).Abs(n).Mul(n, positionalRatioPowers[1]).Sub(n, d)
	if n.Sign() <= 0 {
		return false, true
	}
	n.Mul(n, positionalRatioPowers[scale])
	p.halfStep.Mul(d, positionalRatioFive)
	if n.Cmp(&p.halfStep) >= 0 {
		return true, true
	}
	return false, false
}

func (p *positionalDecimalRatio) eval(env *evalEnv) (Value, error) {
	known := true
	if p.prefix != nil {
		prefix, err := env.eval(p.prefix)
		if err != nil {
			return Value{}, err
		}
		var left bool
		left, known = truthy(prefix)
		if known && !left {
			return boolValue(false), nil
		}
	}
	if known {
		if pass, used := p.prove(env.row[p.sales], env.row[p.average]); used {
			if pass {
				p.accepted++
			} else {
				p.rejected++
			}
			return boolValue(pass), nil
		}
	}
	p.fallback++
	comparison, err := env.eval(p.comparison)
	if err != nil || known {
		return comparison, err
	}
	// UNKNOWN AND FALSE is FALSE; the comparison still runs and can fail.
	if right, valid := truthy(comparison); valid && !right {
		return boolValue(false), nil
	}
	return nullValue(typeBool), nil
}
