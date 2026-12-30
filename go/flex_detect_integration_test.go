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
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/adbc-drivers/redis/go/internal/tlstrust"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// flexOptionOf reports a connection's resolved Flex mode and its database's
// configured value.
func flexOptionOf(t *testing.T, ctx context.Context, conn adbc.ConnectionWithContext, db adbc.DatabaseWithContext) (string, string) {
	t.Helper()
	c, err := conn.(adbc.GetSetOptionsWithContext).GetOption(ctx, OptionStringFlex)
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.(adbc.GetSetOptionsWithContext).GetOption(ctx, OptionStringFlex)
	if err != nil {
		t.Fatal(err)
	}
	return c, d
}

// flexProbeIndexes lists detection probe indexes, including any under the
// adbc-flex-probe: namespace that earlier builds used.
func flexProbeIndexes(t *testing.T, ctx context.Context, raw goredis.UniversalClient) []string {
	t.Helper()
	var indexes []string
	var mu sync.Mutex
	list := func(ctx context.Context, node *goredis.Client) error {
		found, err := node.Do(ctx, "FT._LIST").StringSlice()
		mu.Lock()
		indexes = append(indexes, found...)
		mu.Unlock()
		return err
	}
	var err error
	if cluster, ok := raw.(*goredis.ClusterClient); ok {
		err = cluster.ForEachMaster(ctx, list)
	} else {
		indexes, err = raw.Do(ctx, "FT._LIST").StringSlice()
	}
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(indexes, func(index string) bool {
		return !strings.HasPrefix(index, "adbc:flex-probe:") && !strings.HasPrefix(index, "adbc-flex-probe:")
	})
}

