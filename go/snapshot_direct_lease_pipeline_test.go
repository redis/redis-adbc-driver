// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// directLeaseReplies answers the commands of a managed direct row-ID read and
// records each round trip's command shape, so a test can see exactly which
// lease checks shared the row read's pipeline (docs/sdlc/changes/direct-read-lease-pipeline).
type directLeaseReplies struct {
	t        *testing.T
	rows     map[string]map[string]string // physical key → stored fields
	valid    []int64                      // FCALL valid replies in send order; 1 after the list
	validErr map[int]error                // FCALL valid command errors by send order
	hmgetErr error                        // every HMGET command fails with it
	outerErr error                        // a pipeline holding an HMGET returns it
	count    int64                        // ZCARD reply for a missing-row proof
	onBatch  func()                       // runs before a pipeline is answered
	shapes   []string                     // "batch:a,b" or "direct:a", in order
	wires    [][]any                      // FCALL arguments in send order
	retry    int                          // FCALLs that could have been retried
}

func (*directLeaseReplies) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *directLeaseReplies) reply(cmd goredis.Cmder) error {
	switch cmd.Name() {
	case "fcall":
		c, ok := cmd.(onceCmd)
		if !ok || !c.NoRetry() {
			h.retry++
			h.t.Errorf("lease check can be retried: %T", cmd)
			return errors.New("retryable lease check")
		}
		n := len(h.wires)
		h.wires = append(h.wires, append([]any(nil), c.Args()...))
		if err := h.validErr[n]; err != nil {
			c.SetErr(err)
			return err
		}
		v := int64(1)
		if n < len(h.valid) {
			v = h.valid[n]
		}
		c.SetVal(v)
	case "hmget":
		c := cmd.(*goredis.SliceCmd)
		if h.hmgetErr != nil {
			c.SetErr(h.hmgetErr)
			return h.hmgetErr
		}
		args := c.Args()
		row := h.rows[fmt.Sprint(args[1])]
		values := make([]any, len(args)-2)
		for i, field := range args[2:] {
			if v, ok := row[fmt.Sprint(field)]; ok {
				values[i] = v
			}
		}
		c.SetVal(values)
	case "hgetall":
		c := cmd.(*goredis.MapStringStringCmd)
		row := map[string]string{}
		for k, v := range h.rows[fmt.Sprint(c.Args()[1])] {
			row[k] = v
		}
		c.SetVal(row)
	case "zcard":
		c := cmd.(interface{ SetVal(int64) })
		c.SetVal(h.count)
	case "zscore":
		cmd.SetErr(goredis.Nil)
		return goredis.Nil
	default:
		h.t.Errorf("unexpected direct-read command %v", cmd.Args())
		return errors.New("unexpected command")
	}
	return nil
}
func (h *directLeaseReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, c goredis.Cmder) error {
		h.shapes = append(h.shapes, "direct:"+c.Name())
		return h.reply(c)
	}
}
func (h *directLeaseReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cs []goredis.Cmder) error {
		if h.onBatch != nil {
			h.onBatch()
		}
		names := make([]string, len(cs))
		read := false
		for i, c := range cs {
			names[i] = c.Name()
			read = read || c.Name() == "hmget"
		}
		h.shapes = append(h.shapes, "batch:"+strings.Join(names, ","))
		var first error
		for _, c := range cs {
			if err := h.reply(c); first == nil && err != nil {
				first = err
			}
		}
		if read && h.outerErr != nil {
			return h.outerErr
		}
		return first
	}
}

type directLeaseFixture struct {
	e     *executor
	s     *store
	ctx   context.Context
	scope *snapshotScope
	pin   *snapshotPin
	meta  *tableMeta
	h     *directLeaseReplies
	older string // older segment prefix, when the table has one
}

