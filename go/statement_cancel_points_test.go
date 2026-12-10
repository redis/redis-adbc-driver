// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// callerStopMark marks one ExecuteUpdate's caller context, so the hook counts
// only commands that statement sends (not other connections' traffic).
type callerStopMark struct{}

// expiringContext is a caller context whose deadline passes exactly when the
// hook expires it: Err is then context.DeadlineExceeded, as for a timer, but
// at a chosen command rather than at a wall-clock time. Its AfterFunc lets the
// context package stop derived contexts synchronously, as cancel does.
type expiringContext struct {
	context.Context
	deadline time.Time
	done     chan struct{}
	mu       sync.Mutex
	expired  bool
	after    map[*func()]struct{}
}

func newExpiringContext(parent context.Context) *expiringContext {
	return &expiringContext{Context: parent, deadline: time.Now().Add(time.Hour), done: make(chan struct{}), after: map[*func()]struct{}{}}
}
func (c *expiringContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *expiringContext) Done() <-chan struct{}       { return c.done }
func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}
func (c *expiringContext) AfterFunc(f func()) (stop func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.expired {
		go f()
		return func() bool { return false }
	}
	key := &f
	c.after[key] = struct{}{}
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.after[key]
		delete(c.after, key)
		return ok
	}
}
func (c *expiringContext) expire() {
	c.mu.Lock()
	if c.expired {
		c.mu.Unlock()
		return
	}
	c.expired = true
	close(c.done)
	after := c.after
	c.after = nil
	c.mu.Unlock()
	for f := range after {
		(*f)()
	}
}

// callerStopHook stops the caller's context (cancel, or deadline expiry) just
// before the statement's point-th Redis command or pipeline, so that command
// and everything after it on the caller's contexts see a done context. It
// records the stopped command and its stack for a failure report. The hook
// sends, retries and replays nothing itself.
type callerStopHook struct {
	mu      sync.Mutex
	clients map[goredis.UniversalClient]bool
	point   int
	seen    int
	stop    func()
	fired   bool
	at      string // the command (or pipeline) the stop landed before
	stack   []byte
}

func (h *callerStopHook) install(c goredis.UniversalClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.clients[c] {
		h.clients[c] = true
		addTestHook(c, h)
	}
}

func (h *callerStopHook) arm(point int, stop func()) {
	h.mu.Lock()
	h.point, h.seen, h.stop, h.fired, h.at, h.stack = point, 0, stop, false, "", nil
	h.mu.Unlock()
}

// disarm reports whether the stop fired, before which command, and its stack.
func (h *callerStopHook) disarm() (bool, string, []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.point, h.stop = 0, nil
	return h.fired, h.at, h.stack
}

func (h *callerStopHook) step(ctx context.Context, cmds ...goredis.Cmder) {
	if ctx.Value(callerStopMark{}) == nil {
		return
	}
	h.mu.Lock()
	h.seen++
	fire := h.point != 0 && h.seen == h.point && ctx.Err() == nil
	stop := h.stop
	if fire {
		h.fired, h.at, h.stack = true, callerStopCommands(cmds), debug.Stack()
	}
	h.mu.Unlock()
	if fire {
		stop()
	}
}

// callerStopCommands names a command or pipeline, with an FCALL's function.
func callerStopCommands(cmds []goredis.Cmder) string {
	names := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		name, args := strings.ToUpper(cmd.Name()), cmd.Args()
		if (name == "FCALL" || name == "FCALL_RO") && len(args) > 1 {
			name += " " + fmt.Sprint(args[1])
		}
		names = append(names, name)
	}
	if len(names) > 1 {
		return "pipeline[" + strings.Join(names, ", ") + "]"
	}
	return strings.Join(names, "")
}

func (h *callerStopHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *callerStopHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		h.step(ctx, cmd)
		return next(ctx, cmd)
	}
}
func (h *callerStopHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		h.step(ctx, cmds...)
		return next(ctx, cmds)
	}
}

// callerStopCase is one managed ExecuteUpdate for sweepCallerStops.
type callerStopCase struct {
	// statement makes a fresh statement on the swept connection, after any
	// setup the run needs (which the hook does not count).
	statement func() adbc.StatementWithContext
	// run, instead of statement, calls a package-level API with the caller's
	// context; the hook then counts the commands of every client it dials.
	// setup, when set, prepares each run before its state is read.
	run   func(ctx context.Context) (int64, error)
	setup func()
	// state reads the target's observable state; done is that state after a
	// successful run from before, which reports affected rows.
	state    func() string
	done     func(before string) string
	affected int64
	// check, when set, inspects each run beyond state (for example, the
	// table's layout or a prepared operation's handle), given the run's error.
	check func(before, after string, err error)
	// reset, when set, restores the starting state after each run (for
	// example, drops a table that the run created).
	reset func(after string)
	// sourceWrites marks writes to application-owned HASHes (live and
	// unmanaged tables), applied in place without publication: a stopped run
	// may have applied its acknowledged writes, so a refused run leaves the
	// state before or done, never partial.
	sourceWrites bool
	// stoppedState, when set, decides which states a refused run may leave:
	// application-owned creation and replacement take steps that are not
	// atomic (an index, a registration, guarded deletes, rows), and a stopped
	// run may keep the steps it completed, in order.
	stoppedState func(before, after string) bool
}

// sweepCallerStops runs c once per stop point: by cancel, then by a deadline
// that expires at a chosen command, it stops the caller before the run's
// point-th Redis command (1, 2, ...) until a run completes without reaching
// its point. A stopped run fails with CANCELLED or TIMEOUT and SQLSTATE 57014
// and leaves the target as it was, never with a bare context error. A stop that
// lands after the outcome is durable may still succeed, and an unknown
// publication outcome keeps its IO diagnostics; either leaves the target
// before or done, never partial. Input is not replayed and no admission pin
// remains.
func sweepCallerStops(t *testing.T, h *sqlHarness, raw *goredis.Client, c callerStopCase) {
	t.Helper()
	hook := &callerStopHook{clients: map[goredis.UniversalClient]bool{}}
	if c.run != nil {
		install := hook.install
		if !testHookDialed.CompareAndSwap(nil, &install) {
			t.Fatal("another sweep holds the dial hook")
		}
		defer testHookDialed.Store(nil)
	}
	for _, stopBy := range []string{"cancel", "deadline"} {
		want := map[string]adbc.Status{"cancel": adbc.StatusCancelled, "deadline": adbc.StatusTimeout}[stopBy]
		points := 0
		for point := 1; ; point++ {
			if point > 2000 {
				t.Fatal("statement never completed without reaching the stop point")
			}
			var st adbc.StatementWithContext
			if c.run == nil {
				st = c.statement()
			} else if c.setup != nil {
				c.setup()
			}
			before := c.state()
			base := context.WithValue(h.ctx, callerStopMark{}, true)
			caller, cancel := context.WithCancel(base)
			stop := func() { cancel() }
			if stopBy == "deadline" {
				expiring := newExpiringContext(base)
				caller, stop = expiring, expiring.expire
			}
			var n int64
			var err error
			if c.run != nil {
				hook.arm(point, stop)
				n, err = c.run(caller)
			} else {
				impl := st.(*statementImpl)
				ctx, transport := impl.conn.executionContext(caller)
				hook.install(impl.conn.store.client)
				hook.install(transport.client)
				hook.arm(point, stop)
				n, err = st.ExecuteUpdate(ctx)
				transport.finish()
			}
			fired, at, stack := hook.disarm()
			stop()
			cancel()
			if st != nil {
				_ = st.Close(h.ctx)
			}
			after := c.state()
			if c.check != nil {
				c.check(before, after, err)
			}
			if !fired {
				// Every command of the statement has been a stop point.
				if err != nil || n != c.affected || after != c.done(before) {
					t.Fatalf("unstopped run: %d %v, state %q -> %q", n, err, before, after)
				}
				if c.reset != nil {
					c.reset(after)
				}
				break
			}
			points++
			var ae adbc.Error
			switch {
			case err == nil:
				// Stopped only after its outcome was durable (cleanup).
				if n != c.affected || after != c.done(before) {
					t.Errorf("%s at command %d (%s) succeeded: %d rows, state %q -> %q", stopBy, point, at, n, before, after)
				}
			case isStatus(err, want) && asAdbc(err, &ae) && string(ae.SqlState[:]) == stateQueryCanceled:
				if c.stoppedState != nil && !c.stoppedState(before, after) ||
					c.stoppedState == nil && after != before && !(c.sourceWrites && after == c.done(before)) {
					t.Errorf("%s at command %d (%s) failed but changed state %q -> %q: %v", stopBy, point, at, before, after, err)
				}
			case isStatus(err, adbc.StatusIO) && strings.Contains(err.Error(), "outcome is unknown"):
				// Indeterminate publication keeps its diagnostics; never replayed.
				if after != before && after != c.done(before) {
					t.Errorf("%s at command %d (%s): unknown outcome left partial state %q -> %q", stopBy, point, at, before, after)
				}
			default:
				t.Errorf("%s at statement command %d (%s): want %v/57014, got %T: %v\n%s", stopBy, point, at, want, err, err, stack)
			}
			if c.reset != nil {
				c.reset(after)
			}
			if h.afterExec != nil {
				h.afterExec() // drain compaction between runs, never during one
			}
			noAdmissionPins(t, h, raw)
		}
		if points == 0 {
			t.Fatalf("%s: no statement command was reached", stopBy)
		}
		t.Logf("%s: stopped at each of %d statement commands", stopBy, points)
	}
}

