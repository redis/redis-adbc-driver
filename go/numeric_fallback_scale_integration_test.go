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
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// The Arrow type of an unconstrained NUMERIC that isn't resolved from the
// returned values: a nested field, or a partition's column.
var fallbackNumeric = &arrow.Decimal256Type{Precision: 76, Scale: 16}

// v = ±2^62. v / 3.0 has scale 1 (PostgreSQL's select_div_scale), and
// 1.0 / 4 and 1.0 / 3 have scale 20.
func (h *sqlHarness) setupFallbackScale() {
	h.t.Helper()
	h.dropTables("it_numscale")
	h.exec("CREATE TABLE it_numscale (id INTEGER, v BIGINT)")
	h.exec("INSERT INTO it_numscale VALUES (1, 4611686018427387904), (2, -4611686018427387904)")
	h.t.Cleanup(func() { h.dropTables("it_numscale") })
}

// exactCell renders row r of arr, decimals at their Arrow scale (ValueStr
// drops trailing zeros), lists as [a,b] and structs as (a,b), so a nested
// decimal written at the wrong scale shows.
func exactCell(arr arrow.Array, r int) string {
	if arr.IsNull(r) {
		return "NULL"
	}
	switch a := arr.(type) {
	case *array.Decimal128:
		return formatDecimal(a.Value(r).BigInt(), a.DataType().(*arrow.Decimal128Type).Scale)
	case *array.Decimal256:
		return formatDecimal(a.Value(r).BigInt(), a.DataType().(*arrow.Decimal256Type).Scale)
	case *array.List:
		start, end := a.ValueOffsets(r)
		var parts []string
		for i := start; i < end; i++ {
			parts = append(parts, exactCell(a.ListValues(), int(i)))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case *array.Struct:
		parts := make([]string, a.NumField())
		for f := range parts {
			parts[f] = exactCell(a.Field(f), r)
		}
		return "(" + strings.Join(parts, ",") + ")"
	}
	return arr.ValueStr(r)
}

// exactRows reads rdr to the end and renders each row with exactCell.
func exactRows(rdr array.RecordReader) ([]string, error) {
	var rows []string
	for rdr.Next() {
		rec := rdr.RecordBatch()
		for r := range int(rec.NumRows()) {
			cells := make([]string, rec.NumCols())
			for c := range cells {
				cells[c] = exactCell(rec.Column(c), r)
			}
			rows = append(rows, strings.Join(cells, "|"))
		}
	}
	return rows, rdr.Err()
}

// exactQuery runs sql with ExecuteQuery and returns its rows (exactRows)
// and schema, or the error of the execution or of reading the stream.
func (h *sqlHarness) exactQuery(sql string) ([]string, *arrow.Schema, error) {
	h.t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, sql); err != nil {
		h.t.Fatal(err)
	}
	rdr, _, err := st.ExecuteQuery(h.ctx)
	if err != nil {
		return nil, nil, err
	}
	defer rdr.Release()
	rows, err := exactRows(rdr)
	return rows, rdr.Schema(), err
}

func (h *sqlHarness) expectExactRows(sql string, want ...string) *arrow.Schema {
	h.t.Helper()
	got, schema, err := h.exactQuery(sql)
	if err != nil {
		h.t.Errorf("%s: %v", sql, err)
		return nil
	}
	if !slices.Equal(got, want) {
		h.t.Errorf("%s\n got: %q\nwant: %q", sql, got, want)
	}
	return schema
}

// expectUnfitNumeric checks that a value that doesn't fit its Arrow decimal
// fails with INVALID_DATA, numeric_value_out_of_range, names the value and
// suggests a CAST, instead of being rounded or written at another scale.
func expectUnfitNumeric(t *testing.T, what string, err error, value string) {
	t.Helper()
	if !isStatus(err, adbc.StatusInvalidData) || sqlState(err) != stateNumericRange ||
		!strings.Contains(err.Error(), value) || !strings.Contains(err.Error(), "CAST") {
		t.Errorf("%s: error %v, want INVALID_DATA, numeric_value_out_of_range (22003), naming %s and suggesting a CAST", what, err, value)
	}
}

