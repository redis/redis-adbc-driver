// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// Regressions for foreign-index discovery (#811, #812). This file uses only
// options that predate the fix, so it also runs against the earlier driver.

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
)

// openForeignDB opens another database handle on REDIS_SNAPSHOT_URI, which
// a snapshot harness has already reset. Flex mode follows the harness
// unless options set adbc.redis.flex.
func openForeignDB(t *testing.T, options map[string]string) adbc.DatabaseWithContext {
	t.Helper()
	settings := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringFlex: fmt.Sprint(os.Getenv("REDIS_SNAPSHOT_FLEX") == "true")}
	for key, value := range options {
		settings[key] = value
	}
	impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(context.Background(), managedTestDatabaseOptions(testUsageOptions(settings)))
	if err != nil {
		t.Fatal(err)
	}
	impl.snapshotCompactionDisabled = true
	db := driverbase.NewDatabase(impl)
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	return db
}

func openForeignHarness(t *testing.T, db adbc.DatabaseWithContext) (*sqlHarness, error) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Open(ctx)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	return &sqlHarness{t: t, ctx: ctx, conn: conn}, nil
}

// connStore returns a connection's store, to observe its commands.
func connStore(t *testing.T, h *sqlHarness) *store {
	t.Helper()
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	return stmt.(*statementImpl).conn.store
}