func plusOne(s string) string {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(fmt.Sprintf("not a count: %q", s))
	}
	return strconv.Itoa(n + 1)
}

// tableRows is the row count of table through h's connection, or "absent"
// once it does not exist (42P01).
func tableRows(h *sqlHarness, table string) string {
	h.t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, "SELECT COUNT(*) FROM "+table); err != nil {
		h.t.Fatal(err)
	}
	rdr, _, err := st.ExecuteQuery(h.ctx)
	if sqlState(err) == stateUndefinedTable {
		return "absent"
	}
	if err != nil {
		h.t.Fatalf("count %s: %v", table, err)
	}
	defer rdr.Release()
	if !rdr.Next() || rdr.RecordBatch().NumRows() != 1 {
		h.t.Fatalf("count %s: no row (%v)", table, rdr.Err())
	}
	return rdr.RecordBatch().Column(0).ValueStr(0)
}

// A caller cancel or deadline that reaches a managed Arrow append or replace
// at any of its Redis commands (admission, private workspace and descriptor
// staging, row batches, final index, validation, metadata pruning,
// publication) fails it with CANCELLED or TIMEOUT and SQLSTATE 57014, never
// with a bare context error (TestManagedStatementTimeoutArrow's CI flake).
func TestManagedArrowCallerStopAtEveryCommand(t *testing.T) {
	for _, ingest := range []struct{ mode, table string }{
		{adbc.OptionValueIngestModeAppend, "t"}, {adbc.OptionValueIngestModeReplace, "r"},
	} {
		t.Run(ingest.mode, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE " + ingest.table + "(id BIGINT NOT NULL)")
			h.exec("INSERT INTO " + ingest.table + " VALUES (1),(2)")
			conn := admissionConnection(t, db)
			id := int64(1000)
			done := plusOne
			if ingest.mode == adbc.OptionValueIngestModeReplace {
				done = func(string) string { return "1" }
			}
			sweepCallerStops(t, h, raw, callerStopCase{
				statement: func() adbc.StatementWithContext {
					id++
					st, _ := admissionStatement(t, conn, ingest.table, ingest.mode, id, nil)
					return st
				},
				state:    func() string { return tableRows(h, ingest.table) },
				done:     done,
				affected: 1,
			})
		})
	}
}

// The same holds when the Arrow ingestion creates its target: create and
// create_append into a new managed table, and the connection's temporary
// table (adbc.ingest.temporary), created, appended to or replaced. A stopped
// creation publishes no table.
func TestManagedArrowCreateCallerStopAtEveryCommand(t *testing.T) {
	for _, ingest := range []struct {
		name, mode string
		temporary  bool
	}{
		{"create", adbc.OptionValueIngestModeCreate, false},
		{"create_append", adbc.OptionValueIngestModeCreateAppend, false},
		{"temporary_create", adbc.OptionValueIngestModeCreate, true},
		{"temporary_create_append", adbc.OptionValueIngestModeCreateAppend, true},
		{"temporary_append", adbc.OptionValueIngestModeAppend, true},
		{"temporary_replace", adbc.OptionValueIngestModeReplace, true},
	} {
		t.Run(ingest.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			conn := admissionConnection(t, db)
			// Temporary tables are visible only to their own connection.
			view, target := h, "c"
			if ingest.temporary {
				view, target = &sqlHarness{t: t, ctx: h.ctx, conn: conn}, "pg_temp.c"
			}
			c := callerStopCase{
				state:    func() string { return tableRows(view, target) },
				done:     func(string) string { return "1" },
				affected: 1,
				reset: func(after string) {
					if after != "absent" {
						view.exec("DROP TABLE " + target)
					}
				},
			}
			switch ingest.mode {
			case adbc.OptionValueIngestModeAppend:
				view.exec("CREATE TEMP TABLE c(id BIGINT NOT NULL)")
				c.done, c.reset = plusOne, nil
			case adbc.OptionValueIngestModeReplace:
				// Two rows before every run, so that a replace (one row) shows.
				view.exec("CREATE TEMP TABLE c(id BIGINT NOT NULL)")
				view.exec("INSERT INTO c VALUES (1), (2)")
				c.reset = func(after string) {
					if after == "1" {
						view.exec("INSERT INTO c VALUES (2)")
					}
				}
			}
			id := int64(1000)
			c.statement = func() adbc.StatementWithContext {
				id++
				st, _ := admissionStatement(t, conn, "c", ingest.mode, id, nil)
				if ingest.temporary {
					if err := st.SetOption(h.ctx, adbc.OptionValueIngestTemporary, adbc.OptionValueEnabled); err != nil {
						t.Fatal(err)
					}
				}
				return st
			}
			sweepCallerStops(t, h, raw, c)
		})
	}
}

