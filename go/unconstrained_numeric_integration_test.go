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
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// Issue #857: adbc.redis.unconstrained_numeric gives every top-level
// unconstrained NUMERIC result column a declared NUMERIC(p,s), as if the
// statement cast it (unconstrained_numeric.go).

var (
	numeric38s16 = &arrow.Decimal128Type{Precision: 38, Scale: 16}
	numeric38s9  = &arrow.Decimal128Type{Precision: 38, Scale: 9}
)

func newUnconstrainedNumericHarness(t *testing.T, typ string) *sqlHarness {
	t.Helper()
	return newSQLHarnessWithOptions(t, map[string]string{OptionStringUnconstrainedNumeric: typ})
}

// expectLikeCast checks that sql, run with the option, returns exactly what
// cast (the same query with a hand-written CAST) returns, with the same
// schema, which ExecuteSchema of sql reports.
func (h *sqlHarness) expectLikeCast(sql, cast string, typ arrow.DataType, want ...string) {
	h.t.Helper()
	schema := h.expectExactRows(sql, want...)
	if schema == nil {
		return
	}
	castSchema := h.expectExactRows(cast, want...)
	if castSchema != nil && !schema.Equal(castSchema) {
		h.t.Errorf("%s: schema %s, the CAST's %s", sql, schemaText(schema), schemaText(castSchema))
	}
	h.expectType(schema, sql, schema.NumFields()-1, typ)
	h.executeSchemaMatches(sql, schema)
}

// streamedQuery runs sql with one row per batch and returns its rows
// (exactRows), its schema and the row count ExecuteQuery reported: -1 when
// the result streams.
func (h *sqlHarness) streamedQuery(sql string) ([]string, *arrow.Schema, int64) {
	h.t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetOption(h.ctx, OptionIntStreamBatchRows, "1"); err != nil {
		h.t.Fatal(err)
	}
	if err := st.SetSqlQuery(h.ctx, sql); err != nil {
		h.t.Fatal(err)
	}
	rdr, n, err := st.ExecuteQuery(h.ctx)
	if err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
	defer rdr.Release()
	rows, err := exactRows(rdr)
	if err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
	return rows, rdr.Schema(), n
}

func (h *sqlHarness) setConnectionOption(key, value string) error {
	h.t.Helper()
	return h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, key, value)
}

func (h *sqlHarness) connectionOption(key string) string {
	h.t.Helper()
	v, err := h.conn.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, key)
	if err != nil {
		h.t.Fatalf("GetOption(%s): %v", key, err)
	}
	return v
}

// The issue's measurements: with NUMERIC(38,9), the value-dependent column
// that ExecuteSchema refused behaves like its hand-written CAST.
func TestSQLUnconstrainedNumericIssueQueries(t *testing.T) {
	h := newUnconstrainedNumericHarness(t, "NUMERIC(38,9)")
	h.setupNumericResults()
	h.expectLikeCast("SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_numres",
		"SELECT CAST(max(CAST(v AS NUMERIC) / 3) AS NUMERIC(38,9)) AS x FROM it_numres",
		numeric38s9, "1537228672809129301.333333333")
	// LIMIT 0 executes with the declared type too, not the fallback.
	sql := "SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_numres LIMIT 0"
	schema := h.expectExactRows(sql)
	if schema != nil {
		h.expectType(schema, sql, 0, numeric38s9)
		h.executeSchemaMatches(sql, schema)
	}
	if got := h.connectionOption(OptionStringUnconstrainedNumeric); got != "NUMERIC(38,9)" {
		t.Errorf("connection option = %q, want NUMERIC(38,9) from the database", got)
	}
}

