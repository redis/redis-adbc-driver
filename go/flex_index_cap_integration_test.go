// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// flexCapFillerPrefix names the empty indexes TestFlexIndexCap creates to
// reach the shard's disk-index cap. It is outside every driver namespace.
const flexCapFillerPrefix = "adbc:it-flex-cap:"

// fillDiskIndexCap creates empty one-field indexes until Search on disk
// refuses one with a direct SEARCH_DISK_CREATION reply, and returns their
// names. It skips the test when no cap is reached within limit indexes. A
// cleanup drops them all.
func fillDiskIndexCap(t *testing.T, ctx context.Context, raw goredis.UniversalClient, limit int) []string {
	t.Helper()
	var names []string
	t.Cleanup(func() {
		for _, name := range names {
			_ = raw.Do(context.Background(), "FT.DROPINDEX", name).Err()
		}
	})
	for i := range limit {
		name := flexCapFillerPrefix + strconv.Itoa(i)
		err := raw.Do(ctx, "FT.CREATE", name, "ON", "HASH", "PREFIX", 1, name+":", "SKIPINITIALSCAN", "SCHEMA", "n", "NUMERIC").Err()
		if err == nil {
			names = append(names, name)
			continue
		}
		if !isSearchDiskCreation(err) {
			t.Fatalf("filler index %d: %v", i, err)
		}
		listed, err := raw.Do(ctx, "FT._LIST").StringSlice()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("disk-index cap reached: %d filler indexes, %d on FT._LIST", len(names), len(listed))
		return names
	}
	t.Skipf("no disk-index cap within %d indexes", limit)
	return nil
}

// openFlexCapConnection opens a connection without background maintenance,
// so that nothing frees an index slot while the test holds the shard at
// its cap, and returns it with its connection-level flex option.
func openFlexCapConnection(t *testing.T, ctx context.Context, uri, flex string) (adbc.ConnectionWithContext, string, error) {
	t.Helper()
	impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, managedTestDatabaseOptions(testUsageOptions(map[string]string{adbc.OptionKeyURI: uri, OptionStringFlex: flex})))
	if err != nil {
		t.Fatal(err)
	}
	impl.snapshotCompactionDisabled = true
	db := driverbase.NewDatabase(impl)
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	conn, err := db.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	got, err := conn.(adbc.GetSetOptionsWithContext).GetOption(ctx, OptionStringFlex)
	if err != nil {
		t.Fatal(err)
	}
	return conn, got, nil
}