// A caller cancel or deadline that reaches managed SQL DML (INSERT, UPDATE,
// DELETE, MERGE) at any of its Redis commands fails it with CANCELLED or
// TIMEOUT and SQLSTATE 57014, never with a bare context error, and publishes
// nothing. Compaction drains between runs, so per-run DELETE setup stays
// below the segment admission limit.
func TestManagedDMLCallerStopAtEveryCommand(t *testing.T) {
	for _, dml := range []struct {
		name  string
		sql   func(id int64) string
		setup func(h *sqlHarness, id int64)
		state string
	}{
		{name: "insert", state: "SELECT COUNT(*) FROM d",
			sql: func(id int64) string { return fmt.Sprintf("INSERT INTO d (id, v) VALUES (%d, 0)", id) }},
		{name: "update", state: "SELECT v FROM d WHERE id = 1",
			sql: func(int64) string { return "UPDATE d SET v = v + 1 WHERE id = 1" }},
		{name: "delete", state: "SELECT COUNT(*) FROM d",
			setup: func(h *sqlHarness, id int64) { h.exec(fmt.Sprintf("INSERT INTO d (id, v) VALUES (%d, 0)", id)) },
			sql:   func(id int64) string { return fmt.Sprintf("DELETE FROM d WHERE id = %d", id) }},
		{name: "merge", state: "SELECT v FROM d WHERE id = 2",
			sql: func(int64) string {
				return "MERGE INTO d USING (SELECT 2 AS id) s ON d.id = s.id " +
					"WHEN MATCHED THEN UPDATE SET v = d.v + 1 WHEN NOT MATCHED THEN INSERT (id, v) VALUES (s.id, 1)"
			}},
	} {
		t.Run(dml.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, true)
			h.exec("CREATE TABLE d(id BIGINT NOT NULL, v BIGINT NOT NULL, n BIGINT GENERATED BY DEFAULT AS IDENTITY)")
			h.exec("INSERT INTO d (id, v) VALUES (1, 0), (2, 0)")
			conn := admissionConnection(t, db)
			delta := plusOne
			if dml.name == "delete" {
				delta = func(before string) string {
					n, _ := strconv.Atoi(before)
					return strconv.Itoa(n - 1)
				}
			}
			id := int64(1000)
			sweepCallerStops(t, h, raw, callerStopCase{
				statement: func() adbc.StatementWithContext {
					id++
					if dml.setup != nil {
						dml.setup(h, id)
					}
					st, err := conn.NewStatement(h.ctx)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = st.Close(context.Background()) })
					if err := st.SetSqlQuery(h.ctx, dml.sql(id)); err != nil {
						t.Fatal(err)
					}
					return st
				},
				state: func() string {
					got, _ := h.query(dml.state)
					if len(got) != 1 {
						t.Fatalf("%s: %q", dml.state, got)
					}
					return got[0]
				},
				done:     delta,
				affected: 1,
			})
		})
	}
}

