// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Use the production capture path: a fabricated HASH would miss changes to
// metadata ownership, physical placement, or the native payload encoding.
func checkSnapshotImportPayloadACL(t *testing.T, readerURI string) {
	t.Helper()
	client := func(uri string) *goredis.Client {
		opts, err := goredis.ParseURL(uri)
		if err != nil {
			t.Fatal(err)
		}
		if err := configureTLSRoots(opts, os.Getenv("SSL_CERT_FILE")); err != nil {
			t.Fatal(err)
		}
		opts.DisableIdentity = true
		c := goredis.NewClient(opts)
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	ctx := context.Background()
	raw := client(os.Getenv("REDIS_URI"))
	s := snapshotTestStore(t, raw)
	sctx, pin, err := s.acquireSnapshot(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	wctx, id, err := s.beginSnapshotWrite(sctx, pin)
	if err != nil {
		t.Fatal(err)
	}
	defer s.abortSnapshot(pin, id)
	meta := &tableMeta{Schema: "public", Name: "rbac_private_capture", Columns: []columnMeta{{Name: "secret", Type: typeString}}}
	if _, err := s.createTable(wctx, meta, false); err != nil {
		t.Fatal(err)
	}
	spool := newSnapshotImportSpool(wctx, s, meta)
	const source = "app:private:capture"
	if err := spool.append(wctx, []map[string]Value{{keyField: stringValue(source), "secret": stringValue("captured-private-value")}}); err != nil {
		t.Fatal(err)
	}
	physical, err := resolveSnapshotMetadata(wctx, strings.TrimPrefix(spool.rows, metaPrefix), false)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := raw.HGet(ctx, physical, source).Result()
	if err != nil {
		t.Fatal(err)
	}
	row, err := decodeSnapshotImportRow(meta, payload)
	if err != nil || len(row) != 1 || row[0].S != "captured-private-value" {
		t.Fatal("production capture was not readable by its owner", err)
	}
	reader := client(readerURI)
	deadline := time.Now().Add(20 * time.Second)
	for {
		err := reader.Ping(ctx).Err()
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "WRONGPASS") || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, command := range [][]any{{"HGET", physical, source}, {"HMGET", physical, source}, {"HGETALL", physical}} {
		if err := reader.Do(ctx, command...).Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
			t.Errorf("restricted reader could access captured payload using %s: %v", command[0], err)
		}
	}
	for _, command := range [][]any{
		{"EVAL", "return redis.call('HGET',KEYS[1],ARGV[1])", 1, physical, source},
		{"HSET", snapshotCatalogKey, "root", snapshotID()},
		{"EVAL", "return redis.call('HSET',KEYS[1],'root',ARGV[1])", 1, snapshotCatalogKey, snapshotID()},
		{"HSET", snapshotReaderPrefix + snapshotReaderNamespace("other-principal@example.com"), snapshotID(), "{}"},
		{"SREM", snapshotReaderDirectory, "other-principal"},
		{"SADD", snapshotReaderDomains, "forbidden-domain"},
		{"HSET", meta.prefix() + "1", "secret", "forbidden"},
	} {
		if err := reader.Do(ctx, command...).Err(); err == nil || !(strings.Contains(err.Error(), "NOPERM") || strings.HasPrefix(err.Error(), "ERR ACL failure in script:")) {
			t.Errorf("restricted reader crossed a private command boundary using %s: %v", command[0], err)
		}
	}
}

func checkSnapshotRestrictedPeers(t *testing.T, first, second *sqlHarness, admin goredis.UniversalClient) {
	t.Helper()
	f, s := *first, *second
	f.t, s.t = t, t
	first, second = &f, &s
	storeFor := func(h *sqlHarness) *store {
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		return st.(*statementImpl).conn.store
	}
	a, b := storeFor(first), storeFor(second)
	if !a.restrictedReader || !b.restrictedReader || a.readerNamespace == b.readerNamespace {
		t.Fatal("fixture does not have two distinct restricted principals")
	}
	second.expectRows("SELECT id FROM it_rbac_renamed", "84")
	second.expectError("SELECT id FROM it_rbac_denied", "NOPERM")
	for _, pair := range [][2]*store{{a, b}, {b, a}} {
		key := snapshotReaderPrefix + pair[1].readerNamespace
		modelDenied(t, pair[0].client.HSet(first.ctx, key, "forbidden", "{}").Err())
		modelDenied(t, once(first.ctx, pair[0].client, "FCALL", installTestFunction(t, admin, `return redis.call('HSET',KEYS[1],'forbidden','{}')`), 1, key).Err())
	}
	ctx, pin, err := a.acquireSnapshot(first.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	group, err := a.retainPartitionSnapshot(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer a.releasePartitionSnapshot(first.ctx, group.Token)
	workerCtx, worker, err := b.acquirePartitionSnapshot(second.ctx, group)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.release()
	if worker.leaseKey() != snapshotReaderPrefix+b.readerNamespace {
		t.Fatal("worker did not own its independent lease")
	}
	if err := a.releasePartitionSnapshot(first.ctx, group.Token); err != nil {
		t.Fatal(err)
	}
	pin.release()
	if err := worker.valid(workerCtx); err != nil {
		t.Fatal("producer release invalidated a peer worker", err)
	}
	if _, late, err := b.acquirePartitionSnapshot(second.ctx, group); err == nil {
		late.release()
		t.Fatal("released producer admitted a late peer worker")
	}
}

// Software applies ACL updates asynchronously to each authenticated reader.
// Retry only a permission refusal, validate the complete successful fetch, and
// keep transport failures and wrong results decisive.
func waitRBACRows(t *testing.T, reader *sqlHarness, sql, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		st, err := reader.conn.NewStatement(reader.ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = st.SetSqlQuery(reader.ctx, sql)
		var got []string
		if err == nil {
			rr, _, queryErr := st.ExecuteQuery(reader.ctx)
			err = queryErr
			if err == nil {
				for rr.Next() {
					batch := rr.RecordBatch()
					for row := 0; row < int(batch.NumRows()); row++ {
						got = append(got, batch.Column(0).ValueStr(row))
					}
				}
				err = rr.Err()
				rr.Release()
			}
		}
		closeErr := st.Close(reader.ctx)
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if err == nil {
			if strings.Join(got, "\n") != want {
				t.Fatalf("%s: got %q, want %q", sql, got, want)
			}
			return
		}
		if !strings.Contains(err.Error(), "NOPERM") || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func checkSnapshotSharedRole(t *testing.T, first, second *sqlHarness) {
	t.Helper()
	f, s := *first, *second
	f.t, s.t = t, t
	first, second = &f, &s
	storeFor := func(h *sqlHarness) *store {
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		return st.(*statementImpl).conn.store
	}
	a, b := storeFor(first), storeFor(second)
	if !a.restrictedReader || !b.restrictedReader || a.readerNamespace != b.readerNamespace {
		t.Fatal("shared role did not resolve to one backend authorization domain")
	}
	waitRBACRows(t, first, "SELECT id FROM it_rbac_renamed", "84")
	waitRBACRows(t, second, "SELECT id FROM it_rbac_renamed", "84")
	second.expectError("SELECT id FROM it_rbac_denied", "NOPERM")
	modelDenied(t, b.client.HSet(second.ctx, snapshotCatalogKey, "root", snapshotID()).Err())
	// Raw rights are shared inside the role, just as its row-read ACL is. This
	// intentionally makes no per-user isolation promise within that domain.
	key := snapshotReaderPrefix + b.readerNamespace
	if err := b.client.HSet(second.ctx, key, "domain_canary", "{}").Err(); err != nil {
		t.Fatal(err)
	}
	defer b.client.HDel(second.ctx, key, "domain_canary")
	if a.client.HGet(first.ctx, key, "domain_canary").Val() != "{}" {
		t.Fatal("fixture did not use the shared backend role rights")
	}
}

func checkSnapshotRestrictedPoison(t *testing.T, admin, reader *sqlHarness) {
	t.Helper()
	ac, rc := *admin, *reader
	ac.t, rc.t = t, t
	admin, reader = &ac, &rc
	storeFor := func(h *sqlHarness) *store {
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		return st.(*statementImpl).conn.store
	}
	a, r := storeFor(admin), storeFor(reader)
	admin.dropTables("it_rbac_poison_probe")
	admin.exec("CREATE TABLE it_rbac_poison_probe(v INTEGER)")
	admin.exec("INSERT INTO it_rbac_poison_probe VALUES(55)")
	ctx, pin, err := r.acquireSnapshot(reader.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	meta, err := a.getTable(ctx, "public", "it_rbac_poison_probe")
	if err != nil {
		t.Fatal(err)
	}
	admin.exec("DROP TABLE it_rbac_poison_probe")
	own := snapshotReaderPrefix + r.readerNamespace
	for _, mode := range []string{"malformed_namespace", "namespace_count", "namespace_bytes", "hash_count", "hash_bytes"} {
		t.Run(mode, func(t *testing.T) {
			var cleanup func()
			switch mode {
			case "malformed_namespace", "namespace_count", "namespace_bytes":
				var members []any
				if mode == "malformed_namespace" {
					members = []any{"invalid-principal"}
				}
				if mode == "namespace_bytes" {
					members = []any{strings.Repeat("x", 300000)}
				}
				if mode == "namespace_count" {
					for i := 0; i < 129; i++ {
						members = append(members, snapshotReaderNamespace(fmt.Sprintf("poison_%d", i)))
					}
				}
				if err := r.client.SAdd(reader.ctx, snapshotReaderDirectory, members...).Err(); err != nil {
					t.Fatal(err)
				}
				cleanup = func() {
					if err := a.client.SRem(admin.ctx, snapshotReaderDirectory, members...).Err(); err != nil {
						t.Error(err)
					}
				}
			case "hash_count", "hash_bytes":
				fields := []string{"poison"}
				args := []any{"poison", strings.Repeat("x", 300000)}
				if mode == "hash_count" {
					fields = nil
					args = nil
					for i := 0; i < 129; i++ {
						f := fmt.Sprintf("poison_%d", i)
						fields = append(fields, f)
						args = append(args, f, "{}")
					}
				}
				if err := r.client.HSet(reader.ctx, own, args...).Err(); err != nil {
					t.Fatal(err)
				}
				cleanup = func() {
					if err := a.client.HDel(admin.ctx, own, fields...).Err(); err != nil {
						t.Error(err)
					}
				}
			}
			defer cleanup()
			if err := a.snapshotControl(admin.ctx, "claim", "", "", "").Err(); err == nil {
				t.Fatal("collector accepted poisoned reader state")
			}
			a.reapSnapshot(admin.ctx)
			if a.client.Exists(admin.ctx, meta.prefix()+"1").Val() != 1 {
				t.Fatal("poisoned reader state freed a valid root")
			}
			if err := pin.valid(ctx); err != nil {
				t.Fatal("poisoning invalidated an unrelated valid lease", err)
			}
		})
	}
	snapshotReapTest(a, admin.ctx)
	if a.client.Exists(admin.ctx, meta.prefix()+"1").Val() != 1 {
		t.Fatal("repair lost a valid reader root")
	}
	pin.release()
	snapshotReapTest(a, admin.ctx)
	if a.client.Exists(admin.ctx, meta.prefix()+"1").Val() != 0 {
		t.Fatal("repaired reader state stranded reclamation")
	}
}

func checkSnapshotRestrictedQuota(t *testing.T, admin, reader *sqlHarness) {
	t.Helper()
	storeFor := func(h *sqlHarness) *store {
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		return st.(*statementImpl).conn.store
	}
	a, r := storeFor(admin), storeFor(reader)
	a.stopSnapshotCompactor()
	// Keep real administrator-owned partition capabilities alive. Global quota
	// tests must account for capabilities from earlier completed native clients,
	// without deleting them or assuming all 128 slots belong to this role.
	ctx, producer, err := a.acquireSnapshot(admin.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer producer.release()
	var groups []*partitionSnapshot
	for i := 0; i < 2; i++ {
		group, err := a.retainPartitionSnapshot(ctx, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		groups = append(groups, group)
		defer a.releasePartitionSnapshot(admin.ctx, group.Token)
	}
	producer.release()
	livePins := func() int {
		t.Helper()
		now, err := a.client.Time(admin.ctx).Result()
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := a.client.HGetAll(admin.ctx, snapshotCatalogKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		countPin := func(raw string) {
			var pin struct {
				Root    string `json:"root"`
				Expires int64  `json:"expires"`
			}
			if err := json.Unmarshal([]byte(raw), &pin); err != nil {
				t.Fatal("invalid fixture pin", err)
			}
			if pin.Expires > now.UnixMilli() {
				if len(pin.Root) != 32 || strings.Trim(pin.Root, "0123456789abcdef") != "" {
					t.Fatal("invalid fixture root")
				}
				count++
			}
		}
		for field, raw := range catalog {
			if strings.HasPrefix(field, "p:") {
				countPin(raw)
			}
		}
		names, err := a.client.SMembers(admin.ctx, snapshotReaderDirectory).Result()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			fields, err := a.client.HGetAll(admin.ctx, snapshotReaderPrefix+name).Result()
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range fields {
				countPin(raw)
			}
		}
		return count
	}
	var tokens []string
	defer func() {
		for _, token := range tokens {
			_ = r.snapshotControl(reader.ctx, "release", token, "", "").Err()
		}
	}()
	root := ""
	key := snapshotReaderPrefix + r.readerNamespace
	for i := 0; i <= 128; i++ {
		token := snapshotID()
		var err error
		root, err = r.snapshotControl(reader.ctx, "acquire", token, "", "").Text()
		if err != nil {
			if !strings.Contains(err.Error(), "reader limit (128)") {
				t.Fatalf("reader %d: %v", i, err)
			}
			if n := livePins(); n != 128 {
				t.Fatalf("quota refused at %d global live pins, want 128", n)
			}
			if a.client.HExists(admin.ctx, key, token).Val() {
				t.Fatal("refused admission partially installed a lease")
			}
			break
		}
		tokens = append(tokens, token)
		if len(tokens) == 129 {
			t.Fatal("global quota was not enforced")
		}
	}
	if len(tokens) < 2 || len(tokens) > 126 {
		t.Fatal("quota fixture did not retain both independent producers", len(tokens))
	}
	// Independently verify global accounting, then release one slot and admit
	// exactly one replacement while the foreign capabilities stay alive.
	if err := r.snapshotControl(reader.ctx, "release", tokens[len(tokens)-1], "", "").Err(); err != nil {
		t.Fatal(err)
	}
	if n := livePins(); n != 127 {
		t.Fatal("release did not free exactly one global slot", n)
	}
	replacement := snapshotID()
	if _, err := r.snapshotControl(reader.ctx, "acquire", replacement, "", "").Text(); err != nil {
		t.Fatal("released slot was not reusable", err)
	}
	tokens[len(tokens)-1] = replacement
	if n := livePins(); n != 128 {
		t.Fatal("replacement did not restore exact global capacity", n)
	}
	// The failed command clears its result, so recover the pinned root from a
	// successful, idempotent acquisition of an existing token.
	root, err = r.snapshotControl(reader.ctx, "acquire", tokens[0], "", "").Text()
	if err != nil {
		t.Fatal(err)
	}
	hashBytes, err := a.client.Do(admin.ctx, "MEMORY", "USAGE", key, "SAMPLES", 0).Int64()
	if err != nil || hashBytes > 262144 {
		t.Fatal("legitimate leases exceeded their byte budget", hashBytes, err)
	}
	directoryBytes, err := a.client.Do(admin.ctx, "MEMORY", "USAGE", snapshotReaderDirectory, "SAMPLES", 0).Int64()
	if err != nil || directoryBytes > 262144 {
		t.Fatal("legitimate directory exceeded its byte budget", directoryBytes, err)
	}
	t.Logf("reader resource sample: role_pins=%d global_pins=128 hash_bytes=%d directory_bytes=%d control_script_bytes=%d", len(tokens), hashBytes, directoryBytes, len(snapshotReaderControl))
	expired, _ := json.Marshal(map[string]any{"root": root, "expires": 0})
	if err := a.client.HSet(admin.ctx, key, tokens[0], expired).Err(); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"valid", "renew"} {
		if n, err := r.snapshotControl(reader.ctx, op, tokens[0], "", root).Int(); err != nil || n != 0 {
			t.Fatal("expired lease revived", op, n, err)
		}
	}
	if err := r.snapshotControl(reader.ctx, "acquire", tokens[0], "", "").Err(); err == nil || !strings.Contains(err.Error(), "existing reader lease is no longer valid") {
		t.Fatal("expired token silently repinned", err)
	}
	if n, err := r.snapshotControl(reader.ctx, "renew", tokens[1], "", snapshotID()).Int(); err != nil || n != 0 {
		t.Fatal("wrong-root renewal succeeded", n, err)
	}
	newToken := snapshotID()
	if _, err := r.snapshotControl(reader.ctx, "acquire", newToken, "", "").Text(); err != nil {
		t.Fatal("expired lease did not free quota", err)
	}
	tokens = append(tokens, newToken)
	for _, token := range tokens {
		if err := r.snapshotControl(reader.ctx, "release", token, "", "").Err(); err != nil {
			t.Fatal(err)
		}
	}
	for _, group := range groups {
		workerCtx, worker, err := a.acquirePartitionSnapshot(admin.ctx, group)
		if err != nil {
			t.Fatal("quota test revoked an independent producer", err)
		}
		err = worker.valid(workerCtx)
		worker.release()
		if err != nil {
			t.Fatal("independent producer lost its root", err)
		}
	}
	snapshotReapTest(a, admin.ctx)
	if a.client.SIsMember(admin.ctx, snapshotReaderDirectory, r.readerNamespace).Val() {
		t.Fatal("inactive owned namespace was not reclaimed")
	}
}

func checkSnapshotRestrictedRetention(t *testing.T, admin, reader *sqlHarness) {
	t.Helper()
	ac, rc := *admin, *reader
	ac.t, rc.t = t, t
	admin, reader = &ac, &rc
	admin.dropTables("it_rbac_lease_probe")
	getStore := func(h *sqlHarness) *store {
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		return st.(*statementImpl).conn.store
	}
	a, r := getStore(admin), getStore(reader)
	if !r.restrictedReader {
		t.Fatal("reader unexpectedly has catalog write capability")
	}
	admin.exec("CREATE TABLE it_rbac_lease_probe(v INTEGER)")
	admin.exec("INSERT INTO it_rbac_lease_probe VALUES(77)")
	ctx, pin, err := r.acquireSnapshot(reader.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	meta, err := a.getTable(ctx, "public", "it_rbac_lease_probe")
	if err != nil {
		t.Fatal(err)
	}
	if err := pin.valid(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.client.HGetAll(ctx, meta.prefix()+"1").Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
		t.Fatal("lease expanded raw row access", err)
	}
	group, err := r.retainPartitionSnapshot(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if group.Namespace != r.readerNamespace {
		t.Fatal("partition lost principal namespace")
	}
	workerCtx, worker, err := a.acquirePartitionSnapshot(admin.ctx, group)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.release()
	if err := a.releasePartitionSnapshot(admin.ctx, group.Token); err != nil {
		t.Fatal(err)
	}
	if _, late, err := a.acquirePartitionSnapshot(admin.ctx, group); err == nil {
		late.release()
		t.Fatal("released producer accepted a late worker")
	}
	admin.exec("DROP TABLE it_rbac_lease_probe")
	snapshotReapTest(a, admin.ctx)
	if a.client.Exists(admin.ctx, meta.prefix()+"1").Val() != 1 {
		t.Fatal("collector removed a restricted reader's live root")
	}
	if err := pin.valid(ctx); err != nil {
		t.Fatal(err)
	}
	pin.release()
	snapshotReapTest(a, admin.ctx)
	if err := worker.valid(workerCtx); err != nil {
		t.Fatal(err)
	}
	if a.client.Exists(admin.ctx, meta.prefix()+"1").Val() != 1 {
		t.Fatal("producer release revoked an active cross-principal worker")
	}
	worker.release()
	snapshotReapTest(a, admin.ctx)
	if a.client.Exists(admin.ctx, meta.prefix()+"1").Val() != 0 {
		t.Fatal("released restricted root was not reclaimed")
	}
}

func checkSnapshotGrantedGenerations(t *testing.T, admin, reader *sqlHarness) {
	t.Helper()
	ac, rc := *admin, *reader
	ac.t, rc.t = t, t
	admin, reader = &ac, &rc
	waitRows := func(query, want string) {
		rows, _ := reader.query(query)
		if strings.Join(rows, "\n") != want {
			t.Fatalf("%s: got %q want %q", query, rows, want)
		}
	}
	prefix := func() string {
		rows, _ := admin.query("SELECT key_prefix FROM information_schema.tables WHERE table_schema='public' AND table_name='it_rbac_allowed'")
		if len(rows) != 1 {
			t.Fatal("missing granted table prefix")
		}
		return rows[0]
	}
	initial := prefix()
	admin.exec("UPDATE it_rbac_allowed SET id=43")
	waitRows("SELECT id FROM it_rbac_allowed", "43")
	admin.exec("INSERT INTO it_rbac_allowed VALUES(44)")
	waitRows("SELECT id FROM it_rbac_allowed ORDER BY id", "43\n44")
	admin.exec("DELETE FROM it_rbac_allowed WHERE id=44")
	waitRows("SELECT id FROM it_rbac_allowed", "43")
	admin.execOrSkipFlex("ALTER TABLE it_rbac_allowed ADD COLUMN extra INTEGER DEFAULT 7", "ALTER TABLE")
	reader.expectRows("SELECT id,extra FROM it_rbac_allowed", "43|7")
	admin.exec("ALTER TABLE it_rbac_allowed ALTER COLUMN id TYPE BIGINT")
	waitRows("SELECT id FROM it_rbac_allowed", "43")
	admin.exec("ALTER TABLE it_rbac_allowed DROP COLUMN extra")
	admin.exec("UPDATE it_rbac_allowed SET id=42")
	st, err := admin.conn.NewStatement(admin.ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := st.(*statementImpl).conn.store
	_ = st.Close(admin.ctx)
	snapshotDrainCompactionTest(t, s)
	waitRows("SELECT id FROM it_rbac_allowed", "42")
	final := prefix()
	if final == initial || snapshotAccessID(initial) == "" || snapshotAccessID(initial) != snapshotAccessID(final) {
		t.Fatal("physical replacement changed logical table access identity")
	}
	reader.expectError("SELECT id FROM it_rbac_denied", "NOPERM")
}
