// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// A read-only live reader (registrations, source pattern and SCAN, as in
// docs/live-hash-tables.md#permissions) writes nothing: Redis refuses each
// live write's FCALL before the function runs. The driver reports that as a
// definite insufficient_privilege refusal, not an uncertain outcome.
func TestACLLiveReaderWritesRefusedDefinitely(t *testing.T) {
	a := newACLHarness(t)
	const prefix = "it:acl:live:"
	f := &hashFixture{h: a.sqlHarness, raw: a.raw, opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URI")}), prefix: prefix + "rows:"}
	f.clear()
	f.dropStaleLive()
	t.Cleanup(f.clear)
	for _, p := range []string{prefix + "sql:", prefix + "arrow:"} {
		other := &hashFixture{h: f.h, raw: f.raw, opts: f.opts, prefix: p}
		other.clear()
		t.Cleanup(other.clear)
	}
	f.hset(f.prefix+"one", "id", "1", "label", "a")
	f.hset(f.prefix+"two", "id", "2", "label", "b")
	registerLive(t, f.h, f.h.ctx, f.opts, HashAdoptOptions{Prefix: f.prefix, Table: "it_acl_live", Apply: true})
	t.Cleanup(func() {
		for _, table := range []string{"it_acl_live", "it_acl_live_sql", "it_acl_live_arrow"} {
			if err := UnregisterLiveHashes(context.Background(), f.opts, table); err != nil && !isStatus(err, adbc.StatusNotFound) {
				t.Error(table, err)
			}
		}
	})

	// Live creation checks every index for overlapping prefixes before the
	// guarded write. Include an index outside the reader's source-key grant
	// and allow FT.INFO to read definitions across the fixture.
	unrelated := &hashFixture{h: f.h, raw: f.raw, opts: f.opts, prefix: "it:acl:unrelated:"}
	unrelated.appIndex("it_acl_live_unrelated_idx", "SCHEMA", "label", "TAG")
	a.user("it_acl_live_ro", append(a.readOnlyCommands(),
		"%R~adbc:*", "%R~"+livePrefix+"*", "%R~"+prefix+"*", "+scan", "(+ft.info %R~*)")...)
	u := a.connectReader("it_acl_live_ro", map[string]string{OptionStringReadTimeout: "60s"})
	if err := u.conn.(adbc.GetSetOptionsWithContext).SetOption(u.ctx, OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	u.expectRows(`SELECT id, label FROM redis_live.it_acl_live ORDER BY id`, "1|a", "2|b")

	source := func() map[string]map[string]string {
		out := map[string]map[string]string{}
		for _, key := range []string{f.prefix + "one", f.prefix + "two"} {
			out[key] = f.raw.HGetAll(f.h.ctx, key).Val()
		}
		return out
	}
	control := func() [2]map[string]string {
		return [2]map[string]string{f.raw.HGetAll(f.h.ctx, liveRegistry).Val(), f.raw.HGetAll(f.h.ctx, liveCreationClaims).Val()}
	}
	before, controlBefore := source(), control()
	refused := func(op string, err error, want ...string) {
		t.Helper()
		var ae adbc.Error
		if !errors.As(err, &ae) || ae.Code != adbc.StatusUnauthorized || sqlState(err) != statePermissionDenied {
			t.Fatalf("%s: want UNAUTHORIZED %s, got %v (SQLSTATE %q)", op, statePermissionDenied, err, sqlState(err))
		}
		if strings.Contains(err.Error(), "uncertain") || !strings.Contains(err.Error(), "refused by Redis ACL before it ran") || !strings.Contains(err.Error(), "NOPERM") {
			t.Fatalf("%s: refusal is not definite: %v", op, err)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Fatalf("%s: missing %q: %v", op, w, err)
			}
		}
		if after := source(); !maps.EqualFunc(before, after, maps.Equal) {
			t.Fatalf("%s changed source HASHes: %v -> %v", op, before, after)
		}
		if after := control(); !maps.Equal(controlBefore[0], after[0]) || !maps.Equal(controlBefore[1], after[1]) {
			t.Fatalf("%s changed live registrations or creation claims", op)
		}
	}

	for _, sql := range []string{
		`UPDATE redis_live.it_acl_live SET label = 'x' WHERE __key = '` + f.prefix + `one'`,
		`UPDATE redis_live.it_acl_live SET label = 'x'`,
	} {
		refused(sql, u.execErr(sql), "live UPDATE", "this row is unchanged")
	}
	for _, sql := range []string{
		`DELETE FROM redis_live.it_acl_live WHERE __key = '` + f.prefix + `two'`,
		`DELETE FROM redis_live.it_acl_live`,
	} {
		refused(sql, u.execErr(sql), "live DELETE", "this row is unchanged")
	}
	sql := `CREATE TABLE redis_live.it_acl_live_sql (n TEXT) WITH (prefix = '` + prefix + `sql:')`
	refused(sql, u.execErr(sql), "live registration", "no registration or prefix claim was written")

	st, _ := unmanagedArrowInput(t, u, liveSchema, adbc.OptionValueIngestModeCreate, []string{prefix + "arrow:one"}, []int64{1})
	if err := st.SetOption(u.ctx, adbc.OptionKeyIngestTargetTable, "it_acl_live_arrow"); err != nil {
		t.Fatal(err)
	}
	setLiveSource(t, u, st, unmanagedIngestSource{Prefix: prefix + "arrow:"})
	n, err := st.ExecuteUpdate(u.ctx)
	if n != 0 {
		t.Fatalf("Arrow create acknowledged %d rows", n)
	}
	refused("Arrow create", err, "live registration", "no registration or prefix claim was written", "after 0 acknowledged rows")
	if f.raw.Exists(f.h.ctx, prefix+"arrow:one").Val() != 0 {
		t.Fatal("refused Arrow create wrote a source HASH")
	}
}
