// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"slices"
	"strings"
	"testing"
)

func TestFlexUnmanagedExplicitKeyPredicate(t *testing.T) {
	keys := strings.TrimSuffix(strings.Repeat("'app:a',", flexUnmanagedBatchRows), ",")
	meta := &tableMeta{UnmanagedForeign: true, UnmanagedPrefixes: []string{"app:"}}
	for _, tt := range []struct {
		name, where string
		keys        []string
		ok          bool
	}{
		{"composed array", "__key = ANY(ARRAY['app:a', NULL]::TEXT[]) OR 'app:b' IS NOT DISTINCT FROM __key", []string{"app:a", "app:b"}, true},
		{"grouped guard", "((__key = 'app:a' OR __key IS NOT DISTINCT FROM NULL) AND n > 0) OR __key = 'other:b'", []string{"app:a"}, true},
		{"nullable array guard", "(__key = ANY(ARRAY['app:a', NULL]) AND 10/n > 0) OR __key = 'app:b'", nil, false},
		{"nullable equality guard", "((__key = 'app:a' OR __key = NULL) AND 10/n > 0) OR __key = 'app:b'", nil, false},
		{"unguarded residual", "(10/n > 0 AND __key = 'app:a') OR __key = 'app:b'", nil, false},
		{"unbounded arm", "__key = 'app:a' OR n > 0", nil, false},
		{"long guard", "(__key = 'app:a'" + strings.Repeat(" AND n > 0", 3*flexUnmanagedBatchRows) + ") OR __key = 'app:b'", []string{"app:a", "app:b"}, true},
		{"padded key", "__key = 'app:a'::CHAR(10) OR __key = 'app:b'", nil, false},
		{"array all", "__key = ALL(ARRAY['app:a'])", nil, false},
		{"at limit", "__key = ANY(ARRAY[" + keys + "])", []string{"app:a"}, true},
		{"over combined limit", "__key = ANY(ARRAY[" + keys + "]) OR __key = 'app:b'", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := ParseScript("SELECT n FROM app WHERE " + tt.where)
			if err != nil {
				t.Fatal(err)
			}
			env := &evalEnv{ctx: t.Context()}
			got, ok := flexExplicitUnmanagedKeys(meta, env, parsed[0].Stmt.(*SelectStmt).Where)
			if ok != tt.ok || !slices.Equal(got, tt.keys) {
				t.Fatalf("explicit plan = (%v, %t), want (%v, %t)", got, ok, tt.keys, tt.ok)
			}
		})
	}
}