// #862: at the shard's disk-index cap Search on disk refuses every new
// index with SEARCH_DISK_CREATION. Detection still finds Flex, an explicit
// Flex connection still opens, a statement that needs a new index fails with
// SQLSTATE 53000 and says what to do, and a connection can still read and
// drop tables. Before the fix, auto detection fell back to default mode and
// adbc.redis.flex=true failed to open, so no connection could drop a table.
func TestFlexIndexCap(t *testing.T) {
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Skip("set REDIS_FLEX_URI to a disposable Software Flex database")
	}
	t.Setenv("REDIS_SNAPSHOT_URI", uri)
	h, raw, _ := newSnapshotHarnessOptions(t, false, true, map[string]string{OptionStringFlex: "true"})
	h.exec("CREATE TABLE it_flex_cap (id BIGINT, s VARCHAR)")
	h.exec("INSERT INTO it_flex_cap VALUES (1, 'a'), (2, 'b')")
	// Reclaim what the writes retired, so nothing frees a slot later.
	if _, err := SweepReleased(h.ctx, map[string]string{adbc.OptionKeyURI: uri, OptionStringFlex: "true"}, SweepOptions{Apply: true}); err != nil {
		t.Fatal(err)
	}
	fillers := fillDiskIndexCap(t, h.ctx, raw, 400)

	// Auto detection: the probe's SORTABLE index gets SEARCH_DISK_CREATION.
	if _, flex, err := openFlexCapConnection(t, h.ctx, uri, "auto"); err != nil || flex != "true" {
		t.Fatalf("auto at the cap: flex %q, err %v; want Flex mode", flex, err)
	}
	// Explicit Flex mode: the capability probe's index is refused, and the
	// connection opens without it.
	conn, flex, err := openFlexCapConnection(t, h.ctx, uri, "true")
	if err != nil || flex != "true" {
		t.Fatalf("true at the cap: flex %q, err %v", flex, err)
	}
	if left := flexProbeIndexes(t, h.ctx, raw); len(left) != 0 {
		t.Fatalf("probe indexes left behind: %v", left)
	}
	c := &sqlHarness{t: t, ctx: h.ctx, conn: conn}
	c.expectRows("SELECT id, s FROM it_flex_cap ORDER BY id", "1|a", "2|b")

	// A new table needs an index: a resource error that names the remedies.
	err = c.execErr("CREATE TABLE it_flex_cap_new (id BIGINT)")
	var ae adbc.Error
	if !errors.As(err, &ae) || sqlState(err) != stateInsufficientResources {
		t.Fatalf("CREATE TABLE at the cap: %v (SQLSTATE %q), want 53000", err, sqlState(err))
	}
	for _, want := range []string{"Search on disk refused a new index", "FT._LIST shows", "redis-adbc sweep -apply", searchDiskCreation} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("CREATE TABLE at the cap: %q lacks %q", err, want)
		}
	}
	c.expectRows("SELECT count(*) FROM it_flex_cap", "2")

	// Dropping a table needs no new index, and reclaiming it frees its slot.
	c.exec("DROP TABLE it_flex_cap")
	res, err := SweepReleased(h.ctx, map[string]string{adbc.OptionKeyURI: uri, OptionStringFlex: "true"}, SweepOptions{Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Released == 0 {
		t.Fatalf("sweep at the cap reclaimed nothing: %+v", res)
	}
	// With a few more slots free, the table can be created again.
	for _, name := range fillers[len(fillers)-4:] {
		if err := raw.Do(h.ctx, "FT.DROPINDEX", name).Err(); err != nil {
			t.Fatal(err)
		}
	}
	c.exec("CREATE TABLE it_flex_cap_new (id BIGINT)")
	c.exec("INSERT INTO it_flex_cap_new VALUES (7)")
	c.expectRows("SELECT id FROM it_flex_cap_new", "7")
	c.exec("DROP TABLE it_flex_cap_new")
}

func TestSQLCreateTableWithRetiredIndex(t *testing.T) {
	flex := os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringFlex: strconv.FormatBool(flex)})
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := stmt.(*statementImpl).conn.store
	_ = stmt.Close(h.ctx)
	// Keep ordinary maintenance idle, as when its worker is already busy.
	done := make(chan struct{})
	s.mu.Lock()
	s.compactor = &snapshotCompactor{done: done, cancel: func() { close(done) }}
	s.mu.Unlock()
	h.exec("CREATE TABLE it_cap_retired (id BIGINT)")
	h.exec("CREATE TABLE it_cap_kept (id BIGINT)")
	h.exec("INSERT INTO it_cap_kept VALUES (11)")
	// Leave only the table we're about to drop as a possible source of space.
	if _, err := SweepReleased(h.ctx, map[string]string{
		adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringFlex: strconv.FormatBool(flex),
	}, SweepOptions{Apply: true}); err != nil {
		t.Fatal(err)
	}
	var release func()
	if flex {
		_, pin, err := s.acquireSnapshot(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		release = pin.release
		t.Cleanup(release)
	}
	h.exec("DROP TABLE it_cap_retired")
	const create = "CREATE TABLE it_cap_replacement (id BIGINT)"
	var fillers []string
	if flex {
		fillers = fillDiskIndexCap(t, h.ctx, raw, 400)
		if err := h.execErr(create); sqlState(err) != stateInsufficientResources {
			t.Fatalf("CREATE TABLE with pinned index: %v, want SQLSTATE 53000", err)
		}
		release()
	}
	h.exec(create)
	h.expectRows("SELECT count(*) FROM it_cap_replacement", "0")
	h.exec("DROP TABLE it_cap_replacement")
	h.exec("ALTER TABLE it_cap_kept ADD COLUMN label VARCHAR DEFAULT 'kept'")
	h.expectRows("SELECT id, label FROM it_cap_kept", "11|kept")
	if flex {
		listed, err := raw.Do(h.ctx, "FT._LIST").StringSlice()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range fillers {
			if !slices.Contains(listed, name) {
				t.Fatalf("application index %s was reclaimed", name)
			}
		}
	}
}