// Without adbc.redis.flex, a connection to Search on Flex selects Flex mode.
func TestFlexAutoDetectOnFlex(t *testing.T) {
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Skip("set REDIS_FLEX_URI to a disposable Software Flex database")
	}
	t.Setenv("REDIS_SNAPSHOT_URI", uri)
	h, raw, db := newSnapshotHarnessOptions(t, false, true, map[string]string{})
	if c, d := flexOptionOf(t, h.ctx, h.conn, db); c != "true" || d != "auto" {
		t.Fatalf("connection flex %q, database flex %q; want true and auto", c, d)
	}
	if backend := h.getConnOption(OptionStringBackend); backend != "native" {
		t.Fatalf("connection backend = %q, want native on Flex", backend)
	}
	h.exec("CREATE TABLE t (id INTEGER, v BIGINT, s VARCHAR)")
	h.exec("INSERT INTO t VALUES (1, 10, 'a'), (2, 20, 'b'), (3, NULL, 'c')")
	if rows, _ := h.query("SELECT id, v, s FROM t WHERE v >= 20 OR v IS NULL ORDER BY id"); !slices.Equal(rows, []string{"2|20|b", "3|NULL|c"}) {
		t.Fatalf("rows %v", rows)
	}
	if rows, _ := h.query("SELECT count(*), sum(v) FROM t"); !slices.Equal(rows, []string{"3|30"}) {
		t.Fatalf("aggregate %v", rows)
	}
	// A second connection reuses the remembered result.
	other, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := flexOptionOf(t, h.ctx, other, db); c != "true" {
		t.Fatalf("second connection flex %q", c)
	}
	_ = other.Close(h.ctx)
	if left := flexProbeIndexes(t, h.ctx, raw); len(left) != 0 {
		t.Fatalf("probe indexes left behind: %v", left)
	}

	// Direct HASH entry points resolve the mode too: live registration builds
	// a plain index, which Search on Flex accepts (a SORTABLE one is refused).
	if err := raw.HSet(h.ctx, "flexdetectlive:1", "name", "n1", "qty", 1).Err(); err != nil {
		t.Fatal(err)
	}
	live, err := RegisterLiveHashes(h.ctx, map[string]string{adbc.OptionKeyURI: uri}, HashAdoptOptions{Prefix: "flexdetectlive:", Table: "flexdetect_live", Apply: true})
	if err != nil || !live.Applied {
		t.Fatalf("live registration on Flex: %+v, %v", live, err)
	}
	if err := UnregisterLiveHashes(h.ctx, map[string]string{adbc.OptionKeyURI: uri}, "flexdetect_live"); err != nil {
		t.Fatal(err)
	}
	// The HASH check reports Search on Flex without a Flex blocker, and a copy
	// into a driver table and a managed-copy import both work, as they do with
	// an explicit adbc.redis.flex=true.
	for _, prefix := range []string{"flexdetect:", "flexdetectimport:"} {
		for i := 1; i <= 3; i++ {
			if err := raw.HSet(h.ctx, prefix+strconv.Itoa(i), "name", "n"+strconv.Itoa(i), "qty", i).Err(); err != nil {
				t.Fatal(err)
			}
		}
	}
	report, err := InspectHashes(h.ctx, map[string]string{adbc.OptionKeyURI: uri}, HashInspectOptions{Prefix: "flexdetect:"})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Server.Search || !report.Server.Flex {
		t.Fatalf("server report %+v", report.Server)
	}
	for _, cl := range report.Checks {
		for _, item := range cl.Items {
			if item.Status == CheckBlocker && strings.Contains(item.Text, "Flex") {
				t.Fatalf("checklist %s has a Flex blocker: %+v", cl.Name, item)
			}
		}
	}
	managedOptions := managedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: uri})
	if _, err := CopyHashes(h.ctx, managedOptions, HashCopyOptions{Prefix: "flexdetect:", Table: "copied"}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := h.query("SELECT count(*), sum(qty) FROM copied"); !slices.Equal(rows, []string{"3|6"}) {
		t.Fatalf("copied rows %v", rows)
	}
	imported, err := AdoptHashes(h.ctx, managedOptions, HashAdoptOptions{Prefix: "flexdetectimport:", Table: "imported", Apply: true})
	if err != nil {
		t.Fatalf("managed-copy import on Flex: %v", err)
	}
	if !imported.Applied || !imported.ManagedCopy {
		t.Fatalf("managed-copy import %+v", imported)
	}
	if rows, _ := h.query("SELECT name FROM imported WHERE qty >= 2 ORDER BY qty"); !slices.Equal(rows, []string{"n2", "n3"}) {
		t.Fatalf("imported rows %v", rows)
	}

	// Explicit false keeps default mode, which can't create a table here.
	impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(h.ctx, managedTestDatabaseOptions(testUsageOptions(map[string]string{adbc.OptionKeyURI: uri, OptionStringFlex: "false"})))
	if err != nil {
		t.Fatal(err)
	}
	impl.snapshotCompactionDisabled = true
	db2 := driverbase.NewDatabase(impl)
	conn2, err := db2.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn2.Close(h.ctx); _ = db2.Close(h.ctx) }()
	if c, d := flexOptionOf(t, h.ctx, conn2, db2); c != "false" || d != "false" {
		t.Fatalf("explicit false: connection flex %q, database flex %q", c, d)
	}
	h2 := &sqlHarness{t: t, ctx: h.ctx, conn: conn2}
	if err := h2.execErr("CREATE TABLE u (id INTEGER, v BIGINT)"); err == nil || !strings.Contains(err.Error(), "SORTABLE") {
		t.Fatalf("default mode on Flex: %v", err)
	}
	if left := flexProbeIndexes(t, h.ctx, raw); len(left) != 0 {
		t.Fatalf("probe indexes left behind: %v", left)
	}
}

// On a RAM database the probe selects default mode and leaves nothing behind.
func TestFlexAutoDetectOnRAM(t *testing.T) {
	uri := os.Getenv("REDIS_SNAPSHOT_URI")
	if uri == "" || os.Getenv("REDIS_SNAPSHOT_FLEX") == "true" || uri == os.Getenv("REDIS_FLEX_URI") {
		t.Skip("set REDIS_SNAPSHOT_URI to a disposable RAM Redis Software database")
	}
	h, raw, db := newSnapshotHarnessOptions(t, false, true, map[string]string{})
	if c, d := flexOptionOf(t, h.ctx, h.conn, db); c != "false" || d != "auto" {
		t.Fatalf("connection flex %q, database flex %q; want false and auto", c, d)
	}
	h.exec("CREATE TABLE t (id INTEGER, v BIGINT)")
	h.exec("INSERT INTO t VALUES (1, 10), (2, 20)")
	if rows, _ := h.query("SELECT id, v FROM t ORDER BY v DESC"); !slices.Equal(rows, []string{"2|20", "1|10"}) {
		t.Fatalf("rows %v", rows)
	}
	if left := flexProbeIndexes(t, h.ctx, raw); len(left) != 0 {
		t.Fatalf("probe indexes left behind: %v", left)
	}
}

