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
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// flexDetectHook answers each command with the next scripted reply (an
// error, nil for OK, or a value) and records the commands. It refuses
// pipelines and extra commands.
type flexDetectHook struct {
	replies []any
	cmds    [][]any
}

func (h *flexDetectHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *flexDetectHook) ProcessPipelineHook(goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(context.Context, []goredis.Cmder) error { return errors.New("unexpected pipeline") }
}
func (h *flexDetectHook) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		h.cmds = append(h.cmds, cmd.Args())
		if len(h.replies) == 0 {
			return fmt.Errorf("unexpected command %v", cmd.Args())
		}
		reply := h.replies[0]
		h.replies = h.replies[1:]
		if _, retries := cmd.(interface{ NoRetry() bool }); !retries {
			return fmt.Errorf("%v could be resent", cmd.Args())
		}
		switch v := reply.(type) {
		case error:
			cmd.SetErr(v)
			return v
		case nil:
			cmd.(onceCmd).SetVal("OK")
		default:
			cmd.(onceCmd).SetVal(v)
		}
		return nil
	}
}

func (h *flexDetectHook) names() []string {
	names := make([]string, len(h.cmds))
	for i, cmd := range h.cmds {
		names[i] = strings.ToUpper(fmt.Sprint(cmd[0]))
	}
	return names
}

func flexDetectStore(t *testing.T, replies ...any) (*store, *flexDetectHook) {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{})
	hook := &flexDetectHook{replies: replies}
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	return &store{client: client}, hook
}

const flexSortableRefusal = "SEARCH_QUERY_BAD Disk index does not support SORTABLE fields"

// flexDiskCapRefusal is Search on disk's FT.CREATE refusal at the shard's
// disk-index cap (Redis Software 8.2.6-58, Search 8.8.8; #862).
const flexDiskCapRefusal = "SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds Search disk maximum memory"

// Replies to the detection permission check.
var (
	flexProbePermitted = int64(1)
	flexProbeDenied    = int64(0)
)

func TestFlexOptionValues(t *testing.T) {
	ctx := context.Background()
	d, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, managedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: "redis://default:unused@unused.invalid:1/0"}))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := d.GetOption(ctx, OptionStringFlex); got != "auto" {
		t.Fatalf("default flex option %q, want auto", got)
	}
	for _, value := range []string{"true", "false", "auto"} {
		if err := d.SetOption(ctx, OptionStringFlex, value); err != nil {
			t.Fatalf("%s: %v", value, err)
		}
		if got, _ := d.GetOption(ctx, OptionStringFlex); got != value {
			t.Fatalf("flex option %q after setting %q", got, value)
		}
	}
	for _, value := range []string{"", "yes", "TRUE", "1"} {
		var ae adbc.Error
		if err := d.SetOption(ctx, OptionStringFlex, value); !errors.As(err, &ae) || ae.Code != adbc.StatusInvalidArgument {
			t.Fatalf("%q: %v", value, err)
		}
	}
	for _, flex := range []bool{false, true} {
		c := &connectionImpl{flex: flex}
		if got, _ := c.GetOption(ctx, OptionStringFlex); got != strconv.FormatBool(flex) {
			t.Fatalf("connection flex %q, want %v", got, flex)
		}
	}
}