// callerStopSQL is a statement on conn for query (empty for an operation
// action), with options set.
func callerStopSQL(t *testing.T, conn adbc.ConnectionWithContext, query string, options map[string]string) adbc.StatementWithContext {
	t.Helper()
	st, err := conn.NewStatement(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close(context.Background()) })
	for k, v := range options {
		if err := st.SetOption(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	if query != "" {
		if err := st.SetSqlQuery(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// Managed ALTER TABLE stages its private descriptor through the guarded
// workspace. A definition-only change shares the published rows and index;
// a conversion stages a replacement layout (fresh rows and index); with
// adbc.redis.rename_rekey, RENAME TO also allocates a fresh layout. A caller
// cancel or deadline at any Redis command of each fails it with CANCELLED or
// TIMEOUT and SQLSTATE 57014, never with a bare context error, and publishes
// neither its definition nor its layout.
func TestManagedAlterCallerStopAtEveryCommand(t *testing.T) {
	swap := map[string]string{"t": "u", "u": "t"}
	for _, c := range []struct {
		name    string
		options map[string]string
		// sql is run k's ALTER from the table's state; done is the state after
		// it succeeds; table names the table a state describes.
		sql          func(state string, k int) string
		state        func(h *sqlHarness) string
		done         func(before string, k int) string
		table        func(state string) string
		sharesLayout bool
		// flexRefuses names the operation Flex mode refuses for this ALTER.
		flexRefuses string
	}{
		{
			name: "definition_only",
			sql:  func(_ string, k int) string { return "ALTER TABLE t ALTER COLUMN v SET DEFAULT " + strconv.Itoa(k) },
			state: func(h *sqlHarness) string {
				got, _ := h.query("SELECT column_default FROM information_schema.columns WHERE table_name='t' AND column_name='v'")
				return strings.Join(got, ",")
			},
			done:         func(_ string, k int) string { return strconv.Itoa(k) },
			table:        func(string) string { return "t" },
			sharesLayout: true,
			flexRefuses:  "ALTER TABLE",
		},
		{
			name: "rewrite",
			sql:  func(string, int) string { return "ALTER TABLE t ALTER COLUMN v TYPE BIGINT USING v + 1" },
			state: func(h *sqlHarness) string {
				got, _ := h.query("SELECT COUNT(*), SUM(v) FROM t")
				return got[0]
			},
			done: func(before string, _ int) string {
				count, sum, _ := strings.Cut(before, "|")
				n, _ := strconv.Atoi(sum)
				return count + "|" + strconv.Itoa(n+2)
			},
			table:       func(string) string { return "t" },
			flexRefuses: "ALTER TABLE",
		},
		{
			name:    "rekey",
			options: map[string]string{OptionStringRenameRekey: "true"},
			sql: func(state string, _ int) string {
				from, _, _ := strings.Cut(state, ":")
				return "ALTER TABLE " + from + " RENAME TO " + swap[from]
			},
			state: func(h *sqlHarness) string {
				var names []string
				for _, name := range []string{"t", "u"} {
					if n := tableRows(h, name); n != "absent" {
						names = append(names, name+":"+n)
					}
				}
				return strings.Join(names, ",")
			},
			done: func(before string, _ int) string {
				from, rows, _ := strings.Cut(before, ":")
				return swap[from] + ":" + rows
			},
			table: func(state string) string { from, _, _ := strings.Cut(state, ":"); return from },
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE t(id BIGINT NOT NULL, v BIGINT)")
			h.exec("INSERT INTO t VALUES (1, 0), (2, 0)")
			conn := admissionConnection(t, db)
			for k, v := range c.options {
				if err := conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, k, v); err != nil {
					t.Fatal(err)
				}
			}
			if c.flexRefuses != "" && h.isFlex() {
				before := c.state(h)
				_, err := callerStopSQL(t, conn, c.sql(before, 0), nil).ExecuteUpdate(h.ctx)
				if after := c.state(h); after != before {
					t.Fatalf("refused ALTER changed state %q -> %q", before, after)
				}
				skipFlexRefusal(t, true, err, c.flexRefuses)
			}
			inspect := snapshotTestStore(t, raw)
			layout := func(table string) string {
				t.Helper()
				ctx, pin, err := inspect.acquireSnapshotMode(h.ctx, false)
				if err != nil {
					t.Fatal(err)
				}
				defer pin.release()
				meta, err := inspect.getTable(ctx, defaultSchema, table)
				if err != nil {
					t.Fatalf("table %q: %v", table, err)
				}
				return meta.prefix() + " " + meta.index() + " " + meta.SnapshotLineage
			}
			shape := layout("t")
			k := 0
			sweepCallerStops(t, h, raw, callerStopCase{
				statement: func() adbc.StatementWithContext {
					k++
					return callerStopSQL(t, conn, c.sql(c.state(h), k), nil)
				},
				state:    func() string { return c.state(h) },
				done:     func(before string) string { return c.done(before, k) },
				affected: -1,
				check: func(before, after string, _ error) {
					// The layout changes exactly when a replacing ALTER published.
					now := layout(c.table(after))
					if replaced := after != before && !c.sharesLayout; replaced == (now == shape) {
						t.Errorf("run %d: layout %q -> %q, state %q -> %q", k, shape, now, before, after)
					}
					shape = now
				},
			})
		})
	}
}

// A prepared managed operation (adbc.redis.operation_action=prepare) stages
// SQL or Arrow work under a handle without publishing; status reads it,
// resume publishes it and abort retires it. A caller cancel or deadline at any
// Redis command of each action fails it with CANCELLED or TIMEOUT and
// SQLSTATE 57014, never with a bare context error (the resume takeover's
// metadata reload). A stopped preparation publishes nothing, a stopped resume
// publishes completely or not at all, and a stopped abort leaves the
// operation open; abort then retires it.
func TestManagedOperationCallerStopAtEveryCommand(t *testing.T) {
	for _, action := range []string{"prepare_sql", "prepare_arrow", "status", "resume", "abort"} {
		t.Run(action, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE t(id BIGINT NOT NULL)")
			h.exec("INSERT INTO t VALUES (1), (2)")
			conn := admissionConnection(t, db)
			s := callerStopSQL(t, conn, "", nil).(*statementImpl).conn.store
			operation := func(action, handle string) adbc.StatementWithContext {
				return callerStopSQL(t, conn, "", map[string]string{OptionStringOperationAction: action, OptionStringOperationHandle: handle})
			}
			prepare := func(arrow bool) *statementImpl {
				if !arrow {
					return callerStopSQL(t, conn, "INSERT INTO t VALUES (3)", map[string]string{OptionStringOperationAction: "prepare"}).(*statementImpl)
				}
				st, _ := admissionStatement(t, conn, "t", adbc.OptionValueIngestModeAppend, 3, nil)
				if err := st.SetOption(h.ctx, OptionStringOperationAction, "prepare"); err != nil {
					t.Fatal(err)
				}
				return st.(*statementImpl)
			}
			opState := func(handle string) string {
				t.Helper()
				if handle == "" {
					return "none"
				}
				status, err := s.snapshotOperationStatus(h.ctx, handle)
				if isStatus(err, adbc.StatusNotFound) {
					return "missing"
				}
				if err != nil {
					t.Fatal(err)
				}
				return status.State
			}
			retire := func(handle string) {
				t.Helper()
				switch opState(handle) {
				case "none", "missing", "committed", "aborted":
					return
				}
				if _, err := operation("abort", handle).ExecuteUpdate(h.ctx); err != nil {
					t.Fatalf("abort %s: %v", handle, err)
				}
				if got := opState(handle); got != "aborted" {
					t.Fatalf("abort %s left state %s", handle, got)
				}
			}
			ready := func(arrow bool) string {
				t.Helper()
				st := prepare(arrow)
				if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != 0 {
					t.Fatal("prepare", n, err)
				}
				if got := opState(st.operationHandle); got != "ready" {
					t.Fatalf("prepared operation is %s", got)
				}
				return st.operationHandle
			}
			// settled is the operation's state once published or retired, else open.
			settled := func(handle string) string {
				switch got := opState(handle); got {
				case "committed", "aborted":
					return got
				}
				return "open"
			}
			rows := func(state string) string { n, _, _ := strings.Cut(state, " "); return n }
			var handle string
			var c callerStopCase
			switch action {
			case "prepare_sql", "prepare_arrow":
				var last *statementImpl
				c = callerStopCase{
					statement: func() adbc.StatementWithContext {
						last = prepare(action == "prepare_arrow")
						return last
					},
					state: func() string { return tableRows(h, "t") },
					done:  func(before string) string { return before },
					check: func(_, _ string, err error) {
						got := opState(last.operationHandle)
						if err == nil && got != "ready" || got == "committed" {
							t.Errorf("prepared operation %q is %s after %v", last.operationHandle, got, err)
						}
						retire(last.operationHandle)
					},
				}
			case "status":
				handle = ready(false)
				t.Cleanup(func() { retire(handle) })
				c = callerStopCase{
					statement: func() adbc.StatementWithContext { return operation("status", handle) },
					state:     func() string { return tableRows(h, "t") + " " + opState(handle) },
					done:      func(before string) string { return before },
					check: func(_, _ string, err error) {
						if err != nil && strings.Contains(err.Error(), "outcome is unknown") {
							t.Errorf("status reported an unknown outcome: %v", err)
						}
					},
				}
			case "resume", "abort":
				want := map[string]string{"resume": "committed", "abort": "aborted"}[action]
				c = callerStopCase{
					statement: func() adbc.StatementWithContext {
						handle = ready(false)
						return operation(action, handle)
					},
					state: func() string { return tableRows(h, "t") + " " + settled(handle) },
					done: func(before string) string {
						if action == "resume" {
							return plusOne(rows(before)) + " " + want
						}
						return rows(before) + " " + want
					},
					check: func(_, _ string, _ error) { retire(handle) },
				}
				if action == "resume" {
					c.affected = 1
				}
			}
			sweepCallerStops(t, h, raw, c)
			if strings.HasPrefix(action, "prepare") {
				// Operations prepared on the swept connection still publish.
				before := tableRows(h, "t")
				if n, err := operation("resume", ready(action == "prepare_arrow")).ExecuteUpdate(h.ctx); err != nil || n != 1 {
					t.Fatal("resume", n, err)
				}
				h.expectRows("SELECT COUNT(*) FROM t", plusOne(before))
			}
		})
	}
}

// Managed RENAME COLUMN, CREATE INDEX and SQL CREATE TEMPORARY TABLE each
// stage their own descriptor change. A caller cancel or deadline at any of
// their Redis commands fails them with CANCELLED or TIMEOUT and SQLSTATE
// 57014, never with a bare context error, and publishes nothing.
func TestManagedDDLCallerStopAtEveryCommand(t *testing.T) {
	for _, ddl := range []string{"rename_column", "create_index", "create_temporary_table"} {
		t.Run(ddl, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE t(id BIGINT NOT NULL, v BIGINT NOINDEX)")
			h.exec("INSERT INTO t VALUES (1, 0), (2, 0)")
			conn := admissionConnection(t, db)
			var sql func() string
			// flexRefuses names the operation Flex mode refuses for this DDL.
			var flexRefuses string
			c := callerStopCase{affected: -1}
			switch ddl {
			case "rename_column":
				flexRefuses = "ALTER TABLE"
				// The column alternates between v and w.
				c.state = func() string {
					got, _ := h.query("SELECT column_name FROM information_schema.columns WHERE table_name='t' ORDER BY ordinal_position")
					return strings.Join(got, ",")
				}
				swap := strings.NewReplacer(",v", ",w", ",w", ",v")
				c.done = func(before string) string { return swap.Replace(before) }
				sql = func() string {
					if strings.HasSuffix(c.state(), ",v") {
						return "ALTER TABLE t RENAME COLUMN v TO w"
					}
					return "ALTER TABLE t RENAME COLUMN w TO v"
				}
			case "create_index":
				flexRefuses = "CREATE INDEX"
				c.state = func() string {
					indexed, _ := h.query("SELECT is_indexed FROM information_schema.columns WHERE table_name='t' AND column_name='v'")
					named, _ := h.query("SELECT COUNT(*) FROM pg_indexes WHERE indexname='t_v'")
					return strings.Join(append(indexed, named...), " ")
				}
				c.done = func(string) string { return "YES 1" }
				c.reset = func(after string) {
					if after == "YES 1" {
						h.exec("DROP INDEX t_v")
					}
				}
				sql = func() string { return "CREATE INDEX t_v ON t(v)" }
			case "create_temporary_table":
				// Temporary tables are visible only to their own connection.
				own := &sqlHarness{t: t, ctx: h.ctx, conn: conn}
				c.state = func() string { return tableRows(own, "pg_temp.c") }
				c.done = func(string) string { return "0" }
				c.reset = func(after string) {
					if after != "absent" {
						own.exec("DROP TABLE pg_temp.c")
					}
				}
				sql = func() string { return "CREATE TEMPORARY TABLE c(id BIGINT)" }
			}
			if flexRefuses != "" && h.isFlex() {
				before := c.state()
				_, err := callerStopSQL(t, conn, sql(), nil).ExecuteUpdate(h.ctx)
				if after := c.state(); after != before {
					t.Fatalf("refused %s changed state %q -> %q", ddl, before, after)
				}
				skipFlexRefusal(t, true, err, flexRefuses)
			}
			c.statement = func() adbc.StatementWithContext { return callerStopSQL(t, conn, sql(), nil) }
			sweepCallerStops(t, h, raw, c)
		})
	}
}