// newDirectLeaseFixture is a managed read-scope statement over a table whose
// newest segment is its own prefix. With older set, the table has a second,
// older segment.
func newDirectLeaseFixture(t *testing.T, reader, older bool) *directLeaseFixture {
	t.Helper()
	h := &directLeaseReplies{t: t, rows: map[string]map[string]string{}, validErr: map[int]error{}, count: 1}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1", MaxRetries: -1})
	c.AddHook(h)
	t.Cleanup(func() { _ = c.Close() })
	s := &store{client: c, snapshots: true, restrictedReader: reader, readerNamespace: snapshotReaderNamespace("unit"), hashBatchReadsDisabled: true}
	pin := &snapshotPin{store: s, token: strings.Repeat("a", 32), root: strings.Repeat("b", 32)}
	scope := &snapshotScope{id: pin.root, store: s, pin: pin}
	access := strings.Repeat("c", 32)
	n := int64(1)
	meta := &tableMeta{Schema: defaultSchema, Name: "t", SnapshotAccessID: access, KeyPrefix: snapshotRows(strings.Repeat("d", 32), defaultSchema, access), SnapshotRows: &n,
		Columns: []columnMeta{{Name: "v", Type: typeInt64, Nullable: true}}}
	f := &directLeaseFixture{e: &executor{store: s}, s: s, scope: scope, pin: pin, meta: meta, h: h}
	if older {
		f.older = snapshotRows(strings.Repeat("e", 32), defaultSchema, access)
		meta.SnapshotSegments = []snapshotSegment{{Prefix: f.older, Rows: 1}}
	}
	f.ctx = context.WithValue(context.Background(), snapshotContextKey{}, scope)
	return f
}

