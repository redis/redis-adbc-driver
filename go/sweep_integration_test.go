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

// SweepReleased (redis-adbc sweep): the HASHes left under the key prefixes
// of dropped and truncated tables. Each test sweeps the whole database, so
// it only checks its own prefixes.

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

func sweepOpts(uri string) map[string]string {
	return map[string]string{adbc.OptionKeyURI: uri}
}

func runSweep(t *testing.T, options map[string]string, apply bool) *Sweep {
	t.Helper()
	res, err := SweepReleased(context.Background(), options, SweepOptions{Apply: apply})
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != apply {
		t.Errorf("applied %v, want %v", res.Applied, apply)
	}
	return res
}

// swept returns what a sweep found under a prefix (zero if nothing).
func swept(res *Sweep, prefix string) SweptPrefix {
	for _, p := range res.Prefixes {
		if p.Prefix == prefix {
			return p
		}
	}
	return SweptPrefix{Prefix: prefix}
}

// skipReason returns why a sweep left a prefix alone ("" if it didn't).
func skipReason(res *Sweep, prefix string) string {
	for _, s := range res.Skipped {
		if s.Prefix == prefix {
			return s.Reason
		}
	}
	return ""
}

// Preserve the legacy deletion-time reservation guard on an independent raw
// fixture. Snapshot prefixes are never reused and use reference ownership instead.
func TestSweepRetakenPrefix(t *testing.T) {
	f := newHashFixture(t, "it:sw:retaken:")
	f.hset(f.prefix+"1", "v", "keep")
	// Clone connection options, not hooks. This unmanaged primitive has no SQL
	// descriptor or snapshot catalog; rawClient's metadata admission must stay on.
	var raw goredis.UniversalClient
	switch client := f.raw.(type) {
	case *goredis.Client:
		opts := *client.Options()
		raw = goredis.NewClient(&opts)
	case *goredis.ClusterClient:
		opts := *client.Options()
		raw = goredis.NewClusterClient(&opts)
	default:
		t.Fatalf("unsupported fixture client %T", f.raw)
	}
	defer raw.Close()
	c := &hashConn{client: raw, st: &store{client: raw}}
	s := &sweeper{c: c, res: &Sweep{}, cands: map[string]*SweptPrefix{f.prefix: {Prefix: f.prefix, Found: 1}}, apply: true, batch: []string{f.prefix + "1"}}
	if err := raw.SAdd(f.h.ctx, prefixesKey, f.prefix).Err(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := raw.SRem(context.Background(), prefixesKey, f.prefix).Err(); err != nil {
			t.Error("primitive reservation cleanup", err)
		}
	}()
	if err := s.flush(f.h.ctx); err != nil {
		t.Fatal(err)
	}
	if skipReason(s.res, f.prefix) != sweepRetaken || f.raw.HGet(f.h.ctx, f.prefix+"1", "v").Val() != "keep" {
		t.Fatal("legacy reservation guard deleted a retaken prefix")
	}
}

// driverPrefix tells a driver table's key prefix from others.
func TestSweepDriverPrefix(t *testing.T) {
	for p, want := range map[string]bool{
		rowPrefix("public", "t"):          true,
		namesFor("public", "t", 3).prefix: true,
		rowPrefix("a:b", "c{d} e%"):       true,
		"user:":                           false,
		"app:user:profile:":               false,
		"public:t":                        false,
		":t:":                             false,
		"public:a b:":                     false,
		"public:a%3:":                     false,
		"public:a%3a:":                    false,
	} {
		if got := driverPrefix(p); got != want {
			t.Errorf("driverPrefix(%q) = %v, want %v", p, got, want)
		}
	}
}

// The commands sweep needs besides the driver's (driver reference).
var aclSweepCommands = []string{"+scan"}

// sweptState describes a released generation's keys for a failed count: the
// KEYS and SCAN replies on every primary (duplicates kept), whether one of
// its rows exists, and the generation's reclamation records. A collector
// that finished removes the graph's d:/r: fields and the queue entry; a key
// count that disagrees with EXISTS and SCAN is the count's (#866).
func (a *aclHarness) sweptState(prefix, row string) string {
	a.t.Helper()
	var mu sync.Mutex
	var scanned []string
	scanErr := a.eachNode(func(n *goredis.Client) error {
		var cursor uint64
		for {
			keys, next, err := n.Scan(a.ctx, cursor, prefix+"*", 1000).Result()
			if err != nil {
				return err
			}
			mu.Lock()
			scanned = append(scanned, keys...)
			mu.Unlock()
			if cursor = next; cursor == 0 {
				return nil
			}
		}
	})
	data := snapshotDataID(prefix)
	exists, existsErr := a.raw.Exists(a.ctx, row).Result()
	records, graphErr := a.raw.HMGet(a.ctx, snapshotMetadataGraph, "d:"+data, "r:"+data).Result()
	queued, queueErr := a.raw.ZScore(a.ctx, snapshotDataQueue, data).Result()
	members, membersErr := a.raw.ZCard(a.ctx, snapshotMembers(data)).Result()
	return fmt.Sprintf("KEYS %q; SCAN %q (%v); EXISTS %s = %d (%v); graph d:/r: %v (%v); queue score %v (%v); directory %d members (%v); other goroutines running driver code: %q",
		a.prefixKeys(a.raw, prefix), scanned, scanErr, row, exists, existsErr, records, graphErr, queued, queueErr, members, membersErr, goroutineSummaries(processGoroutines()))
}