// SQL DML and Arrow append on application-owned tables (live tables and
// explicit unmanaged registrations) write the original HASHes in place,
// without managed publication. A caller cancel or deadline at any of their
// Redis commands fails them with CANCELLED or TIMEOUT and SQLSTATE 57014,
// never with a bare context error or a plain IO error. Each run writes one
// row, so a stopped run leaves it as before or written, never partial, and
// nothing is replayed.
func TestApplicationOwnedCallerStopAtEveryCommand(t *testing.T) {
	for _, owner := range []string{"live", "unmanaged"} {
		for _, write := range []string{"insert", "update", "delete", "arrow_append"} {
			t.Run(owner+"_"+write, func(t *testing.T) {
				var h *sqlHarness
				var raw *goredis.Client
				prefix, table, schema := "app:", "live", "public"
				if owner == "live" {
					h, raw, _ = newSnapshotHarnessMode(t, false, false)
					prefix, table, schema = "liveapp:", "redis_live.live", liveSchema
					if err := raw.HSet(h.ctx, prefix+"seed", "n", "10").Err(); err != nil {
						t.Fatal(err)
					}
					registerLiveOrSkipFlex(t, h, h.ctx, unmanagedArrowDatabaseOptions(), HashAdoptOptions{Prefix: prefix, Table: "live", Types: map[string]string{"n": "BIGINT"}, Apply: true})
					t.Cleanup(func() { _ = UnregisterLiveHashes(h.ctx, unmanagedArrowDatabaseOptions(), "live") })
					if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringLiveTables, "true"); err != nil {
						t.Fatal(err)
					}
				} else {
					h, raw, _ = unmanagedIngestFixture(t, false)
					prefix += "x"
				}
				exists := func(key string) string { return strconv.FormatInt(raw.Exists(h.ctx, key).Val(), 10) }
				id := int64(1000)
				key := func() string { return prefix + strconv.FormatInt(id, 10) }
				c := callerStopCase{affected: 1, sourceWrites: true}
				switch write {
				case "insert", "arrow_append":
					c.state = func() string { return exists(key()) }
					c.done = func(string) string { return "1" }
				case "update":
					seed := strings.TrimSuffix(prefix, "x") + "seed"
					c.state = func() string { return raw.HGet(h.ctx, seed, "n").Val() }
					c.done = plusOne
				case "delete":
					c.state = func() string { return exists(key()) }
					c.done = func(string) string { return "0" }
				}
				c.statement = func() adbc.StatementWithContext {
					id++
					switch write {
					case "insert":
						return callerStopSQL(t, h.conn, fmt.Sprintf("INSERT INTO %s(__key, n) VALUES ('%s', 1)", table, key()), nil)
					case "update":
						seed := strings.TrimSuffix(prefix, "x") + "seed"
						return callerStopSQL(t, h.conn, fmt.Sprintf("UPDATE %s SET n = n + 1 WHERE __key = '%s'", table, seed), nil)
					case "delete":
						if err := raw.HSet(h.ctx, key(), "n", "0").Err(); err != nil {
							t.Fatal(err)
						}
						return callerStopSQL(t, h.conn, fmt.Sprintf("DELETE FROM %s WHERE __key = '%s'", table, key()), nil)
					}
					st, _ := unmanagedArrowInput(t, h, schema, adbc.OptionValueIngestModeAppend, []string{key()}, []int64{1})
					return st
				}
				sweepCallerStops(t, h, raw, c)
			})
		}
	}
}

// The package-level operation APIs (PrepareCopyHashes, PrepareAdoptHashes,
// PrepareForeignIndexRefresh, GetOperationStatus, ResumeOperation and
// AbortOperation) dial their own connection with the caller's context. A
// caller cancel or deadline at any of their Redis commands fails them with
// CANCELLED or TIMEOUT and SQLSTATE 57014, never with a bare context error.
// A preparation never publishes, a resume publishes completely or not at
// all, and a stopped abort leaves the operation open; every operation the
// sweep makes is retired.
func TestOperationAPICallerStopAtEveryCommand(t *testing.T) {
	for _, api := range []string{"prepare_copy", "prepare_adopt", "prepare_foreign", "status", "resume", "abort"} {
		t.Run(api, func(t *testing.T) {
			h, raw, _ := newSnapshotHarnessMode(t, false, false)
			options := unmanagedArrowDatabaseOptions()
			for i, v := range []string{"1", "2"} {
				if err := raw.HSet(h.ctx, "opsrc:"+strconv.Itoa(i), "v", v).Err(); err != nil {
					t.Fatal(err)
				}
			}
			index := "opsrc_idx"
			if err := raw.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, "opsrc:", "SCHEMA", "v", "NUMERIC").Err(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = raw.Do(context.Background(), "FT.DROPINDEX", index).Err() })
			s := snapshotTestStore(t, raw)
			if err := s.awaitIndexReady(h.ctx, index); err != nil {
				t.Fatal(err)
			}
			copyTo := func(table string) HashCopyOptions {
				return HashCopyOptions{Prefix: "opsrc:", Table: table, Types: map[string]string{"v": "BIGINT"}}
			}
			// handleOf is the operation a prepare or its error names.
			handleOf := func(status *SnapshotOperationStatus, err error) string {
				var oe *SnapshotOperationError
				switch {
				case status != nil:
					return status.Handle
				case errors.As(err, &oe):
					return oe.Handle
				}
				return ""
			}
			opState := func(handle string) string {
				t.Helper()
				if handle == "" {
					return "none"
				}
				status, err := s.snapshotOperationStatus(h.ctx, handle)
				if isStatus(err, adbc.StatusNotFound) {
					return "missing"
				}
				if err != nil {
					t.Fatal(err)
				}
				return status.State
			}
			settled := func(handle string) string {
				switch got := opState(handle); got {
				case "committed", "aborted":
					return got
				}
				return "open"
			}
			retire := func(handle string) {
				t.Helper()
				switch opState(handle) {
				case "none", "missing", "committed", "aborted":
					return
				}
				if _, err := s.abortSnapshotOperation(h.ctx, handle); err != nil {
					t.Fatalf("abort %s: %v", handle, err)
				}
			}
			ready := func() string {
				t.Helper()
				_, status, err := PrepareCopyHashes(h.ctx, options, copyTo("r"), time.Hour)
				if err != nil || status == nil || status.State != "ready" {
					t.Fatal("prepare", status, err)
				}
				return status.Handle
			}
			var handle string
			var c callerStopCase
			switch api {
			case "prepare_copy", "prepare_adopt", "prepare_foreign":
				var last string
				c = callerStopCase{
					run: func(ctx context.Context) (int64, error) {
						var status *SnapshotOperationStatus
						var err error
						switch api {
						case "prepare_copy":
							_, status, err = PrepareCopyHashes(ctx, options, copyTo("p"), time.Hour)
						case "prepare_adopt":
							_, status, err = PrepareAdoptHashes(ctx, options, HashAdoptOptions{Prefix: "opsrc:", Table: "p", Types: map[string]string{"v": "BIGINT"}}, time.Hour)
						default:
							status, err = PrepareForeignIndexRefresh(ctx, options, index, time.Hour)
						}
						last = handleOf(status, err)
						if err != nil {
							return -1, err
						}
						return 0, nil
					},
					state: func() string { return tableRows(h, "p") },
					done:  func(before string) string { return before },
					check: func(_, _ string, err error) {
						got := opState(last)
						if err == nil && got != "ready" || got == "committed" {
							t.Errorf("prepared operation %q is %s after %v", last, got, err)
						}
						retire(last)
					},
				}
			case "status":
				handle = ready()
				t.Cleanup(func() { retire(handle) })
				c = callerStopCase{
					run: func(ctx context.Context) (int64, error) {
						if _, err := GetOperationStatus(ctx, options, handle); err != nil {
							return -1, err
						}
						return 0, nil
					},
					state: func() string { return tableRows(h, "r") + " " + opState(handle) },
					done:  func(before string) string { return before },
				}
			case "resume", "abort":
				want := map[string]string{"resume": "committed", "abort": "aborted"}[api]
				c = callerStopCase{
					run: func(ctx context.Context) (int64, error) {
						var status *SnapshotOperationStatus
						var err error
						if api == "resume" {
							status, err = ResumeOperation(ctx, options, handle)
						} else {
							status, err = AbortOperation(ctx, options, handle)
						}
						if err != nil {
							return -1, err
						}
						return status.AffectedRows, nil
					},
					state: func() string { return tableRows(h, "r") + " " + settled(handle) },
					done: func(string) string {
						if api == "resume" {
							return "2 " + want
						}
						return "absent " + want
					},
					check: func(_, _ string, _ error) { retire(handle) },
					reset: func(after string) {
						if strings.HasPrefix(after, "2 ") {
							h.exec("DROP TABLE r")
						}
					},
				}
				if api == "resume" {
					c.affected = 2
				}
			}
			if c.state == nil {
				t.Fatal("no case")
			}
			if api == "resume" || api == "abort" {
				// Each run resumes or aborts a fresh prepared copy.
				c.setup = func() { handle = ready() }
			}
			sweepCallerStops(t, h, raw, c)
		})
	}
}

