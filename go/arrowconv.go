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
	"fmt"
	"math/big"
	"os"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// valueAt extracts row i of an Arrow array as a Value.
func valueAt(arr arrow.Array, i int) (Value, error) {
	if ext, ok := arr.(array.ExtensionArray); ok && ext.ExtensionType().ExtensionName() == "arrow.json" {
		v, err := valueAt(ext.Storage(), i)
		if err != nil {
			return Value{}, err
		}
		return coerceJSON(v, typeJSON)
	}
	if encoded, ok := arr.(*array.RunEndEncoded); ok {
		return valueAt(encoded.Values(), encoded.GetPhysicalIndex(i))
	}
	if dict, ok := arr.(*array.Dictionary); ok {
		if dict.IsNull(i) {
			ct, err := colTypeFromArrow(dict.DataType())
			if err != nil {
				return Value{}, err
			}
			return nullValue(ct), nil
		}
		return valueAt(dict.Dictionary(), dict.GetValueIndex(i))
	}
	if arr.DataType().ID() == arrow.NULL {
		return nullValue(typeNull), nil
	}
	ct, err := colTypeFromArrow(arr.DataType())
	if err != nil {
		return Value{}, err
	}
	if arr.IsNull(i) {
		return nullValue(ct), nil
	}
	switch a := arr.(type) {
	case *array.Map:
		return mapValueAt(a, i, ct)
	case *array.DenseUnion:
		return unionValueAt(a, i, int(a.ValueOffset(i)), ct)
	case *array.SparseUnion:
		return unionValueAt(a, i, i, ct)
	case *array.Struct:
		values := make([]Value, a.NumField())
		for j := range values {
			v, err := valueAt(a.Field(j), i)
			if err != nil {
				return Value{}, err
			}
			values[j] = v
		}
		return coerceRecord(Value{T: ct, rec: &values}, ct, utcZone)
	case interface {
		ListValues() arrow.Array
		ValueOffsets(int) (int64, int64)
	}:
		start, end := a.ValueOffsets(i)
		child := a.ListValues()
		if start < 0 || end < start || end > int64(child.Len()) {
			return Value{}, fmt.Errorf("invalid Arrow list offsets [%d,%d) for child length %d", start, end, child.Len())
		}
		values := make([]Value, 0, end-start)
		for j := start; j < end; j++ {
			v, err := valueAt(child, int(j))
			if err != nil {
				return Value{}, err
			}
			values = append(values, v)
		}
		return arrayValue(values, ct.element()), nil
	case *array.Boolean:
		return boolValue(a.Value(i)), nil
	case *array.Int8:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Int16:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Int32:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Int64:
		return intValue(ct, a.Value(i)), nil
	case *array.Uint8:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Uint16:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Uint32:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Uint64:
		return decimalValue(new(big.Int).SetUint64(a.Value(i)), ct.Precision, ct.Scale), nil
	case *array.Float16:
		return floatValue(ct, float64(a.Value(i).Float32())), nil
	case *array.Float32:
		return floatValue(ct, float64(a.Value(i))), nil
	case *array.Float64:
		return floatValue(ct, a.Value(i)), nil
	case *array.Decimal32:
		return decimalValue(big.NewInt(int64(a.Value(i))), ct.Precision, ct.Scale), nil
	case *array.Decimal64:
		return decimalValue(big.NewInt(int64(a.Value(i))), ct.Precision, ct.Scale), nil
	case *array.Decimal128:
		return decimalValue(a.Value(i).BigInt(), ct.Precision, ct.Scale), nil
	case *array.Decimal256:
		return decimalValue(a.Value(i).BigInt(), ct.Precision, ct.Scale), nil
	// Value(i) of a string array points into the Arrow buffer, which the
	// caller may free once the batch is released (bound parameters are read
	// before the statement runs, and stream batches are released as the
	// next one is read). Copy, as the binary cases do via string([]byte).
	case *array.String:
		return stringValue(strings.Clone(a.Value(i))), nil
	case *array.LargeString:
		return stringValue(strings.Clone(a.Value(i))), nil
	case *array.StringView:
		return stringValue(strings.Clone(a.Value(i))), nil
	case *array.Binary:
		return binaryValue(string(a.Value(i))), nil
	case *array.LargeBinary:
		return binaryValue(string(a.Value(i))), nil
	case *array.BinaryView:
		return binaryValue(string(a.Value(i))), nil
	case *array.FixedSizeBinary:
		return binaryValue(string(a.Value(i))), nil
	case *array.Date32:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.Date64:
		return dateValue(floorDiv(int64(a.Value(i)), 86_400_000))
	case *array.Time32:
		return arrowTimeValue(ct, int64(a.Value(i)))
	case *array.Time64:
		return arrowTimeValue(ct, int64(a.Value(i)))
	case *array.Timestamp:
		return intValue(ct, int64(a.Value(i))), nil
	case *array.MonthDayNanoInterval:
		v := a.Value(i)
		return intervalValue(int64(v.Months), int64(v.Days), v.Nanoseconds)
	case *array.MonthInterval:
		return intervalValue(int64(a.Value(i)), 0, 0)
	case *array.DayTimeInterval:
		v := a.Value(i)
		return intervalValue(0, int64(v.Days), int64(v.Milliseconds)*1_000_000)
	case *array.Duration:
		unit := a.DataType().(*arrow.DurationType).Unit
		ns, err := convertUnit(int64(a.Value(i)), unit, arrow.Nanosecond)
		if err != nil {
			return Value{}, stateErr(stateDatetimeRange, "interval out of range")
		}
		return intervalValue(0, 0, ns)
	}
	return Value{}, fmt.Errorf("unsupported Arrow type %s", arr.DataType())
}

