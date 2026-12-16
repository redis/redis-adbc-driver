// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// Test observers count submitted physical HASH rows even when the selectors
// execute inside FCALL_RO. This is conservative for a truncated reply prefix.
func hashReadTestSelectors(cmd goredis.Cmder) (keys, fields []string) {
	a := cmd.Args()
	if len(a) < 2 {
		return nil, nil
	}
	start := 2
	switch cmd.Name() {
	case "hmget", "hgetall":
		keys = []string{fmt.Sprint(a[1])}
	case "fcall_ro":
		if len(a) < 4 || fmt.Sprint(a[1]) != hashBatchRead.Name() {
			return nil, nil
		}
		n, err := strconv.Atoi(fmt.Sprint(a[2]))
		if err != nil || n < 1 || n > hashReadBatchRows || len(a) <= 3+n {
			return nil, nil
		}
		for _, key := range a[3 : 3+n] {
			keys = append(keys, fmt.Sprint(key))
		}
		start = 3 + n
	default:
		return nil, nil
	}
	for _, field := range a[start:] {
		fields = append(fields, fmt.Sprint(field))
	}
	return keys, fields
}

func TestHashBatchReadObserversKeepPhysicalCounts(t *testing.T) {
	keys := []string{snapshotRows(strings.Repeat("a", 32)) + "1", snapshotRows(strings.Repeat("a", 32)) + "2"}
	fields := []string{rowIDField, "payload", "payload"}
	a := hashBatchRead.Args(2)
	for _, key := range keys {
		a = append(a, key)
	}
	for _, field := range fields {
		a = append(a, field)
	}
	cmd := goredis.NewCmd(context.Background(), a...)
	gotKeys, gotFields := hashReadTestSelectors(cmd)
	if !reflect.DeepEqual(gotKeys, keys) || !reflect.DeepEqual(gotFields, fields) {
		t.Fatal("observer lost selectors")
	}
	count := &prefixRowReads{prefixes: []string{snapshotRowPrefix(keys[0])}}
	count.record(cmd)
	if count.n.Load() != 2 {
		t.Fatal("observer undercounted batched row reads", count.n.Load())
	}
	late := &snapshotLatePayloadReads{}
	late.record(cmd)
	if late.rows.Load() != 2 {
		t.Fatal("payload observer lost batched fields", late.rows.Load())
	}
}

