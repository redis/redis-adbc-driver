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

// flexInkeysHook supplies singleton counts, source types and match-all proofs.
type flexInkeysHook struct {
	t        *testing.T
	inkeys   map[string]int64
	types    map[string]any
	proof    any
	proofs   int
	count    int64
	checks   map[string]any // UPDATE size check replies
	failExec error
	typed    []string
	checked  [][]any // UPDATE size check arguments
	batches  []int
}

func (*flexInkeysHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *flexInkeysHook) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		query, ok := cmd.(onceCmd)
		if ok && slices.Equal(query.Args(), []any{"FT.SEARCH", "app_idx", "*", "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2}) {
			query.SetVal([]any{h.count})
			return nil
		}
		want := []any{"FT.SEARCH", "app_idx", "*", "NOCONTENT", "LIMIT", 0, int(h.count) + 1, "TIMEOUT", 0, "DIALECT", 2}
		if !ok || !slices.Equal(query.Args(), want) || h.proof == nil {
			h.t.Fatalf("unexpected membership proof %v", cmd.Args())
		}
		h.proofs++
		if err, ok := h.proof.(error); ok {
			query.SetErr(err)
			return err
		}
		query.SetVal(h.proof)
		return nil
	}
}

func (h *flexInkeysHook) ProcessPipelineHook(goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		h.batches = append(h.batches, len(cmds))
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
			case args[0] == "TYPE":
				key := args[1].(string)
				h.typed = append(h.typed, key)
				var ok bool
				if reply, ok = h.types[key]; !ok {
					h.t.Fatalf("unexpected TYPE %v", args)
				}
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
		return firstError(first, h.failExec)
	}
}

func TestFlexInkeysExplicitBatchesShareProof(t *testing.T) {
	keys := make([]string, flexUnmanagedBatchRows+2)
	inkeys := make(map[string]int64, len(keys))
	types := make(map[string]any, len(keys))
	for i := range keys {
		key := fmt.Sprintf("app:%d", i)
		keys[i] = key
		inkeys[key] = 0
		types[key] = "hash"
	}
	// The last HASH exists but the application index excludes it.
	want := keys[:len(keys)-1]
	s, hook := flexInkeysStore(t, true, inkeys, types)
	hook.count = flexInkeysProofLimit
	reply := []any{hook.count}
	for _, key := range want {
		reply = append(reply, key)
	}
	for len(reply) <= int(hook.count) {
		reply = append(reply, fmt.Sprintf("app:filler:%d", len(reply)))
	}
	hook.proof = reply
	got, err := s.flexUnmanagedMembers(t.Context(), flexInkeysMeta, keys, true)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %d members, want %d: %v", len(got), len(want), err)
	}
	if hook.proofs != 1 || !slices.Equal(hook.batches, []int{flexUnmanagedBatchRows, 2, flexUnmanagedBatchRows, 2}) {
		t.Fatalf("got %d proofs and pipeline sizes %v", hook.proofs, hook.batches)
	}
}

func firstError(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func flexInkeysStore(t *testing.T, flex bool, inkeys map[string]int64, types map[string]any) (*store, *flexInkeysHook) {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1", MaxRetries: -1})
	hook := &flexInkeysHook{t: t, inkeys: inkeys, types: types}
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	return &store{client: client, flex: flex}, hook
}

var flexInkeysMeta = &tableMeta{Schema: "public", Name: "app", KeyPrefix: "app:", IndexName: "app_idx", Adopted: true, KeyRows: true, AppIndex: true, Unmanaged: true, UnmanagedPrefixes: []string{"app:"}}

func TestFlexInkeysMissesUseApplicationIndex(t *testing.T) {
	binaryKey := "app:" + string([]byte{0xff, 0})
	keys := []string{"app:hit", binaryKey, "app:filtered", "app:gone", "app:string"}
	counts := map[string]int64{"app:hit": 1, binaryKey: 0, "app:filtered": 0, "app:gone": 0, "app:string": 0}
	types := map[string]any{binaryKey: "hash", "app:filtered": "hash", "app:gone": "none", "app:string": "string"}
	for _, retained := range []bool{false, true} {
		s, hook := flexInkeysStore(t, true, counts, types)
		hook.count = 3
		hook.proof = []any{int64(3), "app:hit", binaryKey, binaryKey}
		read := func(ctx context.Context, meta *tableMeta, keys []string) ([]string, error) {
			return s.flexUnmanagedMembers(ctx, meta, keys, false)
		}
		if retained {
			read = (&retainedCapture{store: s}).members
		}
		members, err := read(context.Background(), flexInkeysMeta, keys)
		if err != nil || !slices.Equal(members, []string{"app:hit", binaryKey}) ||
			!slices.Equal(hook.typed, keys[1:]) || hook.proofs != 1 {
			t.Fatalf("retained=%v: members %q, types %q, proofs %d, err %v", retained, members, hook.typed, hook.proofs, err)
		}
	}
}

func TestFlexInkeysMissesRequireCompleteProof(t *testing.T) {
	for name, proof := range map[string]any{
		"refusal":   errors.New("NOPERM search denied"),
		"nil":       goredis.Nil,
		"truncated": []any{int64(2), "app:other"},
		"changed":   []any{int64(1), "app:other"},
		"cap":       []any{int64(flexInkeysProofLimit), "app:other"},
		"empty key": []any{int64(2), "app:other", ""},
		"malformed": []any{int64(1), int64(42)},
		"warning":   map[any]any{"total_results": int64(0), "results": []any{}, "warning": []any{"partial"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, hook := flexInkeysStore(t, true, map[string]int64{"app:hit": 1, "app:miss": 0}, map[string]any{"app:miss": "hash"})
			hook.count = 2
			hook.proof = proof
			members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:hit", "app:miss"}, false)
			if members != nil || err == nil || hook.proofs != 1 {
				t.Fatalf("proof %v returned members %v and error %v", proof, members, err)
			}
		})
	}
	s, hook := flexInkeysStore(t, true, map[string]int64{"app:miss": 0}, map[string]any{"app:miss": "hash"})
	hook.count = flexInkeysProofLimit
	if members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:miss"}, false); err == nil || members != nil || hook.proofs != 0 {
		t.Fatalf("over-budget index returned members %v and error %v", members, err)
	}
}