// NUMERIC(38,16) is the DuckDB extension's default: the issue's follow-up
// asks for rounding past scale 16, overflow past 22 integer digits, and
// ExecuteSchema reporting the type of the batches and of an empty result.
func TestSQLUnconstrainedNumericRounding(t *testing.T) {
	h := newUnconstrainedNumericHarness(t, "NUMERIC(38,16)")
	h.setupNumericResults()

	for _, c := range []struct{ sql, cast, want string }{
		// 1.0 / 3 has 20 fractional digits; CAST rounds half away from zero.
		{"SELECT 1.0 / 3 AS x", "SELECT CAST(1.0 / 3 AS NUMERIC(38,16)) AS x", "0.3333333333333333"},
		{"SELECT 2.0 / 3 AS x", "SELECT CAST(2.0 / 3 AS NUMERIC(38,16)) AS x", "0.6666666666666667"},
		{"SELECT -2.0 / 3 AS x", "SELECT CAST(-2.0 / 3 AS NUMERIC(38,16)) AS x", "-0.6666666666666667"},
		// 22 integer digits fit NUMERIC(38,16).
		{"SELECT v / 3.0 * 1000 AS x FROM it_numres WHERE id = 1",
			"SELECT CAST(v / 3.0 * 1000 AS NUMERIC(38,16)) AS x FROM it_numres WHERE id = 1",
			"1537228672809129301300.0000000000000000"},
		{"SELECT stddev(n) AS x FROM it_numres", "SELECT CAST(stddev(n) AS NUMERIC(38,16)) AS x FROM it_numres", "1.5275252316519467"},
		{"SELECT EXTRACT(YEAR FROM DATE '2024-05-01') AS x", "SELECT CAST(EXTRACT(YEAR FROM DATE '2024-05-01') AS NUMERIC(38,16)) AS x", "2024.0000000000000000"},
		{"SELECT g, sum(d / 3) AS x FROM it_numres GROUP BY g ORDER BY g",
			"SELECT g, CAST(sum(d / 3) AS NUMERIC(38,16)) AS x FROM it_numres GROUP BY g ORDER BY g",
			"a|0.8333333333333333\nb|0.4166666666666667"},
		{"SELECT id, max(v / 3.0) OVER () AS x FROM it_numres ORDER BY id",
			"SELECT id, CAST(max(v / 3.0) OVER () AS NUMERIC(38,16)) AS x FROM it_numres ORDER BY id",
			"1|1537228672809129301.3000000000000000\n2|1537228672809129301.3000000000000000\n3|1537228672809129301.3000000000000000"},
		// An aggregate over no rows returns one NULL row.
		{"SELECT max(v / 3.0) AS x FROM it_numres WHERE false",
			"SELECT CAST(max(v / 3.0) AS NUMERIC(38,16)) AS x FROM it_numres WHERE false", "NULL"},
	} {
		h.expectLikeCast(c.sql, c.cast, numeric38s16, strings.Split(c.want, "\n")...)
	}

	// 23 integer digits don't fit: 22003, as the CAST fails.
	for _, sql := range []string{
		"SELECT v / 3.0 * 10000 AS x FROM it_numres WHERE id = 1",
		"SELECT CAST(v / 3.0 * 10000 AS NUMERIC(38,16)) AS x FROM it_numres WHERE id = 1",
	} {
		_, _, err := h.exactQuery(sql)
		if !isStatus(err, adbc.StatusInvalidData) || sqlState(err) != stateNumericRange {
			t.Errorf("%s: error %v, want INVALID_DATA, numeric_value_out_of_range (22003)", sql, err)
		}
	}
	// ExecuteSchema describes it anyway: it doesn't run the statement.
	sql := "SELECT v / 3.0 * 10000 AS x FROM it_numres WHERE id = 1"
	if schema, err := h.executeSchema(sql); err != nil {
		t.Errorf("ExecuteSchema(%s): %v", sql, err)
	} else {
		h.expectType(schema, sql, 0, numeric38s16)
	}

	// Empty results use the declared type, not decimal256(76,16).
	for _, sql := range []string{
		"SELECT id, v / 3.0 AS x FROM it_numres WHERE id > 100",
		"SELECT id, v / 3.0 AS x FROM it_numres WHERE false",
		"SELECT id, v / 3.0 AS x FROM it_numres LIMIT 0",
		"select * from (\nSELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_numres\n) as __dbt_sbq\nwhere false\nlimit 0\n",
	} {
		schema := h.expectExactRows(sql)
		if schema != nil {
			h.expectType(schema, sql, schema.NumFields()-1, numeric38s16)
			h.executeSchemaMatches(sql, schema)
		}
	}
}

