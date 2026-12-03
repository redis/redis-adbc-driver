// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// flexInkeysHook answers pipelined FT.SEARCH INKEYS counts and HASH size
// calls from maps keyed by source key. A size entry holds one reply per round.
type flexInkeysHook struct {
	t        *testing.T
	inkeys   map[string]int64
	sizes    map[string][]any
	checks   map[string]any // UPDATE size check replies
	failExec error
	rounds   [][][]any // size-call arguments per pipeline
	checked  [][]any   // UPDATE size check arguments
}

func (*flexInkeysHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *flexInkeysHook) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		return fmt.Errorf("unexpected command %v", cmd.Args())
	}
}
func (h *flexInkeysHook) ProcessPipelineHook(goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		var sizes [][]any
		var first error
		for _, cmder := range cmds {
			var cmd *goredis.Cmd
			switch c := cmder.(type) {
			case onceCmd:
				cmd = c.Cmd
			case *goredis.Cmd:
				// Retained capture's INKEYS reads predate this check.
				if c.Args()[0] != "FT.SEARCH" {
					h.t.Fatalf("%v could be resent", c.Args())
				}
				cmd = c
			default:
				h.t.Fatalf("unexpected command type %T", cmder)
			}
			args := cmd.Args()
			var reply any
			switch {
			case args[0] == "FT.SEARCH":
				n, ok := h.inkeys[args[5].(string)]
				if !ok {
					h.t.Fatalf("unexpected membership check %v", args)
				}
				reply = map[any]any{"attributes": []any{}, "format": "STRING", "results": []any{}, "total_results": n, "warning": []any{}}
			case args[0] == "FCALL_RO" && args[1] == flexHashSizeScript.Name():
				sizes = append(sizes, args)
				key := args[3].(string)
				if len(h.sizes[key]) == 0 {
					h.t.Fatalf("unexpected size check %v", args[2:])
				}
				reply, h.sizes[key] = h.sizes[key][0], h.sizes[key][1:]
			case args[0] == "FCALL_RO" && args[1] == flexKeyRowCheckScript.Name():
				h.checked = append(h.checked, args)
				var ok bool
				if reply, ok = h.checks[args[3].(string)]; !ok {
					h.t.Fatalf("unexpected UPDATE size check %v", args[2:])
				}
			default:
				h.t.Fatalf("unexpected command %v", args)
			}
			if err, ok := reply.(error); ok {
				cmd.SetErr(err)
				first = firstError(first, err)
				continue
			}
			cmd.SetVal(reply)
		}
		if sizes != nil {
			h.rounds = append(h.rounds, sizes)
		}
		return firstError(first, h.failExec)
	}
}

func firstError(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func flexInkeysStore(t *testing.T, flex bool, inkeys map[string]int64, sizes map[string][]any) (*store, *flexInkeysHook) {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1", MaxRetries: -1})
	hook := &flexInkeysHook{t: t, inkeys: inkeys, sizes: sizes}
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	return &store{client: client, flex: flex}, hook
}

var flexInkeysMeta = &tableMeta{Schema: "public", Name: "app", KeyPrefix: "app:", IndexName: "app_idx", Adopted: true, KeyRows: true, AppIndex: true, Unmanaged: true, UnmanagedPrefixes: []string{"app:"}}

// A key INKEYS doesn't match is a non-member only after a direct, complete
// size reply proves it is no longer a HASH or is certainly under 8 MiB (#796).
func TestFlexInkeysMissesMeasureNonMembers(t *testing.T) {
	s, hook := flexInkeysStore(t, true,
		map[string]int64{"app:a": 1, "app:b": 0, "app:c": 0, "app:d": 0},
		map[string][]any{
			"app:b": {[]any{int64(0)}},
			"app:c": {[]any{int64(1), "0", int64(100)}},
			"app:d": {[]any{int64(1), "9", int64(5000)}, []any{int64(1), "0", int64(6000)}},
		})
	members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:a", "app:b", "app:c", "app:d"})
	if err != nil || !slices.Equal(members, []string{"app:a"}) {
		t.Fatalf("members %v, %v; want [app:a]", members, err)
	}
	if len(hook.rounds) != 2 || len(hook.rounds[0]) != 3 || len(hook.rounds[1]) != 1 {
		t.Fatalf("size rounds %v; want three keys, then app:d alone", hook.rounds)
	}
	want := []any{"FCALL_RO", flexHashSizeScript.Name(), int64(1), "app:b", "0", int64(0), int64(flexInkeysHashBytes), int64(flexHashSizeBudget)}
	if got := hook.rounds[0][0]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("first size call %v, want %v", got, want)
	}
	if got := hook.rounds[1][0]; fmt.Sprint(got[3:6]) != fmt.Sprint([]any{"app:d", "9", int64(5000)}) {
		t.Fatalf("continuation %v does not resume app:d at cursor 9 with 5000 bytes", got)
	}
}

