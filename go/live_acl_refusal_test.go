// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// liveACLNativeError is a direct native server reply.
type liveACLNativeError string

func (e liveACLNativeError) Error() string { return string(e) }
func (liveACLNativeError) RedisError()     {}

// liveACLReplies answers a live write's registration read and its FCALLs
// without a server. Each FCALL takes the next entry of fcall: nil
// acknowledges one row or reservation.
type liveACLReplies struct {
	t      *testing.T
	record string
	fcall  []error
	sent   int
}

func (*liveACLReplies) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *liveACLReplies) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		switch c := cmd.(type) {
		case *goredis.StringCmd:
			if c.Name() != "hget" {
				h.t.Fatalf("unexpected command %v", c.Args())
			}
			c.SetVal(h.record)
			return nil
		case onceCmd:
			if c.Name() != "fcall" || !c.NoRetry() {
				h.t.Fatalf("unexpected command %v", c.Args())
			}
			if h.sent == len(h.fcall) {
				h.t.Fatalf("FCALL %d sent after the refusal (replayed or continued)", h.sent+1)
			}
			err := h.fcall[h.sent]
			h.sent++
			if err != nil {
				c.SetErr(err)
				return err
			}
			c.SetVal(int64(1))
			return nil
		}
		h.t.Fatalf("unexpected command %v", cmd.Args())
		return nil
	}
}
func (h *liveACLReplies) ProcessPipelineHook(goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		h.t.Fatalf("unexpected pipeline of %d commands", len(cmds))
		return nil
	}
}

func liveACLFixture(t *testing.T, fcall ...error) (*store, *tableMeta, *liveACLReplies) {
	t.Helper()
	m := &tableMeta{Name: "t", Schema: liveSchema, Live: true, Adopted: true, KeyRows: true, KeyPrefix: "app:",
		IndexName: liveIndexPrefix + strings.Repeat("a", 32), LiveVersion: strings.Repeat("b", 32),
		Columns: []columnMeta{{Name: "n", Type: typeString, Nullable: true}}}
	raw, err := marshalLiveRecord(liveRecord{State: "ready", Meta: m})
	if err != nil {
		t.Fatal(err)
	}
	h := &liveACLReplies{t: t, record: string(raw), fcall: fcall}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	c.AddHook(h)
	t.Cleanup(func() { _ = c.Close() })
	return &store{client: c, liveTables: true}, m, h
}

// The forms Redis 8.8 replies with when its ACL check refuses FCALL before the
// function starts (the reply observed for a %R~ reader on Redis Software 8.8).
var liveACLRefusals = []error{
	liveACLNativeError("NOPERM No permissions to access a key"),
	liveACLNativeError("NOPERM User reader has no permissions to run the 'fcall' command"),
}

// Replies that do not prove the function never ran. An ACL failure inside a
// function body is an ERR reply after earlier calls in it may have written
// (Redis 8.8); a driver-authored NOPERM error_reply is not the server's
// pre-execution check; and a wrapped, joined or non-native NOPERM can also
// carry reply loss.
var liveACLUncertain = []error{
	liveACLNativeError("ERR ACL failure in script: User reader has no permissions to run the 'hdel' command script: f, on @user_function:2."),
	liveACLNativeError("NOPERM snapshot insert batch requires HSET"),
	fmt.Errorf("pipeline: %w", liveACLNativeError("NOPERM No permissions to access a key")),
	errors.Join(liveACLNativeError("NOPERM No permissions to access a key"), io.ErrUnexpectedEOF),
	errors.New("NOPERM No permissions to access a key"),
	io.ErrUnexpectedEOF,
}

func requireLiveRefusal(t *testing.T, err error, want ...string) {
	t.Helper()
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusUnauthorized || string(ae.SqlState[:]) != "42501" {
		t.Fatalf("want UNAUTHORIZED 42501, got %#v", err)
	}
	if strings.Contains(err.Error(), "uncertain") || !strings.Contains(err.Error(), "NOPERM") {
		t.Fatalf("refusal is not definite or hides the native reply: %v", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("missing %q: %v", w, err)
		}
	}
}