// Every #832 refusal case is described exactly with the option.
func TestSQLUnconstrainedNumericExecuteSchema(t *testing.T) {
	h := newUnconstrainedNumericHarness(t, "NUMERIC(38,16)")
	h.setupNumericResults()
	for _, sql := range []string{
		"SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_numres",
		"SELECT id, v / 3.0 AS q FROM it_numres ORDER BY id",
		"SELECT g, sum(d / 3) AS t FROM it_numres GROUP BY g",
		"SELECT stddev(n) AS sd FROM it_numres",
		"SELECT EXTRACT(YEAR FROM DATE '2024-05-01') AS y",
		"SELECT 1.0 / 3 AS third",
		"SELECT max(v / 3.0) AS m FROM it_numres WHERE false",
		"SELECT id, x FROM (SELECT id, v / 3.0 AS x FROM it_numres) s UNION ALL SELECT 0, 1.0 / 3",
		"SELECT * FROM (SELECT id, v / 3.0 AS x FROM it_numres) s ORDER BY id",
		"WITH c AS (SELECT id, v / 3.0 AS x FROM it_numres) SELECT x FROM c ORDER BY x",
	} {
		_, schema, err := h.exactQuery(sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		h.expectType(schema, sql, schema.NumFields()-1, numeric38s16)
		h.executeSchemaMatches(sql, schema)
	}

	// Inner expressions stay exact: only the returned column is converted.
	// 0.33333333333333333333 * 3 rounds up; a rounded x would give 0.9999999999999999.
	h.expectExactRows("SELECT x * 3 AS y FROM (SELECT 1.0 / 3 AS x) s", "1.0000000000000000")
	h.expectExactRows("SELECT CAST(x AS NUMERIC(40,20)) AS y FROM (SELECT 1.0 / 3 AS x) s", "0.33333333333333333333")
	h.expectExactRows("SELECT x FROM (SELECT 1.0 / 3 AS x) s WHERE x > 0.33333333333333333", "0.3333333333333333")
	// GROUP BY and ORDER BY keep the exact expression; DISTINCT, UNION and
	// INTERSECT compare the converted values, so rows are distinct as returned.
	h.expectExactRows("SELECT d / 3 AS x, count(*) AS n FROM it_numres GROUP BY 1", "0.4166666666666667|3")
	h.expectExactRows("SELECT DISTINCT d / 3 AS x FROM it_numres", "0.4166666666666667")
	h.expectExactRows("SELECT 1.0 / 3 AS x UNION SELECT 0.33333333333333333 ORDER BY 1", "0.3333333333333333")
	h.expectExactRows("SELECT 1.0 / 3 AS x INTERSECT SELECT 0.33333333333333333", "0.3333333333333333")
	h.expectExactRows("SELECT 1.0 / 3 AS x UNION ALL SELECT 0.33333333333333333 ORDER BY 1", "0.3333333333333333", "0.3333333333333333")

	// Declared decimals, explicit casts, other types and nested fields are
	// unaffected.
	for _, c := range []struct {
		sql, want string
		typ       arrow.DataType
	}{
		{"SELECT d AS x FROM it_numres WHERE id = 1", "1.25", &arrow.Decimal128Type{Precision: 12, Scale: 2}},
		{"SELECT sum(d) AS x FROM it_numres", "3.75", &arrow.Decimal128Type{Precision: 38, Scale: 2}},
		{"SELECT CAST(1.0 / 3 AS NUMERIC(40,20)) AS x", "0.33333333333333333333", &arrow.Decimal256Type{Precision: 40, Scale: 20}},
		{"SELECT avg(v) AS x FROM it_numres", "4611686018427387904.0000000000000000", &arrow.Decimal128Type{Precision: 35, Scale: 16}},
		{"SELECT CAST(1 AS DOUBLE PRECISION) / 4 AS x", "0.25", arrow.PrimitiveTypes.Float64},
		{"SELECT ARRAY[v / 3.0] AS x FROM it_numres WHERE id = 1", "[1537228672809129301.3000000000000000]", arrow.ListOf(fallbackNumeric)},
	} {
		schema := h.expectExactRows(c.sql, c.want)
		if schema != nil {
			h.expectType(schema, c.sql, 0, c.typ)
			h.executeSchemaMatches(c.sql, schema)
		}
	}
}

// With the option, a query that a CAST lets stream streams.
func TestSQLUnconstrainedNumericStreams(t *testing.T) {
	h := newUnconstrainedNumericHarness(t, "NUMERIC(38,16)")
	h.setupNumericResults()
	want := []string{
		"1|1537228672809129301.3000000000000000",
		"2|1537228672809129301.3000000000000000",
		"3|1537228672809129301.3000000000000000",
	}
	for _, sql := range []string{
		"SELECT id, v / 3.0 AS x FROM it_numres",
		"SELECT id, CAST(v / 3.0 AS NUMERIC(38,16)) AS x FROM it_numres",
	} {
		rows, schema, n := h.streamedQuery(sql)
		slices.Sort(rows)
		if !slices.Equal(rows, want) {
			t.Errorf("%s: got %q, want %q", sql, rows, want)
		}
		expectTypes(t, schema, arrow.PrimitiveTypes.Int32, numeric38s16)
		if n != -1 {
			t.Errorf("%s: ExecuteQuery reported %d rows, want a stream (-1)", sql, n)
		}
	}
	// A value that doesn't fit fails while streaming, as the CAST does.
	_, _, err := h.exactQuery("SELECT id, v / 3.0 * 10000 AS x FROM it_numres")
	if !isStatus(err, adbc.StatusInvalidData) || sqlState(err) != stateNumericRange {
		t.Errorf("streamed overflow: error %v, want INVALID_DATA (22003)", err)
	}

	// Without the option the same query materializes, as before.
	if err := h.setConnectionOption(OptionStringUnconstrainedNumeric, ""); err != nil {
		t.Fatal(err)
	}
	_, schema, n := h.streamedQuery("SELECT id, v / 3.0 AS x FROM it_numres")
	expectTypes(t, schema, arrow.PrimitiveTypes.Int32, &arrow.Decimal128Type{Precision: 20, Scale: 1})
	if n != 3 {
		t.Errorf("unset: ExecuteQuery reported %d rows, want the materialized 3", n)
	}
}

// RETURNING lists and results of several bound parameter rows use the type.
func TestSQLUnconstrainedNumericReturningAndParams(t *testing.T) {
	h := newUnconstrainedNumericHarness(t, "NUMERIC(38,16)")
	h.dropTables("it_unnum_dml")
	h.exec("CREATE TABLE it_unnum_dml (id INTEGER, v BIGINT)")
	sql := "INSERT INTO it_unnum_dml (id, v) VALUES (1, 1), (2, 2) RETURNING id, v / 3.0 AS r"
	declared, err := h.executeSchema(sql)
	if err != nil {
		t.Fatalf("ExecuteSchema(%s): %v", sql, err)
	}
	schema := h.expectExactRows(sql, "1|0.3333333333333333", "2|0.6666666666666667")
	if schema != nil {
		expectTypes(t, schema, arrow.PrimitiveTypes.Int32, numeric38s16)
		if !declared.Equal(schema) {
			t.Errorf("%s\n ExecuteSchema: %s\n      executed: %s", sql, schemaText(declared), schemaText(schema))
		}
	}
	h.expectExactRows("UPDATE it_unnum_dml SET v = v * 2 WHERE id = 2 RETURNING v / 3.0 AS r", "1.3333333333333333")
	h.expectExactRows("DELETE FROM it_unnum_dml WHERE id = 1 RETURNING 1.0 / v AS r", "1.0000000000000000")

	// Two parameter rows: each execution's values are converted, and the
	// combined result keeps the declared type.
	bldr := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema([]arrow.Field{{Name: "p", Type: arrow.PrimitiveTypes.Int64}}, nil))
	defer bldr.Release()
	bldr.Field(0).(*array.Int64Builder).AppendValues([]int64{1, 2}, nil)
	rec := bldr.NewRecordBatch()
	defer rec.Release()
	q := "SELECT $1 / 3.0 AS x"
	st := h.stmtWith(q, rec)
	declared, err = st.(adbc.StatementExecuteSchemaWithContext).ExecuteSchema(h.ctx)
	if err != nil {
		t.Fatalf("ExecuteSchema(%s) with parameters: %v", q, err)
	}
	rdr, _, err := st.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rdr.Release()
	rows, err := exactRows(rdr)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"0.3333333333333333", "0.6666666666666667"}; !slices.Equal(rows, want) {
		t.Errorf("%s: got %q, want %q", q, rows, want)
	}
	if !declared.Equal(rdr.Schema()) {
		t.Errorf("%s\n ExecuteSchema: %s\n      executed: %s", q, schemaText(declared), schemaText(rdr.Schema()))
	}
	expectTypes(t, rdr.Schema(), numeric38s16)
}