func TestFlexInkeysMissesRequireDirectTypeReplies(t *testing.T) {
	for _, reply := range []any{goredis.Nil, int64(42), "", errors.New("NOPERM TYPE denied")} {
		s, hook := flexInkeysStore(t, true, map[string]int64{"app:miss": 0}, map[string]any{"app:miss": reply})
		if members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:miss"}, false); err == nil || members != nil || hook.proofs != 0 {
			t.Fatalf("TYPE %v returned members %v and error %v", reply, members, err)
		}
	}
	s, hook := flexInkeysStore(t, true, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.resolveFlexInkeysMisses(ctx, searchConn{s.client}, "app_idx", nil, []string{"app:miss"}, false, nil); err == nil || len(hook.typed) != 0 {
		t.Fatalf("cancelled check: %v after %v", err, hook.typed)
	}
}

func TestFlexInkeysPointProofLimit(t *testing.T) {
	s, hook := flexInkeysStore(t, true, map[string]int64{"app:miss": 0, "app:excluded": 0}, map[string]any{"app:miss": "hash", "app:excluded": "hash"})
	hook.count = flexInkeysPointProofLimit - 1
	proof := make([]any, hook.count+1)
	proof[0] = hook.count
	proof[1] = "app:miss"
	for i := 2; i < len(proof); i++ {
		proof[i] = fmt.Sprintf("app:other-%d", i)
	}
	hook.proof = proof
	keys := []string{"app:miss", "app:excluded"}
	members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, keys, true)
	if err != nil || !slices.Equal(members, keys[:1]) || hook.proofs != 1 {
		t.Fatalf("point proof: members %q, proof requests %d, error %v", members, hook.proofs, err)
	}
	hook.count++
	members, err = s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, keys, true)
	if err == nil || members != nil || hook.proofs != 1 {
		t.Fatalf("oversize point proof: members %q, proof requests %d, error %v", members, hook.proofs, err)
	}
}

func TestFlexInkeysScanCanSwitchToCompleteInventory(t *testing.T) {
	s, hook := flexInkeysStore(t, true, map[string]int64{"app:miss": 0}, map[string]any{"app:miss": "hash"})
	hook.count = flexInkeysProofLimit
	proof := []any{hook.count, "app:already", "app:miss", "app:miss", "other:outside", "app:child:metadata", "app:queued"}
	for len(proof) <= int(hook.count) {
		proof = append(proof, fmt.Sprintf("app:filler-%d", len(proof)))
	}
	hook.proof = proof
	var inventory []string
	got, err := s.flexUnmanagedMembersWithInventory(t.Context(), flexInkeysMeta, []string{"app:miss"}, false, &inventory)
	if err != nil || got != nil || len(inventory) != flexInkeysProofLimit || hook.proofs != 1 {
		t.Fatalf("scan membership=%v, inventory size=%d, proofs=%d, error=%v", got, len(inventory), hook.proofs, err)
	}
	scan := &flexUnmanagedScan{meta: flexInkeysMeta, seen: map[string]bool{"app:already": true, "app:queued": false, "app:miss": false}}
	scan.useIndexInventory(inventory)
	if !scan.direct || !scan.membersReady || scan.seen != nil || len(scan.pending) != flexInkeysProofLimit-4 ||
		!slices.Equal(scan.pending[:2], []string{"app:miss", "app:queued"}) {
		t.Fatalf("invalid inventory transition: direct=%t, ready=%t, seen=%v, pending size=%d", scan.direct, scan.membersReady, scan.seen, len(scan.pending))
	}
	for _, expected := range []int64{flexInkeysProofLimit, flexInkeysPointProofLimit} {
		hook.count, hook.proof = expected, proof[:len(proof)-1]
		inventory = nil
		got, err = s.flexUnmanagedMembersWithInventory(t.Context(), flexInkeysMeta, []string{"app:miss"}, false, &inventory)
		if err == nil || got != nil || inventory != nil {
			t.Fatalf("invalid inventory escaped the proof: count=%d, error=%v", expected, err)
		}
	}
	if hook.proofs != 2 {
		t.Fatalf("oversized inventory was fetched: %d proof requests", hook.proofs)
	}
}

func TestFlexInkeysAbsentKeysNeedNoProof(t *testing.T) {
	for _, flex := range []bool{false, true} {
		s, hook := flexInkeysStore(t, flex, map[string]int64{"app:hit": 1, "app:gone": 0}, map[string]any{"app:gone": "none"})
		members, err := s.flexUnmanagedMembers(context.Background(), flexInkeysMeta, []string{"app:hit", "app:gone"}, false)
		if err != nil || !slices.Equal(members, []string{"app:hit"}) || hook.proofs != 0 || (len(hook.typed) > 0) != flex {
			t.Fatalf("flex=%v: members %v, types %v, proofs %d, err %v", flex, members, hook.typed, hook.proofs, err)
		}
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
