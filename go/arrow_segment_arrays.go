// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"math"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// Bare columns with identical SQL metadata need no scalar Value conversion.
// Keep the generic path for byte budgets, literals or output coercions.
func (r *streamReader) appendSegmentArrays(record arrow.RecordBatch) (bool, error) {
	if r.batchBytes != 0 || r.skip != 0 || r.left != -1 || r.arrow.rows != 0 {
		return false, nil
	}
	covered := make([]bool, len(r.cols))
	for i, c := range r.it.projection.columns {
		for _, out := range c.outputs {
			if c.column.Type != r.cols[out].Type || !segmentArrayConversion(record.Column(i).DataType(), r.schema.Field(out).Type) {
				return false, nil
			}
			covered[out] = true
		}
	}
	for _, ok := range covered {
		if !ok {
			return false, nil
		}
	}
	columns := make([]arrow.Array, len(r.cols))
	defer func() {
		for _, a := range columns {
			if a != nil {
				a.Release()
			}
		}
	}()
	for i, c := range r.it.projection.columns {
		if err := cancelled(r.ctx); err != nil {
			return true, err
		}
		if len(c.outputs) == 0 {
			continue
		}
		a, err := segmentOutputArray(r.mem, record.Column(i), r.schema.Field(c.outputs[0]).Type)
		if err != nil {
			return true, err
		}
		for _, out := range c.outputs {
			a.Retain()
			columns[out] = a
		}
		a.Release()
	}
	output := array.NewRecordBatch(r.schema, columns, record.NumRows())
	defer output.Release()
	for start := int64(0); start < output.NumRows(); start += int64(r.batchRows) {
		if err := cancelled(r.ctx); err != nil {
			return true, err
		}
		r.arrow.ready = append(r.arrow.ready, output.NewSlice(start, min(start+int64(r.batchRows), output.NumRows())))
	}
	return true, nil
}

func segmentArrayConversion(source, target arrow.DataType) bool {
	if arrow.TypeEqual(source, target) {
		return true
	}
	if source.ID() == arrow.INT64 {
		return target.ID() == arrow.INT16 || target.ID() == arrow.INT32 || target.ID() == arrow.DATE32
	}
	d, ok := source.(*arrow.DictionaryType)
	return ok && d.IndexType.ID() == arrow.INT32 && d.ValueType.ID() == arrow.STRING && target.ID() == arrow.STRING
}

// Returned arrays own their buffers. Native int64/timestamp/decimal columns
// retain the decoded IPC buffers; narrowing and dictionary expansion allocate
// only their final output arrays, once per column and bounded native page.
func segmentOutputArray(mem memory.Allocator, source arrow.Array, target arrow.DataType) (arrow.Array, error) {
	if arrow.TypeEqual(source.DataType(), target) {
		source.Retain()
		return source, nil
	}
	builder := array.NewBuilder(mem, target)
	defer builder.Release()
	builder.Reserve(source.Len())
	if dict, ok := source.(*array.Dictionary); ok {
		strings, ok := dict.Dictionary().(*array.String)
		text, outOK := builder.(*array.StringBuilder)
		if !ok || !outOK {
			return nil, errorf(adbc.StatusInvalidData, "invalid segment string array")
		}
		for row := 0; row < dict.Len(); row++ {
			if dict.IsNull(row) {
				text.AppendNull()
				continue
			}
			index := dict.GetValueIndex(row)
			if index < 0 || index >= strings.Len() {
				return nil, errorf(adbc.StatusInvalidData, "segment dictionary index out of bounds")
			}
			if strings.IsNull(index) {
				text.AppendNull()
			} else {
				text.Append(strings.Value(index))
			}
		}
		return builder.NewArray(), nil
	}
	ints, ok := source.(*array.Int64)
	if !ok {
		return nil, errorf(adbc.StatusInvalidData, "invalid segment numeric array")
	}
	for row := 0; row < ints.Len(); row++ {
		if ints.IsNull(row) {
			builder.AppendNull()
			continue
		}
		n := ints.Value(row)
		switch b := builder.(type) {
		case *array.Int16Builder:
			if n < math.MinInt16 || n > math.MaxInt16 {
				return nil, errorf(adbc.StatusInvalidData, "segment smallint overflow")
			}
			b.Append(int16(n))
		case *array.Int32Builder:
			if n < math.MinInt32 || n > math.MaxInt32 {
				return nil, errorf(adbc.StatusInvalidData, "segment integer overflow")
			}
			b.Append(int32(n))
		case *array.Date32Builder:
			if n < math.MinInt32 || n > math.MaxInt32 {
				return nil, errorf(adbc.StatusInvalidData, "segment date overflow")
			}
			b.Append(arrow.Date32(n))
		default:
			return nil, errorf(adbc.StatusInvalidData, "unsupported segment output array")
		}
	}
	return builder.NewArray(), nil
}