// The connection option overrides the database's, and unsetting it restores
// the #832 behavior. GetTableSchema of a view reports the type a SELECT *
// returns.
func TestSQLUnconstrainedNumericConnectionOption(t *testing.T) {
	h := newSQLHarness(t)
	h.setupNumericResults()
	const q = "SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_numres"
	h.expectValueDependentSchema(q, "x")
	if got := h.connectionOption(OptionStringUnconstrainedNumeric); got != "" {
		t.Errorf("default connection option = %q, want unset", got)
	}

	h.exec("DROP VIEW IF EXISTS it_unnum_v")
	h.t.Cleanup(func() { h.exec("DROP VIEW IF EXISTS it_unnum_v") })
	h.exec("CREATE VIEW it_unnum_v AS SELECT id, v / 3.0 AS q FROM it_numres")
	viewType := func() arrow.DataType {
		t.Helper()
		s, err := h.conn.GetTableSchema(h.ctx, nil, nil, "it_unnum_v")
		if err != nil {
			t.Fatal(err)
		}
		return s.Field(1).Type
	}
	if got := viewType(); !arrow.TypeEqual(got, fallbackNumeric) {
		t.Errorf("view column without the option: %s, want the fallback %s", got, fallbackNumeric)
	}

	if err := h.setConnectionOption(OptionStringUnconstrainedNumeric, "decimal( 24 , 4 )"); err != nil {
		t.Fatal(err)
	}
	if got := h.connectionOption(OptionStringUnconstrainedNumeric); got != "NUMERIC(24,4)" {
		t.Errorf("connection option = %q, want NUMERIC(24,4)", got)
	}
	dec24s4 := &arrow.Decimal128Type{Precision: 24, Scale: 4}
	h.expectLikeCast(q, "SELECT CAST(max(CAST(v AS NUMERIC) / 3) AS NUMERIC(24,4)) AS x FROM it_numres",
		dec24s4, "1537228672809129301.3333")
	if got := viewType(); !arrow.TypeEqual(got, dec24s4) {
		t.Errorf("view column with the option: %s, want %s", got, dec24s4)
	}
	sql := "SELECT * FROM it_unnum_v ORDER BY id"
	schema := h.expectExactRows(sql,
		"1|1537228672809129301.3000", "2|1537228672809129301.3000", "3|1537228672809129301.3000")
	if s, err := h.conn.GetTableSchema(h.ctx, nil, nil, "it_unnum_v"); err == nil && schema != nil && !arrow.TypeEqual(s.Field(1).Type, schema.Field(1).Type) {
		t.Errorf("GetTableSchema %s, SELECT * %s", s, schema)
	}
	// The stored view definition is unchanged: another connection without
	// the option still sees the fallback.
	other := newSQLHarness(t)
	if s, err := other.conn.GetTableSchema(other.ctx, nil, nil, "it_unnum_v"); err != nil {
		t.Fatal(err)
	} else if !arrow.TypeEqual(s.Field(1).Type, fallbackNumeric) {
		t.Errorf("view column on another connection: %s, want %s", s.Field(1).Type, fallbackNumeric)
	}

	for _, bad := range []string{"NUMERIC", "NUMERIC(77,0)", "NUMERIC(0,0)", "INTEGER", "NUMERIC(38,16) x", "NUMERIC(38,"} {
		if err := h.setConnectionOption(OptionStringUnconstrainedNumeric, bad); !isStatus(err, adbc.StatusInvalidArgument) {
			t.Errorf("SetOption(%q): %v, want INVALID_ARGUMENT", bad, err)
		}
	}
	if got := h.connectionOption(OptionStringUnconstrainedNumeric); got != "NUMERIC(24,4)" {
		t.Errorf("after refused values the option = %q, want NUMERIC(24,4)", got)
	}
	if err := h.setConnectionOption(OptionStringUnconstrainedNumeric, ""); err != nil {
		t.Fatal(err)
	}
	h.expectValueDependentSchema(q, "x")
}