// Nested unconstrained NUMERIC values have the declared fallback type
// decimal256(76,16), which ExecuteSchema reports. Each value is rescaled
// exactly to it; one that would lose digits fails instead.
func TestSQLFallbackNumericScaleNested(t *testing.T) {
	h := newSQLHarness(t)
	h.setupFallbackScale()

	// Top-level columns take their type from the values (resolveNumericColumns).
	schema := h.expectExactRows("SELECT v / 3.0 AS x FROM it_numscale ORDER BY id",
		"1537228672809129301.3", "-1537228672809129301.3")
	h.expectType(schema, "v / 3.0", 0, &arrow.Decimal128Type{Precision: 20, Scale: 1})

	for _, c := range []struct {
		sql  string
		want []string
		typ  arrow.DataType
	}{
		{"SELECT id, ARRAY[v / 3.0, 1.0 / 4] AS x FROM it_numscale ORDER BY id", []string{
			"1|[1537228672809129301.3000000000000000,0.2500000000000000]",
			"2|[-1537228672809129301.3000000000000000,0.2500000000000000]",
		}, arrow.ListOf(fallbackNumeric)},
		{"SELECT id, ARRAY[v / 3.0] AS x FROM it_numscale WHERE id = 1", []string{
			"1|[1537228672809129301.3000000000000000]",
		}, arrow.ListOf(fallbackNumeric)},
		{"SELECT id, ROW(v / 3.0) AS x FROM it_numscale ORDER BY id", []string{
			"1|(1537228672809129301.3000000000000000)",
			"2|(-1537228672809129301.3000000000000000)",
		}, arrow.StructOf(arrow.Field{Name: "f1", Type: fallbackNumeric, Nullable: true})},
		{"SELECT id, ROW(v / 3.0, 1.0 / 4) AS x FROM it_numscale WHERE id = 2", []string{
			"2|(-1537228672809129301.3000000000000000,0.2500000000000000)",
		}, arrow.StructOf(arrow.Field{Name: "f1", Type: fallbackNumeric, Nullable: true},
			arrow.Field{Name: "f2", Type: fallbackNumeric, Nullable: true})},
		{"SELECT 1 AS id, array_agg(v / 3.0 ORDER BY id) AS x FROM it_numscale", []string{
			"1|[1537228672809129301.3000000000000000,-1537228672809129301.3000000000000000]",
		}, arrow.ListOf(fallbackNumeric)},
		// A constrained type is the workaround for values with more digits.
		{"SELECT id, ARRAY[CAST(v / 3.0 AS NUMERIC(40,20)), CAST(1.0 / 3 AS NUMERIC(40,20))] AS x FROM it_numscale WHERE id = 1", []string{
			"1|[1537228672809129301.30000000000000000000,0.33333333333333333333]",
		}, arrow.ListOf(&arrow.Decimal256Type{Precision: 40, Scale: 20})},
	} {
		schema := h.expectExactRows(c.sql, c.want...)
		if schema == nil {
			continue
		}
		if !arrow.TypeEqual(schema.Field(1).Type, c.typ) {
			t.Errorf("%s: type %s, want %s", c.sql, schema.Field(1).Type, c.typ)
		}
		h.executeSchemaMatches(c.sql, schema)
	}

	// 1.0 / 3 has 20 fractional digits, and v / 3.0 * v * v * v has 75
	// integer digits (76 with scale 16 exceeds precision 76): neither fits
	// decimal256(76,16) without rounding.
	for _, c := range []struct{ sql, value string }{
		{"SELECT ARRAY[v / 3.0, 1.0 / 3] AS x FROM it_numscale WHERE id = 1", "0.33333333333333333333"},
		{"SELECT ROW(1.0 / 3) AS x FROM it_numscale WHERE id = 1", "0.33333333333333333333"},
		{"SELECT ARRAY[v / 3.0 * v * v * v] AS x FROM it_numscale WHERE id = 1",
			"150770949527755462787838729576215150452780818875465491501323752382978536243.2"},
	} {
		rows, _, err := h.exactQuery(c.sql)
		expectUnfitNumeric(t, c.sql, err, c.value)
		if err == nil {
			t.Logf("%s returned %q", c.sql, rows)
		}
	}
	// The same value is exact as a top-level column.
	h.expectExactRows("SELECT v / 3.0 * v * v * v AS x FROM it_numscale WHERE id = 1",
		"150770949527755462787838729576215150452780818875465491501323752382978536243.2")
}