// Detection runs on every connection with adbc.redis.flex=auto, so restricted
// users must connect without an ACL denial or a probe index left behind. The
// documented driver user can create and drop the probe, so it decides: Flex
// mode on a Flex database with Search on disk, default mode otherwise. The
// read-only user and a driver user without the probe's keys keep default
// mode, undecided, and are sent nothing their ACL would refuse. The ACL
// harness fails or skips through its own test, so this runs without subtests.
func TestACLFlexDetection(t *testing.T) {
	a := newACLHarness(t)
	users := []struct {
		name    string
		rules   []string
		decided bool
	}{
		{"it_acl_fd_driver", append(a.driverCommands(), "~adbc:*", "~public:*"), true},
		{"it_acl_fd_ro", append(a.readOnlyCommands(), "%R~adbc:*", "%R~public:*"), false},
		// Has FT.CREATE and FT.DROPINDEX, but no access to the probe's keys.
		{"it_acl_fd_nokeys", append(a.driverCommands(), "~adbc:{meta}:*", "~adbc_snapshot17_{meta}_*", "~public:*"), false},
	}
	for _, u := range users {
		a.user(u.name, u.rules...)
	}
	// From the management API, not from detection.
	flexDB := a.searchOnFlex()
	for _, u := range users {
		want := "false"
		if u.decided && flexDB {
			want = "true"
		}
		impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(a.ctx, managedTestDatabaseOptions(testUsageOptions(map[string]string{adbc.OptionKeyURI: a.userURI(u.name)})))
		if err != nil {
			t.Fatal(err)
		}
		impl.snapshotCompactionDisabled = true
		db := driverbase.NewDatabase(impl)
		conn, err := db.Open(a.ctx)
		if err != nil {
			t.Errorf("%s: %v", u.name, err)
		} else {
			if c, d := flexOptionOf(t, a.ctx, conn, db); c != want || d != "auto" {
				t.Errorf("%s: connection flex %q, database flex %q; want %s and auto (Search on Flex: %v)", u.name, c, d, want, flexDB)
			}
			if _, known := impl.flexMode(); known != u.decided {
				t.Errorf("%s: detection decided %v, want %v", u.name, known, u.decided)
			}
			_ = conn.Close(a.ctx)
		}
		_ = db.Close(a.ctx)
		a.expectNoDenials(u.name)
		if left := flexProbeIndexes(t, a.ctx, a.raw); len(left) != 0 {
			t.Fatalf("%s: probe indexes left behind: %v", u.name, left)
		}
	}
}

// #790: the documented driver user runs Flex mode's capability probe; the
// read-only user and a driver user without the probe's keys get Flex mode
// without it. None of them logs an ACL denial or leaves a probe index.
func TestACLFlexCapabilityProbe(t *testing.T) {
	a := newACLHarness(t)
	users := []struct {
		name   string
		rules  []string
		probed bool
	}{
		{"it_acl_fc_driver", append(a.driverCommands(), "~adbc:*", "~public:*"), true},
		{"it_acl_fc_ro", append(a.readOnlyCommands(), "%R~adbc:*", "%R~public:*"), false},
		{"it_acl_fc_nokeys", append(a.driverCommands(), "~adbc:{meta}:*", "~adbc_snapshot17_{meta}_*", "~public:*"), false},
	}
	for _, u := range users {
		a.user(u.name, u.rules...)
	}
	for _, u := range users {
		opts, err := goredis.ParseURL(a.userURI(u.name))
		if err != nil {
			t.Fatal(err)
		}
		opts.Protocol, opts.DisableIdentity = 3, true // suppress go-redis metadata on this raw client
		if opts.TLSConfig != nil {
			if opts.TLSConfig.RootCAs, err = tlstrust.Roots(); err != nil {
				t.Fatal(err)
			}
		}
		var client goredis.UniversalClient
		if a.cluster {
			client = goredis.NewClusterClient(clusterOptions(opts))
		} else {
			client = goredis.NewClient(opts)
		}
		st := &store{client: client}
		probe, err := st.configureSearch(a.ctx, true)
		_ = client.Close()
		probed := probe == flexProbePassed
		if err != nil || probed != u.probed || !st.flex {
			t.Errorf("%s: probed %v, flex %v, err %v; want probed %v and Flex mode", u.name, probed, st.flex, err, u.probed)
		}
		a.expectNoDenials(u.name)
		if left := flexProbeIndexes(t, a.ctx, a.raw); len(left) != 0 {
			t.Fatalf("%s: probe indexes left behind: %v", u.name, left)
		}
	}
}