// Arrow create, create_append (of a new table) and replace on
// application-owned tables (live tables and explicit unmanaged registrations)
// take steps that are not atomic: an index, a registration, guarded deletes
// of the old rows and the new rows. A caller cancel or deadline at any of
// their Redis commands fails them with CANCELLED or TIMEOUT and SQLSTATE 57014,
// keeping their phase and acknowledged details, never with a bare context
// error or a plain IO error. A stopped run keeps only the steps it completed,
// in order, and nothing is replayed. Each run has its own table, prefix and
// index, because a stopped live creation can retain its registration.
func TestApplicationOwnedCreateReplaceCallerStopAtEveryCommand(t *testing.T) {
	for _, owner := range []string{"live", "unmanaged"} {
		for _, mode := range []string{adbc.OptionValueIngestModeCreate, adbc.OptionValueIngestModeCreateAppend, adbc.OptionValueIngestModeReplace} {
			t.Run(owner+"_"+mode, func(t *testing.T) {
				h, raw, _ := newSnapshotHarnessMode(t, false, false)
				schema, sqlSchema := "public", ""
				if owner == "live" {
					enableLiveIngest(t, h)
					schema, sqlSchema = liveSchema, liveSchema+"."
				}
				options := unmanagedArrowDatabaseOptions()
				s := snapshotTestStore(t, raw)
				id := 0
				table := func() string { return "t" + strconv.Itoa(id) }
				prefix := func() string { return "ap" + strconv.Itoa(id) + ":" }
				index := func() string { return "ap" + strconv.Itoa(id) + "_idx" }
				exists := func(key string) string { return strconv.FormatInt(raw.Exists(h.ctx, key).Val(), 10) }
				indexExists := func(name string) string {
					if name != "" && raw.Do(h.ctx, "FT.INFO", name).Err() == nil {
						return "1"
					}
					return "0"
				}
				// liveState is the live registration's state and its index.
				liveState := func() (string, string) {
					_, r, err := s.readLiveRecord(h.ctx, liveRef{schema: liveSchema}, table())
					if isStatus(err, adbc.StatusNotFound) || sqlState(err) == stateUndefinedTable {
						return "absent", ""
					}
					if err != nil {
						t.Fatal(err)
					}
					return r.State, r.Meta.index()
				}
				// registered says whether SQL resolves the unmanaged table.
				registered := func() string {
					st, err := h.conn.NewStatement(h.ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer st.Close(h.ctx)
					if err := st.SetSqlQuery(h.ctx, "SELECT COUNT(*) FROM "+table()); err != nil {
						t.Fatal(err)
					}
					rdr, _, err := st.ExecuteQuery(h.ctx)
					if sqlState(err) == stateUndefinedTable {
						return "absent"
					}
					if rdr != nil {
						rdr.Release()
					}
					return "present"
				}
				input := func(mode string, key string, value int64) adbc.StatementWithContext {
					st, _ := unmanagedArrowInput(t, h, schema, mode, []string{key}, []int64{value})
					if err := st.SetOption(h.ctx, adbc.OptionKeyIngestTargetTable, table()); err != nil {
						t.Fatal(err)
					}
					return st
				}
				source := func(st adbc.StatementWithContext, cfg unmanagedIngestSource) {
					b, err := json.Marshal(cfg)
					if err != nil {
						t.Fatal(err)
					}
					option := OptionStringIngestUnmanagedSource
					if owner == "live" {
						option = OptionStringIngestLiveSource
					}
					if err := st.SetOption(h.ctx, option, string(b)); err != nil {
						t.Fatal(err)
					}
				}
				// seed makes the table a replacement replaces: one row, seed.
				seed := func() {
					t.Helper()
					if owner == "live" {
						st := input(adbc.OptionValueIngestModeCreate, prefix()+"seed", 9)
						source(st, unmanagedIngestSource{Prefix: prefix()})
						if _, err := st.ExecuteUpdate(h.ctx); err != nil {
							t.Fatal(err)
						}
						_ = st.Close(h.ctx)
						return
					}
					if err := raw.HSet(h.ctx, prefix()+"seed", "n", "10").Err(); err != nil {
						t.Fatal(err)
					}
					if err := raw.Do(h.ctx, "FT.CREATE", index(), "ON", "HASH", "PREFIX", 1, prefix(), "SCHEMA", "n", "NUMERIC").Err(); err != nil {
						t.Fatal(err)
					}
					if err := s.awaitIndexReady(h.ctx, index()); err != nil {
						t.Fatal(err)
					}
					if _, err := AdoptHashes(h.ctx, options, HashAdoptOptions{Mode: "unmanaged", Prefix: prefix(), Table: table(), Types: map[string]string{"n": "BIGINT"}, Apply: true}); err != nil {
						t.Fatal(err)
					}
				}
				c := callerStopCase{affected: 1, sourceWrites: true}
				if mode == adbc.OptionValueIngestModeReplace {
					// State: seed row, new row, index, and (live) registration.
					c.state = func() string {
						name := index()
						state := ""
						if owner == "live" {
							state, name = liveState()
							state = " " + state
						}
						return exists(prefix()+"seed") + " " + exists(prefix()+"new") + " " + indexExists(name) + state
					}
					c.done = func(before string) string { return "0 1 1" + strings.TrimPrefix(before, "1 0 1") }
					c.stoppedState = func(before, after string) bool {
						f := strings.Fields(after)
						// The seed goes before the index is reset, and new rows
						// follow the new index.
						return after == before || after == c.done(before) ||
							f[0] == "0" && f[1] == "0" || f[0] == "0" && f[1] == "1" && f[2] == "1"
					}
					c.statement = func() adbc.StatementWithContext {
						id++
						seed()
						st := input(mode, prefix()+"new", 1)
						name := index()
						if owner == "live" {
							_, name = liveState()
						}
						source(st, unmanagedIngestSource{Prefix: prefix(), Index: name, Replace: &unmanagedReplaceConsent{Schema: schema, Table: table(), ExclusiveQuiescent: true, DiscardTTLs: true, ResetIndex: true}})
						return st
					}
				} else {
					// State: registration, index and the new row.
					c.state = func() string {
						if owner == "live" {
							state, name := liveState()
							return state + " " + indexExists(name) + " " + exists(prefix()+"one")
						}
						return registered() + " " + indexExists(index()) + " " + exists(prefix()+"one")
					}
					c.done = func(string) string {
						if owner == "live" {
							return "ready 1 1"
						}
						return "present 1 1"
					}
					c.stoppedState = func(before, after string) bool {
						f := strings.Fields(after)
						// A row needs a usable registration; a registration of an
						// unmanaged table needs its index.
						switch {
						case f[2] == "1":
							return after == c.done(before)
						case owner == "unmanaged" && f[0] == "present":
							return f[1] == "1"
						}
						return true
					}
					c.statement = func() adbc.StatementWithContext {
						id++
						st := input(mode, prefix()+"one", 1)
						cfg := unmanagedIngestSource{Prefix: prefix()}
						if owner == "unmanaged" {
							cfg.Index = index()
						}
						source(st, cfg)
						return st
					}
				}
				c.reset = func(string) {
					// Best-effort cleanup of this run's resources; a later run
					// uses new names, so anything left cannot interfere.
					if owner == "live" {
						_, name := liveState()
						_ = UnregisterLiveHashes(h.ctx, options, table())
						if name != "" {
							_ = raw.Do(h.ctx, "FT.DROPINDEX", name).Err()
						}
					} else {
						if st, err := h.conn.NewStatement(h.ctx); err == nil {
							if st.SetSqlQuery(h.ctx, "DROP TABLE "+sqlSchema+table()) == nil {
								_, _ = st.ExecuteUpdate(h.ctx)
							}
							_ = st.Close(h.ctx)
						}
						_ = raw.Do(h.ctx, "FT.DROPINDEX", index()).Err()
					}
					_ = raw.Del(h.ctx, prefix()+"seed", prefix()+"new", prefix()+"one").Err()
				}
				sweepCallerStops(t, h, raw, c)
			})
		}
	}
}

// The other package-level APIs (database Open, OpenNativeReader,
// InspectHashes, SweepReleased, RefreshForeignIndexes and the live
// administration functions) dial their own connection with the caller's
// context. A caller cancel or deadline at any of their Redis commands fails
// them with CANCELLED or TIMEOUT and SQLSTATE 57014, never with a bare context
// error. Read-only calls change nothing; a stopped live registration change
// keeps only the steps it completed. Each live run has its own table.
func TestPackageAPICallerStopAtEveryCommand(t *testing.T) {
	for _, api := range []string{"open", "open_native_reader", "inspect", "sweep_preview", "refresh_foreign", "register_live", "resume_live", "evolve_live", "cancel_live_evolution", "unregister_live"} {
		t.Run(api, func(t *testing.T) {
			h, raw, _ := newSnapshotHarnessMode(t, false, false)
			options := unmanagedArrowDatabaseOptions()
			for i, v := range []string{"1", "2"} {
				if err := raw.HSet(h.ctx, "opsrc:"+strconv.Itoa(i), "v", v).Err(); err != nil {
					t.Fatal(err)
				}
			}
			s := snapshotTestStore(t, raw)
			id := 0
			table := func() string { return "t" + strconv.Itoa(id) }
			prefix := func() string { return "ap" + strconv.Itoa(id) + ":" }
			// liveState is the live registration's state and column count.
			liveState := func() string {
				_, r, err := s.readLiveRecord(h.ctx, liveRef{schema: liveSchema}, table())
				if isStatus(err, adbc.StatusNotFound) || sqlState(err) == stateUndefinedTable {
					return "absent"
				}
				if err != nil {
					t.Fatal(err)
				}
				return r.State + " " + strconv.Itoa(len(r.Meta.Columns))
			}
			var index string // the live registration's index, for evolve_live
			register := func() {
				t.Helper()
				id++
				if err := raw.HSet(h.ctx, prefix()+"0", "n", "1").Err(); err != nil {
					t.Fatal(err)
				}
				reg := registerLiveOrSkipFlex(t, h, h.ctx, options, HashAdoptOptions{Prefix: prefix(), Table: table(), Types: map[string]string{"n": "BIGINT"}, Apply: true})
				index = reg.Index
				// A field added after registration, for evolve_live to expose.
				if err := raw.HSet(h.ctx, prefix()+"0", "label", "x").Err(); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasSuffix(api, "_live") || strings.HasSuffix(api, "_live_evolution") {
				// Flex mode refuses live tables: assert that, and skip the rest.
				if err := raw.HSet(h.ctx, "ap0:0", "n", "1").Err(); err != nil {
					t.Fatal(err)
				}
				_, err := RegisterLiveHashes(h.ctx, options, HashAdoptOptions{Prefix: "ap0:", Table: "t0", Types: map[string]string{"n": "BIGINT"}, Apply: true})
				skipFlexRefusal(t, h.isFlex(), err, "live HASH tables")
				t.Cleanup(func() { _ = UnregisterLiveHashes(context.Background(), options, "t0") })
			}
			unchanged := func(before string) string { return before }
			c := callerStopCase{done: unchanged, state: func() string { return "" }}
			call := func(f func(ctx context.Context) error) func(ctx context.Context) (int64, error) {
				return func(ctx context.Context) (int64, error) {
					if err := f(ctx); err != nil {
						return -1, err
					}
					return 0, nil
				}
			}
			switch api {
			case "open":
				db, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(h.ctx, options)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close(context.Background()) })
				c.run = call(func(ctx context.Context) error {
					cnxn, err := db.Open(ctx)
					if err == nil {
						err = cnxn.Close(h.ctx)
					}
					return err
				})
			case "open_native_reader":
				c.run = call(func(ctx context.Context) error {
					r, err := OpenNativeReader(ctx, options)
					if err == nil {
						err = r.Close()
					}
					return err
				})
			case "inspect":
				c.run = call(func(ctx context.Context) error {
					_, err := InspectHashes(ctx, options, HashInspectOptions{Prefix: "opsrc:"})
					return err
				})
			case "sweep_preview":
				c.run = call(func(ctx context.Context) error {
					_, err := SweepReleased(ctx, options, SweepOptions{})
					return err
				})
			case "refresh_foreign":
				if err := raw.Do(h.ctx, "FT.CREATE", "opsrc_idx", "ON", "HASH", "PREFIX", 1, "opsrc:", "SCHEMA", "v", "NUMERIC").Err(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = raw.Do(context.Background(), "FT.DROPINDEX", "opsrc_idx").Err() })
				if err := s.awaitIndexReady(h.ctx, "opsrc_idx"); err != nil {
					t.Fatal(err)
				}
				skipFlexRefusal(t, h.isFlex(), h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringForeignIndexes, "true"), "foreign indexes")
				h.expectRows("SELECT COUNT(*) FROM redis_foreign.opsrc_idx", "2")
				c.state = func() string { return tableRows(h, "redis_foreign.opsrc_idx") }
				c.run = call(func(ctx context.Context) error { return RefreshForeignIndexes(ctx, options) })
			case "resume_live":
				register()
				c.state = liveState
				c.run = call(func(ctx context.Context) error { return ResumeLiveHashes(ctx, options, table()) })
			case "register_live":
				c.setup = func() {
					id++
					if err := raw.HSet(h.ctx, prefix()+"0", "n", "1").Err(); err != nil {
						t.Fatal(err)
					}
				}
				c.state = liveState
				c.done = func(string) string { return "ready 1" }
				c.stoppedState = func(_, after string) bool { return true } // any step, never replayed
				c.run = call(func(ctx context.Context) error {
					_, err := RegisterLiveHashes(ctx, options, HashAdoptOptions{Prefix: prefix(), Table: table(), Types: map[string]string{"n": "BIGINT"}, Apply: true})
					return err
				})
			case "evolve_live":
				c.setup = register
				c.state = liveState
				c.done = func(string) string { return "ready 2" }
				c.stoppedState = func(before, after string) bool { return after != "absent" }
				c.run = call(func(ctx context.Context) error {
					_, err := EvolveLiveHashes(ctx, options, LiveHashEvolutionOptions{
						HashAdoptOptions: HashAdoptOptions{Prefix: prefix(), Table: table(), IndexColumns: []string{"label"}, Apply: true},
						Columns:          []string{"n", "label"}, ExpectedIndex: index, ExclusiveQuiescent: true,
					})
					return err
				})
			case "cancel_live_evolution":
				// Each run cancels a fresh transition: an evolving record with
				// its candidate index created, as an interrupted evolution
				// leaves it (see TestLiveEvolutionResumeCancelAndIdentity).
				// The staging connection is closed before the run, so the
				// sweep's no-pin check sees only the run's own pins.
				c.setup = func() {
					register()
					dialed, err := dialHashes(h.ctx, options)
					if err != nil {
						t.Fatal(err)
					}
					defer dialed.close(h.ctx)
					raw, r, err := dialed.st.readLiveRecord(h.ctx, liveRef{schema: liveSchema}, table())
					if err != nil {
						t.Fatal(err)
					}
					encoded, err := json.Marshal(r.Meta)
					if err != nil {
						t.Fatal(err)
					}
					var next tableMeta
					if err := json.Unmarshal(encoded, &next); err != nil {
						t.Fatal(err)
					}
					next.IndexName = liveIndexPrefix + snapshotID()
					next.LiveVersion = snapshotID()
					if _, err := dialed.st.swapLiveEvolution(h.ctx, raw, &liveRecord{State: "evolving", Meta: r.Meta, Pending: &next}); err != nil {
						t.Fatal(err)
					}
					if err := dialed.st.searchDo(h.ctx, next.index(), liveIndexArgs(&next)...).Err(); err != nil {
						t.Fatal(err)
					}
				}
				c.state = liveState
				c.done = func(string) string { return "ready 1" }
				c.stoppedState = func(_, after string) bool {
					return after == "evolving 1" || after == "aborting 1" || after == "ready 1"
				}
				c.run = call(func(ctx context.Context) error { return CancelLiveHashEvolution(ctx, options, table(), index) })
			case "unregister_live":
				c.setup = register
				c.state = func() string { return strings.Fields(liveState())[0] }
				c.done = func(string) string { return "absent" }
				c.stoppedState = func(_, after string) bool { return after == "ready" || after == "deleting" || after == "absent" }
				c.run = call(func(ctx context.Context) error { return UnregisterLiveHashes(ctx, options, table()) })
			}
			if (strings.HasSuffix(api, "_live") || strings.HasSuffix(api, "_live_evolution")) && api != "resume_live" {
				c.reset = func(string) {
					_ = UnregisterLiveHashes(h.ctx, options, table())
					_ = raw.Del(h.ctx, prefix()+"0").Err()
				}
			}
			sweepCallerStops(t, h, raw, c)
		})
	}
}