// Live partitions record the declared type, so a reader without the option,
// or with another one, returns the schema ExecutePartitions reported.
// Retained partitions store the converted output.
func TestPartitionUnconstrainedNumeric(t *testing.T) {
	h := newUnconstrainedNumericHarness(t, "NUMERIC(38,16)")
	h.setupFallbackScale()
	want := []string{
		"1|1537228672809129301.3000000000000000",
		"2|-1537228672809129301.3000000000000000",
	}
	// 1 / 2^62 rounds to zero at scale 16, where the fallback refused it.
	tiny := []string{"1|0.0000000000000000", "2|0.0000000000000000"}

	t.Run("live", func(t *testing.T) {
		plain := newSQLHarness(t)
		other := newUnconstrainedNumericHarness(t, "NUMERIC(20,2)")
		for _, c := range []struct {
			sql  string
			want []string
		}{
			{"SELECT id, v / 3.0 AS x FROM it_numscale", want},
			{"SELECT id, 1.0 / v AS x FROM it_numscale", tiny},
		} {
			schema, parts := planPartitions(t, h, c.sql, 2)
			expectTypes(t, schema, arrow.PrimitiveTypes.Int32, numeric38s16)
			for name, worker := range map[string]*sqlHarness{"without the option": plain, "with NUMERIC(20,2)": other, "planner": h} {
				rows, err := readAllPartitions(h.ctx, worker.conn, schema, parts)
				if err != nil {
					t.Errorf("%s, reader %s: %v", c.sql, name, err)
					continue
				}
				if !slices.Equal(rows, c.want) {
					t.Errorf("%s, reader %s: got %q, want %q", c.sql, name, rows, c.want)
				}
			}
		}
		// Unset, partitions keep the exact fallback (#844).
		schema, _ := planPartitions(t, plain, "SELECT id, v / 3.0 AS x FROM it_numscale", 2)
		expectTypes(t, schema, arrow.PrimitiveTypes.Int32, fallbackNumeric)
	})

	t.Run("retained", func(t *testing.T) {
		storage := retainedFixture(t, h.rawClient(), defaultRetainedLimits())
		publisher := retainedAPIConnection(t, storage.namespace, false)
		worker := retainedAPIConnection(t, storage.namespace, true)
		if err := publisher.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringUnconstrainedNumeric, "NUMERIC(38,16)"); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			sql  string
			want []string
		}{
			{"SELECT id, v / 3.0 AS x FROM it_numscale", want},
			{"SELECT id, 1.0 / v AS x FROM it_numscale", tiny},
		} {
			st, err := publisher.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetSqlQuery(h.ctx, c.sql); err != nil {
				t.Fatal(err)
			}
			for key, value := range map[string]string{OptionStringPartitionResultMode: "retained", OptionIntPartitionCount: "2"} {
				if err := st.SetOption(h.ctx, key, value); err != nil {
					t.Fatal(err)
				}
			}
			schema, parts, _, err := st.ExecutePartitions(h.ctx)
			st.Close(h.ctx)
			if err != nil {
				t.Fatalf("%s: %v", c.sql, err)
			}
			expectTypes(t, schema, arrow.PrimitiveTypes.Int32, numeric38s16)
			rows, err := readAllPartitions(h.ctx, worker, schema, parts)
			if err != nil {
				t.Fatalf("%s: %v", c.sql, err)
			}
			if !slices.Equal(rows, c.want) {
				t.Errorf("%s: got %q, want %q", c.sql, rows, c.want)
			}
		}
	})
}

