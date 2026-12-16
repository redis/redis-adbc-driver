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
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

// Helpers that let the integration suites run against a Flex database
// (REDIS_SNAPSHOT_URI with Search on Flex) as well as a RAM one.

// harnessEndpoint is the address and logical database of the harness's driver
// connection.
func (h *sqlHarness) harnessEndpoint() (addr string, db int, ok bool) {
	if h.conn == nil {
		return "", 0, false
	}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		return "", 0, false
	}
	defer st.Close(h.ctx)
	impl, isImpl := st.(*statementImpl)
	if !isImpl || impl.conn == nil || impl.conn.store == nil {
		return "", 0, false
	}
	switch c := impl.conn.store.client.(type) {
	case *goredis.Client:
		return c.Options().Addr, c.Options().DB, true
	case *goredis.ClusterClient:
		if addrs := c.Options().Addrs; len(addrs) > 0 {
			return addrs[0], 0, true
		}
	}
	return "", 0, false
}

// inspectionURI is the URI rawClient inspects: the first configured test URI
// that names the harness connection's database. REDIS_ADMIN_URI comes first
// so the ordinary database keeps its administrative user. A harness on another
// database (REDIS_SNAPSHOT_URI) is inspected there, not through REDIS_URI.
func (h *sqlHarness) inspectionURI() string {
	addr, db, ok := h.harnessEndpoint()
	if !ok {
		return adminURI()
	}
	for _, name := range []string{"REDIS_ADMIN_URI", "REDIS_URI", "REDIS_SNAPSHOT_URI", "REDIS_FLEX_URI"} {
		uri := os.Getenv(name)
		if uri == "" {
			continue
		}
		opts, err := goredis.ParseURL(uri)
		if err == nil && opts.Addr == addr && opts.DB == db {
			return uri
		}
	}
	return adminURI()
}

// isFlex reports whether the harness connection runs in Flex mode.
func (h *sqlHarness) isFlex() bool {
	h.t.Helper()
	if h.conn == nil {
		return false
	}
	options, ok := h.conn.(adbc.GetSetOptionsWithContext)
	if !ok {
		h.t.Fatal("connection has no options")
	}
	value, err := options.GetOption(h.ctx, OptionStringFlex)
	if err != nil {
		h.t.Fatal(err)
	}
	return value == "true"
}

// isFlexRefusal reports whether err is Flex mode's refusal of operation:
// NotImplemented with SQLSTATE 0A000 (feature_not_supported), naming the
// operation (#839).
func isFlexRefusal(err error, operation string) bool {
	var ae adbc.Error
	return errors.As(err, &ae) && ae.Code == adbc.StatusNotImplemented &&
		sqlState(err) == stateFeatureNotSupported &&
		strings.Contains(err.Error(), "Flex mode does not support "+operation)
}

// skipFlexRefusal ends a test of a feature that Flex mode refuses. In Flex
// mode, err must be that refusal (isFlexRefusal), and the rest of the test is
// skipped. Otherwise err must be nil.
func skipFlexRefusal(t testing.TB, flex bool, err error, operation string) {
	t.Helper()
	if !flex {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil {
		t.Fatalf("Flex mode accepted %s, which it refuses", operation)
	}
	if !isFlexRefusal(err, operation) {
		t.Fatalf("Flex mode's refusal of %s (want NotImplemented, SQLSTATE %s): %v, SQLSTATE %q", operation, stateFeatureNotSupported, err, sqlState(err))
	}
	t.Skipf("Flex mode refuses %s, as asserted: %v", operation, err)
}

// checkFlexRefusal reports an error unless err is Flex mode's refusal of
// operation (isFlexRefusal).
func checkFlexRefusal(t testing.TB, what string, err error, operation string) {
	t.Helper()
	if !isFlexRefusal(err, operation) {
		t.Errorf("%s: %v, SQLSTATE %q, want Flex mode's refusal of %s (NotImplemented, SQLSTATE %s)", what, err, sqlState(err), operation, stateFeatureNotSupported)
	}
}

// execOrSkipFlex runs sql. In Flex mode the statement must be refused as
// operation, and the rest of the test is skipped.
func (h *sqlHarness) execOrSkipFlex(sql, operation string) int64 {
	h.t.Helper()
	if !h.isFlex() {
		return h.exec(sql)
	}
	skipFlexRefusal(h.t, true, h.execErr(sql), operation)
	return 0
}

// skipFlexStatement checks, in Flex mode only, that sql is refused as
// operation, and then skips the rest of the test. In default mode it runs
// nothing: the test sends the statement its own way (through a store, staged
// work or concurrent connections).
func (h *sqlHarness) skipFlexStatement(sql, operation string) {
	h.t.Helper()
	if h.isFlex() {
		skipFlexRefusal(h.t, true, h.execErr(sql), operation)
	}
}

// openWithErr opens and closes a connection to uri with database options, and
// returns the first error.
func openWithErr(uri string, opts map[string]string) error {
	ctx := context.Background()
	all := map[string]string{adbc.OptionKeyURI: uri}
	for k, v := range opts {
		all[k] = v
	}
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, managedTestDatabaseOptions(all))
	if err != nil {
		return err
	}
	defer db.Close(ctx)
	conn, err := db.Open(ctx)
	if err != nil {
		return err
	}
	return conn.Close(ctx)
}