func TestHashBatchDatabaseOption(t *testing.T) {
	ctx := context.Background()
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, managedTestDatabaseOptions(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	opts := db.(adbc.GetSetOptionsWithContext)
	if value, err := opts.GetOption(ctx, OptionStringHashBatchReads); err != nil || value != "false" {
		t.Fatal(value, err)
	}
	for _, value := range []string{"false", "true"} {
		if err := opts.SetOption(ctx, OptionStringHashBatchReads, value); err != nil {
			t.Fatal(err)
		}
		if got, err := opts.GetOption(ctx, OptionStringHashBatchReads); err != nil || got != value {
			t.Fatal(got, err)
		}
	}
	for _, value := range []string{"TRUE", "0", "auto", ""} {
		if err := opts.SetOption(ctx, OptionStringHashBatchReads, value); err == nil {
			t.Fatal("invalid option accepted", value)
		}
	}
}

type hashBatchHook struct {
	snapshotHook
	pipeline func(context.Context, []goredis.Cmder) error
}

func (h hashBatchHook) ProcessPipelineHook(goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return h.pipeline
}

func hashBatchFixture(t *testing.T, hook func(context.Context, []goredis.Cmder) error) (*store, context.Context, []string) {
	t.Helper()
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	t.Cleanup(func() { _ = c.Close() })
	if hook != nil {
		c.AddHook(hashBatchHook{pipeline: hook})
	}
	s := &store{client: c, snapshots: true}
	ctx := context.WithValue(context.Background(), snapshotContextKey{}, &snapshotScope{store: s, pin: &snapshotPin{}})
	keys := make([]string, 260)
	for i := range keys {
		keys[i] = snapshotRows(strings.Repeat("a", 32), "tenant:{other}") + fmt.Sprint(i+1)
	}
	return s, ctx, keys
}

func TestHashBatchEligibility(t *testing.T) {
	// Only the opt-in Flex measurement (TestFlexHashBatchMeasure) admits
	// Flex mode; batch reads were not faster there.
	if hashBatchFlexMeasurement.Load() {
		t.Fatal("Flex batch measurement gate is set outside its test")
	}
	s, ctx, keys := hashBatchFixture(t, nil)
	fields := []string{"x"}
	if !s.hashBatchEligible(ctx, keys, fields) {
		t.Fatal("canonical published same-slot rows rejected")
	}
	for _, name := range []string{"disabled", "flex", "no_snapshot", "write", "maintenance", "no_pin", "foreign_store", "unpublished", "mixed_slots", "few", "wide", "large_field"} {
		t.Run(name, func(t *testing.T) {
			sc := &snapshotScope{store: s, pin: &snapshotPin{}}
			testCtx := context.WithValue(context.Background(), snapshotContextKey{}, sc)
			testKeys := append([]string(nil), keys...)
			testFields := fields
			defer func() { s.hashBatchReadsDisabled = false; s.flex = false; s.snapshots = true }()
			switch name {
			case "disabled":
				s.hashBatchReadsDisabled = true
			case "flex":
				s.flex = true
			case "no_snapshot":
				s.snapshots = false
			case "write":
				sc.write = true
			case "maintenance":
				sc.maintenance = true
			case "no_pin":
				sc.pin = nil
			case "foreign_store":
				sc.store = &store{}
			case "unpublished":
				testCtx = context.Background()
			case "mixed_slots":
				testKeys[1] = "external:{another}:row"
			case "few":
				testKeys = testKeys[:7]
			case "wide":
				testFields = make([]string, 129)
			case "large_field":
				testFields = []string{strings.Repeat("x", hashBatchRequestBytes)}
			}
			if s.hashBatchEligible(testCtx, testKeys, testFields) {
				t.Fatal("unsafe batch admitted")
			}
		})
	}
}

func TestHashBatchPositionBoundsAndOwnership(t *testing.T) {
	field := string([]byte{'a', 0, 'b'})
	if !strings.ContainsRune(field, 0) {
		t.Fatal("fixture lacks a zero byte")
	}
	fields := []string{field, field, "missing"}
	var batches, pipelines int
	s, ctx, keys := hashBatchFixture(t, func(ctx context.Context, cmds []goredis.Cmder) error {
		pipelines++
		for _, c := range cmds {
			cmd, ok := c.(onceCmd)
			if !ok || !cmd.NoRetry() {
				t.Fatal("batch may replay", c)
			}
			want := goredis.NewCmd(ctx, cmd.Args()...)
			want.SetFirstKeyPos(3)
			if !reflect.DeepEqual(cmd.Cmd, want) {
				t.Fatal("batch lost explicit Cluster key routing metadata")
			}
			a := cmd.Args()
			n := a[2].(int)
			if cmd.Name() != "fcall_ro" || n < 1 || n > hashReadBatchRows {
				t.Fatal("unbounded command", a[:3])
			}
			if !reflect.DeepEqual(a[3+n:], []any{field, field, "missing"}) {
				t.Fatal("field bytes/order changed")
			}
			rows := make([]any, n)
			for i := range rows {
				rows[i] = []any{fmt.Sprint(a[3+i]), field, nil}
			}
			cmd.SetVal([]any{int64(n), rows})
			batches++
		}
		return nil
	})
	keys[3] = ""
	got, err := s.fetchHashValues(ctx, keys, fields)
	if err != nil || len(got) != len(keys) || got[3] != nil || batches != 3 || pipelines != 1 {
		t.Fatal(err, batches, pipelines)
	}
	for i, row := range got {
		if i != 3 && !reflect.DeepEqual(row, []any{keys[i], field, nil}) {
			t.Fatal("misaligned row", i, row)
		}
	}
	got[0][0] = "changed"
	if got[1][0] != keys[1] {
		t.Fatal("shared row backing storage")
	}
}

func TestHashBatchRequestWireBudget(t *testing.T) {
	batches := 0
	s, ctx, keys := hashBatchFixture(t, func(_ context.Context, cmds []goredis.Cmder) error {
		for _, c := range cmds {
			cmd := c.(onceCmd)
			a := cmd.Args()
			bytes := len(strconv.Itoa(len(a))) + 3
			for _, arg := range a {
				v := fmt.Sprint(arg)
				bytes += len(v) + len(strconv.Itoa(len(v))) + 5
			}
			if bytes > hashBatchRequestBytes {
				t.Fatal("encoded request exceeds budget", bytes)
			}
			n := a[2].(int)
			rows := make([]any, n)
			for i := range rows {
				rows[i] = []any{"value"}
			}
			cmd.SetVal([]any{int64(n), rows})
			batches++
		}
		return nil
	})
	for i := range keys {
		keys[i] = snapshotRows(strings.Repeat("a", 32), strings.Repeat("s", 4096)) + fmt.Sprint(i+1)
	}
	if got, err := s.fetchHashValues(ctx, keys, []string{"field"}); err != nil || len(got) != len(keys) || batches < 16 {
		t.Fatal("request cap did not split large keys", err, batches)
	}
}

func TestHashBatchNoReplayOfUncertainReplies(t *testing.T) {
	denied := nativePermissionError("NOPERM function denied")
	lost := errors.New("reply lost")
	for _, tc := range []struct {
		name      string
		exec, cmd error
		fallback  bool
		mixed     bool
	}{
		{name: "native", exec: denied, cmd: denied, fallback: true},
		{name: "wrapped", exec: fmt.Errorf("wrapped: %w", denied), cmd: denied},
		{name: "joined", exec: errors.Join(denied, lost), cmd: denied},
		{name: "mixed_success", exec: denied, cmd: denied, mixed: true},
		{name: "individual_loss", exec: denied, cmd: lost},
		{name: "populated_transport_loss", exec: lost},
		{name: "nil_is_not_missing", exec: goredis.Nil, cmd: goredis.Nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacy := 0
			s, ctx, keys := hashBatchFixture(t, func(_ context.Context, cmds []goredis.Cmder) error {
				if cmds[0].Name() == "hmget" {
					legacy++
					for _, c := range cmds {
						c.(*goredis.SliceCmd).SetVal([]any{"value"})
					}
					return nil
				}
				for i, c := range cmds {
					cmd := c.(onceCmd)
					cmd.SetVal([]any{int64(0), []any{}})
					if !tc.mixed || i != 0 {
						cmd.SetErr(tc.cmd)
					}
				}
				return tc.exec
			})
			got, err := s.fetchHashValues(ctx, keys, []string{"field"})
			if tc.fallback {
				if err != nil || legacy != 1 || len(got) != len(keys) {
					t.Fatal(err, legacy)
				}
			} else if err == nil || got != nil || legacy != 0 {
				t.Fatal("uncertain read replayed", err, legacy)
			}
		})
	}
}

