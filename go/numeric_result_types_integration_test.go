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
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

func (h *sqlHarness) setupNumericResults() {
	h.t.Helper()
	h.dropTables("it_numres", "it_numres_edge")
	h.exec(`CREATE TABLE it_numres (id INTEGER, g VARCHAR, v BIGINT, n INTEGER, s SMALLINT,
		d NUMERIC(12,2), w NUMERIC(30,4))`)
	h.exec(`INSERT INTO it_numres VALUES
		(1, 'a', 4611686018427387904, 1, 1, 1.25, 12345678901234567890123456.7891),
		(2, 'a', 4611686018427387904, 2, 2, 1.25, 12345678901234567890123456.7891),
		(3, 'b', 4611686018427387904, 4, 3, 1.25, 12345678901234567890123456.7891)`)
	h.exec("CREATE TABLE it_numres_edge (id INTEGER, v BIGINT)")
	h.exec("INSERT INTO it_numres_edge VALUES (1, 9223372036854775807), (2, 9223372036854775807), (3, -9223372036854775808)")
}

// executeSchemaMatches checks that ExecuteSchema describes the executed
// result exactly.
func (h *sqlHarness) executeSchemaMatches(sql string, executed *arrow.Schema) {
	h.t.Helper()
	declared, err := h.executeSchema(sql)
	if err != nil {
		h.t.Errorf("ExecuteSchema(%s): %v", sql, err)
		return
	}
	if !declared.Equal(executed) {
		h.t.Errorf("%s\n ExecuteSchema: %s\n      executed: %s", sql, schemaText(declared), schemaText(executed))
	}
}

// Issue #823: SUM(bigint) and AVG over integers and bounded NUMERIC declare
// the precision their values can reach, so they are Arrow decimal128 when
// 38 digits suffice, with unchanged values and scales.
func TestSQLAggregateNumericPrecision(t *testing.T) {
	h := newSQLHarness(t)
	h.setupNumericResults()
	dec := func(p, s int32) arrow.DataType {
		if p <= 38 {
			return &arrow.Decimal128Type{Precision: p, Scale: s}
		}
		return &arrow.Decimal256Type{Precision: p, Scale: s}
	}
	for _, c := range []struct {
		expr, want string
		typ        arrow.DataType
	}{
		{"sum(v)", "13835058055282163712", dec(38, 0)},
		{"avg(v)", "4611686018427387904.0000000000000000", dec(35, 16)},
		{"avg(n)", "2.3333333333333333", dec(26, 16)},
		{"avg(s)", "2.0000000000000000", dec(21, 16)},
		{"avg(d)", "1.2500000000000000", dec(26, 16)},
		{"sum(d)", "3.75", dec(38, 2)},
		{"sum(n)", "7", arrow.PrimitiveTypes.Int64},
		// 26 integer digits next to scale 16 need decimal256.
		{"avg(w)", "12345678901234567890123456.7891000000000000", dec(42, 16)},
		{"avg(DISTINCT v)", "4611686018427387904.0000000000000000", dec(35, 16)},
		{"sum(v) FILTER (WHERE id < 3)", "9223372036854775808", dec(38, 0)},
	} {
		sql := fmt.Sprintf("SELECT %s AS x FROM it_numres", c.expr)
		schema := h.expectRows(sql, c.want)
		h.expectType(schema, sql, 0, c.typ)
		h.executeSchemaMatches(sql, schema)
	}

	// The largest and smallest BIGINT values: a sum past the BIGINT range,
	// and means with all 19 integer digits.
	for _, c := range []struct{ sql, want string }{
		{"SELECT sum(v) AS x FROM it_numres_edge WHERE id < 3", "18446744073709551614"},
		{"SELECT avg(v) AS x FROM it_numres_edge WHERE id < 3", "9223372036854775807.0000000000000000"},
		{"SELECT avg(v) AS x FROM it_numres_edge WHERE id = 3", "-9223372036854775808.0000000000000000"},
		{"SELECT sum(v) AS x FROM it_numres_edge", "9223372036854775806"},
	} {
		schema := h.expectRows(c.sql, c.want)
		h.executeSchemaMatches(c.sql, schema)
	}

	// Grouped, window and empty results declare the same types.
	grouped := "SELECT g, sum(v) AS sv, avg(v) AS av, avg(n) AS an FROM it_numres GROUP BY g ORDER BY g"
	schema := h.expectRows(grouped,
		"a|9223372036854775808|4611686018427387904.0000000000000000|1.5000000000000000",
		"b|4611686018427387904|4611686018427387904.0000000000000000|4.0000000000000000")
	expectTypes(t, schema, arrow.BinaryTypes.String, dec(38, 0), dec(35, 16), dec(26, 16))
	h.executeSchemaMatches(grouped, schema)
	window := "SELECT id, sum(v) OVER (ORDER BY id) AS sv, avg(v) OVER () AS av FROM it_numres ORDER BY id"
	schema = h.expectRows(window,
		"1|4611686018427387904|4611686018427387904.0000000000000000",
		"2|9223372036854775808|4611686018427387904.0000000000000000",
		"3|13835058055282163712|4611686018427387904.0000000000000000")
	expectTypes(t, schema, arrow.PrimitiveTypes.Int32, dec(38, 0), dec(35, 16))
	h.executeSchemaMatches(window, schema)
	empty := "SELECT sum(v) AS sv, avg(v) AS av FROM it_numres WHERE id > 100"
	schema = h.expectRows(empty, "NULL|NULL")
	expectTypes(t, schema, dec(38, 0), dec(35, 16))
	h.executeSchemaMatches(empty, schema)

	// CREATE TABLE AS keeps the narrower declared types.
	h.dropTables("it_numres_ctas")
	h.exec("CREATE TABLE it_numres_ctas AS SELECT sum(v) AS sv, avg(v) AS av, avg(d) AS ad FROM it_numres")
	schema = h.expectRows("SELECT sv, av, ad FROM it_numres_ctas",
		"13835058055282163712|4611686018427387904.0000000000000000|1.2500000000000000")
	expectTypes(t, schema, dec(38, 0), dec(35, 16), dec(26, 16))
}

