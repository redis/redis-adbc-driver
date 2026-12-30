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
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// hashFixture is an application's HASHes: it:hc:user:1 … N, written by
// the test, not by the driver.
type hashFixture struct {
	h      *sqlHarness
	raw    goredis.UniversalClient
	opts   map[string]string
	prefix string
}

func newHashFixture(t *testing.T, prefix string) *hashFixture {
	t.Helper()
	h := newSQLHarness(t)
	f := &hashFixture{h: h, raw: h.rawClient(), opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URI")}), prefix: prefix}
	f.clear()
	f.dropStaleLive()
	t.Cleanup(f.clear)
	return f
}

// dropStaleLive unregisters live tables left on the fixture's own prefix by
// an interrupted earlier run (a test timeout skips t.Cleanup), so that the
// test's fixed table name can be registered again (#653). Registrations on
// other prefixes are left alone.
func (f *hashFixture) dropStaleLive() {
	f.h.t.Helper()
	records, err := f.raw.HGetAll(f.h.ctx, liveRegistry).Result()
	if err != nil {
		f.h.t.Fatal(err)
	}
	for name, raw := range records {
		var r liveRecord
		if json.Unmarshal([]byte(raw), &r) != nil || r.Meta == nil || r.Meta.KeyPrefix != f.prefix {
			continue
		}
		if err := UnregisterLiveHashes(f.h.ctx, f.opts, name); err != nil && !isStatus(err, adbc.StatusNotFound) {
			f.h.t.Fatalf("stale live registration %q on this fixture's prefix %q could not be removed (%v); use a dedicated database", name, f.prefix, err)
		}
	}
}

// clear deletes the fixture's keys, on every primary of a cluster.
func (f *hashFixture) clear() {
	f.h.t.Helper()
	del := func(ctx context.Context, c *goredis.Client) error {
		keys, err := c.Keys(ctx, globEscape(f.prefix)+"*").Result()
		if err != nil || len(keys) == 0 {
			return err
		}
		for _, k := range keys {
			if err := c.Del(ctx, k).Err(); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	if cc, ok := f.raw.(*goredis.ClusterClient); ok {
		err = cc.ForEachMaster(f.h.ctx, del)
	} else {
		err = del(f.h.ctx, f.raw.(*goredis.Client))
	}
	if err != nil {
		f.h.t.Fatal(err)
	}
}

func (f *hashFixture) hset(key string, fv ...any) {
	f.h.t.Helper()
	if err := f.raw.HSet(f.h.ctx, key, fv...).Err(); err != nil {
		f.h.t.Fatal(err)
	}
}

// users writes n HASHes of an application's users: user 5 has age "n/a",
// every tenth an avatar that isn't UTF-8.
func (f *hashFixture) users(n int) {
	for i := 1; i <= n; i++ {
		age := fmt.Sprint(20 + i%50)
		if i == 5 {
			age = "n/a"
		}
		fv := []any{"name", fmt.Sprintf("User %d", i), "age", age, "active", []string{"true", "false"}[i%2],
			"joined", fmt.Sprintf("2024-01-%02dT10:00:00Z", 1+i%28), "balance", fmt.Sprintf("%d.%02d", i, i%100),
			"zip", fmt.Sprintf("%05d", i*7)}
		if i%10 == 0 {
			fv = append(fv, "avatar", string([]byte{0xff, byte(i)}))
		}
		f.hset(fmt.Sprintf("%s%d", f.prefix, i), fv...)
	}
}

func (f *hashFixture) inspect(o HashInspectOptions) *HashReport {
	f.h.t.Helper()
	o.Prefix = f.prefix
	r, err := InspectHashes(f.h.ctx, f.opts, o)
	if err != nil {
		f.h.t.Fatal(err)
	}
	return r
}

func checklist(t *testing.T, r *HashReport, name string) Checklist {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no checklist %s in %+v", name, r.Checks)
	return Checklist{}
}

// expectItem checks that a checklist has an item with the status whose
// text has want.
func expectItem(t *testing.T, cl Checklist, status, want string) {
	t.Helper()
	if !slices.ContainsFunc(cl.Items, func(i CheckItem) bool { return i.Status == status && strings.Contains(i.Text, want) }) {
		t.Errorf("%s: no %s item with %q in %+v", cl.Name, status, want, cl.Items)
	}
}

func TestHashInspect(t *testing.T) {
	f := newHashFixture(t, "it:hc:user:")
	f.users(40)
	f.hset("it:hc:user:alice", "name", "Alice", "age", "33")
	f.h.exec(`DROP TABLE IF EXISTS it_hc_user`)
	r := f.inspect(HashInspectOptions{KeyColumn: "_key", Table: "it_hc_user"})
	if r.Keys != 41 || r.Sampled != 41 {
		t.Errorf("keys %d, sampled %d", r.Keys, r.Sampled)
	}
	var cols []string
	for _, c := range r.Columns {
		cols = append(cols, c.Name+" "+c.Type)
	}
	want := []string{"_key VARCHAR", "name VARCHAR", "age VARCHAR", "active BOOLEAN", "joined TIMESTAMP(6) WITH TIME ZONE",
		"balance NUMERIC(38,2)", "zip VARCHAR", "avatar VARBINARY"}
	slices.Sort(cols)
	slices.Sort(want)
	if strings.Join(cols, "|") != strings.Join(want, "|") {
		t.Errorf("columns %q\nwant %q", cols, want)
	}
	cp := checklist(t, r, ChecklistSQLCopy)
	if !cp.Ready || cp.Command != "redis-adbc copy -prefix it:hc:user: -table it_hc_user" {
		t.Errorf("copy: %+v", cp)
	}
	expectItem(t, cp, CheckWarn, `age is VARCHAR: 1 of 41 values aren't BIGINT (such as "n/a" in it:hc:user:5)`)
	expectItem(t, cp, CheckOK, "public.it_hc_user doesn't exist yet")
	expectItem(t, cp, CheckOK, "a copy needs about")

	// A sample of 10 says so; -type checks the sampled values.
	r = f.inspect(HashInspectOptions{Sample: 10, Types: map[string]string{"zip": "INTEGER"}})
	if r.Keys != 41 || r.Sampled != 10 {
		t.Errorf("keys %d, sampled %d", r.Keys, r.Sampled)
	}
	expectItem(t, checklist(t, r, ChecklistSQLCopy), CheckWarn, "the columns are guessed from 10 of the 41 HASHes")
}

// Views and empty sources block a copy; legacy-looking external keys do not.
func TestHashInspectCopyBlockers(t *testing.T) {
	f := newHashFixture(t, "it:hc:blk:")
	f.users(3)
	f.h.exec(`DROP VIEW IF EXISTS it_hc_view`)
	f.h.exec(`DROP TABLE IF EXISTS it_hc_exists`)
	f.h.exec(`CREATE VIEW it_hc_view AS SELECT 1 AS x`)
	f.h.exec(`CREATE TABLE it_hc_exists (x INTEGER)`)
	t.Cleanup(func() {
		f.h.exec(`DROP VIEW IF EXISTS it_hc_view`)
		f.h.exec(`DROP TABLE IF EXISTS it_hc_exists`)
	})

	cp := checklist(t, f.inspect(HashInspectOptions{Table: "it_hc_view"}), ChecklistSQLCopy)
	if cp.Ready || cp.Command != "" {
		t.Errorf("view: %+v", cp)
	}
	expectItem(t, cp, CheckBlocker, "public.it_hc_view is a view")
	cp = checklist(t, f.inspect(HashInspectOptions{Table: "it_hc_exists"}), ChecklistSQLCopy)
	if !cp.Ready {
		t.Errorf("existing table: %+v", cp)
	}
	expectItem(t, cp, CheckWarn, "the table public.it_hc_exists exists")

	// Legacy-looking names are application-owned. Copy allocates a fresh
	// private generation rather than merging into their physical prefix.
	taken := namesFor("public", "it_hc_taken", 1).prefix + "1"
	f.hset(taken, "x", "1")
	t.Cleanup(func() { _ = f.raw.Del(f.h.ctx, taken).Err() })
	cp = checklist(t, f.inspect(HashInspectOptions{Table: "it_hc_taken"}), ChecklistSQLCopy)
	if !cp.Ready {
		t.Errorf("taken prefix: %+v", cp)
	}
	expectItem(t, cp, CheckOK, "copy uses a fresh private row generation")

	// The source may also overlap the old logical destination prefix.
	cp = checklist(t, f.inspect(HashInspectOptions{Schema: "it", Table: "hc"}), ChecklistSQLCopy)
	if !cp.Ready {
		t.Errorf("overlapping legacy source: %+v", cp)
	}
	expectItem(t, cp, CheckOK, "copy uses a fresh private row generation")

	// No HASHes at all.
	g := newHashFixture(t, "it:hc:none:")
	r := g.inspect(HashInspectOptions{})
	expectItem(t, checklist(t, r, ChecklistSQLCopy), CheckBlocker, "no HASH keys under it:hc:none:")
}

// Without a prefix, the collections are listed: the application's, and
// driver tables as tables.
func TestHashDiscover(t *testing.T) {
	f := newHashFixture(t, "it:hc:disc:")
	f.users(3)
	f.h.exec(`DROP TABLE IF EXISTS it_hc_disc`)
	f.h.exec(`CREATE TABLE it_hc_disc (x INTEGER)`)
	f.h.exec(`INSERT INTO it_hc_disc VALUES (1)`)
	t.Cleanup(func() { f.h.exec(`DROP TABLE IF EXISTS it_hc_disc`) })
	r, err := InspectHashes(f.h.ctx, f.opts, HashInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	prefix := f.h.tablePrefix(f.raw, "public", "it_hc_disc")
	var app, table bool
	for _, c := range r.Candidates {
		app = app || (c.Prefix == f.prefix && c.Table == "" && c.Keys == 3)
		table = table || (c.Prefix == prefix && c.Table == "public.it_hc_disc")
	}
	if !app || !table {
		t.Errorf("candidates %+v: app %v, table %v", r.Candidates, app, table)
	}
}

// scanAll reads every batch of a scan into rows of "k=v" cells, by key.
func scanAll(t *testing.T, s *hashScan) map[string]string {
	t.Helper()
	out := map[string]string{}
	for s.Next() {
		rec := s.RecordBatch()
		for r := 0; r < int(rec.NumRows()); r++ {
			var cells []string
			key := ""
			for c := 0; c < int(rec.NumCols()); c++ {
				v := "NULL"
				if !rec.Column(c).IsNull(r) {
					v = rec.Column(c).ValueStr(r)
				}
				if rec.ColumnName(c) == "_key" {
					key = v
					continue
				}
				cells = append(cells, rec.ColumnName(c)+"="+v)
			}
			if _, dup := out[key]; dup {
				t.Errorf("%s read twice", key)
			}
			out[key] = strings.Join(cells, " ")
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHashScan(t *testing.T) {
	f := newHashFixture(t, "it:hc:scan:")
	f.users(2500) // more than a batch's worth of SCAN pages
	s, err := scanHashes(f.h.ctx, f.opts, HashCopyOptions{Prefix: f.prefix, KeyColumn: "_key", Sample: -1})
	if err != nil {
		t.Fatal(err)
	}
	rows := scanAll(t, s)
	s.Release()
	if len(rows) != 2500 {
		t.Fatalf("%d rows", len(rows))
	}
	if got, want := rows["it:hc:scan:10"], "name=User 10 age=30 active=true joined=2024-01-11T10:00:00Z balance=10.1 zip=00070 avatar=/wo="; got != want {
		t.Errorf("it:hc:scan:10: %s\nwant %s", got, want)
	}
	if got := rows["it:hc:scan:11"]; !strings.HasSuffix(got, "avatar=NULL") {
		t.Errorf("it:hc:scan:11: %s", got)
	}

	// Infer from numeric ages, then introduce "n/a" before reading. SCAN
	// order is unspecified, so the sample cannot be assumed to omit user 5.
	f.hset("it:hc:scan:5", "age", "25")
	s, err = scanHashes(f.h.ctx, f.opts, HashCopyOptions{Prefix: f.prefix, KeyColumn: "_key", Sample: 3})
	if err != nil {
		t.Fatal(err)
	}
	f.hset("it:hc:scan:5", "age", "n/a")
	for s.Next() {
	}
	if err := s.Err(); err == nil || !strings.Contains(err.Error(), "the type guessed from 3 sampled HASHes") {
		t.Errorf("got %v", err)
	}
	s.Release()

	// -type age=BIGINT: "n/a" fails the scan, or reads as NULL.
	opts := HashCopyOptions{Prefix: f.prefix, KeyColumn: "_key", Types: map[string]string{"age": "BIGINT"}}
	s, err = scanHashes(f.h.ctx, f.opts, opts)
	if err != nil {
		t.Fatal(err)
	}
	for s.Next() {
	}
	if err := s.Err(); err == nil || !strings.Contains(err.Error(), `it:hc:scan:5, field "age": "n/a" doesn't convert to BIGINT`) {
		t.Errorf("got %v", err)
	}
	s.Release()
	opts.NullOnError = true
	s, err = scanHashes(f.h.ctx, f.opts, opts)
	if err != nil {
		t.Fatal(err)
	}
	rows = scanAll(t, s)
	if !strings.Contains(rows["it:hc:scan:5"], "age=NULL") || s.stats.Nulls["age"] != 1 {
		t.Errorf("it:hc:scan:5: %s; nulls %v", rows["it:hc:scan:5"], s.stats.Nulls)
	}
	s.Release()
}

// A field that the sample doesn't have is skipped and counted.
func TestHashScanUnknownFields(t *testing.T) {
	f := newHashFixture(t, "it:hc:unk:")
	for i := 1; i <= 5; i++ {
		f.hset(fmt.Sprintf("%s%d", f.prefix, i), "a", i, fmt.Sprintf("only%d", i), "x")
	}
	s, err := scanHashes(f.h.ctx, f.opts, HashCopyOptions{Prefix: f.prefix, Sample: 1, KeyColumn: "_key"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	scanAll(t, s)
	if got := len(s.stats.UnknownFields); got != 4 || s.stats.Rows != 5 {
		t.Errorf("unknown fields %v, rows %d", s.stats.UnknownFields, s.stats.Rows)
	}
	if _, err := scanHashes(f.h.ctx, f.opts, HashCopyOptions{Prefix: "it:hc:nothing:"}); err == nil ||
		!strings.Contains(err.Error(), `no HASH keys under "it:hc:nothing:"`) {
		t.Errorf("empty prefix: %v", err)
	}
}

// CopyHashes copies the HASHes into a driver table, which SQL then reads.
func TestCopyHashes(t *testing.T) {
	f := newHashFixture(t, "it:hc:cp:")
	f.users(30)
	f.h.exec(`DROP TABLE IF EXISTS it_hc_copy`)
	t.Cleanup(func() { f.h.exec(`DROP TABLE IF EXISTS it_hc_copy`) })
	o := HashCopyOptions{Prefix: f.prefix, KeyColumn: "_key", Table: "it_hc_copy",
		Types: map[string]string{"age": "INTEGER"}, NullOnError: true}
	res, err := CopyHashes(f.h.ctx, f.opts, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows != 30 || res.Table != "public.it_hc_copy" || res.Nulls["age"] != 1 {
		t.Errorf("copy: %+v", res)
	}
	f.h.expectRows(`SELECT COUNT(*), COUNT(age), SUM(balance) FROM it_hc_copy WHERE active`, "15|15|242.40")
	f.h.expectRows(`SELECT _key, joined, zip FROM it_hc_copy WHERE age = 31 ORDER BY _key`,
		"it:hc:cp:11|2024-01-12T10:00:00Z|00077")
	f.h.expectRows(`SELECT column_name, driver_data_type FROM information_schema.columns WHERE table_name = 'it_hc_copy' AND column_name IN ('active', 'age', 'joined') ORDER BY 1`,
		"active|BOOLEAN", "age|INTEGER", "joined|TIMESTAMP(6) WITH TIME ZONE")

	// The table exists: create fails, append adds the rows again.
	if _, err := CopyHashes(f.h.ctx, f.opts, o); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("create again: %v", err)
	}
	f.h.expectRows(`SELECT COUNT(*) FROM it_hc_copy`, "30")
	o.Mode = adbc.OptionValueIngestModeAppend
	if _, err := CopyHashes(f.h.ctx, f.opts, o); err != nil {
		t.Fatal(err)
	}
	f.h.expectRows(`SELECT COUNT(*) FROM it_hc_copy`, "60")

	// A value that doesn't convert fails the copy, and a table it created
	// is dropped again.
	f.h.exec(`DROP TABLE it_hc_copy`)
	o.Mode, o.NullOnError = "", false
	if _, err := CopyHashes(f.h.ctx, f.opts, o); err == nil || !strings.Contains(err.Error(), `"n/a" doesn't convert to INTEGER`) {
		t.Errorf("got %v", err)
	}
	if n, _ := f.raw.Exists(f.h.ctx, metaKey("public", "it_hc_copy")).Result(); n != 0 {
		t.Error("the failed copy left its table")
	}
}

// The ACL rules the driver reference documents for check and copy.
var (
	aclCheckCommands     = []string{"+ping", "+info", "+command|info", "+scan", "+hkeys", "+hmget", "+ft._list", "+ft.info", "+ft.aggregate", "+memory|usage"}
	aclCheckMetaCommands = []string{"+get", "+exists", "+sscan", "+sismember", "+hget", "+hexists", "+hgetall"}
	aclCopyCommands      = []string{"+scan", "+hkeys"}
)

// Users with exactly the documented rules run check and copy without a
// command refused, and check leaves out the indexes they can't read.
func TestACLHashTools(t *testing.T) {
	raw, err := os.ReadFile("../docs/driver-reference.md")
	if err != nil {
		t.Skip(err)
	}
	for _, rules := range [][]string{aclCheckCommands, aclCheckMetaCommands} {
		if line := strings.Join(rules, " "); !strings.Contains(string(raw), line) {
			t.Errorf("the driver reference doesn't list these commands as tested: %s", line)
		}
	}
	a := newACLHarness(t)
	f := newHashFixture(t, "it:hc:acl:")
	f.users(5)
	f.h.exec(`DROP TABLE IF EXISTS it_hc_acl`)
	t.Cleanup(func() { f.h.exec(`DROP TABLE IF EXISTS it_hc_acl`) })
	var cluster []string
	if a.cluster {
		cluster = aclClusterCommands
	}
	a.user("it_hc_check", slices.Concat(aclCheckCommands, aclCheckMetaCommands, cluster, []string{"%R~it:hc:acl:*", "%R~adbc:*"})...)
	a.user("it_hc_copy", slices.Concat(a.driverCommands(), aclCopyCommands, []string{"~adbc:*", "~public:*", "%R~it:hc:acl:*"})...)

	// The users can't create the detection index: on a Flex database they set
	// Flex mode (docs/redis-flex.md), as connectReader does.
	userOptions := func(name string) map[string]string {
		opts := map[string]string{adbc.OptionKeyURI: a.userURI(name), OptionStringDefaultSchema: defaultSchema}
		if a.searchOnFlex() {
			opts[OptionStringFlex] = "true"
		}
		return opts
	}
	r, err := InspectHashes(a.ctx, userOptions("it_hc_check"), HashInspectOptions{Prefix: f.prefix})
	if err != nil {
		t.Fatal(err)
	}
	for _, cl := range r.Checks {
		for _, it := range cl.Items {
			if strings.Contains(it.Text, "couldn't") || it.Status == CheckBlocker {
				t.Errorf("%s: %+v", cl.Name, it)
			}
		}
	}
	if !r.Server.Search || r.Keys != 5 {
		t.Errorf("search %v, keys %d", r.Server.Search, r.Keys)
	}
	// The documented minimum grants omit the best-effort client identity command.
	a.expectOnlyDenials("it_hc_check", "command client|setinfo")

	res, err := CopyHashes(a.ctx, userOptions("it_hc_copy"),
		HashCopyOptions{Prefix: f.prefix, KeyColumn: "_key", Table: "it_hc_acl"})
	if err != nil || res.Rows != 5 {
		t.Fatalf("copy: %+v, %v", res, err)
	}
	a.expectNoDenials("it_hc_copy")
}
