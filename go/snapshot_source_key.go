// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

const snapshotSourceKeyField = "__adbc_snapshot_source_key"

// The original application key is provenance, never a physical HASH address.
// It remains a system column, excluded from SELECT * and public table schemas.
// Flex Search rejects non-UTF-8 TAG values, while application keys are arbitrary
// bytes. Resolve Flex provenance from the authoritative HASH.
func (m *tableMeta) snapshotSourceKeyColumn() columnMeta {
	return columnMeta{Name: keyField, Field: snapshotSourceKeyField, Type: typeString,
		Nullable: true, Indexed: !m.PlainIndex, TagsChecked: true, TagValues: tagsTruncated}
}

func (m *tableMeta) scanColumns() []columnMeta {
	if m.group != nil && len(m.group.hidden) > 0 {
		return append(append([]columnMeta(nil), m.Columns...), m.group.hidden...)
	}
	if m.Live && m.KeyRows {
		return append(append([]columnMeta(nil), m.Columns...), columnMeta{Name: keyField, Field: keyField, Type: typeString})
	}
	if !m.SnapshotSourceKey {
		return m.Columns
	}
	return append(append([]columnMeta(nil), m.Columns...), m.snapshotSourceKeyColumn())
}