// planPartitionsSchema is planPartitions with statement options, returning
// the schema ExecutePartitions reported.
func planPartitionsSchema(t *testing.T, conn adbc.ConnectionWithContext, q string, options map[string]string) (*arrow.Schema, adbc.Partitions) {
	t.Helper()
	ctx := context.Background()
	st, err := conn.NewStatement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(ctx)
	if err := st.SetSqlQuery(ctx, q); err != nil {
		t.Fatal(err)
	}
	for k, v := range options {
		if err := st.SetOption(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	schema, parts, _, err := st.ExecutePartitions(ctx)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return schema, parts
}

// live_hash partitions record the type in their descriptor too.
func TestLiveHashPartitionUnconstrainedNumeric(t *testing.T) {
	f, name := livePartitionFixture(t)
	if err := f.h.setConnectionOption(OptionStringUnconstrainedNumeric, "NUMERIC(38,16)"); err != nil {
		t.Fatal(err)
	}
	q := "SELECT n / 3.0 AS x FROM redis_live." + name + " WHERE n < 4"
	schema, parts := planPartitionsSchema(t, f.h.conn, q, map[string]string{OptionStringPartitionSourceMode: "live_hash", OptionIntPartitionCount: "3"})
	d, err := decodeLiveHashPartition(parts.PartitionIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = (&store{client: f.raw, snapshots: true}).releasePartitionSnapshot(context.Background(), d.Snapshot.Token)
	})
	if d.Numeric != "NUMERIC(38,16)" {
		t.Errorf("descriptor type %q, want NUMERIC(38,16)", d.Numeric)
	}
	expectTypes(t, schema, numeric38s16)
	rows, err := readAllPartitions(f.h.ctx, liveHashWorker(t, f), schema, parts)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"0.0000000000000000", "0.3333333333333333", "0.6666666666666667", "1.0000000000000000"}; !slices.Equal(rows, want) {
		t.Errorf("got %q, want %q", rows, want)
	}
}

