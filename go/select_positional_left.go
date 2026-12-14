// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

const (
	positionalLeftJoinOption     = "REDIS_POSITIONAL_LEFT_JOIN_CHAIN"
	positionalLeftJoinMaxColumns = 32
)

type positionalLeftJoinSource struct {
	sides       [3]positionalRelation
	leftKeys    [2][3]int
	rightKeys   [2][3]int
	filterSlot  int
	filterValue int64
	inputRows   int
}

func bindPositionalLeftJoin(jp *joinPlan) *positionalLeftJoinSource {
	if len(jp.items) != 3 || len(jp.merged) != 0 || len(jp.unseen) != 0 ||
		jp.items[0].kind != "" || jp.items[0].nullable || jp.items[0].on != nil ||
		jp.items[1].kind != "LEFT" || jp.items[2].kind != "LEFT" {
		return nil
	}
	source := &positionalLeftJoinSource{filterSlot: -1}
	left := *jp.items[0]
	pushed := left.pushed
	left.pushed = nil // The one admitted predicate is applied before probing.
	names := make(map[string]bool)
	for i, item := range []*joinItem{&left, jp.items[1], jp.items[2]} {
		side, ok := positionalJoinInput(item, false)
		if !ok || len(side.names) > positionalLeftJoinMaxColumns || side.len() == 0 ||
			int64(side.len()) >= snowflakeMinFactRows ||
			side.len() > fixedWidthTripleJoinRows-source.inputRows {
			return nil
		}
		// These known-size held inputs take the ordinary eager join. Do not
		// replace a shape that can instead use the streamed snowflake path.
		source.sides[i] = side
		source.inputRows += side.len()
		for _, name := range side.names {
			if names[name] {
				return nil
			}
			names[name] = true
		}
		if side.presence != "" {
			if names[side.presence] {
				return nil
			}
			names[side.presence] = true
		}
	}
	if len(pushed) > 0 {
		if len(pushed) != 1 {
			return nil
		}
		ref, op, other, ok := comparison(pushed[0])
		literal, isLiteral := other.(*Literal)
		if !ok || op != "=" || !isLiteral || literal.Unknown || !positionalLeftInteger(literal.V) {
			return nil
		}
		col, ok := positionalJoinSlot(&left, source.sides[0], ref)
		if !ok || col.kind != KindInt64 {
			return nil
		}
		source.filterSlot, source.filterValue = col.slot, literal.V.I
	}
	for i, item := range jp.items[1:] {
		terms := conjuncts(item.on, nil)
		if len(terms) != 3 {
			return nil
		}
		for j, term := range terms {
			pair, ok := term.(*Binary)
			if !ok || pair.Op != "=" || pair.nested {
				return nil
			}
			a, aOK := positionalJoinSlot(&left, source.sides[0], pair.L)
			b, bOK := positionalJoinSlot(item, source.sides[i+1], pair.R)
			if !aOK || !bOK {
				a, aOK = positionalJoinSlot(&left, source.sides[0], pair.R)
				b, bOK = positionalJoinSlot(item, source.sides[i+1], pair.L)
			}
			if !aOK || !bOK || a.kind != KindInt64 || b.kind != KindInt64 {
				return nil
			}
			for prior := range j {
				if source.leftKeys[i][prior] == a.slot || source.rightKeys[i][prior] == b.slot {
					return nil
				}
			}
			source.leftKeys[i][j], source.rightKeys[i][j] = a.slot, b.slot
		}
	}
	if source.leftKeys[0] != source.leftKeys[1] {
		return nil
	}
	return source
}

func positionalLeftInteger(v Value) bool {
	return !v.Null && v.T.Kind.isInteger() && v.T.Alias == ""
}

func positionalLeftKey(row []Value, slots [3]int) (key [3]int64, matchable, supported bool) {
	for i, slot := range slots {
		v := row[slot]
		if v.Null {
			return key, false, true
		}
		if !positionalLeftInteger(v) {
			return key, false, false
		}
		key[i] = v.I
	}
	return key, true, true
}

func positionalLeftIndex(ctx context.Context, side positionalRelation, slots [3]int) (*fixedWidthTripleJoinIndex, error) {
	index := &fixedWidthTripleJoinIndex{first: make(map[[3]int64]int), next: make([]int, side.len())}
	for i := side.len() - 1; i >= 0; i-- {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, err
		}
		row := side.rows[i]
		if len(row) != len(side.names) {
			return nil, nil
		}
		key, matchable, supported := positionalLeftKey(row, slots)
		if !supported {
			return nil, nil
		}
		if matchable {
			index.next[i], index.first[key] = index.first[key], i+1
		}
	}
	return index, nil
}

// Head zero represents the original LEFT join's single unmatched row.
// A negative head terminates the loop without appending an unmatched row
// after a nonempty duplicate chain.
func nextPositionalLeftMatch(index *fixedWidthTripleJoinIndex, head int) int {
	if head > 0 && index.next[head-1] != 0 {
		return index.next[head-1]
	}
	return -1
}

func (s *positionalLeftJoinSource) ordinals(ctx context.Context, limit int) ([][3]int32, error) {
	var right [2]*fixedWidthTripleJoinIndex
	for i := range right {
		index, err := positionalLeftIndex(ctx, s.sides[i+1], s.rightKeys[i])
		if err != nil || index == nil {
			return nil, err
		}
		right[i] = index
	}
	left := s.sides[0]
	out := make([][3]int32, 0, min(left.len(), limit))
	for i, row := range left.rows {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		if len(row) != len(left.names) {
			return nil, nil
		}
		if s.filterSlot >= 0 {
			filter := row[s.filterSlot]
			if filter.Null {
				continue
			}
			if !positionalLeftInteger(filter) {
				return nil, nil
			}
			if filter.I != s.filterValue {
				continue
			}
		}
		key, matchable, supported := positionalLeftKey(row, s.leftKeys[0])
		if !supported {
			return nil, nil
		}
		var first, second int
		if matchable {
			first, second = right[0].first[key], right[1].first[key]
		}
		// The second equality depends only on the original left. Iterate
		// all of its matches for each first-side match in the written order.
		for a := first; a >= 0; a = nextPositionalLeftMatch(right[0], a) {
			for b := second; b >= 0; b = nextPositionalLeftMatch(right[1], b) {
				if len(out) >= limit {
					return nil, nil
				}
				if err := cancelled(ctx); err != nil {
					return nil, err
				}
				out = append(out, [3]int32{int32(i), int32(a - 1), int32(b - 1)})
			}
		}
	}
	return out, nil
}

func positionalLeftJoin(ctx context.Context, jp *joinPlan) (int, func(int) map[string]Value, int, error) {
	source := bindPositionalLeftJoin(jp)
	if source == nil {
		return 0, nil, 0, nil
	}
	rows, err := source.ordinals(ctx, fixedWidthTripleJoinRows)
	if err != nil || rows == nil {
		return 0, nil, 0, err
	}
	scratch := make(map[string]Value, len(source.sides[0].names)+len(source.sides[1].names)+len(source.sides[2].names)+3)
	return len(rows), func(i int) map[string]Value {
		for side, ordinal := range rows[i] {
			fillPositionalJoinRow(scratch, source.sides[side], int(ordinal))
		}
		return scratch
	}, source.inputRows, nil
}
