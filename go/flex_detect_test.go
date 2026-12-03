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

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// flexDetectHook answers each command with the next scripted reply (nil is
// OK) and records the commands. It refuses pipelines and extra commands.
type flexDetectHook struct {
	replies []error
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
		err := h.replies[0]
		h.replies = h.replies[1:]
		if _, retries := cmd.(interface{ NoRetry() bool }); !retries {
			return fmt.Errorf("%v could be resent", cmd.Args())
		}
		if err == nil {
			cmd.(onceCmd).SetVal("OK")
		}
		return err
	}
}

func (h *flexDetectHook) names() []string {
	names := make([]string, len(h.cmds))
	for i, cmd := range h.cmds {
		names[i] = strings.ToUpper(fmt.Sprint(cmd[0]))
	}
	return names
}

func flexDetectStore(t *testing.T, replies ...error) (*store, *flexDetectHook) {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{})
	hook := &flexDetectHook{replies: replies}
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	return &store{client: client}, hook
}

const flexSortableRefusal = "SEARCH_QUERY_BAD Disk index does not support SORTABLE fields"

func TestFlexOptionValues(t *testing.T) {
	ctx := context.Background()
	d, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, map[string]string{adbc.OptionKeyURI: "redis://default:unused@unused.invalid:1/0"})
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
	for _, tc := range []struct {
		name    string
		replies []error
		want    flexDetection
		failed  bool     // Open fails with an I/O error naming the probe index
		cmds    []string // commands sent, in order
	}{
		{"ram", []error{nil, nil}, flexNotDetected, false, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"ram drop fails", []error{nil, redisErr("ERR drop failed")}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"ram drop transport", []error{nil, io.EOF}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"search on flex", []error{redisErr(flexSortableRefusal)}, flexDetected, false, []string{"FT.CREATE"}},
		// Older Flex builds are unsupported; their generic refusal decides nothing.
		{"older flex build", []error{redisErr("SORTABLE is not supported in Redis Flex")}, flexUndecided, false, []string{"FT.CREATE"}},
		{"noperm", []error{redisErr("NOPERM User has no permissions to run the 'FT.CREATE' command")}, flexUndecided, false, []string{"FT.CREATE"}},
		{"unknown command", []error{redisErr("ERR unknown command 'FT.CREATE'")}, flexUndecided, false, []string{"FT.CREATE"}},
		{"other refusal", []error{redisErr("SEARCH_DISK_CREATION write-buffer budget exceeds Search disk maximum memory")}, flexUndecided, false, []string{"FT.CREATE"}},
		// Not a direct native reply: the index may exist, so drop it once.
		{"transport", []error{io.EOF, nil}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"transport cleanup fails", []error{io.EOF, io.EOF}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"wrapped refusal", []error{fmt.Errorf("reply: %w", redisErr(flexSortableRefusal)), nil}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"joined refusal", []error{errors.Join(redisErr(flexSortableRefusal), io.EOF), nil}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
		{"plain-text refusal", []error{errors.New(flexSortableRefusal), nil}, flexUndecided, true, []string{"FT.CREATE", "FT.DROPINDEX"}},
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
			index := fmt.Sprint(hook.cmds[0][1])
			if !strings.HasPrefix(index, "adbc-flex-probe:") {
				t.Fatalf("probe index %q outside the probe namespace", index)
			}
			create := fmt.Sprint(hook.cmds[0])
			if want := fmt.Sprintf("[FT.CREATE %s ON HASH PREFIX 1 %s: SCHEMA n NUMERIC SORTABLE]", index, index); create != want {
				t.Fatalf("probe %s, want %s", create, want)
			}
			if len(hook.cmds) == 2 && fmt.Sprint(hook.cmds[1]) != fmt.Sprintf("[FT.DROPINDEX %s]", index) {
				t.Fatalf("cleanup %v does not drop only the probe index", hook.cmds[1])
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

func TestFlexDetectionRemembered(t *testing.T) {
	ctx := context.Background()
	newDB := func(t *testing.T, opts map[string]string) *databaseImpl {
		t.Helper()
		opts[adbc.OptionKeyURI] = "redis://default:unused@unused.invalid:1/0"
		d, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, tc := range []struct {
		name    string
		option  string
		replies []error // per connection: one reply list each
		flex    []bool
		probes  []int // commands sent by each connection
	}{
		{"ram remembered", "", []error{nil, nil}, []bool{false, false}, []int{2, 0}},
		{"flex remembered", "", []error{redisErr(flexSortableRefusal)}, []bool{true, true}, []int{1, 0}},
		{"undecided probes again", "", []error{redisErr("NOPERM denied"), redisErr("NOPERM denied")}, []bool{false, false}, []int{1, 1}},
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
	s, _ := flexDetectStore(t, io.EOF, nil)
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
		d, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		if workers, _ := d.GetOption(ctx, OptionStringQueryWorkers); tc.opts[OptionStringQueryWorkers] == "" && workers != auto {
			t.Fatalf("%s: query_workers %s before detection, want %s", tc.name, workers, auto)
		}
		s, _ := flexDetectStore(t, tc.reply)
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
