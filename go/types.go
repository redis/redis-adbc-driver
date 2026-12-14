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
	"encoding/json"
	"fmt"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
)

// Kind is the logical type of a column or value. It is 16 bits so that it
// shares a word with ColType's string flags and length (see ColType).
type Kind int16

const (
	KindNull Kind = iota
	KindBool
	KindInt16
	KindInt32
	KindInt64
	KindFloat32
	KindFloat64
	KindDecimal
	KindString
	KindBinary
	KindDate
	KindTime
	KindTimestamp
	KindInterval
	// KindTimeTZ is TIME WITH TIME ZONE: a time of day and a UTC offset
	// (timetz.go).
	KindTimeTZ
	// KindRecord is a row value, (a, b) or ROW(…): Postgres's anonymous
	// record type (see record.go), or a stored named Arrow struct
	// (stored_struct.go).
	KindRecord
	KindArray
	KindMap
	KindUnion
	KindJSON
	KindJSONB
)

var kindNames = map[Kind]string{
	KindNull:      "null",
	KindBool:      "bool",
	KindInt16:     "int16",
	KindInt32:     "int32",
	KindInt64:     "int64",
	KindFloat32:   "float32",
	KindFloat64:   "float64",
	KindDecimal:   "decimal",
	KindString:    "string",
	KindBinary:    "binary",
	KindDate:      "date",
	KindTime:      "time",
	KindTimestamp: "timestamp",
	KindInterval:  "interval",
	KindTimeTZ:    "timetz",
	KindRecord:    "record",
	KindArray:     "array",
	KindMap:       "map",
	KindUnion:     "union",
	KindJSON:      "json",
	KindJSONB:     "jsonb",
}

func (k Kind) String() string { return kindNames[k] }

func (k Kind) isInteger() bool { return k == KindInt16 || k == KindInt32 || k == KindInt64 }
func (k Kind) isFloat() bool   { return k == KindFloat32 || k == KindFloat64 }
func (k Kind) isNumeric() bool { return k.isInteger() || k.isFloat() || k == KindDecimal }

// indexedAsNumeric reports whether values of this kind are stored as numbers
// in the row HASH and therefore indexed as NUMERIC SORTABLE fields.
func (k Kind) indexedAsNumeric() bool {
	switch k {
	case KindBool, KindInt16, KindInt32, KindInt64, KindFloat32, KindFloat64,
		KindDecimal, KindDate, KindTime, KindTimestamp:
		return true
	}
	return false
}

// ColType is the logical type of a column; it is persisted in the table
// metadata and maps 1:1 onto an Arrow type.
//
// The field order is layout only: Kind, Fixed, Text and Length share one
// word, which makes ColType 80 bytes and Value 144 (#679). A Go map stores a
// value larger than 128 bytes out of line, one allocation per entry, so a
// decoded row map of a few columns holds just those entries; at 128 bytes or
// less every row map would hold eight inline slots (TestValueLayout).
type ColType struct {
	Kind Kind
	// Strings: Fixed marks the blank-padded CHAR types and Length is the
	// declared length of VARCHAR(n) / CHAR(n), 0 without one (see
	// lengths.go).
	Fixed bool
	// Text distinguishes a declared PostgreSQL TEXT from VARCHAR in catalogs.
	Text   bool
	Length int32
	Unit   arrow.TimeUnit // time, time with time zone and timestamp
	// Precision is a decimal's digits, and a time's or timestamp's declared
	// fractional-second digits when they are fewer than its unit's (1 or 2
	// with milliseconds, 4 or 5 with microseconds, 7 or 8 with
	// nanoseconds), 0 otherwise (see fracType).
	Precision int32
	Scale     int32  // decimal
	TZ        string // timestamp: "" (naive) or "UTC"
	Alias     string
	Collation string
	// Rec holds a record's field types (recordOf); nil for a record whose
	// fields aren't known (CAST(x AS RECORD), NULL::record).
	Rec *recordType
}

type colTypeJSON struct {
	Codes     []arrow.UnionTypeCode `json:"codes,omitempty"`
	Fields    []structField         `json:"fields,omitempty"`
	Element   *ColType              `json:"element,omitempty"`
	Kind      string                `json:"kind"`
	Unit      string                `json:"unit,omitempty"`
	TZ        string                `json:"tz,omitempty"`
	Precision int32                 `json:"precision,omitempty"`
	Scale     int32                 `json:"scale,omitempty"`
	Length    int32                 `json:"length,omitempty"`
	Fixed     bool                  `json:"fixed,omitempty"`
	Text      bool                  `json:"text,omitempty"`
	Alias     string                `json:"alias,omitempty"`
	Collation string                `json:"collation,omitempty"`
}

