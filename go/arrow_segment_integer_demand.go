// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

const arrowMultiJoinIntegerDemandOption = "REDIS_ARROW_SEGMENT_JOIN_INTEGER_DEMAND"
const arrowMultiJoinIntegerDemandArms = 8

// Shared grouped CTE consumers can each demand a different period in the
// same year. The pushed demand is an OR of their two-equality conjunctions.
// On one resolved inner-join source, factor the common integer equality and
// feed the remaining clauses to the existing exact range binder. Keep the
// statement predicate intact for legacy planning and fallback.
func arrowMultiJoinFactoredIntegerBounds(meta *tableMeta, expr Expr, env *evalEnv) (common, low, high Expr, ok bool) {
	root, ok := expr.(*Binary)
	if !ok || root.Op != "OR" || !arrowProfileOptimization(env.ctx, arrowMultiJoinIntegerDemandOption) {
		return nil, nil, nil, false
	}
	var nodes [2*arrowMultiJoinIntegerDemandArms - 1]Expr
	var arms [arrowMultiJoinIntegerDemandArms][2]arrowIntegerDemandEquality
	nodes[0] = root
	nodeCount, armCount := 1, 0
	for i := 0; i < nodeCount; i++ {
		b, ok := nodes[i].(*Binary)
		if !ok || b.nested || b.keyDemand {
			return nil, nil, nil, false
		}
		switch b.Op {
		case "OR":
			if nodeCount+2 > len(nodes) {
				return nil, nil, nil, false
			}
			nodes[nodeCount], nodes[nodeCount+1] = b.L, b.R
			nodeCount += 2
		case "AND":
			left, lok := arrowIntegerDemandTerm(meta, b.L)
			right, rok := arrowIntegerDemandTerm(meta, b.R)
			if !lok || !rok || left.column == right.column || armCount == len(arms) {
				return nil, nil, nil, false
			}
			arms[armCount] = [2]arrowIntegerDemandEquality{left, right}
			armCount++
		default:
			return nil, nil, nil, false
		}
	}
	for i, candidate := range arms[0] {
		other := arms[0][1-i]
		var demand Expr = other.expr
		for _, arm := range arms[1:armCount] {
			matching, varying := arm[0], arm[1]
			if matching.column != candidate.column {
				matching, varying = varying, matching
			}
			if matching.column != candidate.column || matching.value != candidate.value || varying.column != other.column {
				demand = nil
				break
			}
			demand = &Binary{Op: "OR", L: demand, R: varying.expr}
		}
		if lo, hi, ok := arrowContiguousIntegerBounds(meta, demand, env); ok {
			return candidate.expr, lo, hi, true
		}
	}
	return nil, nil, nil, false
}

type arrowIntegerDemandEquality struct {
	column columnMeta
	value  int64
	expr   Expr
}

func arrowIntegerDemandTerm(meta *tableMeta, expr Expr) (arrowIntegerDemandEquality, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.Op != "=" || b.nested || b.keyDemand {
		return arrowIntegerDemandEquality{}, false
	}
	ref, _, literal, ok := comparison(b)
	if !ok {
		return arrowIntegerDemandEquality{}, false
	}
	column, ok := arrowFixedColumn(meta, ref)
	if !ok || !column.Type.Kind.isInteger() {
		return arrowIntegerDemandEquality{}, false
	}
	v, ok := literal.(*Literal)
	if !ok || v.Unknown || v.V.Null || !v.V.T.Kind.isInteger() {
		return arrowIntegerDemandEquality{}, false
	}
	minValue, maxValue := intRange(column.Type.Kind)
	if v.V.I < minValue || v.V.I > maxValue {
		return arrowIntegerDemandEquality{}, false
	}
	return arrowIntegerDemandEquality{column: column, value: v.V.I, expr: expr}, true
}
