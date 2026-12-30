// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
)

// liveReader creates a restricted reader from a generated policy plus the
// application's source pattern and +scan, the grants the policy can't know,
// and registers its lease domain.
func (a *aclHarness) liveReader(name string, policy SnapshotReaderPolicy, source string) {
	a.t.Helper()
	// Keep each parenthesized selector one argument, as the policy requires.
	rules := regexp.MustCompile(`\([^)]*\)|\S+`).FindAllString(policy.ACL, -1)
	a.user(name, append(rules, "%R~"+source, "+scan")...)
	a.t.Cleanup(func() {
		ctx := context.Background()
		_ = a.raw.SRem(ctx, snapshotReaderDomains, policy.Namespace).Err()
		_ = a.raw.SRem(ctx, snapshotReaderDirectory, policy.Namespace).Err()
		_ = a.raw.Del(ctx, snapshotReaderPrefix+policy.Namespace).Err()
	})
	if err := a.raw.SAdd(a.ctx, snapshotReaderDomains, policy.Namespace).Err(); err != nil {
		a.t.Fatal(err)
	}
}

// A reader provisioned from `redis-adbc reader-acl -live-tables`, plus the
// application's source pattern and +scan, reads live tables in redis_live and
// in a named live schema. On Redis Software 8.8 a reader from the default
// policy and the same source grants failed with `failed to read live
// registration: NOPERM`, and on a named live schema with `snapshot metadata
// object unavailable: NOPERM`. The live reader's writes stay refused and
// change nothing.
func TestACLLiveTablesReader(t *testing.T) {
	a := newACLHarness(t)
	ctx := a.ctx
	users := newHashFixture(t, "it:acl:livereader:users:")
	pets := newHashFixture(t, "it:acl:livereader:pets:")
	const source = "it:acl:livereader:*"
	const schema = "it_acl_live_app"

	users.hset(users.prefix+"ada", "name", "Ada", "age", "37")
	users.hset(users.prefix+"bob", "name", "Bob", "age", "5")
	pets.hset(pets.prefix+"p1", "kind", "cat")
	registerLive(t, a.sqlHarness, ctx, users.opts, HashAdoptOptions{Prefix: users.prefix, Table: "it_acl_live_users", Types: map[string]string{"age": "BIGINT"}, Apply: true})
	t.Cleanup(func() { _ = UnregisterLiveHashes(context.Background(), users.opts, "it_acl_live_users") })

	setConnOption(t, a.sqlHarness, OptionStringLiveTables, "true")
	setConnOption(t, a.sqlHarness, OptionStringSchemaOwnership, "live")
	// DROP SCHEMA of a live schema unregisters its tables and keeps sources.
	a.exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
	a.exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { a.exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE") })
	setConnOption(t, a.sqlHarness, OptionStringSchemaOwnership, "managed")
	registerLive(t, a.sqlHarness, ctx, pets.opts, HashAdoptOptions{Prefix: pets.prefix, Schema: schema, Table: "pets", Apply: true})
	a.dropTables("it_acl_live_m")
	a.exec("CREATE TABLE it_acl_live_m (id INTEGER)")
	a.exec("INSERT INTO it_acl_live_m VALUES (1)")

	opts := map[string]string{OptionStringLiveTables: "true", OptionStringReadTimeout: "60s"}
	selectUsers, selectPets := "SELECT name, age FROM redis_live.it_acl_live_users ORDER BY age", "SELECT kind FROM "+schema+".pets"

	// Without the live grants the same source grants are not enough.
	a.liveReader("it_acl_live_default", SnapshotReaderPermissions("acl-fixture:it_acl_live_default"), source)
	d := a.connectReader("it_acl_live_default", opts)
	d.expectError(selectUsers, "failed to read live registration: NOPERM")
	d.expectError(selectPets, "snapshot metadata object unavailable: NOPERM")

	policy := SnapshotReaderPermissionsFor("acl-fixture:it_acl_live_reader", SnapshotReaderOptions{LiveTables: true})
	a.liveReader("it_acl_live_reader", policy, source)
	u := a.connectReader("it_acl_live_reader", opts)
	u.expectRows(selectUsers, "Bob|5", "Ada|37")
	u.expectRows("SELECT name FROM redis_live.it_acl_live_users WHERE __key = '"+users.prefix+"ada'", "Ada")
	u.expectRows("SELECT name FROM redis_live.it_acl_live_users WHERE age > 10", "Ada")
	u.expectRows(selectPets, "cat")
	u.expectRows("SELECT u.name, p.kind FROM redis_live.it_acl_live_users u CROSS JOIN "+schema+".pets p WHERE u.age = 37", "Ada|cat")
	u.expectRows("SELECT table_name FROM information_schema.tables WHERE table_schema = '"+schema+"'", "pets")
	a.expectOnlyDenials("it_acl_live_reader", "command client|setinfo")

	// Managed writes stop at the writer lease, before any row access (the
	// reader has no row grant for it_acl_live_m).
	for _, sql := range []string{
		"INSERT INTO it_acl_live_m VALUES (2)",
		"CREATE TABLE it_acl_live_m2 (id INTEGER)",
		"CREATE TEMP TABLE it_acl_live_t (id INTEGER)",
	} {
		a.expectSnapshotWriteDenied(u, sql)
	}
	// Live writes and live DDL are refused, and change no source HASH,
	// registration or index.
	keys := []string{users.prefix + "ada", users.prefix + "bob", pets.prefix + "p1"}
	flex := a.isFlex()
	before := map[string]string{}
	for _, key := range keys {
		before[key] = sourceImage(t, ctx, a.raw, key, flex)
	}
	registry, err := a.raw.HGetAll(ctx, liveRegistry).Result()
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"INSERT INTO redis_live.it_acl_live_users (__key, name, age) VALUES ('" + users.prefix + "new', 'New', 1)",
		"UPDATE redis_live.it_acl_live_users SET age = 38 WHERE __key = '" + users.prefix + "ada'",
		"UPDATE redis_live.it_acl_live_users SET age = 38",
		"DELETE FROM redis_live.it_acl_live_users WHERE __key = '" + users.prefix + "bob'",
		"INSERT INTO " + schema + ".pets (__key, kind) VALUES ('" + pets.prefix + "p2', 'dog')",
		"DELETE FROM " + schema + ".pets",
		"DROP TABLE " + schema + ".pets",
		"DROP SCHEMA " + schema + " CASCADE",
	} {
		u.expectError(sql, "NOPERM")
	}
	for _, key := range keys {
		if sourceImage(t, ctx, a.raw, key, flex) != before[key] {
			t.Errorf("a refused write changed %s", key)
		}
	}
	for _, key := range []string{users.prefix + "new", pets.prefix + "p2"} {
		if n, err := a.raw.Exists(ctx, key).Result(); err != nil || n != 0 {
			t.Errorf("a refused INSERT wrote %s: %d, %v", key, n, err)
		}
	}
	after, err := a.raw.HGetAll(ctx, liveRegistry).Result()
	if err != nil || len(after) != len(registry) || after["it_acl_live_users"] != registry["it_acl_live_users"] {
		t.Errorf("a refused write changed the live registry: %v", err)
	}
	var record liveRecord
	if err := json.Unmarshal([]byte(after["it_acl_live_users"]), &record); err != nil || record.Meta == nil {
		t.Fatalf("live registration: %v", err)
	}
	if err := a.raw.Do(ctx, "FT.INFO", record.Meta.index()).Err(); err != nil {
		t.Errorf("the live index is gone: %v", err)
	}
	a.expectRows(selectPets, "cat")
}