// appIndexDef is an application index's FT.CREATE definition for the
// harness's database. Search on Flex refuses SORTABLE in every index (the
// refusal that Flex detection probes for), so in Flex mode no application
// index has it, and the definition leaves it out.
func (h *sqlHarness) appIndexDef(def ...any) []any {
	h.t.Helper()
	if !h.isFlex() {
		return def
	}
	return slices.DeleteFunc(slices.Clone(def), func(a any) bool { return a == "SORTABLE" })
}

// registerLive registers live HASHes and ends the test on an error. Flex mode
// supports live HASH tables with a plain driver-owned index
// (docs/redis-flex.md), so the same tests run in both modes.
func registerLive(t testing.TB, h *sqlHarness, ctx context.Context, options map[string]string, o HashAdoptOptions) *LiveHashRegistration {
	t.Helper()
	r, err := RegisterLiveHashes(ctx, options, o)
	if err != nil {
		t.Fatalf("live registration (flex %v): %v", h.isFlex(), err)
	}
	return r
}

// sourceImage is a source HASH's stored state, for tests that check the driver
// didn't change it: its DUMP payload on RAM. Search on Flex also keeps, in a
// key's DUMP, an entry for each disk index over the key, which creating or
// dropping an index changes without any write to the HASH (seen on Software
// 8.2.6-58 with Search on Flex, 2026-12-09). In Flex mode the image is every
// field name and value, exactly, with each field's expiry. Compare the key's
// own expiry separately (PEXPIRETIME).
func sourceImage(t testing.TB, ctx context.Context, raw goredis.UniversalClient, key string, flex bool) string {
	t.Helper()
	if !flex {
		dump, err := raw.Dump(ctx, key).Result()
		if err != nil {
			t.Fatalf("DUMP %q: %v", key, err)
		}
		return dump
	}
	fields, err := raw.HGetAll(ctx, key).Result()
	if err != nil || len(fields) == 0 {
		t.Fatalf("HGETALL %q: %d fields, %v", key, len(fields), err)
	}
	names := slices.Sorted(maps.Keys(fields))
	expiry, err := raw.HPExpireTime(ctx, key, names...).Result()
	if err != nil || len(expiry) != len(names) {
		t.Fatalf("HPEXPIRETIME %q: %v, %v", key, expiry, err)
	}
	var b strings.Builder
	for i, name := range names {
		fmt.Fprintf(&b, "%q=%q@%d\n", name, fields[name], expiry[i])
	}
	return b.String()
}

// flexRefusalOr returns want, or in Flex mode the error text (errText) of
// Flex mode's refusal of operation. It is for a list of expected errors that
// includes statements Flex mode refuses before checking them, such as an
// ALTER TABLE with an invalid expression: the list's other statements keep
// their checks in Flex mode.
func (h *sqlHarness) flexRefusalOr(operation, want string) string {
	h.t.Helper()
	if h.isFlex() {
		return "Flex mode does not support " + operation
	}
	return want
}

// indexAggregates reports whether the harness connection's mode runs an
// aggregate that is eligible under pushdown mode in Search (FT.AGGREGATE).
// Flex mode never does: indexAggregate returns at once, and the driver
// aggregates (docs/redis-flex.md#capabilities-and-scope).
func (h *sqlHarness) indexAggregates(mode string) bool {
	h.t.Helper()
	return mode != PushdownNone && !h.isFlex()
}

// flexSemiWholeBuilds reports whether a statement's subquery work is Flex
// mode's plan for its decorrelated semi-joins: each of its bodies built
// whole once, with no per-row runs and no page probes. Flex snapshot reads
// traverse exact row-ID directories and ignore Search candidates, so a page
// probe's key union or a per-row run would read the inner side whole each
// time; semiJoinState builds it once instead (#639). Tests of the default
// mode's adaptive per-row runs, page probes and cost builds expect this plan
// in Flex mode. A Flex keyed build (#636) also counts one body read, but it
// needs an inner side of at least flexKeyedMinInnerRows rows, more than those
// tests' fixtures have.
func flexSemiWholeBuilds(runs, semiJoins, bodies int64) bool {
	return runs == 0 && semiJoins == bodies
}

// skipFlexPlan skips the rest of a test whose subject is a plan Flex mode
// doesn't use, such as Search index candidates, reducers or projections. Call
// it where the test finds that its fixture didn't select that plan, just
// before failing: in default mode it does nothing, so the failure stands. If
// Flex mode ever selects the plan, the test's full assertions run there too.
func skipFlexPlan(t testing.TB, flex bool, plan string) {
	t.Helper()
	if flex {
		t.Skipf("Flex mode doesn't use %s", plan)
	}
}