// createAppIndex creates an application HASH index over prefix name+":"
// with one row whose n is value.
func createAppIndex(t *testing.T, raw *goredis.Client, name string, value int) {
	t.Helper()
	ctx := context.Background()
	if err := raw.HSet(ctx, name+":1", "n", value).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Do(ctx, "FT.CREATE", name, "ON", "HASH", "PREFIX", 1, name+":", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	if err := (&store{client: raw}).awaitIndexReady(ctx, name); err != nil {
		t.Fatal(err)
	}
}

// foreignTables lists the redis_foreign tables that h's catalog has.
func foreignTables(h *sqlHarness) string {
	h.t.Helper()
	rows, _ := h.query("SELECT table_name FROM information_schema.tables WHERE table_schema = 'redis_foreign' ORDER BY table_name")
	return strings.Join(rows, " ")
}

// drainQuery runs sql and reads its whole result, reporting any error to
// the caller instead of failing the test (it runs off the test goroutine).
func drainQuery(ctx context.Context, conn adbc.ConnectionWithContext, sql string) error {
	st, err := conn.NewStatement(ctx)
	if err != nil {
		return err
	}
	defer st.Close(ctx)
	if err := st.SetSqlQuery(ctx, sql); err != nil {
		return err
	}
	rdr, _, err := st.ExecuteQuery(ctx)
	if err != nil {
		return err
	}
	defer rdr.Release()
	for rdr.Next() {
	}
	return rdr.Err()
}

// dropIndexHook drops index just before the connection sends its after-th
// matching command for it (counted from zero), as if the application had
// dropped the index between two discovery steps.
type dropIndexHook struct {
	raw            *goredis.Client
	index, command string
	after          int
	mu             sync.Mutex
	seen           int
	dropped        bool
	err            error
}

func (h *dropIndexHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *dropIndexHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (h *dropIndexHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		args := cmd.Args()
		if len(args) > 1 && strings.EqualFold(fmt.Sprint(args[0]), h.command) && fmt.Sprint(args[1]) == h.index {
			h.mu.Lock()
			if h.seen == h.after && !h.dropped {
				h.dropped = true
				h.err = h.raw.Do(context.WithoutCancel(ctx), "FT.DROPINDEX", h.index).Err()
			}
			h.seen++
			h.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func (h *dropIndexHook) check(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.dropped || h.err != nil {
		t.Fatalf("index %s was not dropped before %s #%d: dropped=%v err=%v", h.index, h.command, h.after, h.dropped, h.err)
	}
}

// Discovery never registers another connection's Flex detection probe
// index as an application index (#812). The probe-shaped index here has no
// SORTABLE field so that Search on Flex accepts it as well.
func TestForeignDiscoverySkipsFlexProbeIndexes(t *testing.T) {
	for _, mode := range []string{"unmanaged", "managed"} {
		t.Run(mode, func(t *testing.T) {
			h, raw, _ := newSnapshotHarness(t)
			if mode == "managed" && h.isFlex() {
				t.Skip("Flex mode refuses managed foreign copies")
			}
			probe := "adbc:flex-probe:" + uuid.NewString()
			if err := raw.Do(h.ctx, "FT.CREATE", probe, "ON", "HASH", "PREFIX", 1, probe+":", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
				t.Fatal(err)
			}
			// Only the driver's exact probe spelling is a driver index.
			createAppIndex(t, raw, "adbc:flex-probe:app", 1)
			createAppIndex(t, raw, "app_idx", 2)
			if err := h.setConnOption(OptionStringForeignIndexesMode, mode); err != nil {
				t.Fatal(err)
			}
			if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
				t.Fatal(err)
			}
			if got, want := foreignTables(h), "adbc:flex-probe:app app_idx"; got != want {
				t.Fatalf("redis_foreign tables %q, want %q", got, want)
			}
			h.expectRows(`SELECT n FROM redis_foreign."adbc:flex-probe:app"`, "1")
			h.expectError(`SELECT count(*) FROM redis_foreign."`+probe+`"`, "does not exist")
			if err := h.setConnOption(OptionStringForeignIndexesRefresh, "true"); err != nil {
				t.Fatal(err)
			}
			if got, want := foreignTables(h), "adbc:flex-probe:app app_idx"; got != want {
				t.Fatalf("redis_foreign tables after refresh %q, want %q", got, want)
			}
		})
	}
}

// An index that the application drops between discovery's listing and its
// registration is skipped; the open (or refresh) does not fail (#812).
func TestForeignDiscoverySkipsVanishedIndexes(t *testing.T) {
	for _, mode := range []string{"unmanaged", "managed"} {
		for _, step := range []struct {
			name, command string
			after         int
		}{
			// The listing reads FT.INFO once; registration inspects it again.
			{"definition", "FT.INFO", 1},
			{"sample", "FT.SEARCH", 0},
		} {
			t.Run(mode+"/"+step.name, func(t *testing.T) {
				h, raw, _ := newSnapshotHarness(t)
				if mode == "managed" && h.isFlex() {
					t.Skip("Flex mode refuses managed foreign copies")
				}
				createAppIndex(t, raw, "gone_idx", 1)
				createAppIndex(t, raw, "kept_idx", 2)
				hook := &dropIndexHook{raw: raw, index: "gone_idx", command: step.command, after: step.after}
				addTestHook(connStore(t, h).client, hook)
				if err := h.setConnOption(OptionStringForeignIndexesMode, mode); err != nil {
					t.Fatal(err)
				}
				if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
					t.Fatalf("enabling foreign indexes: %v", err)
				}
				hook.check(t)
				if got, want := foreignTables(h), "kept_idx"; got != want {
					t.Fatalf("redis_foreign tables %q, want %q", got, want)
				}
				h.expectRows("SELECT n FROM redis_foreign.kept_idx", "2")
			})
		}
		// Explicit refresh removes the registration of an index that is gone
		// by the time refresh inspects it.
		t.Run(mode+"/refresh", func(t *testing.T) {
			h, raw, _ := newSnapshotHarness(t)
			if mode == "managed" && h.isFlex() {
				t.Skip("Flex mode refuses managed foreign copies")
			}
			createAppIndex(t, raw, "gone_idx", 1)
			createAppIndex(t, raw, "kept_idx", 2)
			if err := h.setConnOption(OptionStringForeignIndexesMode, mode); err != nil {
				t.Fatal(err)
			}
			if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
				t.Fatal(err)
			}
			if got, want := foreignTables(h), "gone_idx kept_idx"; got != want {
				t.Fatalf("redis_foreign tables %q, want %q", got, want)
			}
			hook := &dropIndexHook{raw: raw, index: "gone_idx", command: "FT.INFO", after: 1}
			addTestHook(connStore(t, h).client, hook)
			if err := h.setConnOption(OptionStringForeignIndexesRefresh, "true"); err != nil {
				t.Fatalf("refresh: %v", err)
			}
			hook.check(t)
			if got, want := foreignTables(h), "kept_idx"; got != want {
				t.Fatalf("redis_foreign tables after refresh %q, want %q", got, want)
			}
		})
	}
}

// Foreign-index connections open while other connections create and drop
// their Flex detection probes (#812). Each plain open uses a new database
// handle, because a handle remembers a definitive detection.
//
// The loops count opens instead of running for a fixed time. Every open makes
// new TCP connections, and an unpaced loop exhausts the client host's
// ephemeral ports (behind Docker's userland proxy, each connection also holds
// a proxy port in TIME_WAIT); the server is then unreachable for reasons that
// have nothing to do with discovery, for this test and for any test sharing
// the host. Failures are reported by kind, with UUIDs and numbers masked.
func TestForeignDiscoveryDuringConcurrentFlexProbes(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	if h.isFlex() {
		t.Skip("Search on Flex refuses the probe's SORTABLE field, so no probe index ever exists")
	}
	createAppIndex(t, raw, "app_idx", 1)
	uri := os.Getenv("REDIS_SNAPSHOT_URI")
	foreignOpens := 100 // per foreign-index goroutine
	if testing.Short() {
		foreignOpens = 20
	}
	deadline := time.Now().Add(2 * time.Minute)
	var probes, opens, failures atomic.Int64
	var finished atomic.Bool
	var mu sync.Mutex
	kinds := map[string]int{}
	var examples []string
	mask := regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|[0-9]+`)
	record := func(kind string, err error) {
		failures.Add(1)
		message := kind + ": " + err.Error()
		key := mask.ReplaceAllString(message, "#")
		mu.Lock()
		defer mu.Unlock()
		if kinds[key] == 0 {
			examples = append(examples, message)
		}
		kinds[key]++
	}
	open := func(options map[string]string) (adbc.ConnectionWithContext, func(), error) {
		ctx := context.Background()
		settings := map[string]string{adbc.OptionKeyURI: uri}
		for key, value := range options {
			settings[key] = value
		}
		impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, managedTestDatabaseOptions(testUsageOptions(settings)))
		if err != nil {
			return nil, func() {}, err
		}
		impl.snapshotCompactionDisabled = true
		db := driverbase.NewDatabase(impl)
		conn, err := db.Open(ctx)
		if err != nil {
			_ = db.Close(ctx)
			return nil, func() {}, err
		}
		return conn, func() { _ = conn.Close(ctx); _ = db.Close(ctx) }, nil
	}
	// Probing connections run until the foreign-index opens finish.
	var probing, foreign sync.WaitGroup
	for range 6 {
		probing.Go(func() {
			for !finished.Load() && time.Now().Before(deadline) {
				_, closeConn, err := open(nil)
				if err != nil {
					record("probe", err)
					continue
				}
				probes.Add(1)
				closeConn()
			}
		})
	}
	for range 3 {
		foreign.Go(func() {
			for range foreignOpens {
				if time.Now().After(deadline) {
					return
				}
				conn, closeConn, err := open(map[string]string{OptionStringForeignIndexesMode: "unmanaged", OptionStringForeignIndexes: "true"})
				if err != nil {
					record("foreign open", err)
					continue
				}
				opens.Add(1)
				if err := drainQuery(context.Background(), conn, "SELECT 1"); err != nil {
					record("foreign query", err)
				}
				closeConn()
			}
		})
	}
	foreign.Wait()
	finished.Store(true)
	probing.Wait()
	t.Logf("%d probing opens, %d foreign-index opens, %d failures", probes.Load(), opens.Load(), failures.Load())
	if failures.Load() != 0 {
		var counts []string
		for key, n := range kinds {
			counts = append(counts, fmt.Sprintf("%6d  %s", n, key))
		}
		sort.Strings(counts)
		t.Fatalf("%d failures by kind:\n%s\nfirst of each kind:\n%s", failures.Load(), strings.Join(counts, "\n"), strings.Join(examples, "\n"))
	}
	if probes.Load() == 0 || opens.Load() == 0 {
		t.Fatal("no concurrent opens ran")
	}
	if err := h.setConnOption(OptionStringForeignIndexesMode, "unmanaged"); err != nil {
		t.Fatal(err)
	}
	if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	if got := foreignTables(h); got != "app_idx" {
		t.Fatalf("redis_foreign tables %q, want only app_idx", got)
	}
}

// A registration in the other ownership mode no longer fails the open of a
// foreign-index connection; only statements that name it fail (#811).
func TestForeignDiscoveryLeavesOtherModeRegistrations(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	if h.isFlex() {
		t.Skip("Flex mode refuses managed foreign copies")
	}
	createAppIndex(t, raw, "copy_idx", 1)
	if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT n FROM redis_foreign.copy_idx", "1")
	createAppIndex(t, raw, "live_idx", 2)

	// The DuckDB extension's form: database options, unmanaged mode.
	u, err := openForeignHarness(t, openForeignDB(t, map[string]string{OptionStringForeignIndexesMode: "unmanaged", OptionStringForeignIndexes: "true"}))
	if err != nil {
		t.Fatalf("opening an unmanaged foreign-index connection: %v", err)
	}
	u.expectRows("SELECT n FROM redis_foreign.live_idx", "2")
	u.expectError("SELECT n FROM redis_foreign.copy_idx", "ownership mode differs")
	u.expectError("SELECT n FROM redis_foreign.live_idx JOIN redis_foreign.copy_idx USING (n)", "ownership mode differs")
	if got, want := foreignTables(u), "copy_idx live_idx"; got != want {
		t.Fatalf("redis_foreign tables %q, want %q", got, want)
	}

	// And the reverse: a managed-mode connection opens beside the unmanaged
	// registration, and fails only statements that name it.
	m, err := openForeignHarness(t, openForeignDB(t, map[string]string{OptionStringForeignIndexes: "true"}))
	if err != nil {
		t.Fatalf("opening a managed foreign-index connection: %v", err)
	}
	m.expectRows("SELECT n FROM redis_foreign.copy_idx", "1")
	m.expectError("SELECT n FROM redis_foreign.live_idx", "ownership mode differs")
	// The registration can still be dropped, and then imported in this mode.
	u.exec("DROP TABLE redis_foreign.live_idx")
	if err := m.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	m.expectRows("SELECT n FROM redis_foreign.live_idx", "2")
}