// #790: the documented read-only user can't run Flex mode's capability probe,
// which writes. With adbc.redis.flex=true it still connects in Flex mode and
// reads tables created in Flex mode, without an ACL denial. With auto, its
// detection is undecided, and the refusal says which table needs Flex mode.
func TestACLFlexReadOnlyUser(t *testing.T) {
	a := newACLHarness(t)
	admin := openWith(t, adminURI(), map[string]string{OptionStringFlex: "true", OptionStringReadTimeout: "60s"})
	admin.dropTables("it_acl_flex")
	t.Cleanup(func() { admin.dropTables("it_acl_flex") })
	admin.exec(`CREATE TABLE it_acl_flex (id INTEGER, v BIGINT, s VARCHAR)`)
	admin.exec(`INSERT INTO it_acl_flex VALUES (1, 10, 'a'), (2, 20, 'b'), (3, NULL, 'c'), (4, 20, 'a')`)
	a.user("it_acl_flex_ro", append(a.readOnlyCommands(), "%R~adbc:*", "%R~public:*")...)

	u := a.connect("it_acl_flex_ro", map[string]string{OptionStringFlex: "true", OptionStringReadTimeout: "60s"})
	if got := u.getConnOption(OptionStringFlex); got != "true" {
		t.Fatalf("connection flex %q, want true", got)
	}
	u.expectRows(`SELECT count(*), sum(v) FROM it_acl_flex`, "4|50")
	u.expectRows(`SELECT id, s FROM it_acl_flex ORDER BY id`, "1|a", "2|b", "3|c", "4|a")
	u.expectRows(`SELECT id FROM it_acl_flex WHERE v = 20 ORDER BY id`, "2", "4")
	u.expectRows(`SELECT id FROM it_acl_flex ORDER BY v DESC NULLS LAST, id LIMIT 2`, "2", "4")
	u.expectRows(`SELECT s, count(*) FROM it_acl_flex GROUP BY s ORDER BY s`, "a|2", "b|1", "c|1")
	a.expectNoDenials("it_acl_flex_ro")
	// Skipping the probe grants nothing: writes keep the reader's refusal.
	a.expectSnapshotWriteDenied(u, `INSERT INTO it_acl_flex VALUES (5, 50, 'd')`)
	if left := flexProbeIndexes(t, a.ctx, a.raw); len(left) != 0 {
		t.Fatalf("probe indexes left behind: %v", left)
	}

	auto := a.connect("it_acl_flex_ro", map[string]string{OptionStringReadTimeout: "60s"})
	if got := auto.getConnOption(OptionStringFlex); got != "false" {
		t.Fatalf("auto connection flex %q, want false", got)
	}
	err := auto.queryErr(`SELECT count(*) FROM it_acl_flex`)
	if !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatalf("default-mode read of a Flex table: %v", err)
	}
	t.Logf("default-mode refusal: %v", err)
	for _, want := range []string{`"public"."it_acl_flex"`, "plain-index tables require adbc.redis.flex=true", "detection"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("default-mode refusal %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "does not support") {
		t.Errorf("default-mode refusal %q says Flex mode doesn't support the table", err)
	}
	a.expectNoDenials("it_acl_flex_ro")
}
