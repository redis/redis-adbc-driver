// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"

	"github.com/adbc-drivers/redis/go/internal/tlstrust"
	goredis "github.com/redis/go-redis/v9"
)

func TestArrowGuardedHashReadACLAndMismatch(t *testing.T) {
	if os.Getenv("REDIS_OLTP_POINT_GUARDED_TEST") == "" {
		t.Skip("set REDIS_OLTP_POINT_GUARDED_TEST on the owned fixture with ARROW.HGETALL.IF")
	}
	a := newACLHarness(t)
	const guard = "oltp:guarded:{fixture}:registry"
	const source = "oltp:guarded:{fixture}:source"
	const wrongType = "oltp:guarded:{fixture}:string"
	for _, err := range []error{
		a.raw.HSet(a.ctx, guard, "table", "ready").Err(),
		a.raw.HSet(a.ctx, source, "column\x00", "data\x00").Err(),
		a.raw.Set(a.ctx, wrongType, "not a HASH", 0).Err(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = a.raw.Del(a.ctx, guard, source, wrongType).Err() })

	const cmd = "ARROW.HGETALL.IF"
	for _, test := range []struct {
		name, key, expected, wantError string
		noGuard, noSource              bool
	}{
		{name: "match", key: source, expected: "ready"},
		{name: "mismatch", key: wrongType, expected: "stale", wantError: "guard changed"},
		{name: "wrong_type", key: wrongType, expected: "ready", wantError: "WRONGTYPE"},
		{name: "guard_denied", key: source, expected: "ready", noGuard: true, wantError: "guard read failed"},
		{name: "source_denied", key: source, expected: "ready", noSource: true, wantError: "NOPERM"},
	} {
		t.Run(test.name, func(t *testing.T) {
			name := "it_oltp_guard_" + test.name
			rules := []string{"+hello", "+ping", "+arrow.hgetall.if", "~" + guard, "~" + source, "~" + wrongType}
			if !test.noGuard {
				rules = append(rules, "+hget")
			}
			if !test.noSource {
				rules = append(rules, "+hgetall")
			}
			a.user(name, rules...)
			opts, err := goredis.ParseURL(a.userURI(name))
			if err != nil {
				t.Fatal(err)
			}
			opts.DisableIdentity = true
			if opts.TLSConfig != nil {
				opts.TLSConfig.RootCAs, err = tlstrust.Roots()
				if err != nil {
					t.Fatal(err)
				}
			}
			reader := goredis.NewClient(opts)
			defer reader.Close()
			got, err := reader.Do(a.ctx, cmd, guard, test.key, "table", test.expected).Text()
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("expected %q, got %v", test.wantError, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			row, err := decodeFullArrowHash(strings.NewReader(got))
			if err != nil || len(row) != 1 || row["column\x00"] != "data\x00" {
				t.Fatalf("guarded HASH image did not preserve binary fields: %v", err)
			}
		})
	}
}