var unitNames = map[arrow.TimeUnit]string{
	arrow.Second:      "s",
	arrow.Millisecond: "ms",
	arrow.Microsecond: "us",
	arrow.Nanosecond:  "ns",
}

func (t ColType) MarshalJSON() ([]byte, error) {
	j := colTypeJSON{Kind: t.Kind.String()}
	if t.namedRecord() || t.taggedNested() {
		j.Codes = t.Rec.codes
		j.Fields = t.Rec.named
	}
	if t.Kind == KindArray {
		el := t.element()
		j.Element = &el
	}
	j.Alias = t.Alias
	j.Collation = t.Collation
	if t.isTimeOfDay() || t.Kind == KindTimestamp {
		j.Unit = unitNames[t.Unit]
		j.TZ = t.TZ
		j.Precision = t.Precision // set only for a p below the unit's digits
	}
	if t.Kind == KindDecimal {
		j.Precision = t.Precision
		j.Scale = t.Scale
	}
	if t.Kind == KindString {
		j.Length = t.Length
		j.Fixed = t.Fixed
		j.Text = t.Text
	}
	return json.Marshal(j)
}

func (t *ColType) UnmarshalJSON(data []byte) error {
	if err := checkNestedMetadataJSON(data); err != nil {
		return err
	}
	var j colTypeJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	found := false
	for k, name := range kindNames {
		if name == j.Kind {
			t.Kind = k
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("unknown column kind %q", j.Kind)
	}
	for u, name := range unitNames {
		if name == j.Unit {
			t.Unit = u
		}
	}
	t.TZ = j.TZ
	t.Alias = j.Alias
	t.Collation = j.Collation
	t.Precision = j.Precision
	t.Scale = j.Scale
	t.Length = j.Length
	t.Fixed = j.Fixed
	t.Text = j.Text
	t.Rec = nil
	if t.Kind.isJSON() && (j.Unit != "" || j.TZ != "" || j.Precision != 0 || j.Scale != 0 || j.Length != 0 || j.Fixed || j.Text || j.Alias != "" || j.Collation != "" || j.Element != nil || j.Fields != nil || j.Codes != nil) {
		return fmt.Errorf("invalid logical JSON type metadata")
	}
	if t.Kind == KindArray {
		if j.Element == nil || j.Element.Kind == KindRecord && !j.Element.namedRecord() {
			return fmt.Errorf("invalid array element type")
		}
		t.Rec = arrayOf(*j.Element).Rec
	}
	if t.taggedNested() {
		if j.Element != nil || j.Alias != "" || j.Collation != "" || j.Unit != "" || j.TZ != "" || j.Precision != 0 || j.Scale != 0 || j.Length != 0 || j.Fixed || j.Text {
			return fmt.Errorf("invalid Map/Union metadata qualifiers")
		}
		nested, err := nestedType(t.Kind, j.Fields, j.Codes)
		if err != nil {
			return err
		}
		t.Rec = nested.Rec
	}
	if t.Kind == KindRecord && len(j.Fields) > 0 {
		named, err := namedRecordOf(j.Fields)
		if err != nil {
			return err
		}
		t.Rec = named.Rec
	}
	if t.isTimeOfDay() || t.Kind == KindTimestamp {
		// Without a precision (metadata written before it was kept), the
		// unit's digits.
		*t = fracType(t.Kind, t.fracDigits(), t.TZ)
	}
	return nil
}

var (
	typeNull     = ColType{Kind: KindNull}
	typeBool     = ColType{Kind: KindBool}
	typeInt16    = ColType{Kind: KindInt16}
	typeInt32    = ColType{Kind: KindInt32}
	typeInt64    = ColType{Kind: KindInt64}
	typeFloat32  = ColType{Kind: KindFloat32}
	typeFloat64  = ColType{Kind: KindFloat64}
	typeString   = ColType{Kind: KindString}
	typeBinary   = ColType{Kind: KindBinary}
	typeDate     = ColType{Kind: KindDate}
	typeInterval = ColType{Kind: KindInterval}
	typeRecord   = ColType{Kind: KindRecord}
)

func timeType(unit arrow.TimeUnit) ColType { return ColType{Kind: KindTime, Unit: unit} }

// isTimeOfDay reports whether t is a time of day: TIME or TIME WITH TIME
// ZONE.
func (t ColType) isTimeOfDay() bool { return t.Kind == KindTime || t.Kind == KindTimeTZ }

func timestampType(unit arrow.TimeUnit, tz string) ColType {
	return ColType{Kind: KindTimestamp, Unit: unit, TZ: tz}
}

func decimalType(precision, scale int32) ColType {
	return ColType{Kind: KindDecimal, Precision: precision, Scale: scale}
}

// fracType is TIME(p) (k = KindTime), TIME(p) WITH TIME ZONE (KindTimeTZ)
// or TIMESTAMP(p) with time zone tz (KindTimestamp): the Arrow unit that
// holds p digits, and p itself when the unit has more. So TIMESTAMP(3) is
// timestampType(arrow.Millisecond, "") and TIMESTAMP(2) is that with
// Precision 2, whose values are milliseconds rounded to 2 digits. A p above
// 9 is 9, and above 6 for a time with time zone, which holds microseconds as
// in Postgres.
func fracType(k Kind, p int, tz string) ColType {
	if k == KindTimeTZ {
		p, tz = min(p, maxTimeTZDigits), ""
	}
	t := ColType{Kind: k, Unit: unitForPrecision(p), TZ: tz}
	if p > 0 && p < precisionForUnit(t.Unit) {
		t.Precision = int32(p)
	}
	return t
}

// fracDigits is the number of fractional-second digits a time or timestamp
// type holds: its declared precision, or its unit's.
func (t ColType) fracDigits() int {
	d := precisionForUnit(t.Unit)
	if t.Precision > 0 && int(t.Precision) < d {
		return int(t.Precision)
	}
	return d
}

// withFracDigits is the time or timestamp type t with p fractional digits.
func (t ColType) withFracDigits(p int) ColType { return fracType(t.Kind, p, t.TZ) }

// finerTime is time or timestamp type a with the fractional digits of a
// or b, whichever has more, so that it holds the values of both.
func finerTime(a, b ColType) ColType {
	return a.withFracDigits(max(a.fracDigits(), b.fracDigits()))
}

// unitForPrecision maps SQL fractional-second precision onto an Arrow unit.
func unitForPrecision(p int) arrow.TimeUnit {
	switch {
	case p <= 0:
		return arrow.Second
	case p <= 3:
		return arrow.Millisecond
	case p <= 6:
		return arrow.Microsecond
	default:
		return arrow.Nanosecond
	}
}

func precisionForUnit(u arrow.TimeUnit) int {
	switch u {
	case arrow.Second:
		return 0
	case arrow.Millisecond:
		return 3
	case arrow.Microsecond:
		return 6
	default:
		return 9
	}
}

// ArrowType returns the Arrow type used to represent this column.
func (t ColType) ArrowType() arrow.DataType {
	switch t.Kind {
	case KindBool:
		return arrow.FixedWidthTypes.Boolean
	case KindInt16:
		return arrow.PrimitiveTypes.Int16
	case KindInt32:
		return arrow.PrimitiveTypes.Int32
	case KindInt64:
		return arrow.PrimitiveTypes.Int64
	case KindFloat32:
		return arrow.PrimitiveTypes.Float32
	case KindFloat64:
		return arrow.PrimitiveTypes.Float64
	case KindDecimal:
		if t.Precision == 0 {
			return &arrow.Decimal256Type{Precision: 76, Scale: 16}
		}
		if t.Precision <= 38 {
			return &arrow.Decimal128Type{Precision: t.Precision, Scale: t.Scale}
		}
		return &arrow.Decimal256Type{Precision: t.Precision, Scale: t.Scale}
	case KindString, KindJSON, KindJSONB:
		return arrow.BinaryTypes.String
	case KindBinary:
		return arrow.BinaryTypes.Binary
	case KindDate:
		return arrow.FixedWidthTypes.Date32
	case KindTime:
		if t.Unit == arrow.Second || t.Unit == arrow.Millisecond {
			return &arrow.Time32Type{Unit: t.Unit}
		}
		return &arrow.Time64Type{Unit: t.Unit}
	case KindTimestamp:
		return &arrow.TimestampType{Unit: t.Unit, TimeZone: t.TZ}
	case KindInterval:
		return arrow.FixedWidthTypes.MonthDayNanoInterval
	case KindTimeTZ:
		// Arrow has no time with time zone: its text, as Postgres writes it
		// (see arrowField).
		return arrow.BinaryTypes.String
	case KindMap, KindUnion:
		return t.nestedArrowType()
	case KindRecord:
		return t.Rec.arrowType()
	case KindArray:
		return arrow.ListOfField(arrowField("item", t.element(), true))
	default:
		return arrow.Null
	}
}

// SQLName returns the SQL type name reported through GetObjects.
func (t ColType) SQLName() string {
	if t.Alias == "void" {
		return "VOID"
	}
	if t.Alias == "uuid" {
		return "UUID"
	}
	switch t.Kind {
	case KindJSON:
		return "JSON"
	case KindJSONB:
		return "JSONB"
	case KindBool:
		return "BOOLEAN"
	case KindInt16:
		return "SMALLINT"
	case KindInt32:
		return "INTEGER"
	case KindInt64:
		return "BIGINT"
	case KindFloat32:
		return "REAL"
	case KindFloat64:
		return "DOUBLE PRECISION"
	case KindDecimal:
		if t.Precision == 0 {
			return "NUMERIC"
		}
		return fmt.Sprintf("NUMERIC(%d,%d)", t.Precision, t.Scale)
	case KindString:
		switch {
		case t.Fixed && t.Length > 0:
			return fmt.Sprintf("CHAR(%d)", t.Length)
		case t.Fixed:
			return "BPCHAR"
		case t.Length > 0:
			return fmt.Sprintf("VARCHAR(%d)", t.Length)
		}
		return "VARCHAR"
	case KindBinary:
		return "VARBINARY"
	case KindDate:
		return "DATE"
	case KindTime:
		return fmt.Sprintf("TIME(%d)", t.fracDigits())
	case KindTimeTZ:
		return fmt.Sprintf("TIME(%d) WITH TIME ZONE", t.fracDigits())
	case KindTimestamp:
		if t.TZ != "" {
			return fmt.Sprintf("TIMESTAMP(%d) WITH TIME ZONE", t.fracDigits())
		}
		return fmt.Sprintf("TIMESTAMP(%d)", t.fracDigits())
	case KindInterval:
		return "INTERVAL"
	case KindMap:
		return "MAP"
	case KindUnion:
		return "UNION"
	case KindRecord:
		return "RECORD"
	case KindArray:
		return t.element().SQLName() + "[]"
	default:
		return "NULL"
	}
}

// colTypeFromArrow maps an Arrow type (from bulk ingest) onto a column type.
func colTypeFromArrow(dt arrow.DataType) (ColType, error) {
	if err := checkArrowTypeDepth(dt, 0); err != nil {
		return ColType{}, err
	}
	switch t := dt.(type) {
	case *arrow.MapType:
		return mapFromArrow(t)
	case *arrow.DenseUnionType:
		return unionFromArrow(t)
	case *arrow.SparseUnionType:
		return unionFromArrow(t)
	case *arrow.ListType, *arrow.LargeListType, *arrow.FixedSizeListType, *arrow.ListViewType, *arrow.LargeListViewType:
		field := dt.(interface{ ElemField() arrow.Field }).ElemField()
		el, err := colTypeFromField(field)
		if err != nil {
			return ColType{}, err
		}
		return arrayOf(el), nil
	case *arrow.RunEndEncodedType:
		if !t.ValidRunEndsType(t.RunEnds()) {
			return ColType{}, fmt.Errorf("unsupported run-end index type %s", t.RunEnds())
		}
		return colTypeFromArrow(t.Encoded())
	case *arrow.StructType:
		return structFromArrow(t)
	case *arrow.DictionaryType:
		return colTypeFromArrow(t.ValueType)
	case *arrow.BooleanType:
		return typeBool, nil
	case *arrow.Int8Type, *arrow.Int16Type, *arrow.Uint8Type:
		return typeInt16, nil
	case *arrow.Int32Type, *arrow.Uint16Type:
		return typeInt32, nil
	case *arrow.Int64Type, *arrow.Uint32Type:
		return typeInt64, nil
	case *arrow.Uint64Type:
		// SQL has no unsigned integer type. NUMERIC(20,0) holds the entire
		// domain exactly and uses the established decimal arithmetic/HASH path.
		return decimalType(20, 0), nil
	case *arrow.Float16Type, *arrow.Float32Type:
		return typeFloat32, nil
	case *arrow.Float64Type:
		return typeFloat64, nil
	case *arrow.Decimal32Type:
		return decimalType(t.Precision, t.Scale), nil
	case *arrow.Decimal64Type:
		return decimalType(t.Precision, t.Scale), nil
	case *arrow.Decimal128Type:
		return decimalType(t.Precision, t.Scale), nil
	case *arrow.Decimal256Type:
		return decimalType(t.Precision, t.Scale), nil
	case *arrow.StringType, *arrow.LargeStringType, *arrow.StringViewType:
		return typeString, nil
	case *arrow.BinaryType, *arrow.LargeBinaryType, *arrow.BinaryViewType, *arrow.FixedSizeBinaryType:
		return typeBinary, nil
	case *arrow.Date32Type, *arrow.Date64Type:
		return typeDate, nil
	case *arrow.Time32Type:
		if t.Unit != arrow.Second && t.Unit != arrow.Millisecond {
			return ColType{}, fmt.Errorf("invalid Arrow Time32 unit")
		}
		return timeType(t.Unit), nil
	case *arrow.Time64Type:
		if t.Unit != arrow.Microsecond && t.Unit != arrow.Nanosecond {
			return ColType{}, fmt.Errorf("invalid Arrow Time64 unit")
		}
		return timeType(t.Unit), nil
	case *arrow.TimestampType:
		if t.Unit < arrow.Second || t.Unit > arrow.Nanosecond {
			return ColType{}, fmt.Errorf("invalid Arrow timestamp unit")
		}
		if t.TimeZone == "Local" {
			return ColType{}, fmt.Errorf("Arrow timestamp zone must be explicit")
		}
		if _, err := t.GetZone(); err != nil {
			return ColType{}, fmt.Errorf("invalid Arrow timestamp zone: %w", err)
		}
		tz := ""
		if t.TimeZone != "" {
			// Instants are stored normalized to UTC.
			tz = "UTC"
		}
		return timestampType(t.Unit, tz), nil
	case *arrow.MonthDayNanoIntervalType, *arrow.MonthIntervalType, *arrow.DayTimeIntervalType, *arrow.DurationType:
		return typeInterval, nil
	case *arrow.NullType:
		return typeString, nil
	}
	return ColType{}, fmt.Errorf("unsupported Arrow type %s", dt)
}

// sqlTypeSpec is a parsed SQL type name, e.g. NUMERIC(10, 2).
type sqlTypeSpec struct {
	Array  bool
	Name   string // upper-cased, multi-word names joined by a single space
	Params []int
	WithTZ bool
}

func colTypeFromSQL(spec sqlTypeSpec) (ColType, error) {
	if spec.Array {
		spec.Array = false
		t, err := colTypeFromSQL(spec)
		return arrayOf(t), err
	}
	param := func(i, def int) int {
		if i < len(spec.Params) {
			return spec.Params[i]
		}
		return def
	}
	switch spec.Name {
	case "BOOLEAN", "BOOL":
		return typeBool, nil
	case "SMALLINT", "INT2", "TINYINT":
		return typeInt16, nil
	case "INTEGER", "INT", "INT4", "MEDIUMINT":
		return typeInt32, nil
	case "BIGINT", "INT8", "LONG":
		return typeInt64, nil
	case "REAL", "FLOAT4":
		return typeFloat32, nil
	case "DOUBLE PRECISION", "DOUBLE", "FLOAT8":
		return typeFloat64, nil
	case "FLOAT":
		if len(spec.Params) > 0 && spec.Params[0] <= 24 {
			return typeFloat32, nil
		}
		return typeFloat64, nil
	case "NUMERIC", "DECIMAL", "DEC":
		p := param(0, 38)
		s := param(1, 0)
		if len(spec.Params) == 0 {
			s = 9
		}
		if p < 1 || p > 76 {
			return ColType{}, stateErr(stateInvalidParameter, "invalid NUMERIC precision %d", p)
		}
		return decimalType(int32(p), int32(s)), nil
	case "VARCHAR", "CHARACTER VARYING", "NVARCHAR":
		return stringTypeFromSQL(spec, false)
	case "CHAR", "CHARACTER", "NCHAR", "BPCHAR":
		return stringTypeFromSQL(spec, true)
	case "TEXT":
		return ColType{Kind: KindString, Text: true}, nil
	case "STRING", "CLOB":
		return typeString, nil
	case "JSON", "JSONB":
		if len(spec.Params) > 0 || spec.WithTZ {
			return ColType{}, stateErr(stateSyntax, "type modifiers are not allowed for %s", spec.Name)
		}
		if spec.Name == "JSONB" {
			return typeJSONB, nil
		}
		return typeJSON, nil
	case "UUID":
		return typeUUID, nil
	case "REGCLASS", "REGTYPE", "REGPROC", "REGNAMESPACE":
		return ColType{Kind: KindString, Alias: strings.ToLower(spec.Name)}, nil
	case "OID":
		return ColType{Kind: KindInt64, Alias: "oid"}, nil
	case "VARBINARY", "BLOB", "BYTEA", "BINARY", "BYTES", "BINARY VARYING":
		return typeBinary, nil
	case "DATE":
		return typeDate, nil
	case "TIME", "TIMESTAMP", "DATETIME", "TIMESTAMPTZ", "TIMETZ":
		return timeTypeFromSQL(spec, param(0, 6))
	case "INTERVAL":
		return typeInterval, nil
	case "RECORD":
		return typeRecord, nil
	}
	return ColType{}, fmt.Errorf("unsupported SQL type %s", strings.ToUpper(spec.Name))
}

// timeTypeFromSQL returns the type of TIME(p) and TIMESTAMP(p) [WITH TIME
// ZONE] and their synonyms, with p fractional digits (fracType). As in
// Postgres a negative p is an error; a p above 9 is 9 (Postgres reduces a
// p above 6 to 6, with a warning), and for TIME WITH TIME ZONE (TIMETZ) a p
// above 6 is 6, as in Postgres.
func timeTypeFromSQL(spec sqlTypeSpec, p int) (ColType, error) {
	k, tz := KindTimestamp, ""
	withTZ := spec.WithTZ || spec.Name == "TIMESTAMPTZ" || spec.Name == "TIMETZ"
	switch {
	case spec.Name == "TIMETZ" || spec.Name == "TIME" && withTZ:
		k = KindTimeTZ
	case spec.Name == "TIME":
		k = KindTime
	case withTZ:
		tz = "UTC"
	}
	switch {
	case len(spec.Params) > 1:
		return ColType{}, stateErr(stateInvalidParameter, "invalid type modifier for type %s", strings.ToLower(spec.Name))
	case p < 0:
		name := "TIMESTAMP"
		if k != KindTimestamp {
			name = "TIME"
		}
		suffix := ""
		if withTZ {
			suffix = " WITH TIME ZONE"
		}
		return ColType{}, stateErr(stateInvalidParameter, "%s(%d)%s precision must not be negative", name, p, suffix)
	}
	return fracType(k, p, tz), nil
}

// Bound recursive schema work independently of the number of rows/buffers.
func checkArrowTypeDepth(dt arrow.DataType, depth int) error {
	if depth > 16 {
		return fmt.Errorf("Arrow type nesting exceeds 16 levels")
	}
	if dec, ok := dt.(arrow.DecimalType); ok {
		maxPrecision := map[arrow.Type]int32{arrow.DECIMAL32: 9, arrow.DECIMAL64: 18, arrow.DECIMAL128: 38, arrow.DECIMAL256: 76}[dt.ID()]
		if dec.GetPrecision() < 1 || dec.GetPrecision() > maxPrecision {
			return fmt.Errorf("invalid Arrow decimal precision %d for %s", dec.GetPrecision(), dt)
		}
		if dec.GetScale() > maxNumericScale || int64(dec.GetPrecision())-int64(dec.GetScale()) > maxNumericIntDigits {
			return fmt.Errorf("Arrow decimal scale is outside the SQL numeric range")
		}
	}
	if dict, ok := dt.(*arrow.DictionaryType); ok {
		return checkArrowTypeDepth(dict.ValueType, depth+1)
	}
	if nested, ok := dt.(arrow.NestedType); ok {
		for _, f := range nested.Fields() {
			if err := checkArrowTypeDepth(f.Type, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
