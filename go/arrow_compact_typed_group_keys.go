// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const compactFullJoinTypedKeysOption = "REDIS_ARROW_COMPACT_FULL_JOIN_TYPED_KEYS"
const arrowTableJoinTypedGroupsCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V15"
const arrowInt64GroupKeyEncoding = "int64"

// V15 retains the existing legacy two-way PLAN.V2 shape and all its execution
// flags. This capture only needs exact native presence of two probe keys.
func compactFullJoinTypedProgram(bound arrowFixedBinding, program arrowTableJoinProgram, probe *tableMeta) bool {
	if probe == nil || probe.SnapshotArrow == nil || len(program.Keys) != 1 || program.Left ||
		len(program.Dimensions) != 0 || len(program.TextFilters) != 0 || len(program.TextAny) != 0 ||
		len(program.GroupYears) != 0 || len(program.Comparisons) != 0 || program.Witness != nil ||
		len(program.IntegerSets) != 0 || len(program.DateSets) != 0 || len(program.IntegerAny) != 0 ||
		len(program.WhereArms) != 0 || bound.usesCase || bound.usesIntRanges || len(bound.joinCases) != 0 ||
		len(bound.groups) != 2 || len(bound.types) != 1 || len(program.Aggregate.Groups) != 2 ||
		len(program.Aggregate.Reductions) != 1 || len(program.Aggregate.Scales) != len(program.Fields) {
		return false
	}
	reduction := program.Aggregate.Reductions[0]
	if reduction.Op != "count" || reduction.Input != nil || reduction.When != nil {
		return false
	}
	for _, scale := range program.Aggregate.Scales {
		if scale == nil || *scale != 0 {
			return false
		}
	}
	var names [2]string
	for i, slot := range program.Aggregate.Groups {
		if slot < 0 || slot >= len(program.Fields) {
			return false
		}
		wire := program.Fields[slot]
		col, found := probe.column(bound.groups[i].Name)
		scale, projected := probe.SnapshotArrow.columnScale(wire.Name)
		if !found || col.Type != bound.groups[i].Type || !col.Type.Kind.isInteger() ||
			col.Type.Alias != "" || col.MissingThrough != 0 || col.Encoding != "" ||
			wire.Build || wire.Relation != 0 || wire.TextCase != nil || wire.Name != col.field() ||
			!projected || scale != 0 {
			return false
		}
		names[i] = wire.Name
	}
	return names[0] != names[1]
}

func compactTypedGroupPrepareRefused(err error) bool {
	return isDirectServerError(err) &&
		(err.Error() == "ERR Arrow segment table join unavailable" ||
			strings.HasPrefix(err.Error(), "ERR unknown command "))
}

func compactFullJoinTypedColumns(batch arrow.RecordBatch, rows int) ([2]*array.Int64, *array.Int64, *array.Decimal128, error) {
	var keys [2]*array.Int64
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	if batch.NumCols() != 4 || batch.NumRows() > int64(rows) {
		return keys, nil, nil, invalid
	}
	schema := batch.Schema()
	for i, name := range [2]string{"group_0", "group_1"} {
		var ok bool
		field := schema.Field(i)
		keys[i], ok = batch.Column(i).(*array.Int64)
		if !ok || field.Name != name || !field.Nullable || !arrow.TypeEqual(field.Type, arrow.PrimitiveTypes.Int64) {
			return keys, nil, nil, invalid
		}
	}
	count, countOK := batch.Column(2).(*array.Int64)
	values, valuesOK := batch.Column(3).(*array.Decimal128)
	countField, valueField := schema.Field(2), schema.Field(3)
	decimalType := &arrow.Decimal128Type{Precision: 38}
	if !countOK || !valuesOK || countField.Name != "count_0" || countField.Nullable ||
		!arrow.TypeEqual(countField.Type, arrow.PrimitiveTypes.Int64) ||
		valueField.Name != "value_0" || !valueField.Nullable ||
		!arrow.TypeEqual(valueField.Type, decimalType) || !arrow.TypeEqual(values.DataType(), decimalType) {
		return keys, nil, nil, invalid
	}
	return keys, count, values, nil
}