func arrowTimeValue(t ColType, ticks int64) (Value, error) {
	if ticks < 0 || ticks > 86400*unitsPerSecond[t.Unit] {
		return Value{}, stateErr(stateDatetimeRange, "Arrow time is outside the SQL time-of-day range")
	}
	return intValue(t, ticks), nil
}

// appendValue appends a value (already coerced to t) to a builder created
// for t.ArrowType(). A decimal is written at the builder's own scale
// (arrowDecimal).
func appendValue(b array.Builder, t ColType, v Value) error {
	if v.Null {
		b.AppendNull()
		return nil
	}
	switch bb := b.(type) {
	case *array.NullBuilder:
		bb.AppendNull()
	case *array.BooleanBuilder:
		bb.Append(v.I != 0)
	case *array.Int16Builder:
		bb.Append(int16(v.I))
	case *array.Int32Builder:
		bb.Append(int32(v.I))
	case *array.Int64Builder:
		bb.Append(v.I)
	case *array.Float32Builder:
		bb.Append(float32(v.F))
	case *array.Float64Builder:
		bb.Append(v.F)
	case *array.Decimal128Builder:
		dt := bb.Type().(*arrow.Decimal128Type)
		d, err := arrowDecimal(v, dt, dt.Precision, dt.Scale)
		if err != nil {
			return err
		}
		bb.Append(decimal128.FromBigInt(d))
	case *array.Decimal256Builder:
		dt := bb.Type().(*arrow.Decimal256Type)
		d, err := arrowDecimal(v, dt, dt.Precision, dt.Scale)
		if err != nil {
			return err
		}
		bb.Append(decimal256.FromBigInt(d))
	case *array.StringBuilder:
		if v.T.Kind == KindTimeTZ {
			bb.Append(timeTZText(v)) // its text (see arrowField)
		} else {
			bb.Append(v.S)
		}
	case *array.BinaryBuilder:
		bb.Append([]byte(v.S))
	case *array.Date32Builder:
		bb.Append(arrow.Date32(v.I))
	case *array.Time32Builder:
		bb.Append(arrow.Time32(v.I))
	case *array.Time64Builder:
		bb.Append(arrow.Time64(v.I))
	case *array.TimestampBuilder:
		bb.Append(arrow.Timestamp(v.I))
	case *array.MonthDayNanoIntervalBuilder:
		bb.Append(arrow.MonthDayNanoInterval{Months: v.Months, Days: v.Days, Nanoseconds: v.I})
	case *array.MapBuilder:
		bb.Append(true)
		for i, f := range v.fields() {
			builder := bb.KeyBuilder()
			if i%2 == 1 {
				builder = bb.ItemBuilder()
			}
			if err := appendValue(builder, t.Rec.fields[i%2], f); err != nil {
				return err
			}
		}
	case *array.DenseUnionBuilder:
		id := t.unionChild(v.I)
		if id < 0 || len(v.fields()) != 1 {
			return fmt.Errorf("invalid stored union")
		}
		bb.Append(arrow.UnionTypeCode(v.I))
		return appendValue(bb.Child(id), t.Rec.fields[id], v.fields()[0])
	case *array.StructBuilder:
		return appendRecord(bb, t, v)
	case *array.ListBuilder:
		bb.Append(true)
		for _, v := range v.fields() {
			if err := appendValue(bb.ValueBuilder(), t.element(), v); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported builder %T for %s", b, t.Kind)
	}
	return nil
}

// arrowDecimal returns the coefficient of decimal value v at the precision
// and scale of Arrow type dt. Coerce leaves a value of an unconstrained
// NUMERIC at the scale of its computation. A top-level query column takes
// its type from its values (resolveNumericColumns), but a nested field and
// a live partition's column have the declared decimal256(76,16)
// (ColType.ArrowType). The value is rescaled exactly: one with more
// fractional digits than the scale holds (other than zeros), or more digits
// than the precision, is an error, never rounded or truncated.
func arrowDecimal(v Value, dt arrow.DataType, precision, scale int32) (*big.Int, error) {
	if v.T.Scale == scale && v.T.Precision != 0 && v.T.Precision <= precision {
		return v.D, nil // a NUMERIC(p,s) value, which Coerce checked
	}
	d := v.D
	switch {
	case v.T.Scale < scale:
		d = new(big.Int).Mul(d, arrowPow10(scale-v.T.Scale))
	case v.T.Scale > scale:
		q, r := new(big.Int).QuoRem(d, arrowPow10(v.T.Scale-scale), new(big.Int))
		if r.Sign() != 0 {
			return nil, unfitDecimalError(v, dt, precision, scale)
		}
		d = q
	}
	if d.CmpAbs(arrowPow10(precision)) >= 0 {
		return nil, unfitDecimalError(v, dt, precision, scale)
	}
	return d, nil
}

// arrowPowers[n] is 10^n for the precisions and scales of Arrow decimals
// (at most 76), so that rescaling a column of values doesn't recompute them.
// They are shared: never modify one.
var arrowPowers = func() (p [77]*big.Int) {
	for n := range p {
		p[n] = pow10(int32(n))
	}
	return p
}()

func arrowPow10(n int32) *big.Int {
	if n >= 0 && int(n) < len(arrowPowers) {
		return arrowPowers[n]
	}
	return pow10(n)
}

func unfitDecimalError(v Value, dt arrow.DataType, precision, scale int32) error {
	why := ""
	if fallback := (ColType{Kind: KindDecimal}).ArrowType(); arrow.TypeEqual(dt, fallback) {
		why = fmt.Sprintf(" (the type of an unconstrained NUMERIC in nested fields and live partitions: at most %d integer and %d fractional digits)",
			precision-scale, scale)
	}
	return stateErr(stateNumericRange, "numeric value %s does not fit Arrow %s without rounding%s; CAST it to a NUMERIC(p,s) that holds it",
		formatDecimal(v.D, v.T.Scale), dt, why)
}

// resultColumn describes one column of a result set.
type resultColumn struct {
	Name string
	Type ColType
}

func resultSchema(cols []resultColumn) *arrow.Schema {
	fields := make([]arrow.Field, len(cols))
	for i, c := range cols {
		fields[i] = arrowField(c.Name, c.Type, true)
	}
	return arrow.NewSchema(fields, nil)
}

const arrowExactDecimalResultOption = "REDIS_ARROW_EXACT_DECIMAL_RESULT"

// A fixed plain NUMERIC of the same declared type needs no rescale. Check
// the coefficient against the same precision bound as Coerce before lending
// it to appendValue, which writes its own fixed-width Arrow coefficient.
// Valid coefficients at precisions 38 and 76 fit signed Decimal128 and
// Decimal256 respectively, the same precision split as ColType.ArrowType.
func exactArrowDecimalResult(v Value, t ColType) bool {
	return !v.Null && v.T == t && t.Kind == KindDecimal && t.Precision > 0 && t.Precision <= 76 &&
		t.Scale >= 0 && t.Scale <= t.Precision && t == decimalType(t.Precision, t.Scale) &&
		v.D != nil && v.D.CmpAbs(arrowPow10(t.Precision)) < 0
}

// buildRecord converts rows of values into an Arrow record batch.
func buildRecord(mem memory.Allocator, cols []resultColumn, rows [][]Value) (arrow.RecordBatch, error) {
	return buildRecordWithReserve(mem, cols, rows, false)
}

func buildRecordWithReserve(mem memory.Allocator, cols []resultColumn, rows [][]Value, reserve bool) (arrow.RecordBatch, error) {
	schema := resultSchema(cols)
	rb := array.NewRecordBuilder(mem, schema)
	defer rb.Release()
	if reserve {
		rb.Reserve(len(rows))
	}
	exactDecimal := os.Getenv(arrowExactDecimalResultOption) == "1"
	for _, row := range rows {
		for j, c := range cols {
			v := row[j]
			if !exactDecimal || !exactArrowDecimalResult(v, c.Type) {
				var err error
				v, err = Coerce(v, c.Type)
				if err != nil {
					return nil, err
				}
			}
			if err := appendValue(rb.Field(j), c.Type, v); err != nil {
				return nil, err
			}
		}
	}
	return rb.NewRecordBatch(), nil
}

const reserveFixedReaderOption = "REDIS_ARROW_RESERVE_FIXED_RESULT"

// Reserve only a small detached, fixed-width result whose exact row count
// is already known. Arrow rounds the capacity to the same power of two it
// would reach by growing the buffers as it appends rows.
func reserveFixedReader(cols []resultColumn, rows int) bool {
	if rows < 128 || rows > 8192 || len(cols) != 2 {
		return false
	}
	key, value := cols[0].Type, cols[1].Type
	if value == typeInt64 {
		key, value = value, key
	}
	return key == typeInt64 && value.Kind == KindDecimal && value.Precision > 0 &&
		value.Precision <= 76 && value.Scale >= 0 && value.Scale <= value.Precision &&
		value == decimalType(value.Precision, value.Scale) && os.Getenv(reserveFixedReaderOption) == "1"
}

// recordsReader builds a RecordReader over rows, chunked into batches.
func recordsReader(mem memory.Allocator, cols []resultColumn, rows [][]Value) (array.RecordReader, error) {
	const batchSize = 65536
	reserve := reserveFixedReader(cols, len(rows))
	var recs []arrow.RecordBatch
	for start := 0; start < len(rows) || (start == 0 && len(rows) == 0); start += batchSize {
		end := min(start+batchSize, len(rows))
		rec, err := buildRecordWithReserve(mem, cols, rows[start:end], reserve)
		if err != nil {
			for _, r := range recs {
				r.Release()
			}
			return nil, err
		}
		recs = append(recs, rec)
		if len(rows) == 0 {
			break
		}
	}
	rdr, err := array.NewRecordReader(resultSchema(cols), recs)
	for _, r := range recs {
		r.Release()
	}
	return rdr, err
}