func TestFlexInkeysMissesFailLargeHashes(t *testing.T) {
	key := "app:" + string([]byte{0xff, 0})
	s, _ := flexInkeysStore(t, true, map[string]int64{"app:a": 1, key: 0}, map[string][]any{key: {[]any{int64(2)}}})
	members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:a", key})
	var ae adbc.Error
	if members != nil || err == nil || !errors.As(err, &ae) || ae.Code != adbc.StatusNotImplemented ||
		!strings.Contains(err.Error(), fmt.Sprintf("%q", key)) || !strings.Contains(err.Error(), "over 8 MiB") {
		t.Fatalf("got %v, %v; want the Flex limit error naming %q", members, err, key)
	}
}

// Errors, refusals and malformed replies never let a key be omitted.
func TestFlexInkeysMissesRequireDirectReplies(t *testing.T) {
	for name, reply := range map[string]any{
		"refusal":       errors.New("NOPERM this user has no permissions to run the 'hscan' command"),
		"nil":           goredis.Nil,
		"empty":         []any{},
		"state":         []any{int64(3)},
		"short":         []any{int64(1), "0"},
		"cursor":        []any{int64(1), "x", int64(5)},
		"negative":      []any{int64(1), "0", int64(-1)},
		"limit":         []any{int64(1), "0", int64(flexInkeysHashBytes)},
		"bytes type":    []any{int64(1), "0", "5"},
		"padded":        []any{int64(0), int64(0)},
		"non-array":     "OK",
		"large padded":  []any{int64(2), "0"},
		"string status": []any{"1", "0", int64(5)},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := flexInkeysStore(t, true, map[string]int64{"app:b": 0}, map[string][]any{"app:b": {reply}})
			if members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:b"}); err == nil {
				t.Fatalf("reply %v omitted app:b (members %v)", reply, members)
			}
		})
	}
	// A continuation may not report fewer bytes than it was given.
	s, _ := flexInkeysStore(t, true, map[string]int64{"app:b": 0}, map[string][]any{"app:b": {[]any{int64(1), "7", int64(500)}, []any{int64(1), "0", int64(499)}}})
	if _, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:b"}); err == nil {
		t.Fatal("decreasing continuation omitted app:b")
	}
	// Direct replies with an unaccounted outer pipeline error still fail.
	s, hook := flexInkeysStore(t, true, map[string]int64{"app:b": 0}, map[string][]any{"app:b": {[]any{int64(1), "0", int64(5)}}})
	hook.failExec = errors.New("connection reset")
	if _, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:b"}); err == nil {
		t.Fatal("outer pipeline error omitted app:b")
	}
	// Cancellation stops before another round.
	ctx, cancel := context.WithCancel(context.Background())
	s, hook = flexInkeysStore(t, true, nil, map[string][]any{"app:b": {[]any{int64(1), "7", int64(5)}}})
	cancel()
	if err := s.flexInkeysMisses(ctx, []string{"app:b"}); err == nil || len(hook.rounds) != 0 {
		t.Fatalf("cancelled check: %v after %d rounds", err, len(hook.rounds))
	}
}

// INKEYS is reliable on RAM: default mode, including unmanaged partitions,
// keeps treating a count of 0 as non-membership without a size check.
func TestFlexInkeysMissesOnlyInFlexMode(t *testing.T) {
	s, hook := flexInkeysStore(t, false, map[string]int64{"app:a": 1, "app:b": 0}, nil)
	members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:a", "app:b"})
	if err != nil || !slices.Equal(members, []string{"app:a"}) || len(hook.rounds) != 0 {
		t.Fatalf("default mode: %v, %v after %d size rounds", members, err, len(hook.rounds))
	}
}

