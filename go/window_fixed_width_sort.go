// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Short partitions cannot amortize radix scratch. Prove the comparison
// domain once, then compare the signed payloads directly in the existing sort.
func (ws *windowSet) sortFixedWidthPartition(ctx context.Context, start, end int) (bool, error) {
	if ws.no != 1 || end-start < 8 || end-start >= windowRadixMinRows {
		return false, nil
	}
	rows := ws.perm[start:end]
	domain := KindNull
	for _, row := range rows {
		value := &ws.okeys[row]
		if value.Null {
			continue
		}
		kind := value.T.Kind
		if value.T.Alias == "uuid" || value.T.taggedNested() || (!kind.isInteger() && kind != KindDate) {
			return false, nil
		}
		if kind.isInteger() {
			kind = KindInt64
		}
		if domain != KindNull && domain != kind {
			return false, nil
		}
		domain = kind
	}
	order := ws.order[0]
	nullsFirst := order.nullFirst(Value{})
	err := sortSliceUnstable(ctx, rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		x, y := &ws.okeys[a], &ws.okeys[b]
		if x.Null != y.Null {
			return x.Null == nullsFirst
		}
		if x.Null || x.I == y.I {
			return a < b
		}
		if order.desc {
			return x.I > y.I
		}
		return x.I < y.I
	})
	return true, err
}

// Each explicit growing ROWS frame reads positions only. Limit elision to
// aggregate calls whose specialized and generic paths both ignore peers.
func peerFreePrefixWindows(calls []windowCall) bool {
	for _, call := range calls {
		if !isPrefixRowsFrame(call.fn.Over.Frame) {
			return false
		}
		switch call.fn.Func.Name {
		case "SUM", "AVG", "COUNT", "MIN", "MAX":
		default:
			return false
		}
	}
	return len(calls) > 0
}