func requireLiveUncertain(t *testing.T, err error, want string) {
	t.Helper()
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusIO || ae.SqlState[0] != 0 || !strings.Contains(err.Error(), want) {
		t.Fatalf("want uncertain IO %q, got %#v", want, err)
	}
}

func TestLiveWriteDirectACLRefusalIsDefinite(t *testing.T) {
	rows := []rowChange{{key: "app:1", set: []any{"n", "x"}}, {key: "app:2", set: []any{"n", "y"}}}
	keys := []string{"app:1", "app:2"}
	for i, refusal := range liveACLRefusals {
		t.Run(fmt.Sprint("update first row ", i), func(t *testing.T) {
			s, m, h := liveACLFixture(t, refusal)
			requireLiveRefusal(t, s.updateLiveRows(context.Background(), m, rows), "live UPDATE", "row is unchanged", "earlier row changes may have applied")
			if h.sent != 1 {
				t.Fatalf("sent %d FCALLs", h.sent)
			}
		})
		t.Run(fmt.Sprint("update second row ", i), func(t *testing.T) {
			s, m, h := liveACLFixture(t, nil, refusal)
			requireLiveRefusal(t, s.updateLiveRows(context.Background(), m, rows), "live UPDATE", "earlier row changes may have applied")
			if h.sent != 2 {
				t.Fatalf("sent %d FCALLs", h.sent)
			}
		})
		t.Run(fmt.Sprint("delete first row ", i), func(t *testing.T) {
			s, m, h := liveACLFixture(t, refusal)
			requireLiveRefusal(t, s.deleteLiveKeys(context.Background(), m, keys), "live DELETE", "row is unchanged", "earlier row changes may have applied")
			if h.sent != 1 {
				t.Fatalf("sent %d FCALLs", h.sent)
			}
		})
		t.Run(fmt.Sprint("delete second row ", i), func(t *testing.T) {
			s, m, h := liveACLFixture(t, nil, refusal)
			requireLiveRefusal(t, s.deleteLiveKeys(context.Background(), m, keys), "live DELETE", "earlier row changes may have applied")
			if h.sent != 2 {
				t.Fatalf("sent %d FCALLs", h.sent)
			}
		})
		t.Run(fmt.Sprint("create reservation ", i), func(t *testing.T) {
			s, m, h := liveACLFixture(t, refusal)
			_, err := s.reserveLiveCreation(context.Background(), m)
			requireLiveRefusal(t, err, "live registration", "no registration or prefix claim was written")
			if h.sent != 1 {
				t.Fatalf("sent %d FCALLs", h.sent)
			}
		})
		t.Run(fmt.Sprint("register reservation ", i), func(t *testing.T) {
			s, m, h := liveACLFixture(t, refusal)
			_, err := s.reserveLive(context.Background(), m)
			requireLiveRefusal(t, err, "live registration", "no registration was written")
			if h.sent != 1 {
				t.Fatalf("sent %d FCALLs", h.sent)
			}
		})
	}
}

func TestLiveWriteUnprovenACLReplyStaysUncertain(t *testing.T) {
	rows := []rowChange{{key: "app:1", set: []any{"n", "x"}}}
	for i, reply := range liveACLUncertain {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			s, m, _ := liveACLFixture(t, reply)
			requireLiveUncertain(t, s.updateLiveRows(context.Background(), m, rows), "live UPDATE outcome is uncertain; earlier row changes may have applied")
			s, m, _ = liveACLFixture(t, reply)
			requireLiveUncertain(t, s.deleteLiveKeys(context.Background(), m, []string{"app:1"}), "live DELETE outcome is uncertain; earlier row changes may have applied")
			s, m, _ = liveACLFixture(t, reply)
			_, err := s.reserveLiveCreation(context.Background(), m)
			requireLiveUncertain(t, err, "live registration outcome uncertain; inspect before retrying")
			s, m, _ = liveACLFixture(t, reply)
			_, err = s.reserveLive(context.Background(), m)
			requireLiveUncertain(t, err, "live registration outcome uncertain; inspect before retrying")
		})
	}
}