// Retained capture gates application-index and foreign sources with the same
// singleton INKEYS count, so Flex mode measures its non-members too.
func TestFlexRetainedCaptureMembersMeasureNonMembers(t *testing.T) {
	keys := []string{"app:a", "app:b"}
	s, _ := flexInkeysStore(t, true, map[string]int64{"app:a": 1, "app:b": 0}, map[string][]any{"app:b": {[]any{int64(2)}}})
	if members, err := (&retainedCapture{store: s}).members(context.Background(), flexInkeysMeta, keys); err == nil || !strings.Contains(err.Error(), "over 8 MiB") {
		t.Fatalf("Flex retained capture: %v, %v; want the Flex limit error", members, err)
	}
	s, _ = flexInkeysStore(t, true, map[string]int64{"app:a": 1, "app:b": 0}, map[string][]any{"app:b": {[]any{int64(1), "0", int64(64)}}})
	if members, err := (&retainedCapture{store: s}).members(context.Background(), flexInkeysMeta, keys); err != nil || !slices.Equal(members, []string{"app:a"}) {
		t.Fatalf("Flex retained capture of a small non-member: %v, %v", members, err)
	}
	s, hook := flexInkeysStore(t, false, map[string]int64{"app:a": 1, "app:b": 0}, nil)
	if members, err := (&retainedCapture{store: s}).members(context.Background(), flexInkeysMeta, keys); err != nil || !slices.Equal(members, []string{"app:a"}) || len(hook.rounds) != 0 {
		t.Fatalf("default-mode retained capture: %v, %v after %d size rounds", members, err, len(hook.rounds))
	}
}

// Flex mode refuses a source INSERT row whose HASH bound reaches 8 MiB before
// sending it; one byte under is sent. Default mode keeps its own ceiling.
func TestFlexSourceInsertHashLimit(t *testing.T) {
	meta := &tableMeta{Schema: "public", Name: "app", Unmanaged: true,
		Columns: []columnMeta{{Name: keyField, Type: typeString}, {Name: "v", Type: typeString}}}
	value := strings.Repeat("x", flexInkeysHashBytes-flexHashBytes(1, len("v")))
	if flexHashBytes(1, len("v")+len(value)) != flexInkeysHashBytes {
		t.Fatal("fixture is not at the limit")
	}
	rows := [][]Value{{stringValue("app:1"), stringValue(value)}}
	s, hook := flexDetectStore(t)
	s.flex = true
	n, err := s.writeUnmanagedKeyRows(context.Background(), meta, rows)
	wantInvalidArgument(t, err, "unmanaged INSERT row reaches 8 MiB")
	if n != 0 || len(hook.cmds) != 0 {
		t.Fatalf("Flex row at the HASH limit wrote %d rows and sent %v", n, hook.names())
	}
	under := [][]Value{{stringValue("app:1"), stringValue(value[1:])}}
	if _, err := s.writeUnmanagedKeyRows(context.Background(), meta, under); err != nil && strings.Contains(err.Error(), "reaches 8 MiB") {
		t.Fatal("Flex refused a row one byte under the HASH limit:", err)
	}
	s, _ = flexDetectStore(t)
	if _, err := s.writeUnmanagedKeyRows(context.Background(), meta, rows); err != nil && strings.Contains(err.Error(), "reaches 8 MiB") {
		t.Fatal("default mode applied the Flex HASH limit:", err)
	}
	// A row the Flex row-call ceiling refuses keeps that diagnostic.
	s, _ = flexDetectStore(t)
	s.flex = true
	_, err = s.writeUnmanagedKeyRows(context.Background(), meta, [][]Value{{stringValue("app:1"), stringValue(strings.Repeat("x", flexRowCallBytes))}})
	wantInvalidArgument(t, err, "unmanaged INSERT row exceeds 24 MiB")
}

