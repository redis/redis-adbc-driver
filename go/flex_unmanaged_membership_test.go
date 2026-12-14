// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"slices"
	"testing"
)

// Search on Flex refuses NOINDEX, so Flex mode's unmanaged membership index
// names a field that no row has (#784). Default mode keeps NOINDEX on the
// first column.
func TestUnmanagedMembershipIndexShape(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{{Name: "label", Type: typeString}, {Name: "n", Type: typeInt64}}}
	for _, tc := range []struct {
		flex   bool
		schema []any
		attr   indexAttr
	}{
		{false, []any{"label", "TAG", "NOINDEX"}, indexAttr{identifier: "label", name: "label", typ: "TAG", options: []string{"NOINDEX", "SEPARATOR ,"}}},
		{true, []any{flexMembershipField, "TAG"}, indexAttr{identifier: flexMembershipField, name: flexMembershipField, typ: "TAG", options: []string{"SEPARATOR ,"}}},
	} {
		s := &store{flex: tc.flex}
		if got := s.unmanagedMembershipSchema(meta); !slices.Equal(got, tc.schema) {
			t.Fatalf("flex=%v: schema %v, want %v", tc.flex, got, tc.schema)
		}
		if shape, options := s.unmanagedMembershipAttr(meta, []indexAttr{tc.attr}); !shape || !options {
			t.Fatalf("flex=%v: own index not recognized (%v, %v)", tc.flex, shape, options)
		}
		other := (&store{flex: !tc.flex}).unmanagedMembershipSchema(meta)
		if shape, _ := s.unmanagedMembershipAttr(meta, []indexAttr{{identifier: other[0].(string), name: other[0].(string), typ: "TAG"}}); shape {
			t.Fatalf("flex=%v: accepted the other mode's attribute", tc.flex)
		}
		changed := tc.attr
		changed.options = append(slices.Clone(tc.attr.options), "CASESENSITIVE")
		if shape, options := s.unmanagedMembershipAttr(meta, []indexAttr{changed}); !shape || options {
			t.Fatalf("flex=%v: changed options (%v, %v)", tc.flex, shape, options)
		}
		for _, attrs := range [][]indexAttr{nil, {tc.attr, tc.attr}, {{identifier: tc.attr.identifier, name: "alias", typ: "TAG", options: tc.attr.options}}, {{identifier: tc.attr.identifier, name: tc.attr.name, typ: "NUMERIC"}}} {
			if shape, _ := s.unmanagedMembershipAttr(meta, attrs); shape {
				t.Fatalf("flex=%v: accepted %+v", tc.flex, attrs)
			}
		}
	}
	// Default mode requires NOINDEX.
	if shape, _ := (&store{}).unmanagedMembershipAttr(meta, []indexAttr{{identifier: "label", name: "label", typ: "TAG", options: []string{"SEPARATOR ,"}}}); shape {
		t.Fatal("default mode accepted an indexed first column")
	}
}