// readAllPartitions reads every partition with conn and returns the rows
// (exactRows, sorted), or the first error.
func readAllPartitions(ctx context.Context, conn adbc.ConnectionWithContext, schema *arrow.Schema, parts adbc.Partitions) ([]string, error) {
	var rows []string
	for _, id := range parts.PartitionIDs {
		r, err := conn.ReadPartition(ctx, id)
		if err != nil {
			return nil, err
		}
		if !r.Schema().Equal(schema) {
			r.Release()
			return nil, &sqlError{msg: "partition schema " + r.Schema().String() + " != " + schema.String()}
		}
		got, err := exactRows(r)
		r.Release()
		if err != nil {
			return nil, err
		}
		rows = append(rows, got...)
	}
	slices.Sort(rows)
	return rows, nil
}

// Live partitions declare an unconstrained NUMERIC column as
// decimal256(76,16) before any value is read, and read it at that scale
// exactly; a value that doesn't fit fails.
func TestPartitionFallbackNumericScale(t *testing.T) {
	h := newSQLHarness(t)
	h.setupFallbackScale()
	want := []string{
		"1|1537228672809129301.3000000000000000",
		"2|-1537228672809129301.3000000000000000",
	}
	// 1 / 2^62 has 36 fractional digits, too many for decimal256(76,16).
	const unfit = "0.000000000000000000216840434497100887"

	t.Run("live", func(t *testing.T) {
		worker := newSQLHarness(t)
		schema, parts := planPartitions(t, h, "SELECT id, v / 3.0 AS x FROM it_numscale", 2)
		expectTypes(t, schema, arrow.PrimitiveTypes.Int32, fallbackNumeric)
		rows, err := readAllPartitions(h.ctx, worker.conn, schema, parts)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(rows, want) {
			t.Fatalf("got %q, want %q", rows, want)
		}

		schema, parts = planPartitions(t, h, "SELECT id, 1.0 / v AS x FROM it_numscale", 2)
		rows, err = readAllPartitions(h.ctx, worker.conn, schema, parts)
		expectUnfitNumeric(t, "ReadPartition(1.0 / v)", err, unfit)
		if err == nil {
			t.Logf("1.0 / v returned %q", rows)
		}
	})

	t.Run("retained", func(t *testing.T) {
		storage := retainedFixture(t, h.rawClient(), defaultRetainedLimits())
		publisher := retainedAPIConnection(t, storage.namespace, false)
		worker := retainedAPIConnection(t, storage.namespace, true)
		plan := func(sql string) (*arrow.Schema, adbc.Partitions, error) {
			st, err := publisher.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close(h.ctx)
			if err := st.SetSqlQuery(h.ctx, sql); err != nil {
				t.Fatal(err)
			}
			for key, value := range map[string]string{OptionStringPartitionResultMode: "retained", OptionIntPartitionCount: "2"} {
				if err := st.SetOption(h.ctx, key, value); err != nil {
					t.Fatal(err)
				}
			}
			schema, parts, _, err := st.ExecutePartitions(h.ctx)
			return schema, parts, err
		}
		// Retained execution runs the statement before it returns the
		// schema, so the column takes its type from the values, as in
		// ExecuteQuery.
		for _, c := range []struct {
			sql  string
			typ  arrow.DataType
			want []string
		}{
			{"SELECT id, v / 3.0 AS x FROM it_numscale", &arrow.Decimal128Type{Precision: 20, Scale: 1},
				[]string{"1|1537228672809129301.3", "2|-1537228672809129301.3"}},
			{"SELECT id, 1.0 / v AS x FROM it_numscale", &arrow.Decimal128Type{Precision: 37, Scale: 36},
				[]string{"1|" + unfit, "2|-" + unfit}},
		} {
			schema, parts, err := plan(c.sql)
			if err != nil {
				t.Fatal(err)
			}
			expectTypes(t, schema, arrow.PrimitiveTypes.Int32, c.typ)
			rows, err := readAllPartitions(h.ctx, worker, schema, parts)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(rows, c.want) {
				t.Errorf("%s: got %q, want %q", c.sql, rows, c.want)
			}
		}
	})
}
