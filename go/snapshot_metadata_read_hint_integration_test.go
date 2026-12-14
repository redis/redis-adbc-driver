// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"
)

func TestSnapshotMetadataReadHintRechecksCurrentRootAndAddresses(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, true, false)
	h.exec("CREATE TABLE hint_read(v BIGINT)")
	h.exec("INSERT INTO hint_read VALUES(42)")
	const query = "SELECT v FROM hint_read WHERE __rowid=1"
	h.expectRows(query, "42")
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := stmt.(*statementImpl).conn.store
	if err := stmt.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	hint := s.metadataReadHint.Load()
	if hint == nil {
		t.Fatal("no immutable address hint after the initial lookup")
	}
	slot := snapshotMetadataSlot(hint.suffix)
	rootMap := snapshotMetadataMap(hint.root)
	if err := raw.HSet(h.ctx, rootMap, slot, snapshotID()).Err(); err != nil {
		t.Fatal(err)
	}
	h.expectError(query, "pinned snapshot metadata bucket identity changed")
	if err := raw.HSet(h.ctx, rootMap, slot, hint.bucketOwner).Err(); err != nil {
		t.Fatal(err)
	}

	bucket := snapshotMetadataBucket(hint.bucketOwner, slot)
	if err := raw.HSet(h.ctx, bucket, hint.suffix, snapshotID()).Err(); err != nil {
		t.Fatal(err)
	}
	h.expectError(query, "pinned snapshot metadata value identity changed")
	if err := raw.HSet(h.ctx, bucket, hint.suffix, hint.valueOwner).Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows(query, "42")
	h.exec("UPDATE hint_read SET v=52 WHERE __rowid=1")
	h.expectRows(query, "52")
	if next := s.metadataReadHint.Load(); next == nil || next.root == hint.root {
		t.Fatal("new publication did not replace the previous address hint")
	}
}
