// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// A lazy DAG for exact numeric inputs. Evaluate roots in original aggregate
// order and children left-to-right, caching only successful pure expressions.
// Scratch results live through this row; retained sums copy their digits.
// The general evaluator retains unsupported/unknown literal semantics.
type partialExpression struct {
	expr             Expr
	col, left, right int
	value            Value
	generation       uint64
	scratch          *partialDecimalScratch
}

type partialExpressions struct {
	nodes      []partialExpression
	roots      []int
	generation uint64
}

func compilePartialExpressions(plan *tupleAggregatePlan, types map[string]ColType) *partialExpressions {
	p := &partialExpressions{roots: make([]int, len(plan.functions))}
	for i := range p.roots {
		p.roots[i] = -1
		if x := plan.argExprs[i]; x != nil && (plan.functions[i].Name == "SUM" || plan.functions[i].Name == "AVG") && exactDecimalSumInput(x, types) {
			p.roots[i] = p.compile(x, plan.cols)
		}
	}
	return p
}

func (p *partialExpressions) compile(x Expr, cols []columnMeta) int {
	for i, node := range p.nodes {
		if exprEqual(x, node.expr) {
			return i
		}
	}
	n := partialExpression{expr: x, col: -1, left: -1, right: -1}
	switch x := x.(type) {
	case *ColumnRef:
		for i, col := range cols {
			if col.Name == x.Name {
				n.col = i
				break
			}
		}
		if n.col < 0 {
			return -1
		}
	case *Literal:
		if x.Unknown {
			return -1
		}
	case *Binary:
		n.left, n.right = p.compile(x.L, cols), p.compile(x.R, cols)
		n.scratch = &partialDecimalScratch{}
		if n.left < 0 || n.right < 0 {
			return -1
		}
	default:
		return -1
	}
	p.nodes = append(p.nodes, n)
	return len(p.nodes) - 1
}

func (p *partialExpressions) nextRow() {
	// Drop input references and oversized scratch before another row can reuse it.
	// A worker retains at most this budget of big.Int backing storage across rows.
	budget := partialDecimalRetainedBytes
	for i := range p.nodes {
		n := &p.nodes[i]
		n.value = Value{}
		if n.scratch != nil {
			used := n.scratch.retainedBytes()
			if used > budget {
				*n.scratch = partialDecimalScratch{}
			} else {
				budget -= used
			}
		}
	}
	p.generation++
	if p.generation == 0 {
		for i := range p.nodes {
			p.nodes[i].generation = 0
		}
		p.generation = 1
	}
}

func (p *partialExpressions) value(id int, vals []Value) (Value, error) {
	n := &p.nodes[id]
	if n.generation == p.generation {
		return n.value, nil
	}
	var v Value
	switch x := n.expr.(type) {
	case *ColumnRef:
		v = vals[n.col]
	case *Literal:
		v = x.V
	case *Binary:
		l, err := p.value(n.left, vals)
		if err != nil {
			return Value{}, err
		}
		r, err := p.value(n.right, vals)
		if err != nil {
			return Value{}, err
		}
		v, err = n.scratch.eval(x.Op, l, r)
		if err != nil {
			return Value{}, err
		}
	}
	n.value, n.generation = v, p.generation
	return v, nil
}

// Completion and cancellation release all operand references and high-water
// buffers. Nodes/plan constants remain independent of concurrent workers.
func (p *partialExpressions) close() {
	for i := range p.nodes {
		p.nodes[i].value = Value{}
		p.nodes[i].scratch = nil
	}
}
