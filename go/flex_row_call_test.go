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
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func flexRowCallFixture(t *testing.T, flex bool, replies ...any) (*store, *flexDetectHook, context.Context, *snapshotScope, string) {
	t.Helper()
	s, hook := flexDetectStore(t, replies...)
	s.flex, s.snapshots = flex, true
	data := snapshotID()
	scope := &snapshotScope{id: snapshotID(), pin: &snapshotPin{token: snapshotID()}, store: s, write: true, owned: map[string]bool{data: true}}
	ctx := context.WithValue(context.Background(), snapshotContextKey{}, scope)
	prefix := snapshotRows(data, "public", snapshotID())
	if snapshotRowPrefix(prefix) != prefix || snapshotDataID(prefix) != data {
		t.Fatal("fixture prefix is not an owned row prefix")
	}
	return s, hook, ctx, scope, prefix
}

func wantInvalidArgument(t *testing.T, err error, text string) {
	t.Helper()
	var ae adbc.Error
	if err == nil || !strings.Contains(err.Error(), text) || !errors.As(err, &ae) || ae.Code != adbc.StatusInvalidArgument {
		t.Fatalf("got %v, want an invalid-argument refusal containing %q", err, text)
	}
}

// A managed row write at the Flex ceiling is sent; one byte over is refused
// before any command. Default mode leaves the 64 MiB check to the function.
func TestFlexRowBatchCallCeiling(t *testing.T) {
	s, hook, ctx, scope, prefix := flexRowCallFixture(t, true, int64(1))
	data := snapshotDataID(prefix)
	row := snapshotInsertRow{key: prefix + "1", member: fmt.Sprintf("%020d", 1)}
	// KEYS + ARGV as the server counts them; the operation ID is 32 bytes and
	// both row suffixes have equal length.
	fixed := 0
	for _, value := range []string{snapshotCatalogKey, snapshotMetadataGraph, snapshotMembers(data), row.key,
		scope.id, scope.pin.token, data, strings.Repeat("0", 32), "insert", row.member, "4", rowIDField, "1", "payload"} {
		fixed += len(value)
	}
	payload := strings.Repeat("x", flexRowCallBytes-fixed+1)
	row.fields = []any{rowIDField, "1", "payload", payload[:len(payload)-1]}
	if err := s.insertSnapshotBatch(ctx, prefix, []snapshotInsertRow{row}); err != nil {
		t.Fatal("row at the Flex ceiling refused:", err)
	}
	if len(hook.cmds) != 1 || hook.names()[0] != "FCALL" || functionArgBytes(hook.cmds[0][3:]) != flexRowCallBytes {
		t.Fatalf("sent %d commands; want one FCALL of exactly %d bytes", len(hook.cmds), flexRowCallBytes)
	}
	oversized := snapshotInsertRow{key: prefix + "2", member: fmt.Sprintf("%020d", 2), fields: []any{rowIDField, "2", "payload", payload}}
	err := s.insertSnapshotBatch(ctx, prefix, []snapshotInsertRow{oversized})
	wantInvalidArgument(t, err, "batch byte limit exceeded")
	if len(hook.cmds) != 1 {
		t.Fatalf("one-byte-over Flex call sent %v (or read an outcome)", hook.names()[1:])
	}

	s, hook, ctx, _, prefix = flexRowCallFixture(t, false, int64(1))
	oversized.key, oversized.fields[1] = prefix+"2", "2"
	if err := s.insertSnapshotBatch(ctx, prefix, []snapshotInsertRow{oversized}); err != nil || len(hook.cmds) != 1 {
		t.Fatalf("default mode did not send a %d-byte call: %v", flexRowCallBytes+1, err)
	}
}

// Unmanaged and live source INSERT send one function call per row.
func TestFlexSourceInsertRowCeiling(t *testing.T) {
	meta := &tableMeta{Schema: "public", Name: "app", Unmanaged: true,
		Columns: []columnMeta{{Name: keyField, Type: typeString}, {Name: "v", Type: typeString}}}
	rows := [][]Value{{stringValue("app:1"), stringValue(strings.Repeat("x", flexRowCallBytes))}}
	s, hook := flexDetectStore(t)
	s.flex = true
	n, err := s.writeUnmanagedKeyRows(context.Background(), meta, rows)
	wantInvalidArgument(t, err, "unmanaged INSERT row exceeds 24 MiB")
	if n != 0 || len(hook.cmds) != 0 {
		t.Fatalf("oversized Flex source row wrote %d rows and sent %v", n, hook.names())
	}
	s, _ = flexDetectStore(t)
	if _, err := s.writeUnmanagedKeyRows(context.Background(), meta, rows); err != nil && strings.Contains(err.Error(), "INSERT row exceeds") {
		t.Fatal("default mode applied the Flex row ceiling:", err)
	}
}

// Import journal pages carry one captured source row each.
func TestFlexImportJournalCallCeiling(t *testing.T) {
	key := metaPrefix + "journal"
	payload := strings.Repeat("x", flexRowCallBytes)
	s, hook, ctx, _, _ := flexRowCallFixture(t, true)
	err := (&snapshotImportSpool{store: s}).mutate(ctx, "hset", key, "app:1", payload)
	if err == nil || !strings.Contains(err.Error(), "import journal page exceeds byte limit") || len(hook.cmds) != 0 {
		t.Fatalf("oversized Flex journal page: %v; sent %v", err, hook.names())
	}
	s, _, ctx, _, _ = flexRowCallFixture(t, false)
	if err := (&snapshotImportSpool{store: s}).mutate(ctx, "hset", key, "app:1", payload); err != nil && strings.Contains(err.Error(), "exceeds byte limit") {
		t.Fatal("default mode applied the Flex journal ceiling:", err)
	}
}

func TestFlexArrowSourceInsertBounds(t *testing.T) {
	const fields = 1
	unmanagedLimit := flexInkeysHashBytes - flexHashBytes(fields, 0)
	if !flexSourceArrowInsertFits(false, "source:1", fields, unmanagedLimit-1) ||
		flexSourceArrowInsertFits(false, "source:1", fields, unmanagedLimit) {
		t.Fatal("packed or typed Arrow write bypassed Flex Search membership limit")
	}
	if !flexSourceArrowInsertFits(true, "source:1", fields, unmanagedLimit) ||
		flexSourceArrowInsertFits(true, "source:1", fields, flexRowCallBytes) {
		t.Fatal("live Arrow write must preserve its Redis Function call boundary")
	}
}