// expectValueDependentSchema checks that ExecuteSchema refuses a result
// column whose type execution takes from the values.
func (h *sqlHarness) expectValueDependentSchema(sql, column string) {
	h.t.Helper()
	_, err := h.executeSchema(sql)
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusNotImplemented || string(ae.SqlState[:]) != "0A000" ||
		!strings.Contains(ae.Msg, fmt.Sprintf("%q", column)) || !strings.Contains(ae.Msg, "CAST") {
		h.t.Errorf("ExecuteSchema(%s): error %v, want NOT_IMPLEMENTED (0A000) naming %q and suggesting a CAST", sql, err, column)
	}
}

// Issue #824: an unconstrained NUMERIC result takes its Arrow precision and
// scale from its values, so ExecuteSchema, which doesn't run the statement,
// refuses to describe it rather than report a fallback that the executed
// batches don't use. A statement that can't return rows executes with the
// fallback, so ExecuteSchema still reports it.
func TestSQLExecuteSchemaValueDependentNumeric(t *testing.T) {
	h := newSQLHarness(t)
	h.setupNumericResults()
	const q = "SELECT max(CAST(v AS NUMERIC) / 3) AS x FROM it_numres"
	schema := h.expectRows(q, "1537228672809129301.333333333")
	h.expectType(schema, q, 0, &arrow.Decimal128Type{Precision: 28, Scale: 9})
	h.expectValueDependentSchema(q, "x")
	for _, c := range []struct{ sql, column string }{
		{"SELECT id, v / 3.0 AS q FROM it_numres ORDER BY id", "q"},
		{"SELECT g, sum(d / 3) AS t FROM it_numres GROUP BY g", "t"},
		{"SELECT stddev(n) AS sd FROM it_numres", "sd"},
		{"SELECT EXTRACT(YEAR FROM DATE '2024-05-01') AS y", "y"},
		{"SELECT 1.0 / 3 AS third", "third"},
		// An aggregate without GROUP BY returns a row from no input rows.
		{"SELECT max(v / 3.0) AS m FROM it_numres WHERE false", "m"},
		{"SELECT id, x FROM (SELECT id, v / 3.0 AS x FROM it_numres) s UNION ALL SELECT 0, 1.0 / 3", "x"},
		{"INSERT INTO it_numres (id, v) VALUES (9, 1) RETURNING v / 3.0 AS r", "r"},
	} {
		h.expectValueDependentSchema(c.sql, c.column)
	}

	// Statements that return no rows execute with the declared fallback,
	// which ExecuteSchema then describes exactly (dbt's column queries).
	for _, sql := range []string{
		"select * from (\n" + q + "\n) as __dbt_sbq\nwhere false\nlimit 0\n",
		"SELECT * FROM (" + q + ") s WHERE false",
		"SELECT * FROM (" + q + ") s LIMIT 0",
		"SELECT id, v / 3.0 AS q FROM it_numres WHERE 1 = 0",
		"SELECT g, sum(d / 3) AS t FROM it_numres WHERE false GROUP BY g",
	} {
		schema := h.expectRows(sql)
		h.expectType(schema, sql, schema.NumFields()-1, &arrow.Decimal256Type{Precision: 76, Scale: 16})
		h.executeSchemaMatches(sql, schema)
	}

	// Bounded NUMERIC results are fixed: ExecuteSchema and execution agree,
	// and a CAST gives a value-dependent expression a fixed schema.
	for _, c := range []struct {
		sql, want string
		typ       arrow.DataType
	}{
		{"SELECT sum(CAST(v AS NUMERIC)) AS x FROM it_numres", "13835058055282163712.000000000", &arrow.Decimal256Type{Precision: 57, Scale: 9}},
		{"SELECT CAST(max(CAST(v AS NUMERIC) / 3) AS NUMERIC(38,9)) AS x FROM it_numres", "1537228672809129301.333333333", &arrow.Decimal128Type{Precision: 38, Scale: 9}},
	} {
		schema := h.expectRows(c.sql, c.want)
		h.expectType(schema, c.sql, 0, c.typ)
		h.executeSchemaMatches(c.sql, schema)
	}
}
