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
	"encoding/json"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// Issue #857: adbc.redis.unconstrained_numeric's values.
func TestParseUnconstrainedNumeric(t *testing.T) {
	for _, c := range []struct {
		value string
		want  ColType
		text  string
	}{
		{"", ColType{}, ""},
		{"NUMERIC(38,16)", decimalType(38, 16), "NUMERIC(38,16)"},
		{"numeric( 38 , 9 )", decimalType(38, 9), "NUMERIC(38,9)"},
		{"DECIMAL(10)", decimalType(10, 0), "NUMERIC(10,0)"},
		{"dec(76,16)", decimalType(76, 16), "NUMERIC(76,16)"},
		{"Numeric(1,0)", decimalType(1, 0), "NUMERIC(1,0)"},
	} {
		got, err := parseUnconstrainedNumeric(c.value)
		if err != nil || got != c.want {
			t.Errorf("parse(%q) = %v, %v, want %v", c.value, got, err, c.want)
			continue
		}
		if text := formatUnconstrainedNumeric(got); text != c.text {
			t.Errorf("format(%q) = %q, want %q", c.value, text, c.text)
		}
	}
	for _, value := range []string{
		"NUMERIC", "DECIMAL", "NUMERIC(0,0)", "NUMERIC(77,0)", "NUMERIC(MAX)", "INTEGER", "DOUBLE PRECISION",
		"VARCHAR(10)", "NUMERIC(38,16)[]", "NUMERIC(38,16) x", "NUMERIC(38,", "38,16", " ", "NUMERIC(38,16);",
	} {
		_, err := parseUnconstrainedNumeric(value)
		if !isStatus(err, adbc.StatusInvalidArgument) || !strings.Contains(err.Error(), OptionStringUnconstrainedNumeric) {
			t.Errorf("parse(%q): %v, want INVALID_ARGUMENT naming the option", value, err)
		}
	}
}

// The database option round-trips and refuses invalid values without
// changing the current one; opening a connection isn't needed.
func TestUnconstrainedNumericDatabaseOption(t *testing.T) {
	ctx := context.Background()
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, managedTestDatabaseOptions(map[string]string{
		adbc.OptionKeyURI:                "redis://default:pass@localhost:1/0",
		OptionStringUnconstrainedNumeric: "decimal(38, 16)",
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	opts := db.(adbc.GetSetOptionsWithContext)
	get := func() string {
		t.Helper()
		v, err := opts.GetOption(ctx, OptionStringUnconstrainedNumeric)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := get(); got != "NUMERIC(38,16)" {
		t.Errorf("GetOption = %q, want NUMERIC(38,16)", got)
	}
	if err := opts.SetOption(ctx, OptionStringUnconstrainedNumeric, "NUMERIC"); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Errorf("SetOption(NUMERIC): %v, want INVALID_ARGUMENT", err)
	}
	if got := get(); got != "NUMERIC(38,16)" {
		t.Errorf("after a refused value GetOption = %q, want NUMERIC(38,16)", got)
	}
	if err := opts.SetOption(ctx, OptionStringUnconstrainedNumeric, ""); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "" {
		t.Errorf("unset GetOption = %q, want empty", got)
	}
	if _, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, managedTestDatabaseOptions(map[string]string{
		adbc.OptionKeyURI:                "redis://default:pass@localhost:1/0",
		OptionStringUnconstrainedNumeric: "BIGINT",
	})); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Errorf("NewDatabase with BIGINT: %v, want INVALID_ARGUMENT", err)
	}
}

// declareNumericResult casts only unconstrained NUMERIC items, and only when
// the option is set; a set operation's items get the type alone.
func TestDeclareNumericResult(t *testing.T) {
	div := &Binary{Op: "/", L: &ColumnRef{Name: "v"}, R: &Literal{V: decimalLiteral(t, "3.0")}}
	items := func() []planItem {
		return []planItem{
			{expr: &ColumnRef{Name: "id"}, name: "id", typ: typeInt32},
			{expr: div, name: "x", typ: decimalType(0, 0)},
			{expr: &ColumnRef{Name: "d"}, name: "d", typ: decimalType(12, 2)},
		}
	}
	unset := &selectPlan{items: items()}
	(&executor{}).declareNumericResult(unset)
	if unset.items[1].expr != div || unset.items[1].typ != decimalType(0, 0) {
		t.Errorf("unset: item changed to %#v", unset.items[1])
	}

	declared := decimalType(38, 16)
	e := &executor{numericResult: declared}
	original := items()
	plan := &selectPlan{items: original}
	e.declareNumericResult(plan)
	if c, ok := plan.items[1].expr.(*Cast); !ok || c.X != div || c.T != declared || plan.items[1].typ != declared || plan.items[1].name != "x" {
		t.Errorf("value-dependent item = %#v, want CAST(… AS NUMERIC(38,16)) named x", plan.items[1])
	}
	if plan.items[0] != original[0] || plan.items[2] != original[2] {
		t.Errorf("other items changed: %#v", plan.items)
	}
	if original[1].expr != div {
		t.Errorf("the original items slice was modified")
	}
	cols := plan.columns()
	if cols[1].Type != declared || cols[2].Type != decimalType(12, 2) {
		t.Errorf("columns = %#v", cols)
	}

	setop := &selectPlan{items: []planItem{{name: "x", typ: decimalType(0, 0)}}, setop: &setOpPlan{op: "UNION"}}
	e.declareNumericResult(setop)
	if setop.items[0].expr != nil || setop.items[0].typ != declared {
		t.Errorf("set operation item = %#v, want the declared type and no expression", setop.items[0])
	}

	got, changed := e.declareNumericColumns([]resultColumn{{Name: "r", Type: decimalType(0, 0)}, {Name: "n", Type: typeInt64}})
	if !changed || got[0].Type != declared || got[1].Type != typeInt64 {
		t.Errorf("declareNumericColumns = %#v, %v", got, changed)
	}
	if _, changed := e.declareNumericColumns([]resultColumn{{Name: "n", Type: typeInt64}}); changed {
		t.Errorf("declareNumericColumns changed a result without unconstrained NUMERIC")
	}
}

