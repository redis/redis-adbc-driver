// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0
package redis

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
)

// Requires an explicitly disposable Software database and its management API:
// REDIS_RBAC_TEST_API, or the owned fixture's REDIS_SOFTWARE_API that
// software-setup.sh writes. The test provisions and deletes its own ACL, role
// and user; preserves all existing database role bindings. The local TLS proxy
// trusts the disposable Software API's self-signed certificate; production
// clients verify TLS.
func TestSQLRBACSelect(t *testing.T) {
	api := os.Getenv("REDIS_RBAC_TEST_API")
	if api == "" {
		api = os.Getenv("REDIS_SOFTWARE_API")
	}
	if api == "" {
		t.Skip("set REDIS_RBAC_TEST_API (or REDIS_SOFTWARE_API) and REDIS_URI for disposable Software RBAC tests")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Skip("set REDIS_URI")
	}
	upstream, err := url.Parse(api)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // disposable fixture only
	var failWrite atomic.Bool
	var aclWrites atomic.Int64
	proxy.ModifyResponse = func(res *http.Response) error {
		if res.Request.Method == "PUT" && strings.HasPrefix(res.Request.URL.Path, "/v1/redis_acls/") {
			aclWrites.Add(1)
		}
		if res.Request.Method == "PUT" && strings.HasPrefix(res.Request.URL.Path, "/v1/redis_acls/") && failWrite.Load() {
			res.StatusCode = 503
		}
		return nil
	}
	server := httptest.NewTLSServer(proxy)
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "api-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := rbacConfig{APIURL: server.URL, Username: cmp.Or(os.Getenv("REDIS_RBAC_TEST_USER"), os.Getenv("SOFTWARE_ADMIN_USER")), Password: cmp.Or(os.Getenv("REDIS_RBAC_TEST_PASSWORD"), os.Getenv("SOFTWARE_ADMIN_PASSWORD")), CAFile: ca, DatabaseUID: 1, Roles: map[string]rbacBinding{"placeholder": {1, 1}}}
	if cfg.Username == "" {
		cfg.Username = "admin@example.com"
	}
	if cfg.Password == "" {
		cfg.Password = "adbc-software-test"
	}
	raw, _ := json.Marshal(cfg)
	manager, err := newRBAC(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	call := func(method, path string, body, out any) {
		t.Helper()
		if err := fixtureRBACRequest(manager, ctx, method, path, body, out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	var dbs []rbacDatabase
	call("GET", "bdbs", nil, &dbs)
	if len(dbs) != 1 {
		t.Fatal("RBAC test requires an isolated, single-database Software instance")
	}
	cfg.DatabaseUID = dbs[0].UID
	// A reader that may not create the detection index must set Flex mode on
	// a Flex database (docs/redis-flex.md). The management API says which.
	var bdb struct {
		Bigstore         bool `json:"bigstore"`
		SearchOnBigstore bool `json:"search_on_bigstore"`
	}
	call("GET", "bdbs/"+strconv.Itoa(cfg.DatabaseUID), nil, &bdb)
	readerOptions := map[string]string{}
	if bdb.Bigstore && bdb.SearchOnBigstore {
		readerOptions[OptionStringFlex] = "true"
	}
	roleName := "adbc_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var role struct {
		UID int `json:"uid"`
	}
	call("POST", "roles", map[string]any{"name": roleName, "management": "none"}, &role)
	defer fixtureRBACRequest(manager, ctx, "DELETE", "roles/"+strconv.Itoa(role.UID), nil, nil)
	user := roleName + "@example.com"
	var acl rbacACL
	call("POST", "redis_acls", map[string]string{"name": rbacACLName(cfg.DatabaseUID, role.UID), "acl": rbacReaderACL(rbacACLName(cfg.DatabaseUID, role.UID))}, &acl)
	defer fixtureRBACRequest(manager, ctx, "DELETE", "redis_acls/"+strconv.Itoa(acl.UID), nil, nil)
	dbpath := "bdbs/" + strconv.Itoa(cfg.DatabaseUID)
	original := dbs[0].Permissions
	call("PUT", dbpath, map[string]any{"roles_permissions": append(slices.Clone(original), rbacPermission{role.UID, acl.UID})}, nil)
	defer fixtureRBACRequest(manager, ctx, "PUT", dbpath, map[string]any{"roles_permissions": original}, nil)
	password := "RBAC-test-" + uuid.NewString()
	var created struct {
		UID int `json:"uid"`
	}
	call("POST", "users", map[string]any{"name": roleName, "email": user, "password": password, "role_uids": []int{role.UID}}, &created)
	defer fixtureRBACRequest(manager, ctx, "DELETE", "users/"+strconv.Itoa(created.UID), nil, nil)
	cfg.Roles = map[string]rbacBinding{roleName: {role.UID, acl.UID}}
	raw, _ = json.Marshal(cfg)
	// options are extra database options: readerOptions for a restricted
	// reader, which is empty in default mode.
	open := func(uri, rbac string, options map[string]string) *sqlHarness {
		t.Helper()
		opts := map[string]string{adbc.OptionKeyURI: uri}
		for k, v := range options {
			opts[k] = v
		}
		if rbac != "" {
			opts[OptionStringRBAC] = rbac
		}
		db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := db.Open(ctx)
		deadline := time.Now().Add(20 * time.Second)
		for err != nil && strings.Contains(err.Error(), "WRONGPASS") && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			conn, err = db.Open(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close(ctx); db.Close(ctx) })
		return &sqlHarness{t: t, ctx: ctx, conn: conn}
	}
	admin := open(os.Getenv("REDIS_URI"), string(raw), nil)
	admin.dropTables("it_rbac_allowed", "it_rbac_denied", "it_rbac_renamed")
	admin.exec(`CREATE TABLE it_rbac_allowed (id integer)`)
	admin.exec(`INSERT INTO it_rbac_allowed VALUES (42)`)
	admin.exec(`CREATE TABLE it_rbac_denied (id integer)`)
	admin.exec(`INSERT INTO it_rbac_denied VALUES (99)`)
	uri, _ := url.Parse(os.Getenv("REDIS_URI"))
	uri.User = url.UserPassword(user, password)
	t.Run("captured_import_payload_is_private", func(t *testing.T) {
		checkSnapshotImportPayloadACL(t, uri.String())
	})
	var reader *sqlHarness
	// User provisioning is propagated asynchronously to the data proxy.
	deadline := time.Now().Add(20 * time.Second)
	for {
		opts := map[string]string{adbc.OptionKeyURI: uri.String()}
		for k, v := range readerOptions {
			opts[k] = v
		}
		db, e := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, opts)
		if e != nil {
			t.Fatal(e)
		}
		conn, e := db.Open(ctx)
		if e == nil {
			reader = &sqlHarness{t: t, ctx: ctx, conn: conn}
			defer conn.Close(ctx)
			defer db.Close(ctx)
			break
		}
		db.Close(ctx)
		if time.Now().After(deadline) {
			t.Fatal("reader provisioning failed:", e)
		}
		time.Sleep(100 * time.Millisecond)
	}
	reader.expectError(`SELECT * FROM it_rbac_allowed`, "NOPERM")
	t.Run("metadata_with_absent_view_directory", func(t *testing.T) {
		writesBefore := aclWrites.Load()
		schema, err := reader.conn.GetTableSchema(ctx, nil, ptr("public"), "it_rbac_allowed")
		if err != nil || len(schema.Fields()) != 1 || schema.Field(0).Name != "id" {
			t.Fatal("restricted schema metadata failed", err)
		}
		objects, err := reader.conn.GetObjects(ctx, adbc.ObjectDepthAll, nil, ptr("public"), ptr("it_rbac_allowed"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer objects.Release()
		seen := false
		for objects.Next() {
			seen = true
		}
		if err := objects.Err(); err != nil || !seen {
			t.Fatal("metadata enumeration failed", err)
		}
		for _, filter := range [][]string{nil, {}, {"TABLE"}, {"VIEW", "TABLE"}, {"VIEW"}, {"MATERIALIZED VIEW"}, {"UNKNOWN"}} {
			objects, err := reader.conn.GetObjects(ctx, adbc.ObjectDepthTables, ptr("redis"), ptr("public"), ptr("it_rbac_allowed"), nil, filter)
			if err != nil {
				t.Fatal("restricted filtered metadata failed", filter, err)
			}
			var names []string
			for objects.Next() {
				// Inspect actual nested tables: an empty table list can still
				// produce a catalog record batch.
				catalogSchemas := objects.RecordBatch().Column(1).(*array.List)
				schemas := catalogSchemas.ListValues().(*array.Struct)
				schemaTables := schemas.Field(1).(*array.List)
				tables := schemaTables.ListValues().(*array.Struct)
				tableNames := tables.Field(0).(*array.String)
				for i := 0; i < tableNames.Len(); i++ {
					names = append(names, tableNames.Value(i))
				}
			}
			err = objects.Err()
			objects.Release()
			if err != nil {
				t.Fatal("restricted filtered metadata stream failed", filter, err)
			}
			wantTable := len(filter) == 0 || slices.Contains(filter, "TABLE")
			if wantTable && !slices.Equal(names, []string{"it_rbac_allowed"}) || !wantTable && len(names) != 0 {
				t.Fatalf("filter %v: unexpected restricted tables %v", filter, names)
			}
		}
		if aclWrites.Load() != writesBefore {
			t.Fatal("metadata discovery mutated management ACLs")
		}
	})
	t.Run("named_catalog_metadata_preserves_reader_acl", func(t *testing.T) {
		catalog := "it_rbac_catalog_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		schemaName, tableName := "public", "metadata_target"
		admin.exec("CREATE DATABASE " + quoteSQLName(catalog))
		defer admin.exec("DROP DATABASE " + quoteSQLName(catalog) + " CASCADE")
		admin.exec("CREATE TABLE " + quoteSQLName(catalog) + ".public.metadata_target(id BIGINT,note TEXT)")
		writesBefore := aclWrites.Load()
		schema, err := reader.conn.GetTableSchema(ctx, &catalog, &schemaName, tableName)
		if err != nil {
			t.Fatal("named catalog restricted schema metadata failed", err)
		}
		if len(schema.Fields()) != 2 || schema.Field(0).Name != "id" || schema.Field(0).Type.String() != "int64" || schema.Field(1).Name != "note" {
			t.Fatalf("unexpected named catalog Arrow schema: %s", schema)
		}
		objects, err := reader.conn.GetObjects(ctx, adbc.ObjectDepthAll, &catalog, &schemaName, &tableName, nil, nil)
		if err != nil {
			t.Fatal("named catalog restricted discovery failed", err)
		}
		defer objects.Release()
		var paths []string
		for objects.Next() {
			var buf bytes.Buffer
			if err := array.RecordToJSON(objects.RecordBatch(), &buf); err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(&buf)
			for dec.More() {
				var row struct {
					Name    string `json:"catalog_name"`
					Schemas []struct {
						Name   string `json:"db_schema_name"`
						Tables []struct {
							Name    string `json:"table_name"`
							Type    string `json:"table_type"`
							Columns []struct {
								Name string `json:"column_name"`
							} `json:"table_columns"`
						} `json:"db_schema_tables"`
					} `json:"catalog_db_schemas"`
				}
				if err := dec.Decode(&row); err != nil {
					t.Fatal(err)
				}
				if row.Name != catalog || len(row.Schemas) != 1 || row.Schemas[0].Name != schemaName || len(row.Schemas[0].Tables) != 1 {
					t.Fatalf("unexpected logical catalog/schema metadata: %+v", row)
				}
				table := row.Schemas[0].Tables[0]
				if table.Name != tableName || table.Type != "TABLE" || len(table.Columns) != 2 || table.Columns[0].Name != "id" || table.Columns[1].Name != "note" {
					t.Fatalf("unexpected logical table metadata: %+v", table)
				}
				paths = append(paths, row.Name+"."+row.Schemas[0].Name+"."+table.Name)
			}
		}
		if err := objects.Err(); err != nil {
			t.Fatal("named catalog metadata stream failed", err)
		}
		if len(paths) != 1 || paths[0] != catalog+".public.metadata_target" {
			t.Fatalf("unexpected named catalog metadata paths: %v", paths)
		}
		if aclWrites.Load() != writesBefore {
			t.Fatal("named catalog metadata discovery mutated management ACLs")
		}
	})
	reader.expectError(`SELECT * FROM it_rbac_allowed`, "NOPERM")
	t.Run("restricted_reader_retains_roots", func(t *testing.T) {
		checkSnapshotRestrictedRetention(t, admin, reader)
	})
	t.Run("restricted_reader_quota_and_expiry", func(t *testing.T) { checkSnapshotRestrictedQuota(t, admin, reader) })
	t.Run("restricted_reader_poisoning_fails_closed", func(t *testing.T) { checkSnapshotRestrictedPoison(t, admin, reader) })
	t.Run("restricted_reader_transport", func(t *testing.T) { checkSnapshotRestrictedTransport(t, admin, reader) })
	grant := `GRANT SELECT ON TABLE it_rbac_allowed TO ` + roleName
	admin.exec(grant)
	admin.exec(grant) // idempotent
	// A complete fetched result is required, including after proxy propagation.
	waitRows := func(sql, want string) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			st, _ := reader.conn.NewStatement(ctx)
			st.SetSqlQuery(ctx, sql)
			rr, _, e := st.ExecuteQuery(ctx)
			var got []string
			if e == nil {
				for rr.Next() {
					batch := rr.RecordBatch()
					for row := 0; row < int(batch.NumRows()); row++ {
						got = append(got, batch.Column(0).ValueStr(row))
					}
				}
				e = rr.Err()
				rr.Release()
			}
			st.Close(ctx)
			if e == nil {
				// Assert the fetched result that passed the propagation wait.
				// A second query can reach a proxy/shard still applying the ACL.
				if strings.Join(got, "\n") != want {
					t.Fatalf("%s: got %q, want %q", sql, got, want)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(e)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitRows(`SELECT id FROM it_rbac_allowed`, "42")
	t.Run("grants_survive_dml_ddl_and_compaction", func(t *testing.T) { checkSnapshotGrantedGenerations(t, admin, reader) })
	if admin.isFlex() {
		// In Flex mode that subtest can end at the refusal of its ALTER
		// TABLE, after it set id to 43 and before it set it back to 42.
		admin.exec(`UPDATE it_rbac_allowed SET id=42`)
		waitRows(`SELECT id FROM it_rbac_allowed`, "42")
	}
	reader.expectError(`SELECT * FROM it_rbac_denied`, "NOPERM")
	if err := reader.execErr(`INSERT INTO it_rbac_allowed VALUES (7)`); err == nil {
		t.Fatal("reader could write")
	}
	for _, view := range []string{"role_table_grants", "table_privileges"} {
		admin.expectRows(`SELECT grantee, privilege_type FROM information_schema.`+view+` WHERE table_schema='public' AND table_name='it_rbac_allowed'`, roleName+"|SELECT")
	}
	if admin.isFlex() {
		// Flex mode renames only with rename_rekey, which moves the rows to
		// new keys; the grant must follow the table there too.
		if err := admin.setConnOption(OptionStringRenameRekey, "true"); err != nil {
			t.Fatal(err)
		}
		admin.exec(`ALTER TABLE it_rbac_allowed RENAME TO it_rbac_renamed`)
		if err := admin.setConnOption(OptionStringRenameRekey, "false"); err != nil {
			t.Fatal(err)
		}
	} else {
		admin.exec(`ALTER TABLE it_rbac_allowed RENAME TO it_rbac_renamed`)
	}
	waitRows(`SELECT id FROM it_rbac_renamed`, "42")
	// A long-lived read view retains data, never SQL grant authority. The old
	// generation remains readable after DML and is refused after REVOKE below.
	shared := reader.conn.(adbc.GetSetOptionsWithContext)
	if err := shared.SetOption(ctx, OptionStringReadSnapshotAction, "acquire"); err != nil {
		t.Fatal(err)
	}
	defer shared.SetOption(ctx, OptionStringReadSnapshotAction, "release")
	admin.exec(`UPDATE it_rbac_renamed SET id=999`)
	waitRows(`SELECT id FROM it_rbac_renamed`, "42")

	admin.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)
	admin.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)
	deadline = time.Now().Add(20 * time.Second)
	for {
		st, _ := reader.conn.NewStatement(ctx)
		st.SetSqlQuery(ctx, `SELECT id FROM it_rbac_renamed`)
		rr, _, e := st.ExecuteQuery(ctx)
		if e == nil {
			for rr.Next() {
			}
			e = rr.Err()
			rr.Release()
		}
		st.Close(ctx)
		if e != nil && strings.Contains(e.Error(), "NOPERM") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("revocation did not deny fetched results", e)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := shared.SetOption(ctx, OptionStringReadSnapshotAction, "release"); err != nil {
		t.Fatal(err)
	}
	admin.expectRows(`SELECT count(*) FROM information_schema.role_table_grants WHERE grantee='`+roleName+`'`, "0")
	// Stable table access survives physical replacement; REVOKE removes the
	// logical grant across every retained and current generation.
	admin.exec(`GRANT SELECT ON it_rbac_renamed TO ` + roleName)
	admin.exec(`TRUNCATE it_rbac_renamed`)
	admin.exec(`INSERT INTO it_rbac_renamed VALUES (84)`)
	waitRows(`SELECT id FROM it_rbac_renamed`, "84")
	admin.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)
	var afterTruncate rbacACL
	call("GET", "redis_acls/"+strconv.Itoa(acl.UID), nil, &afterTruncate)
	if afterTruncate.ACL != rbacReaderACL(rbacACLName(cfg.DatabaseUID, role.UID)) {
		t.Fatal("revocation retained the old prefix")
	}
	admin.exec(`GRANT SELECT ON it_rbac_renamed TO ` + roleName)
	waitRows(`SELECT id FROM it_rbac_renamed`, "84")
	admin.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)

	// An unrelated ACL remains byte-for-byte unchanged; no membership mutation.
	var actual rbacDatabase
	call("GET", dbpath, nil, &actual)
	if len(actual.Permissions) != len(original)+1 {
		t.Fatal("changed unrelated bindings")
	}
	var roleAfter struct {
		UID  int    `json:"uid"`
		Name string `json:"name"`
	}
	call("GET", "roles/"+strconv.Itoa(role.UID), nil, &roleAfter)
	if roleAfter.Name != roleName {
		t.Fatal("changed role")
	}
	// Serialize across driver processes and reject a second writer.
	opts, err := goredis.ParseURL(os.Getenv("REDIS_URI"))
	if err != nil {
		t.Fatal(err)
	}
	if err := configureTLSRoots(opts, os.Getenv("SSL_CERT_FILE")); err != nil {
		t.Fatal(err)
	}
	client := goredis.NewClient(opts)
	defer client.Close()
	defer client.SRem(ctx, snapshotReaderDomains, snapshotReaderNamespace(rbacACLName(cfg.DatabaseUID, role.UID)))
	defer client.Del(ctx, snapshotPrefix+"rbac:grants:"+strconv.Itoa(cfg.DatabaseUID)+":"+strconv.Itoa(acl.UID))
	t.Run("lost_global_lock_reply", func(t *testing.T) { checkRBACLockLostReply(t, admin, roleName, aclWrites.Load) })
	client.Set(ctx, snapshotPrefix+"rbac:lock", "other writer", 0)
	if e := admin.execErr(`GRANT SELECT ON it_rbac_renamed TO ` + roleName); e == nil || !strings.Contains(e.Error(), "locked") {
		t.Fatal(e)
	}
	client.Del(ctx, snapshotPrefix+"rbac:lock")
	// Simulate an accepted PUT whose response reports failure. The lock must
	// remain, so another writer cannot overwrite an ambiguous outcome.
	failWrite.Store(true)
	if e := admin.execErr(`GRANT SELECT ON it_rbac_renamed TO ` + roleName); e == nil || !strings.Contains(e.Error(), "lock retained") {
		t.Fatal(e)
	}
	if n := client.Exists(ctx, snapshotPrefix+"rbac:lock").Val(); n != 1 {
		t.Fatal("lost uncertain-write lock")
	}
	failWrite.Store(false)
	// Explicit fixture reconciliation restores the last committed empty ACL.
	call("PUT", "redis_acls/"+strconv.Itoa(acl.UID), map[string]string{"acl": rbacReaderACL(rbacACLName(cfg.DatabaseUID, role.UID))}, nil)
	client.Del(ctx, snapshotPrefix+"rbac:lock")

	// Provision an independent ACL and a mixed-role user. Rejected SQL must
	// leave both ACLs, the ledger and the user's memberships unchanged.
	var independentRole struct {
		UID int `json:"uid"`
	}
	call("POST", "roles", map[string]any{"name": roleName + "_other", "management": "none"}, &independentRole)
	var currentGrants []rbacGrant
	// Read the current physical prefix from driver metadata through its catalog.
	rows, _ := admin.query(`SELECT key_prefix FROM information_schema.tables WHERE table_name='it_rbac_renamed' AND table_schema='public'`)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	independentEmail := roleName + "_both@example.com"
	var independentACL rbacACL
	call("POST", "redis_acls", map[string]string{"name": roleName + "_independent", "acl": rbacACLString([]string{snapshotAccessID(rows[0]) + "~"}, rbacReaderACL(roleName+"_independent"))}, &independentACL)
	bound := append(slices.Clone(original), rbacPermission{role.UID, acl.UID})
	var independentUser struct {
		UID int `json:"uid"`
	}
	defer func() {
		fixtureRBACRequest(manager, ctx, "DELETE", "users/"+strconv.Itoa(independentUser.UID), nil, nil)
		fixtureRBACRequest(manager, ctx, "PUT", dbpath, map[string]any{"roles_permissions": bound}, nil)
		fixtureRBACRequest(manager, ctx, "DELETE", "redis_acls/"+strconv.Itoa(independentACL.UID), nil, nil)
		fixtureRBACRequest(manager, ctx, "DELETE", "roles/"+strconv.Itoa(independentRole.UID), nil, nil)
	}()
	call("PUT", dbpath, map[string]any{"roles_permissions": append(slices.Clone(bound), rbacPermission{independentRole.UID, independentACL.UID})}, nil)
	call("POST", "users", map[string]any{"name": roleName + "_both", "email": independentEmail, "password": password, "role_uids": []int{independentRole.UID}}, &independentUser)
	peerURI := *uri
	peerURI.User = url.UserPassword(independentEmail, password)
	if err := client.SAdd(ctx, snapshotReaderDomains, snapshotReaderNamespace(roleName+"_independent")).Err(); err != nil {
		t.Fatal(err)
	}
	defer client.SRem(ctx, snapshotReaderDomains, snapshotReaderNamespace(roleName+"_independent"))
	peer := open(peerURI.String(), "", readerOptions)
	admin.exec(`GRANT SELECT ON it_rbac_renamed TO ` + roleName)
	waitRows(`SELECT id FROM it_rbac_renamed`, "84")
	t.Run("two_restricted_principals", func(t *testing.T) { checkSnapshotRestrictedPeers(t, reader, peer, client) })
	t.Run("peer_captured_payload_is_private", func(t *testing.T) { checkSnapshotImportPayloadACL(t, peerURI.String()) })
	admin.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)
	// Users sharing one backend role share its lease authorization domain.
	// Their grants work without adding per-user control/catalog permissions.
	var sameRole struct {
		UID int `json:"uid"`
	}
	sameEmail := roleName + "_same@example.com"
	call("POST", "users", map[string]any{"name": roleName + "_same", "email": sameEmail, "password": password, "role_uids": []int{role.UID}}, &sameRole)
	defer fixtureRBACRequest(manager, ctx, "DELETE", "users/"+strconv.Itoa(sameRole.UID), nil, nil)
	sameURI := *uri
	sameURI.User = url.UserPassword(sameEmail, password)
	same := open(sameURI.String(), "", readerOptions)
	same.expectError(`SELECT id FROM it_rbac_renamed`, "NOPERM")
	admin.exec(`GRANT SELECT ON it_rbac_renamed TO ` + roleName)
	waitRows(`SELECT id FROM it_rbac_renamed`, "84")
	t.Run("shared_role_readers", func(t *testing.T) { checkSnapshotSharedRole(t, reader, same) })
	admin.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)
	call("DELETE", "users/"+strconv.Itoa(sameRole.UID), nil, nil)
	call("PUT", "users/"+strconv.Itoa(independentUser.UID), map[string]any{"role_uids": []int{role.UID, independentRole.UID}}, nil)
	// The mixed-role reader is outside the supported authorization contract.
	// Retain this regression: SQL must fail before changing the dedicated ACL.
	if err := admin.execErr(`GRANT SELECT ON it_rbac_renamed TO ` + roleName); err == nil || !strings.Contains(err.Error(), "single Redis role") {
		t.Fatal(err)
	}
	var memberships struct {
		Roles []int `json:"role_uids"`
	}
	call("GET", "users/"+strconv.Itoa(independentUser.UID), nil, &memberships)
	if len(memberships.Roles) != 2 || !slices.Contains(memberships.Roles, role.UID) || !slices.Contains(memberships.Roles, independentRole.UID) {
		t.Fatal("changed mixed-role memberships")
	}
	var dedicatedAfter rbacACL
	call("GET", "redis_acls/"+strconv.Itoa(acl.UID), nil, &dedicatedAfter)
	if dedicatedAfter.ACL != rbacReaderACL(rbacACLName(cfg.DatabaseUID, role.UID)) {
		t.Fatal("changed ACL for unsupported mixed-role binding")
	}

	var unchanged rbacACL
	call("GET", "redis_acls/"+strconv.Itoa(independentACL.UID), nil, &unchanged)
	if unchanged.ACL != independentACL.ACL {
		t.Fatal("changed independent ACL")
	}
	ledgerRaw, _ := client.Get(ctx, snapshotPrefix+"rbac:grants:"+strconv.Itoa(cfg.DatabaseUID)+":"+strconv.Itoa(acl.UID)).Result()
	json.Unmarshal([]byte(ledgerRaw), &currentGrants)
	if len(currentGrants) != 0 {
		t.Fatal("revocation left managed grants")
	}
	client.Del(ctx, snapshotPrefix+"rbac:grants:"+strconv.Itoa(cfg.DatabaseUID)+":"+strconv.Itoa(acl.UID))
	// Restore the supported membership before the independent DROP/recreate
	// security check. The old logical table's ACL must not reach its successor.
	call("PUT", "users/"+strconv.Itoa(independentUser.UID), map[string]any{"role_uids": []int{independentRole.UID}}, nil)
	admin.exec(`GRANT SELECT ON it_rbac_renamed TO ` + roleName)
	waitRows(`SELECT id FROM it_rbac_renamed`, "84")
	t.Run("drop_recreate_does_not_inherit_grant", func(t *testing.T) {
		ac, rc := *admin, *reader
		ac.t, rc.t = t, t
		before, _ := ac.query("SELECT key_prefix FROM information_schema.tables WHERE table_schema='public' AND table_name='it_rbac_renamed'")
		ac.exec("DROP TABLE it_rbac_renamed")
		ac.exec("CREATE TABLE it_rbac_renamed(id INTEGER)")
		ac.exec("INSERT INTO it_rbac_renamed VALUES(85)")
		after, _ := ac.query("SELECT key_prefix FROM information_schema.tables WHERE table_schema='public' AND table_name='it_rbac_renamed'")
		if len(before) != 1 || len(after) != 1 || snapshotAccessID(before[0]) == snapshotAccessID(after[0]) {
			t.Fatal("DROP/recreate reused a logical access identity")
		}
		rc.expectError("SELECT id FROM it_rbac_renamed", "NOPERM")
	})
	// An ACL provisioned from a reader-acl that predates the Cluster API
	// topology commands (#883) still serves proxy endpoints. Grant writers
	// accept it and keep its form: SQL changes only its row prefixes.
	t.Run("legacy_baseline_keeps_its_form", func(t *testing.T) {
		ac := *admin
		ac.t = t
		domain := rbacACLName(cfg.DatabaseUID, role.UID)
		path := "redis_acls/" + strconv.Itoa(acl.UID)
		get := func() string {
			t.Helper()
			var got rbacACL
			if err := fixtureRBACRequest(manager, ctx, "GET", path, nil, &got); err != nil {
				t.Fatal(err)
			}
			return got.ACL
		}
		current := get()
		committed, err := rbacPrefixes(current, rbacReaderACL(domain))
		if err != nil {
			t.Fatal("dedicated ACL does not use the current baseline:", err)
		}
		legacy := rbacACLString(committed, rbacLegacyReaderACL(domain))
		if err := fixtureRBACRequest(manager, ctx, "PUT", path, map[string]string{"acl": legacy}, nil); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := fixtureRBACRequest(manager, ctx, "PUT", path, map[string]string{"acl": current}, nil); err != nil {
				t.Error("restoring the current baseline:", err)
			}
		}()
		if get() != legacy {
			t.Fatal("management API did not store the legacy baseline verbatim")
		}
		ac.exec(`GRANT SELECT ON it_rbac_renamed TO ` + roleName)
		granted := get()
		prefixes, err := rbacPrefixes(granted, rbacLegacyReaderACL(domain))
		if err != nil || len(prefixes) != len(committed)+1 {
			t.Fatalf("GRANT changed the legacy baseline: %q %v", granted, err)
		}
		ac.exec(`REVOKE SELECT ON it_rbac_renamed FROM ` + roleName)
		if got := get(); got != legacy {
			t.Fatalf("REVOKE did not restore the legacy ACL: %q", got)
		}
	})
}

// Software serializes database configuration tasks. Retry only explicit busy
// responses while provisioning/cleaning our disposable fixture, not SQL writes.
func fixtureRBACRequest(r *rbacManager, ctx context.Context, method, path string, body, out any) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := r.request(ctx, method, path, body, out)
		if err == nil || !strings.Contains(err.Error(), "HTTP 409") || time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}