// CopyHashes in each ingest mode and AdoptHashes in managed and unmanaged
// mode, called directly rather than through a prepared operation, dial their
// own connection with the caller's context. A caller cancel or deadline at
// any of their Redis commands fails them with CANCELLED or TIMEOUT and
// SQLSTATE 57014, never with a bare context error. A managed copy publishes
// its complete input or nothing; an unmanaged registration is either made or
// not, and its source HASHes and index are never changed.
func TestHashCopyAdoptCallerStopAtEveryCommand(t *testing.T) {
	for _, api := range []string{"copy_create", "copy_append", "copy_replace", "copy_create_append", "adopt_managed", "adopt_unmanaged"} {
		t.Run(api, func(t *testing.T) {
			h, raw, _ := newSnapshotHarnessMode(t, false, false)
			options := unmanagedArrowDatabaseOptions()
			for i, v := range []string{"1", "2", "3"} {
				if err := raw.HSet(h.ctx, "opsrc:"+strconv.Itoa(i), "v", v).Err(); err != nil {
					t.Fatal(err)
				}
			}
			index := "opsrc_idx"
			if err := raw.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, "opsrc:", "SCHEMA", "v", "NUMERIC").Err(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = raw.Do(context.Background(), "FT.DROPINDEX", index).Err() })
			if err := snapshotTestStore(t, raw).awaitIndexReady(h.ctx, index); err != nil {
				t.Fatal(err)
			}
			copyOptions := func(mode string) HashCopyOptions {
				return HashCopyOptions{Prefix: "opsrc:", Table: "r", Types: map[string]string{"v": "BIGINT"}, Mode: mode}
			}
			// sources is the source HASHes' values, which no mode changes.
			sources := func() string {
				return raw.HGet(h.ctx, "opsrc:0", "v").Val() + raw.HGet(h.ctx, "opsrc:1", "v").Val() + raw.HGet(h.ctx, "opsrc:2", "v").Val()
			}
			drop := func(after string) {
				if !strings.HasPrefix(after, "absent") {
					h.exec("DROP TABLE r")
				}
			}
			c := callerStopCase{
				state: func() string { return tableRows(h, "r") + " " + sources() },
				reset: drop,
			}
			call := func(f func(ctx context.Context) error) func(ctx context.Context) (int64, error) {
				return func(ctx context.Context) (int64, error) {
					if err := f(ctx); err != nil {
						return -1, err
					}
					return 0, nil
				}
			}
			created := func(string) string { return "3 " + sources() }
			switch api {
			case "copy_create", "copy_create_append":
				mode := adbc.OptionValueIngestModeCreate
				if api == "copy_create_append" {
					mode = adbc.OptionValueIngestModeCreateAppend
				}
				c.done = created
				c.run = call(func(ctx context.Context) error { _, err := CopyHashes(ctx, options, copyOptions(mode)); return err })
			case "copy_append":
				// Each run appends the three source rows to the table.
				c.setup = func() {
					if tableRows(h, "r") == "absent" {
						if _, err := CopyHashes(h.ctx, options, copyOptions(adbc.OptionValueIngestModeCreate)); err != nil {
							t.Fatal(err)
						}
					}
				}
				c.done = func(before string) string {
					f := strings.SplitN(before, " ", 2)
					n, _ := strconv.Atoi(f[0])
					return strconv.Itoa(n+3) + " " + f[1]
				}
				c.reset = nil
				c.run = call(func(ctx context.Context) error {
					_, err := CopyHashes(ctx, options, copyOptions(adbc.OptionValueIngestModeAppend))
					return err
				})
			case "copy_replace":
				// Each run replaces a two-row table with the three source rows.
				c.setup = func() {
					if tableRows(h, "r") == "absent" {
						if _, err := CopyHashes(h.ctx, options, copyOptions(adbc.OptionValueIngestModeCreate)); err != nil {
							t.Fatal(err)
						}
					}
					if tableRows(h, "r") != "2" {
						h.exec("DELETE FROM r WHERE v = 3")
					}
				}
				c.done = created
				c.reset = nil
				c.run = call(func(ctx context.Context) error {
					_, err := CopyHashes(ctx, options, copyOptions(adbc.OptionValueIngestModeReplace))
					return err
				})
			case "adopt_managed", "adopt_unmanaged":
				mode := ""
				if api == "adopt_unmanaged" {
					mode = "unmanaged"
				}
				c.done = created
				c.run = call(func(ctx context.Context) error {
					_, err := AdoptHashes(ctx, options, HashAdoptOptions{Mode: mode, Prefix: "opsrc:", Table: "r", Types: map[string]string{"v": "BIGINT"}, Apply: true})
					return err
				})
			}
			sweepCallerStops(t, h, raw, c)
			if got := raw.Do(h.ctx, "FT.INFO", index).Err(); got != nil {
				t.Fatalf("the application index is gone: %v", got)
			}
		})
	}
}