// RETURNING rows convert as CAST does: rounding to the scale, NULL kept, and
// a value with too many digits fails with 22003.
func TestDeclareNumericRows(t *testing.T) {
	e := &executor{numericResult: decimalType(38, 16)}
	res := execResult{isQuery: true, cols: []resultColumn{{Name: "id", Type: typeInt32}, {Name: "r", Type: decimalType(0, 0)}}, rows: [][]Value{
		{intValue(typeInt32, 1), decimalLiteral(t, "0.33333333333333333333")},
		{intValue(typeInt32, 2), decimalLiteral(t, "-0.66666666666666666667")},
		{intValue(typeInt32, 3), nullValue(decimalType(0, 0))},
	}}
	if err := e.declareNumericRows(&res); err != nil {
		t.Fatal(err)
	}
	if res.cols[1].Type != decimalType(38, 16) {
		t.Errorf("column type %s", res.cols[1].Type.SQLName())
	}
	for i, want := range []string{"0.3333333333333333", "-0.6666666666666667", ""} {
		v := res.rows[i][1]
		if want == "" {
			if !v.Null {
				t.Errorf("row %d: %v, want NULL", i, v)
			}
			continue
		}
		if v.T != decimalType(38, 16) || formatDecimal(v.D, v.T.Scale) != want {
			t.Errorf("row %d: %s %s, want %s", i, v.T.SQLName(), formatDecimal(v.D, v.T.Scale), want)
		}
	}
	over := execResult{isQuery: true, cols: []resultColumn{{Name: "r", Type: decimalType(0, 0)}}, rows: [][]Value{
		{decimalLiteral(t, "15372286728091293013000.3")},
	}}
	if err := e.declareNumericRows(&over); !isStatus(err, adbc.StatusInvalidData) || sqlState(err) != stateNumericRange {
		t.Errorf("23 integer digits: %v, want INVALID_DATA (22003)", err)
	}
}

// Partition descriptors carry the type; old forms stay valid, and a version 1
// descriptor or a noncanonical value is refused.
func TestPartitionDescriptorUnconstrainedNumeric(t *testing.T) {
	base := partitionID{Version: 1, Query: "SELECT id FROM t", Schema: "public", Table: "t", Target: strings.Repeat("a", 64), Zone: "UTC", Lo: 1, Hi: 2}
	encode := func(d partitionID) []byte {
		t.Helper()
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if _, err := decodePartition(encode(base)); err != nil {
		t.Fatalf("version 1 without the type: %v", err)
	}
	with := base
	with.Version, with.Numeric = 3, "NUMERIC(38,16)"
	if d, err := decodePartition(encode(with)); err != nil || d.Numeric != "NUMERIC(38,16)" {
		t.Errorf("version 3 with the type: %v, %v", d.Numeric, err)
	}
	if !strings.Contains(string(encode(with)), `"unconstrained_numeric":"NUMERIC(38,16)"`) {
		t.Errorf("descriptor %s lacks the type", encode(with))
	}
	if strings.Contains(string(encode(base)), "unconstrained_numeric") {
		t.Errorf("descriptor %s names an unset type", encode(base))
	}
	for name, d := range map[string]partitionID{
		"version 1 with the type":   {Version: 1, Query: base.Query, Schema: base.Schema, Table: base.Table, Target: base.Target, Zone: base.Zone, Lo: 1, Hi: 2, Numeric: "NUMERIC(38,16)"},
		"version 3 with nothing":    {Version: 3, Query: base.Query, Schema: base.Schema, Table: base.Table, Target: base.Target, Zone: base.Zone, Lo: 1, Hi: 2},
		"noncanonical type":         {Version: 3, Query: base.Query, Schema: base.Schema, Table: base.Table, Target: base.Target, Zone: base.Zone, Lo: 1, Hi: 2, Numeric: "numeric(38,16)"},
		"invalid type":              {Version: 3, Query: base.Query, Schema: base.Schema, Table: base.Table, Target: base.Target, Zone: base.Zone, Lo: 1, Hi: 2, Numeric: "INTEGER"},
		"unconstrained NUMERIC set": {Version: 3, Query: base.Query, Schema: base.Schema, Table: base.Table, Target: base.Target, Zone: base.Zone, Lo: 1, Hi: 2, Numeric: "NUMERIC"},
	} {
		if _, err := decodePartition(encode(d)); !isStatus(err, adbc.StatusInvalidArgument) {
			t.Errorf("%s: %v, want an invalid descriptor", name, err)
		}
	}
}
