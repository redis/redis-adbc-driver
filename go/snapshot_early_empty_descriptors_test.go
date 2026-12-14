// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestEarlyEmptyDirectDescriptorOrder(t *testing.T) {
	for _, tc := range []struct {
		name, replies, malformed string
		cancelAfterPrefix        bool
	}{
		{name: "second denial before lost third", replies: "$2\r\n{}\r\n-NOPERM descriptor revoked\r\n$4\r\nab"},
		{name: "second denial before cancelled third", replies: "$2\r\n{}\r\n-NOPERM descriptor revoked\r\n$4\r\nab", cancelAfterPrefix: true},
		{name: "malformed first before later native denial", replies: "$1\r\n{\r\n-NOPERM descriptor revoked\r\n$2\r\n{}\r\n", malformed: "corrupt metadata"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, scope, batch, conn, peer, ctx := earlyEmptyDescriptorTestFixture(t)
			defer conn.Close()
			defer peer.Close()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			var commands bytes.Buffer
			for _, read := range batch.reads {
				fmt.Fprintf(&commands, "*2\r\n$3\r\nget\r\n$%d\r\n%s\r\n", len(read.physical), read.physical)
			}
			server := make(chan error, 1)
			go func() {
				defer peer.Close()
				raw := make([]byte, commands.Len())
				if _, err := io.ReadFull(peer, raw); err != nil {
					server <- err
					return
				}
				if !bytes.Equal(raw, commands.Bytes()) {
					server <- fmt.Errorf("GET order changed")
					return
				}
				_, err := io.WriteString(peer, tc.replies)
				if tc.cancelAfterPrefix {
					cancel()
				}
				server <- err
			}()
			_, first := s.getTableMetadata(ctx, defaultSchema, "first")
			if tc.malformed != "" {
				if first == nil || !strings.Contains(first.Error(), tc.malformed) || batch.next != 1 {
					t.Fatalf("the earlier ordinary JSON error must win, consumed %d: %v", batch.next, first)
				}
				if got := batch.reads[1].reply.Err(); got == nil || !strings.Contains(got.Error(), "NOPERM") {
					t.Fatalf("expected a later complete denial, got %v", got)
				}
			} else {
				if first != nil {
					t.Fatalf("ordinary hydration of the first reply: %v", first)
				}
				_, second := s.getTableMetadata(ctx, defaultSchema, "second")
				if second == nil || !strings.Contains(second.Error(), "NOPERM") {
					t.Fatalf("second denial was lost after a later truncated frame: %v", second)
				}
				_, third := s.getTableMetadata(ctx, defaultSchema, "third")
				want := "EOF"
				if tc.cancelAfterPrefix {
					want = "context canceled"
				}
				if third == nil || !strings.Contains(third.Error(), want) || batch.next != len(batch.reads) {
					t.Fatalf("third frame must retain terminal transport result with no replay, consumed %d: %v", batch.next, third)
				}
			}
			if err := <-server; err != nil {
				t.Fatal(err)
			}
			if scope.metadata.reads[strings.TrimPrefix(batch.reads[0].logical, metaPrefix)] != scope.id {
				t.Fatal("ordinary resolver lost the read dependency")
			}
		})
	}
}

func TestEarlyEmptyDirectDescriptorExpiredBeforeDispatch(t *testing.T) {
	_, _, batch, conn, peer, ctx := earlyEmptyDescriptorTestFixture(t)
	defer conn.Close()
	defer peer.Close()
	ctx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	for _, read := range batch.reads {
		reply := batch.take(ctx, read.logical, read.physical)
		if reply == nil || !errors.Is(reply.Err(), context.DeadlineExceeded) {
			t.Fatalf("expected the original expired context for each queued GET, got %v", reply)
		}
	}
	if batch.next != len(batch.reads) {
		t.Fatal("expired batch replies were not consumed once")
	}
}

func earlyEmptyDescriptorTestFixture(t *testing.T) (*store, *snapshotScope, *earlyEmptyDescriptorBatch, net.Conn, net.Conn, context.Context) {
	t.Helper()
	conn, peer := net.Pipe()
	deadline := time.Now().Add(5 * time.Second)
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	t.Cleanup(cancel)
	wire := &arrowSearchWire{Conn: conn, reader: bufio.NewReader(conn), writer: bufio.NewWriter(conn)}
	c := &directRedisClient{fixed: wire}
	c.AddHook(errorHook{})
	s := &store{client: c}
	root := snapshotID()
	scope := &snapshotScope{store: s, pin: &snapshotPin{store: s, root: root}, id: root}
	batch := &earlyEmptyDescriptorBatch{scope: scope, client: c}
	m := &scope.metadata
	m.roots, m.reads = map[string]string{}, map[string]string{}
	m.buckets = map[string]map[string]string{}
	m.loaded, m.bucketChecked, m.checked = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, name := range []string{"first", "second", "third"} {
		logical := metaKey(defaultSchema, name)
		suffix := strings.TrimPrefix(logical, metaPrefix)
		physical := snapshotWorkspace(root) + suffix
		slot := snapshotMetadataSlot(suffix)
		if m.buckets[slot] == nil {
			m.buckets[slot] = map[string]string{}
		}
		m.roots[slot], m.buckets[slot][suffix], m.reads[suffix] = root, root, root
		m.loaded[suffix], m.bucketChecked[slot], m.checked[physical] = true, true, true
		batch.reads = append(batch.reads, earlyEmptyDescriptorRead{logical: logical, physical: physical})
	}
	ctx = context.WithValue(ctx, snapshotContextKey{}, scope)
	return s, scope, batch, conn, peer, context.WithValue(ctx, earlyEmptyDescriptorKey{}, batch)
}
