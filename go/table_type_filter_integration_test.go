// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// GetTablesForDBSchema receives GetObjects' table types (driverbase-go#257)
// and filters before describing tables. It must keep exactly what driverbase's
// exact-match post-filter keeps, with and without columns, so GetObjects
// results do not change.
func TestGetTablesForDBSchemaTableTypes(t *testing.T) {
	h := newSQLHarness(t)
	const schema = "TableTypes257"
	h.exec(`CREATE SCHEMA "TableTypes257"`)
	defer h.exec(`DROP SCHEMA "TableTypes257" CASCADE`)
	h.exec(`CREATE TABLE "TableTypes257".t (id INT)`)
	h.exec(`CREATE VIEW "TableTypes257".v AS SELECT id FROM "TableTypes257".t`)
	kinds := map[string]string{"t": "TABLE", "v": "VIEW"}
	if !h.isFlex() {
		// Flex refuses materialized views (docs/redis-flex.md).
		h.exec(`CREATE MATERIALIZED VIEW "TableTypes257".m AS SELECT id FROM "TableTypes257".t`)
		kinds["m"] = "MATERIALIZED VIEW"
	}
	want := func(types []string) []string {
		var names []string
		for name, kind := range kinds {
			if len(types) == 0 || slices.Contains(types, kind) {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		return names
	}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	impl := st.(*statementImpl).conn
	filters := [][]string{nil, {}, {"TABLE"}, {"VIEW"}, {"MATERIALIZED VIEW"}, {"VIEW", "TABLE"}, {"table"}, {"UNKNOWN"}}
	for _, types := range filters {
		for _, columns := range []bool{false, true} {
			tables, err := impl.GetTablesForDBSchema(h.ctx, catalogName, schema, nil, nil, types, columns)
			if err != nil {
				t.Fatalf("types %q, columns %v: %v", types, columns, err)
			}
			var names []string
			for _, info := range tables {
				names = append(names, info.TableName)
				if info.TableType != kinds[info.TableName] {
					t.Errorf("types %q: %s has type %q, want %q", types, info.TableName, info.TableType, kinds[info.TableName])
				}
				if columns && (len(info.TableColumns) != 1 || info.TableColumns[0].ColumnName != "id") {
					t.Errorf("types %q: %s columns %+v", types, info.TableName, info.TableColumns)
				}
				if !columns && info.TableColumns != nil {
					t.Errorf("types %q: %s has columns without includeColumns", types, info.TableName)
				}
			}
			if w := want(types); !slices.Equal(names, w) {
				t.Errorf("types %q, columns %v: tables %v, want %v", types, columns, names, w)
			}
		}
		// The ADBC path: driverbase.EnumerateObjects with the same filter.
		objects, err := h.conn.GetObjects(h.ctx, adbc.ObjectDepthAll, ptr(catalogName), ptr(schema), nil, nil, types)
		if err != nil {
			t.Fatalf("GetObjects types %q: %v", types, err)
		}
		var names []string
		for objects.Next() {
			catalogSchemas := objects.RecordBatch().Column(1).(*array.List)
			schemas := catalogSchemas.ListValues().(*array.Struct)
			schemaTables := schemas.Field(1).(*array.List)
			tables := schemaTables.ListValues().(*array.Struct)
			tableNames := tables.Field(0).(*array.String)
			for i := 0; i < tableNames.Len(); i++ {
				names = append(names, tableNames.Value(i))
			}
		}
		err = objects.Err()
		objects.Release()
		if err != nil {
			t.Fatalf("GetObjects types %q stream: %v", types, err)
		}
		if w := want(types); !slices.Equal(names, w) {
			t.Errorf("GetObjects types %q: tables %v, want %v", types, names, w)
		}
	}
}
