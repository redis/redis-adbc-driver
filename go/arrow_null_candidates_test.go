// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"slices"
	"strings"
	"testing"
)

func TestArrowNullIndexUsesSearchSchemaOrder(t *testing.T) {
	t.Setenv("REDIS_ARROW_NULL_INDEX_FIELDS", "fact_key,old_default")
	meta := &tableMeta{
		KeyPrefix: snapshotRows(strings.Repeat("a", 32)),
		Columns: []columnMeta{
			{Name: "fact_key", Type: typeInt64, Indexed: true},
			{Name: "old_default", Type: typeInt64, Indexed: true, MissingThrough: 5},
		},
	}
	args := indexCreateArgs(meta)
	at := slices.Index(args, any("fact_key"))
	if at < 0 || !slices.Equal(args[at:at+4], []any{"fact_key", "NUMERIC", "INDEXMISSING", "SORTABLE"}) {
		t.Fatalf("unexpected missing-value index schema %v", args)
	}
	at = slices.Index(args, any("old_default"))
	if at < 0 || !slices.Equal(args[at:at+3], []any{"old_default", "NUMERIC", "SORTABLE"}) {
		t.Fatalf("index schema for column with missing defaults = %v", args)
	}
	t.Setenv("REDIS_ARROW_NULL_INDEX_FIELDS", "")
	if slices.Contains(indexCreateArgs(meta), any("INDEXMISSING")) {
		t.Fatal("missing-value indexing enabled without configured fields")
	}
}