const driverPackage = "github.com/adbc-drivers/redis/go"

// processGoroutines returns the stacks of the test process's other goroutines
// that run this package's code, apart from TestMain. Tests run one at a time,
// and TestACLSweep stops its harness's compactor, so each is work the test
// didn't start: a database's usage telemetry, or an earlier test's compactor,
// reader or statement, which can still act on the database with that test's
// credentials.
func processGoroutines() []string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var out []string
	// The first stack is the caller's.
	for _, g := range strings.Split(string(buf), "\n\n")[1:] {
		for _, line := range strings.Split(ownFrames(g), "\n") {
			if strings.HasPrefix(line, driverPackage+".") && !strings.HasPrefix(line, driverPackage+".TestMain(") {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

// ownFrames drops the creators' stacks that GODEBUG=tracebackancestors appends
// after "[originating from goroutine N]:", so only a goroutine's own frames
// and its "created by" line count.
func ownFrames(g string) string {
	own, _, _ := strings.Cut(g, "\n[originating from goroutine ")
	return own
}

// processCompactors returns the stacks of the snapshot compactors running in
// the test process.
func processCompactors() []string {
	var out []string
	for _, g := range processGoroutines() {
		if strings.Contains(ownFrames(g), "\n"+driverPackage+".(*snapshotCompactor).run(") {
			out = append(out, g)
		}
	}
	return out
}

// awaitNoCompactors fails the test unless every snapshot compactor in the
// process stops within a few seconds; one just stopped can show its frames
// briefly. One that keeps running belongs to a connection an earlier test left
// open, and it collects released data with that test's credentials.
func awaitNoCompactors(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		g := processCompactors()
		if len(g) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d snapshot compactors that this test didn't start are running; each collects released data, so an earlier test left its connection open (GODEBUG=tracebackancestors=3 names the test): %q", len(g), goroutineSummaries(g))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// goroutineSummaries shortens stacks to their header, their innermost frame
// of this package, their creator and, when GODEBUG=tracebackancestors adds the
// creators' stacks, the first test function among them.
func goroutineSummaries(stacks []string) []string {
	out := make([]string, 0, len(stacks))
	for _, g := range stacks {
		lines := strings.Split(g, "\n")
		parts := []string{lines[0]}
		for _, line := range lines[1:] {
			if strings.HasPrefix(line, driverPackage+".") {
				parts = append(parts, line)
				break
			}
		}
		for _, line := range lines {
			if strings.HasPrefix(line, "created by ") {
				parts = append(parts, line)
			}
		}
		for _, line := range lines {
			if strings.HasPrefix(line, driverPackage+".Test") {
				parts = append(parts, "started under "+line)
				break
			}
		}
		out = append(out, strings.Join(parts, " | "))
	}
	return out
}

// processCompactors sees a running compactor, so a renamed frame can't
// silently disable TestACLSweep's check. Nothing listens on the address: the
// worker's steps fail, and it keeps running until it is stopped. Only the
// compactor this test starts counts, whatever else the process runs.
func TestProcessCompactorsSeesCompactor(t *testing.T) {
	cfg := newClientConfig(&goredis.Options{Addr: "127.0.0.1:1", Protocol: 3, MaxRetries: -1})
	limits := timeouts{read: time.Second, write: time.Second}
	s := &store{client: newClient(cfg, false, limits), snapshots: true}
	defer s.client.Close()
	self := make([]byte, 64)
	self = self[:runtime.Stack(self, false)]
	id, _, _ := strings.Cut(strings.TrimPrefix(string(self), "goroutine "), " ")
	creator := "\ncreated by " + driverPackage + ".(*store).startSnapshotCompactor in goroutine " + id + "\n"
	mine := func() int {
		n := 0
		for _, g := range processCompactors() {
			if strings.Contains(ownFrames(g)+"\n", creator) {
				n++
			}
		}
		return n
	}
	// A goroutine that hasn't run yet, or is returning, can show no frames of
	// its own, so wait for each count.
	await := func(want int, what string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for mine() != want {
			if time.Now().After(deadline) {
				t.Fatalf("%d compactors of goroutine %s %s, want %d: %q", mine(), id, what, want, goroutineSummaries(processCompactors()))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	s.startSnapshotCompactor(cfg, limits)
	await(1, "with one running")
	s.stopSnapshotCompactor()
	await(0, "after it stopped")
}

// A restricted operator reclaims authorized registered data and reports a
// partial error without deleting another schema's rows. An admin can resume.
func TestACLSweep(t *testing.T) {
	raw, err := os.ReadFile("../docs/driver-reference.md")
	if err != nil {
		t.Skip(err)
	}
	if want := "`sweep` needs the driver's own rules, with `" + strings.Join(aclSweepCommands, " ") + "`"; !strings.Contains(string(raw), want) {
		t.Errorf("the driver reference doesn't say %s", want)
	}
	a := newACLHarness(t)
	// Read access lets index validation reach the actual deletion permission
	// boundary; the other schema deliberately has no write grant.
	a.user("it_sw_acl", slices.Concat(a.driverCommands(), aclSweepCommands, []string{"~adbc:*", "~public:*", "%R~it_sw_acls:*", "%R~*~it_sw_acls:{meta}:snapshot:17:rows:*"})...)
	stopMatviewTestMaintenance(t, a.sqlHarness)
	// An administrator's compactor would collect the forbidden row that the
	// restricted sweep must leave (#866).
	awaitNoCompactors(t)
	runSweep(t, sweepOpts(adminURI()), true)
	a.dropTables("it_sw_acl")
	a.exec(`DROP SCHEMA IF EXISTS it_sw_acls CASCADE`)
	a.exec(`CREATE SCHEMA it_sw_acls`)
	t.Cleanup(func() { a.exec(`DROP SCHEMA IF EXISTS it_sw_acls CASCADE`) })
	a.exec(`CREATE TABLE it_sw_acl (id BIGINT)`)
	a.exec(`INSERT INTO it_sw_acl SELECT generate_series FROM generate_series(1,20)`)
	a.exec(`CREATE TABLE it_sw_acls.t (id BIGINT)`)
	a.exec(`INSERT INTO it_sw_acls.t VALUES (1)`)
	public, publicIndex := a.tableNames(a.raw, defaultSchema, "it_sw_acl")
	other, otherIndex := a.tableNames(a.raw, "it_sw_acls", "t")
	// Keep both real data generations registered and alive through both DROP
	// statements, then make them eligible together immediately before sweeping.
	_, _, pin := a.inspectionSnapshot(a.raw)
	defer pin.release()
	a.exec(`DROP TABLE it_sw_acl`)
	a.exec(`DROP TABLE it_sw_acls.t`)
	forbidden := other + "1"
	if n, m := a.prefixKeyCount(a.raw, public), a.prefixKeyCount(a.raw, other); n != 20 || m != 1 {
		t.Fatalf("pinned sweep fixture lost rows: public %d, other %d; %s", n, m, a.sweptState(other, forbidden))
	}
	pin.release()
	released := time.Now()
	if g := processGoroutines(); len(g) > 0 {
		t.Logf("%d other goroutines run driver code at the release: %q", len(g), goroutineSummaries(g))
	}
	res, err := SweepReleased(a.ctx, sweepOpts(a.userURI("it_sw_acl")), SweepOptions{Apply: true})
	if err == nil || !isStatus(err, adbc.StatusIO) || !strings.Contains(err.Error(), "NOPERM") || res == nil || !res.ManagedSnapshots || !res.Applied || !res.More {
		t.Fatalf("expected explicit partial permission failure: %+v %v", res, err)
	}
	remaining := a.prefixKeyCount(a.raw, public)
	// GC ordering may encounter the forbidden segment first. Every confirmed
	// authorized deletion must still be accounted for by the partial report.
	if m := a.prefixKeyCount(a.raw, other); res.Deleted != int64(20-remaining) || res.Deleted < 0 || res.Deleted > 20 || m != 1 {
		t.Fatalf("partial sweep lost or misreported rows: public=%d other=%d report=%+v; %s", remaining, m, res, a.sweptState(other, forbidden))
	}
	// Lua's acl_check_cmd preflight can refuse without writing ACL LOG.
	// Verify the same row-key boundary through a direct backend command,
	// which must also be denied and produces the auditable key refusal.
	opts, err := goredis.ParseURL(a.userURI("it_sw_acl"))
	if err != nil {
		t.Fatal(err)
	}
	opts.Protocol, opts.DisableIdentity = 3, true // suppress go-redis metadata on this raw client
	probe := newClient(newClientConfig(opts), a.cluster, timeouts{read: time.Minute, write: time.Minute})
	defer probe.Close()
	if a.raw.Exists(a.ctx, forbidden).Val() != 1 {
		t.Fatalf("missing forbidden row before direct permission probe, %v after the release; %s", time.Since(released), a.sweptState(other, forbidden))
	}
	if err := probe.Del(a.ctx, forbidden).Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
		t.Fatal("direct row deletion permission was not denied", err)
	}
	if m := a.prefixKeyCount(a.raw, other); m != 1 {
		t.Fatalf("direct permission probe changed forbidden rows: other=%d public=%d, %v after the release; %s",
			m, a.prefixKeyCount(a.raw, public), time.Since(released), a.sweptState(other, forbidden))
	}
	if d := a.denials("it_sw_acl"); len(d) != 1 || d[0] != "key "+forbidden {
		t.Errorf("ACL log: %v", d)
	}
	runSweep(t, sweepOpts(adminURI()), true)
	a.expectSnapshotReleased(a.raw, public, publicIndex)
	a.expectSnapshotReleased(a.raw, other, otherIndex)
}