// In a snapshot catalog, partitions read through the snapshot reader, which
// plans again with the descriptor's type; queries stream and ExecuteSchema
// reports the type as elsewhere.
func TestSnapshotUnconstrainedNumeric(t *testing.T) {
	h, _, db := newSnapshotHarnessOptions(t, false, true, map[string]string{
		OptionStringFlex:                 fmt.Sprint(os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"),
		OptionStringUnconstrainedNumeric: "NUMERIC(38,16)",
	})
	h.exec("CREATE TABLE it_unnum_snap (id INTEGER, v BIGINT)")
	h.exec("INSERT INTO it_unnum_snap VALUES (1, 4611686018427387904), (2, -4611686018427387904), (3, 1)")
	for _, c := range []struct {
		sql  string
		want []string
	}{
		{"SELECT id, v / 3.0 AS x FROM it_unnum_snap ORDER BY id", []string{
			"1|1537228672809129301.3000000000000000", "2|-1537228672809129301.3000000000000000", "3|0.3333333333333333"}},
		{"SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_unnum_snap", []string{"1537228672809129301.3333333330000000"}},
		{"SELECT id, v / 3.0 AS x FROM it_unnum_snap WHERE false", nil},
	} {
		schema := h.expectExactRows(c.sql, c.want...)
		if schema != nil {
			h.expectType(schema, c.sql, schema.NumFields()-1, numeric38s16)
			h.executeSchemaMatches(c.sql, schema)
		}
	}
	rows, schema, n := h.streamedQuery("SELECT id, v / 3.0 AS x FROM it_unnum_snap")
	slices.Sort(rows)
	if want := []string{"1|1537228672809129301.3000000000000000", "2|-1537228672809129301.3000000000000000", "3|0.3333333333333333"}; !slices.Equal(rows, want) || n != -1 {
		t.Errorf("streamed: %q, %d rows reported; want %q as a stream (-1)", rows, n, want)
	}
	expectTypes(t, schema, arrow.PrimitiveTypes.Int32, numeric38s16)

	schema, parts := planPartitions(t, h, "SELECT id, v / 3.0 AS x FROM it_unnum_snap", 2)
	expectTypes(t, schema, arrow.PrimitiveTypes.Int32, numeric38s16)
	reader, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(h.ctx)
	if err := reader.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringUnconstrainedNumeric, ""); err != nil {
		t.Fatal(err)
	}
	got, err := readAllPartitions(h.ctx, reader, schema, parts)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"1|1537228672809129301.3000000000000000", "2|-1537228672809129301.3000000000000000", "3|0.3333333333333333"}; !slices.Equal(got, want) {
		t.Errorf("partitions: got %q, want %q", got, want)
	}
}

// Unmanaged partitions record the type; a reader connection whose database
// doesn't set it returns the planner's schema.
func TestUnmanagedPartitionUnconstrainedNumeric(t *testing.T) {
	h, _, db, _ := unmanagedPartitionFixture(t)
	if err := h.setConnectionOption(OptionStringUnconstrainedNumeric, "NUMERIC(38,16)"); err != nil {
		t.Fatal(err)
	}
	q := "SELECT CAST(n AS BIGINT) / 3.0 AS x FROM redis_foreign.source_idx WHERE n >= 2 AND n < 10 AND n % 2 = 0"
	schema, parts := planPartitionsSchema(t, h.conn, q, map[string]string{OptionStringPartitionSourceMode: "unmanaged", OptionIntPartitionCount: "2"})
	expectTypes(t, schema, numeric38s16)
	reader, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(h.ctx)
	if got, err := reader.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringUnconstrainedNumeric); err != nil || got != "" {
		t.Fatalf("reader option %q, %v; want unset", got, err)
	}
	rows, err := readAllPartitions(h.ctx, reader, schema, parts)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"0.6666666666666667", "1.3333333333333333", "2.0000000000000000", "2.6666666666666667"}; !slices.Equal(rows, want) {
		t.Errorf("got %q, want %q", rows, want)
	}
}