// Flex unmanaged UPDATE checks every change before writing any row (#796): a
// change that would grow a HASH to 8 MiB, or that it can't measure, is refused,
// and only direct replies allow a change.
func TestFlexUpdateSizeCheckBeforeWriting(t *testing.T) {
	changes := []rowChange{
		{key: "app:a", set: []any{"v", "1"}},
		{key: "app:b", set: []any{"v", "2"}, del: []string{"w"}},
		{key: "app:c", del: []string{"w"}},
	}
	s, hook := flexInkeysStore(t, true, nil, nil)
	hook.checks = map[string]any{"app:a": int64(1), "app:b": int64(0), "app:c": int64(1)}
	if err := s.checkFlexKeyRowSizes(context.Background(), changes); err != nil {
		t.Fatal(err)
	}
	want := []any{"FCALL_RO", flexKeyRowCheckScript.Name(), int64(1), "app:b", int64(1), "v", "2", "w"}
	if len(hook.checked) != 3 || fmt.Sprint(hook.checked[1]) != fmt.Sprint(want) {
		t.Fatalf("checks %v; want three, the second %v", hook.checked, want)
	}
	for name, tc := range map[string]struct {
		reply any
		code  adbc.Status
		text  string
	}{
		"limit":     {int64(-2), adbc.StatusInvalidArgument, `unmanaged UPDATE would grow HASH "app:b" to 8 MiB or more`},
		"budget":    {int64(-3), adbc.StatusNotImplemented, `cannot check whether unmanaged UPDATE would grow HASH "app:b" to 8 MiB`},
		"code":      {int64(2), adbc.StatusIO, "invalid Flex unmanaged UPDATE size reply"},
		"empties":   {int64(-1), adbc.StatusIO, "invalid Flex unmanaged UPDATE size reply"},
		"string":    {"1", adbc.StatusIO, "invalid Flex unmanaged UPDATE size reply"},
		"array":     {[]any{int64(1)}, adbc.StatusIO, "invalid Flex unmanaged UPDATE size reply"},
		"refusal":   {errors.New("NOPERM this user has no permissions to run the 'hscan' command"), adbc.StatusIO, "NOPERM"},
		"redis nil": {goredis.Nil, adbc.StatusIO, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, hook := flexInkeysStore(t, true, nil, nil)
			hook.checks = map[string]any{"app:a": int64(1), "app:b": tc.reply, "app:c": int64(1)}
			err := s.checkFlexKeyRowSizes(context.Background(), changes)
			var ae adbc.Error
			if err == nil || !strings.Contains(err.Error(), tc.text) || strings.Contains(err.Error(), "earlier row changes") {
				t.Fatalf("reply %v: got %v, want %q before any write", tc.reply, err, tc.text)
			}
			if tc.code != adbc.StatusIO && (!errors.As(err, &ae) || ae.Code != tc.code) {
				t.Fatalf("reply %v: got %v, want status %v", tc.reply, err, tc.code)
			}
		})
	}
	// Direct replies with an unaccounted outer pipeline error still fail.
	s, hook = flexInkeysStore(t, true, nil, nil)
	hook.checks = map[string]any{"app:a": int64(1), "app:b": int64(1), "app:c": int64(1)}
	hook.failExec = errors.New("connection reset")
	if err := s.checkFlexKeyRowSizes(context.Background(), changes); err == nil {
		t.Fatal("outer pipeline error allowed the UPDATE")
	}
}

// A refusal found while writing rows says that earlier rows may have changed.
func TestFlexKeyRowSizeErrorAfterWrites(t *testing.T) {
	for code, status := range map[int64]adbc.Status{-2: adbc.StatusInvalidArgument, -3: adbc.StatusNotImplemented, 7: adbc.StatusIO} {
		err := flexKeyRowSizeError("app:\xff", code, true)
		var ae adbc.Error
		if !errors.As(err, &ae) || ae.Code != status || !strings.HasSuffix(err.Error(), "; earlier row changes may have applied") {
			t.Fatalf("code %d: %v; want status %v noting earlier changes", code, err, status)
		}
	}
	key := "app:" + string([]byte{0xff, 0})
	if err := flexKeyRowSizeError(key, -2, false); !strings.Contains(err.Error(), fmt.Sprintf("%q", key)) {
		t.Fatalf("%v doesn't quote the binary key", err)
	}
}

// Only Flex mode uses the size-checking update function; the default function
// is unchanged.
func TestFlexKeyRowUpdateFunction(t *testing.T) {
	if flexKeyRowUpdateLua != keyRowUpdateHead+flexKeyRowSizeLua+keyRowUpdateApply || keyRowUpdateLua != keyRowUpdateHead+keyRowUpdateApply {
		t.Fatal("update functions are not composed from their parts")
	}
	if strings.Contains(keyRowUpdateLua, "HSCAN") || flexKeyRowUpdateScript.Name() == keyRowUpdateScript.Name() {
		t.Fatal("the default update function measures sizes")
	}
	if flexKeyRowUpdateScript.Command() != "FCALL" || flexKeyRowCheckScript.Command() != "FCALL_RO" {
		t.Fatalf("commands %s and %s", flexKeyRowUpdateScript.Command(), flexKeyRowCheckScript.Command())
	}
}
