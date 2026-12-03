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
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/adbc-drivers/driverbase-go/driverbase"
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

func flexProbeIndexes(t *testing.T, ctx context.Context, raw *goredis.Client) []string {
	t.Helper()
	indexes, err := raw.Do(ctx, "FT._LIST").StringSlice()
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(indexes, func(index string) bool { return !strings.HasPrefix(index, "adbc-flex-probe:") })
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

	// Direct HASH entry points resolve the mode too.
	_, err = RegisterLiveHashes(h.ctx, map[string]string{adbc.OptionKeyURI: uri}, HashAdoptOptions{Prefix: "flexdetect:"})
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusNotImplemented || !strings.Contains(err.Error(), "live HASH tables") {
		t.Fatalf("live registration on Flex: %v", err)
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
	if _, err := CopyHashes(h.ctx, map[string]string{adbc.OptionKeyURI: uri}, HashCopyOptions{Prefix: "flexdetect:", Table: "copied"}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := h.query("SELECT count(*), sum(qty) FROM copied"); !slices.Equal(rows, []string{"3|6"}) {
		t.Fatalf("copied rows %v", rows)
	}
	imported, err := AdoptHashes(h.ctx, map[string]string{adbc.OptionKeyURI: uri}, HashAdoptOptions{Prefix: "flexdetectimport:", Table: "imported", Apply: true})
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
	impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(h.ctx, testUsageOptions(map[string]string{adbc.OptionKeyURI: uri, OptionStringFlex: "false"}))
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