func TestHashBatchReplyValidationAndCancellation(t *testing.T) {
	for _, v := range []any{[]any{}, []any{int64(129), []any{}}, []any{int64(1), []any{[]any{}}}, []any{int64(1), []any{[]any{false}}}, []any{int64(1), []any{[]any{strings.Repeat("x", hashBatchReplyBytes)}}}} {
		s, ctx, keys := hashBatchFixture(t, func(_ context.Context, cmds []goredis.Cmder) error {
			for _, c := range cmds {
				c.(onceCmd).SetVal(v)
			}
			return nil
		})
		if got, err := s.fetchHashValues(ctx, keys, []string{"field"}); err == nil || got != nil {
			t.Fatal("malformed response accepted", v)
		}
	}
	s, ctx, keys := hashBatchFixture(t, func(context.Context, []goredis.Cmder) error { t.Fatal("sent after cancellation"); return nil })
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.fetchHashValues(ctx, keys, []string{"field"}); err == nil {
		t.Fatal("cancellation lost")
	}
}

func TestHashBatchLateRefusalNeverRestartsRead(t *testing.T) {
	pipelines := 0
	denied := nativePermissionError("NOPERM deliberately denied continuation")
	s, ctx, keys := hashBatchFixture(t, func(_ context.Context, cmds []goredis.Cmder) error {
		pipelines++
		if cmds[0].Name() != "fcall_ro" {
			t.Fatal("replayed through legacy reader")
		}
		for _, c := range cmds {
			cmd := c.(onceCmd)
			if pipelines == 1 {
				cmd.SetVal([]any{int64(1), []any{[]any{"first"}}})
			} else {
				cmd.SetErr(denied)
			}
		}
		if pipelines > 1 {
			return denied
		}
		return nil
	})
	if got, err := s.fetchHashValues(ctx, keys, []string{"field"}); err == nil || got != nil || pipelines != 2 {
		t.Fatal("partial success followed by refusal did not abort", err, pipelines)
	}
}