// read runs one page of a direct row-ID scan, like WHERE __rowid IN (...).
func (f *directLeaseFixture) read(t *testing.T, ids ...string) ([]map[string]Value, error) {
	t.Helper()
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = f.meta.prefix() + id
	}
	it, err := f.e.openScan(f.ctx, scanRequest{meta: f.meta, where: wherePlan{keys: keys}, need: map[string]bool{"v": true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer it.close(context.Background())
	if len(f.h.shapes) != 0 {
		t.Fatal("opening a direct scan sent commands", f.h.shapes)
	}
	_, rows, err := it.next(f.ctx)
	return rows, err
}

const directLeaseMerged = "batch:fcall,hmget,fcall"

func TestDirectReadLeaseChecksShareRowPipeline(t *testing.T) {
	for _, kind := range []string{"ordinary", "restricted-reader", "reader-pin"} {
		t.Run(kind, func(t *testing.T) {
			f := newDirectLeaseFixture(t, kind == "restricted-reader", false)
			f.pin.reader = kind == "reader-pin"
			if err := f.pin.control(f.ctx, "valid", "").Err(); err != nil {
				t.Fatal(err)
			}
			baseline := f.h.wires[0]
			f.h.wires, f.h.shapes = nil, nil
			f.h.rows[f.meta.prefix()+"1"] = map[string]string{rowIDField: "1", "v": "9007199254740993"}
			f.h.rows[f.meta.prefix()+"2"] = map[string]string{rowIDField: "2", "v": "-9223372036854775808"}
			rows, err := f.read(t, "1", "2")
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 2 || rows[0]["v"].I != 9007199254740993 || rows[1]["v"].I != -9223372036854775808 {
				t.Fatal("direct read changed exact rows", rows)
			}
			if !reflect.DeepEqual(f.h.shapes, []string{"batch:fcall,hmget,hmget,fcall"}) {
				t.Fatal("lease checks did not share the row read's round trip", f.h.shapes)
			}
			if len(f.h.wires) != 2 || !reflect.DeepEqual(f.h.wires[0], baseline) || !reflect.DeepEqual(f.h.wires[1], baseline) {
				t.Fatal("pipelined lease checks changed keys or arguments", f.h.wires)
			}
		})
	}
}

func TestDirectReadLeasePipelineFailures(t *testing.T) {
	permission := controlScriptNativeError("NOPERM this user has no permissions to run the 'hmget' command")
	for _, test := range []struct {
		name   string
		setup  func(*directLeaseFixture)
		want   string
		state  string
		shapes []string
	}{
		{"pre-expired", func(f *directLeaseFixture) { f.h.valid = []int64{0} }, "statement snapshot expired", "", []string{directLeaseMerged}},
		{"post-expired", func(f *directLeaseFixture) { f.h.valid = []int64{1, 0} }, "statement snapshot expired", "", []string{directLeaseMerged}},
		{"materialized-post-expired", func(f *directLeaseFixture) { f.pin.materialized = true; f.h.valid = []int64{1, 0} }, "materialized view reader lease expired", "55000", []string{directLeaseMerged}},
		{"materialized-pre-expired", func(f *directLeaseFixture) { f.pin.materialized = true; f.h.valid = []int64{0} }, "materialized view reader lease expired", "55000", []string{directLeaseMerged}},
		{"lost-reply", func(f *directLeaseFixture) { f.h.outerErr = io.ErrUnexpectedEOF }, "unexpected EOF", "", []string{directLeaseMerged}},
		{"pre-command-error", func(f *directLeaseFixture) { f.h.validErr[0] = controlScriptNativeError("NOPERM fcall") }, "failed to validate statement snapshot: NOPERM fcall", "", []string{directLeaseMerged}},
		{"post-command-error", func(f *directLeaseFixture) { f.h.validErr[1] = controlScriptNativeError("NOPERM fcall") }, "failed to validate statement snapshot: NOPERM fcall", "", []string{directLeaseMerged}},
		{"row-permission", func(f *directLeaseFixture) { f.h.hmgetErr = permission }, "failed to read rows: NOPERM", "", []string{directLeaseMerged}},
		{"row-permission-after-expiry", func(f *directLeaseFixture) { f.h.hmgetErr = permission; f.h.valid = []int64{0} }, "statement snapshot expired", "", []string{directLeaseMerged}},
		{"local-loss", func(f *directLeaseFixture) { f.pin.err = io.ErrUnexpectedEOF }, "unexpected EOF", "", nil},
		{"row-identity", func(f *directLeaseFixture) {
			f.h.rows[f.meta.prefix()+"1"] = map[string]string{rowIDField: "7", "v": "1"}
		}, "snapshot row identity does not match its key", "", []string{directLeaseMerged}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newDirectLeaseFixture(t, false, false)
			f.h.rows[f.meta.prefix()+"1"] = map[string]string{rowIDField: "1", "v": "1"}
			test.setup(f)
			rows, err := f.read(t, "1")
			if err == nil || !strings.Contains(err.Error(), test.want) || rows != nil {
				t.Fatalf("failure accepted or original error hidden: rows=%v err=%v", rows, err)
			}
			if test.state != "" {
				var ae adbc.Error
				if !errors.As(err, &ae) || string(ae.SqlState[:]) != test.state {
					t.Fatal("lost SQLSTATE", test.state, err)
				}
			}
			if !reflect.DeepEqual(f.h.shapes, test.shapes) {
				t.Fatal("failed read retried, replayed or sent another command", f.h.shapes)
			}
		})
	}
}

func TestDirectReadLeasePipelineCancelKeepsCause(t *testing.T) {
	f := newDirectLeaseFixture(t, false, false)
	f.h.rows[f.meta.prefix()+"1"] = map[string]string{rowIDField: "1", "v": "1"}
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	f.ctx = ctx
	f.h.onBatch = cancel
	f.h.validErr[0] = io.ErrUnexpectedEOF // the interrupted socket's error
	_, err := f.read(t, "1")
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusCancelled || string(ae.SqlState[:]) != stateQueryCanceled {
		t.Fatal("interrupted lease check lost its cancellation", err)
	}
	if !reflect.DeepEqual(f.h.shapes, []string{directLeaseMerged}) {
		t.Fatal("interrupted read was retried", f.h.shapes)
	}
}

// A key that needs a missing-row proof or an older segment sends one more
// standalone check after its last read, as before.
func TestDirectReadLeasePipelineOlderSegments(t *testing.T) {
	t.Run("older-image", func(t *testing.T) {
		f := newDirectLeaseFixture(t, false, true)
		f.h.rows[f.older+"1"] = map[string]string{rowIDField: "1", "v": "9223372036854775807"}
		rows, err := f.read(t, "1")
		if err != nil || len(rows) != 1 || rows[0]["v"].I != 9223372036854775807 {
			t.Fatal("older image changed", rows, err)
		}
		want := []string{directLeaseMerged, "batch:zcard,zscore", "batch:hmget", "direct:fcall"}
		if !reflect.DeepEqual(f.h.shapes, want) {
			t.Fatal("older-segment read lost its final lease check", f.h.shapes)
		}
	})
	t.Run("absent", func(t *testing.T) {
		f := newDirectLeaseFixture(t, false, false)
		rows, err := f.read(t, "1")
		if err != nil || len(rows) != 0 {
			t.Fatal("absent row changed", rows, err)
		}
		want := []string{directLeaseMerged, "batch:zcard,zscore", "direct:fcall"}
		if !reflect.DeepEqual(f.h.shapes, want) {
			t.Fatal("missing-row proof lost its final lease check", f.h.shapes)
		}
	})
	t.Run("newest-tombstone", func(t *testing.T) {
		f := newDirectLeaseFixture(t, false, true)
		f.h.rows[f.meta.prefix()+"1"] = map[string]string{rowIDField: "1", snapshotDeletedField: "1"}
		f.h.rows[f.older+"1"] = map[string]string{rowIDField: "1", "v": "1"}
		rows, err := f.read(t, "1")
		if err != nil || len(rows) != 0 {
			t.Fatal("tombstone exposed an older image", rows, err)
		}
		if !reflect.DeepEqual(f.h.shapes, []string{directLeaseMerged}) {
			t.Fatal("tombstone resolved outside the pipelined read", f.h.shapes)
		}
	})
	t.Run("post-expired-before-older-read", func(t *testing.T) {
		f := newDirectLeaseFixture(t, false, true)
		f.h.rows[f.older+"1"] = map[string]string{rowIDField: "1", "v": "1"}
		f.h.valid = []int64{1, 0}
		rows, err := f.read(t, "1")
		if err == nil || !strings.Contains(err.Error(), "statement snapshot expired") || rows != nil {
			t.Fatal("expired lease read an older segment", rows, err)
		}
		if !reflect.DeepEqual(f.h.shapes, []string{directLeaseMerged}) {
			t.Fatal("expired lease sent more commands", f.h.shapes)
		}
	})
}

func TestDirectReadLeasePipelineEligibility(t *testing.T) {
	keys := func(f *directLeaseFixture, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = f.meta.prefix() + fmt.Sprint(i+1)
		}
		return out
	}
	for _, test := range []struct {
		name   string
		change func(*directLeaseFixture) ([]string, []string)
		want   bool
	}{
		{"eligible", func(f *directLeaseFixture) ([]string, []string) { return keys(f, 1), []string{"v"} }, true},
		{"seven-keys-batched-reads-enabled", func(f *directLeaseFixture) ([]string, []string) {
			f.s.hashBatchReadsDisabled = false
			return keys(f, 7), []string{"v"}
		}, true},
		{"batched-reader", func(f *directLeaseFixture) ([]string, []string) {
			f.s.hashBatchReadsDisabled = false
			return keys(f, 8), []string{"v"}
		}, false},
		{"no-fields", func(f *directLeaseFixture) ([]string, []string) { return keys(f, 1), nil }, false},
		{"non-snapshot-store", func(f *directLeaseFixture) ([]string, []string) {
			f.s.snapshots = false
			return keys(f, 1), []string{"v"}
		}, false},
		{"no-scope", func(f *directLeaseFixture) ([]string, []string) {
			f.ctx = context.Background()
			return keys(f, 1), []string{"v"}
		}, false},
		{"other-store-scope", func(f *directLeaseFixture) ([]string, []string) {
			f.scope.store = &store{snapshots: true}
			return keys(f, 1), []string{"v"}
		}, false},
		{"no-pin", func(f *directLeaseFixture) ([]string, []string) { f.scope.pin = nil; return keys(f, 1), []string{"v"} }, false},
		{"shared-pin", func(f *directLeaseFixture) ([]string, []string) {
			f.pin.shared = &sharedReadView{}
			return keys(f, 1), []string{"v"}
		}, false},
		{"write-scope", func(f *directLeaseFixture) ([]string, []string) {
			f.scope.write = true
			return keys(f, 1), []string{"v"}
		}, false},
		{"maintenance-scope", func(f *directLeaseFixture) ([]string, []string) {
			f.scope.maintenance = true
			return keys(f, 1), []string{"v"}
		}, false},
		{"strict-partition", func(f *directLeaseFixture) ([]string, []string) {
			f.ctx = context.WithValue(f.ctx, snapshotDirectReadKey{}, true)
			return keys(f, 1), []string{"v"}
		}, false},
		{"live", func(f *directLeaseFixture) ([]string, []string) { f.meta.Live = true; return keys(f, 1), []string{"v"} }, false},
		{"not-managed-snapshot", func(f *directLeaseFixture) ([]string, []string) {
			f.meta.KeyPrefix = "app:"
			return []string{"app:1"}, []string{"v"}
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newDirectLeaseFixture(t, false, false)
			keys, fields := test.change(f)
			if got := f.s.directReadLeasePipelined(f.ctx, f.meta, keys, fields); got != test.want {
				t.Fatal("direct-read lease pipeline eligibility changed", got)
			}
		})
	}
}

// An ineligible direct read keeps both standalone checks around its read.
func TestDirectReadLeasePipelineIneligibleKeepsStandaloneChecks(t *testing.T) {
	f := newDirectLeaseFixture(t, false, false)
	f.h.rows[f.meta.prefix()+"1"] = map[string]string{rowIDField: "1", "v": "1"}
	it, err := f.e.openScan(f.ctx, scanRequest{meta: f.meta, where: wherePlan{keys: []string{f.meta.prefix() + "1"}}, need: map[string]bool{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer it.close(context.Background())
	if _, rows, err := it.next(f.ctx); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	want := []string{"direct:fcall", "batch:hgetall", "direct:fcall"}
	if !reflect.DeepEqual(f.h.shapes, want) {
		t.Fatal("ineligible direct read changed its round trips", f.h.shapes)
	}
}