func TestFlexDetectionReplies(t *testing.T) {
	ctx := context.Background()
	ok := flexProbePermitted
	for _, tc := range []struct {
		name    string
		replies []any
		want    flexDetection
		failed  bool     // Open fails with an I/O error naming the probe index
		cmds    []string // commands sent, in order
	}{
		{"ram", []any{ok, nil, nil}, flexNotDetected, false, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"ram drop fails", []any{ok, nil, redisErr("ERR drop failed")}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"ram drop transport", []any{ok, nil, io.EOF}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"search on flex", []any{ok, redisErr(flexSortableRefusal)}, flexDetected, false, []string{"FCALL_RO", "FT.CREATE"}},
		// Older Flex builds are unsupported; their generic refusal decides nothing.
		{"older flex build", []any{ok, redisErr("SORTABLE is not supported in Redis Flex")}, flexUndecided, false, []string{"FCALL_RO", "FT.CREATE"}},
		{"noperm", []any{ok, redisErr("NOPERM User has no permissions to run the 'FT.CREATE' command")}, flexUndecided, false, []string{"FCALL_RO", "FT.CREATE"}},
		{"unknown command", []any{ok, redisErr("ERR unknown command 'FT.CREATE'")}, flexUndecided, false, []string{"FCALL_RO", "FT.CREATE"}},
		{"other refusal", []any{ok, redisErr("SEARCH_INDEX_LIMIT too many indexes")}, flexUndecided, false, []string{"FCALL_RO", "FT.CREATE"}},
		// #862: at the shard's disk-index cap, Search on disk refuses every new
		// index with SEARCH_DISK_CREATION, which only disk-index creation
		// returns. The direct reply detects Flex; nothing was created.
		{"search on flex at the index cap", []any{ok, redisErr(flexDiskCapRefusal)}, flexDetected, false, []string{"FCALL_RO", "FT.CREATE"}},
		{"bare disk creation code", []any{ok, redisErr("SEARCH_DISK_CREATION")}, flexDetected, false, []string{"FCALL_RO", "FT.CREATE"}},
		{"longer code", []any{ok, redisErr("SEARCH_DISK_CREATIONS other")}, flexUndecided, false, []string{"FCALL_RO", "FT.CREATE"}},
		{"wrapped index cap", []any{ok, fmt.Errorf("reply: %w", redisErr(flexDiskCapRefusal)), nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"joined index cap", []any{ok, errors.Join(redisErr(flexDiskCapRefusal), io.EOF), nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"plain-text index cap", []any{ok, errors.New(flexDiskCapRefusal), nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		// Not a direct native reply: the index may exist, so drop it once.
		{"transport", []any{ok, io.EOF, nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"transport cleanup fails", []any{ok, io.EOF, io.EOF}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"wrapped refusal", []any{ok, fmt.Errorf("reply: %w", redisErr(flexSortableRefusal)), nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"joined refusal", []any{ok, errors.Join(redisErr(flexSortableRefusal), io.EOF), nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		{"plain-text refusal", []any{ok, errors.New(flexSortableRefusal), nil}, flexUndecided, true, []string{"FCALL_RO", "FT.CREATE", "FT.DROPINDEX"}},
		// A user who may not create, drop or read the probe gets default
		// mode, and is sent nothing its ACL would refuse.
		{"probe not permitted", []any{flexProbeDenied}, flexUndecided, false, []string{"FCALL_RO"}},
		// Nothing was created, but the check didn't answer: fail the connection.
		{"check refused", []any{redisErr("NOPERM User has no permissions to run the 'fcall_ro' command")}, flexUndecided, true, []string{"FCALL_RO"}},
		{"check transport", []any{io.EOF}, flexUndecided, true, []string{"FCALL_RO"}},
		{"check reply not an integer", []any{"OK"}, flexUndecided, true, []string{"FCALL_RO"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, hook := flexDetectStore(t, tc.replies...)
			got, err := s.detectSearchOnFlex(ctx)
			if got != tc.want || strings.Join(hook.names(), " ") != strings.Join(tc.cmds, " ") {
				t.Fatalf("detection %v, commands %v; want %v, %v (err %v)", got, hook.names(), tc.want, tc.cmds, err)
			}
			if len(hook.replies) != 0 {
				t.Fatalf("unused replies %v", hook.replies)
			}
			check := hook.cmds[0]
			fn := newReadOnlyRedisFunction(flexProbePermissionLua)
			if len(check) != 5 || fmt.Sprint(check[:3]) != fmt.Sprint(fn.Args(0)) {
				t.Fatalf("permission check %v, want %v with the index and its prefix", check, fn.Args(0))
			}
			index := fmt.Sprint(check[3])
			if !strings.HasPrefix(index, "adbc:flex-probe:") || strings.Count(index, ":") != 2 || fmt.Sprint(check[4]) != index+":" {
				t.Fatalf("permission check %v outside the probe namespace", check)
			}
			if len(hook.cmds) > 1 {
				create := fmt.Sprint(hook.cmds[1])
				if want := fmt.Sprintf("[FT.CREATE %s ON HASH PREFIX 1 %s: SCHEMA n NUMERIC SORTABLE]", index, index); create != want {
					t.Fatalf("probe %s, want %s", create, want)
				}
			}
			if len(hook.cmds) == 3 && fmt.Sprint(hook.cmds[2]) != fmt.Sprintf("[FT.DROPINDEX %s]", index) {
				t.Fatalf("cleanup %v does not drop only the probe index", hook.cmds[2])
			}
			var ae adbc.Error
			if !tc.failed {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.As(err, &ae) || ae.Code != adbc.StatusIO || !strings.Contains(err.Error(), index) {
				t.Fatalf("want an I/O error naming %s, got %v", index, err)
			}
		})
	}
}

// #790: Flex mode's capability probe writes. A user who may not run it, such
// as the documented read-only user, gets Flex mode without it and is sent
// nothing else. A check that doesn't answer fails; nothing was created.
func TestFlexCapabilityPermission(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		reply  any
		failed bool
	}{
		{"not permitted", flexProbeDenied, false},
		{"check refused", redisErr("NOPERM User has no permissions to run the 'fcall_ro' command"), true},
		{"check transport", io.EOF, true},
		{"check reply not an integer", "OK", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, hook := flexDetectStore(t, tc.reply)
			probe, err := s.configureSearch(ctx, true)
			if probe == flexProbePassed || len(hook.cmds) != 1 || len(hook.replies) != 0 {
				t.Fatalf("probe %v, commands %v, unused replies %v (err %v)", probe, hook.names(), hook.replies, err)
			}
			check := hook.cmds[0]
			fn := newReadOnlyRedisFunction(flexCapabilityPermissionLua)
			if len(check) < 7 || fmt.Sprint(check[:3]) != fmt.Sprint(fn.Args(0)) {
				t.Fatalf("permission check %v, want %v with the probe's names and FT.CREATE arguments", check, fn.Args(0))
			}
			index := fmt.Sprint(check[3])
			if !strings.HasPrefix(index, "adbc:flex-probe:") || strings.Count(index, ":") != 2 || fmt.Sprint(check[4]) != index+":" || fmt.Sprint(check[5]) != index+":1" {
				t.Fatalf("permission check %v outside the probe namespace", check)
			}
			// The check covers the probe's exact FT.CREATE.
			meta := &tableMeta{IndexName: index, KeyPrefix: index + ":", PlainIndex: true,
				Columns: []columnMeta{{Name: "n", Type: typeInt64, Indexed: true, PlainIndex: true}, {Name: "s", Type: typeString, Indexed: true, PlainIndex: true}}}
			if got, want := fmt.Sprint(check[6:]), fmt.Sprint(indexCreateArgs(meta)[1:]); got != want {
				t.Fatalf("checked FT.CREATE arguments %s, want %s", got, want)
			}
			if !tc.failed {
				if err != nil || !s.flex || probe != flexProbeNotPermitted {
					t.Fatalf("flex %v, probe %v, err %v; want Flex mode without the probe", s.flex, probe, err)
				}
				return
			}
			var ae adbc.Error
			if s.flex || !errors.As(err, &ae) || ae.Code != adbc.StatusIO || !strings.Contains(err.Error(), index) {
				t.Fatalf("flex %v; want an I/O error naming %s, got %v", s.flex, index, err)
			}
		})
	}
}

// A caller stop during the probe's permission check is the stop
// (CANCELLED/TIMEOUT, 57014), not an I/O failure. Nothing was created, the
// check is not resent and the connection keeps default mode.
func TestFlexProbeCheckCallerStop(t *testing.T) {
	for _, tc := range []struct {
		stop error
		code adbc.Status
	}{{context.Canceled, adbc.StatusCancelled}, {context.DeadlineExceeded, adbc.StatusTimeout}} {
		s, hook := flexDetectStore(t, fmt.Errorf("transport: %w", tc.stop))
		probe, err := s.configureSearch(context.Background(), true)
		var ae adbc.Error
		if probe != flexProbeNone || s.flex || len(hook.cmds) != 1 || !errors.As(err, &ae) || ae.Code != tc.code ||
			string(ae.SqlState[:]) != stateQueryCanceled || !strings.Contains(err.Error(), "adbc:flex-probe:") {
			t.Fatalf("%v: probe %v, flex %v, commands %v: %v", tc.stop, probe, s.flex, hook.names(), err)
		}
	}
}

// A plain-index table on a default-mode connection names the table and the
// option, and says when auto detection didn't decide.
func TestFlexTableRequired(t *testing.T) {
	meta := &tableMeta{Schema: defaultSchema, Name: "t", PlainIndex: true}
	for _, undecided := range []bool{false, true} {
		err := (&store{flexUndecided: undecided}).hydrateTableMetadata(context.Background(), meta, time.Time{})
		var ae adbc.Error
		if !errors.As(err, &ae) || ae.Code != adbc.StatusNotImplemented {
			t.Fatalf("undecided %v: %v", undecided, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, `table "public"."t" was created in Flex mode: plain-index tables require adbc.redis.flex=true`) || strings.Contains(msg, "does not support") {
			t.Fatalf("undecided %v: %q", undecided, msg)
		}
		if strings.Contains(msg, "detection") != undecided {
			t.Fatalf("undecided %v: detection hint in %q", undecided, msg)
		}
	}
	// Flex mode reads it.
	if err := (&store{flex: true}).hydrateTableMetadata(context.Background(), meta, time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestFlexDetectionRemembered(t *testing.T) {
	ctx := context.Background()
	newDB := func(t *testing.T, opts map[string]string) *databaseImpl {
		t.Helper()
		opts[adbc.OptionKeyURI] = "redis://default:unused@unused.invalid:1/0"
		d, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, managedTestDatabaseOptions(opts))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, tc := range []struct {
		name    string
		option  string
		replies []any // every connection's replies, in order
		flex    []bool
		probes  []int // commands sent by each connection
	}{
		{"ram remembered", "", []any{flexProbePermitted, nil, nil}, []bool{false, false}, []int{3, 0}},
		{"flex remembered", "", []any{flexProbePermitted, redisErr(flexSortableRefusal)}, []bool{true, true}, []int{2, 0}},
		{"flex at the index cap remembered", "", []any{flexProbePermitted, redisErr(flexDiskCapRefusal)}, []bool{true, true}, []int{2, 0}},
		{"undecided probes again", "", []any{flexProbePermitted, redisErr("NOPERM denied"), flexProbePermitted, redisErr("NOPERM denied")}, []bool{false, false}, []int{2, 2}},
		{"not permitted probes again", "", []any{flexProbeDenied, flexProbeDenied}, []bool{false, false}, []int{1, 1}},
		{"explicit true", "true", nil, []bool{true, true}, []int{0, 0}},
		{"explicit false", "false", nil, []bool{false, false}, []int{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := map[string]string{}
			if tc.option != "" {
				opts[OptionStringFlex] = tc.option
			}
			d := newDB(t, opts)
			replies := tc.replies
			for i := range tc.flex {
				take := min(tc.probes[i], len(replies))
				s, hook := flexDetectStore(t, replies[:take]...)
				replies = replies[take:]
				flex, err := d.resolveFlex(ctx, s)
				if err != nil || flex != tc.flex[i] || len(hook.cmds) != tc.probes[i] {
					t.Fatalf("connection %d: flex %v, %d commands, err %v; want %v, %d", i, flex, len(hook.cmds), err, tc.flex[i], tc.probes[i])
				}
			}
			want := tc.option
			if want == "" {
				want = "auto"
			}
			if got, _ := d.GetOption(ctx, OptionStringFlex); got != want {
				t.Fatalf("database option %q after detection, want %q", got, want)
			}
		})
	}
	// An uncertain probe fails Open and is not remembered.
	d := newDB(t, map[string]string{})
	s, _ := flexDetectStore(t, flexProbePermitted, io.EOF, nil)
	if _, err := d.resolveFlex(ctx, s); err == nil {
		t.Fatal("uncertain probe opened a connection")
	}
	if _, known := d.flexMode(); known {
		t.Fatal("uncertain probe was remembered")
	}
}

// Detected Flex gets the same worker defaults as adbc.redis.flex=true.
func TestFlexDetectedWorkerDefaults(t *testing.T) {
	ctx := context.Background()
	auto := strconv.Itoa(effectiveQueryWorkers(0))
	autoBudget := (&workerBudget{}).option(OptionStringQueryWorkerBudget)
	for _, tc := range []struct {
		name           string
		opts           map[string]string
		reply          error
		workers, limit string
	}{
		{"detected", map[string]string{}, redisErr(flexSortableRefusal), "32", "32"},
		{"detected explicit workers", map[string]string{OptionStringQueryWorkers: "4"}, redisErr(flexSortableRefusal), "4", "32"},
		{"detected explicit budget", map[string]string{OptionStringQueryWorkerBudget: "3"}, redisErr(flexSortableRefusal), "32", "3"},
		{"undecided", map[string]string{}, redisErr("NOPERM denied"), auto, autoBudget},
	} {
		tc.opts[adbc.OptionKeyURI] = "redis://default:unused@unused.invalid:1/0"
		d, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, managedTestDatabaseOptions(tc.opts))
		if err != nil {
			t.Fatal(err)
		}
		if workers, _ := d.GetOption(ctx, OptionStringQueryWorkers); tc.opts[OptionStringQueryWorkers] == "" && workers != auto {
			t.Fatalf("%s: query_workers %s before detection, want %s", tc.name, workers, auto)
		}
		s, _ := flexDetectStore(t, flexProbePermitted, tc.reply)
		flex, err := d.resolveFlex(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		d.applyFlexWorkers(flex) // as openConnection does after detection
		workers, _ := d.GetOption(ctx, OptionStringQueryWorkers)
		limit, _ := d.GetOption(ctx, OptionStringQueryWorkerBudget)
		if workers != tc.workers || limit != tc.limit || strconv.Itoa(effectiveQueryWorkers(d.connectionQueryWorkers(flex))) != tc.workers {
			t.Errorf("%s: query_workers %s budget %s, want %s and %s", tc.name, workers, limit, tc.workers, tc.limit)
		}
	}
}
