// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0
package redis

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func testRBAC(t *testing.T, handler http.HandlerFunc) (*rbacManager, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := rbacConfig{APIURL: server.URL, Username: "manager", Password: "management-secret", CAFile: ca, DatabaseUID: 1, Roles: map[string]rbacBinding{"analyst": {7, 9}}}
	raw, _ := json.Marshal(cfg)
	manager, err := newRBAC(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.client.CloseIdleConnections)
	return manager, string(raw)
}

// A Cluster API client loads the topology with CLUSTER SHARDS (falling back to
// CLUSTER SLOTS) and reads command metadata with COMMAND before any statement.
// A user provisioned from the reader policy must be able to run them, or it
// can't connect to an OSS Cluster API database (#883).
func TestRBACReaderACLClusterTopology(t *testing.T) {
	policy := SnapshotReaderPermissions(rbacACLName(1, 7))
	for name, acl := range map[string]string{"SQL RBAC baseline": rbacReaderACL(rbacACLName(1, 7)), "reader-acl policy": policy.ACL} {
		var missing []string
		for _, command := range []string{"+cluster|shards", "+cluster|slots", "+command"} {
			if !slices.Contains(strings.Fields(acl), command) {
				missing = append(missing, command)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s lacks %v", name, missing)
		}
	}
	if policy.ACL != rbacReaderACL(rbacACLName(1, 7)) {
		t.Fatal("reader-acl and SQL RBAC provisioning disagree")
	}
}

// Dedicated ACLs provisioned before #883 lack the topology commands. They
// still serve proxy endpoints, so grant writers accept them and keep their
// form; a GRANT never changes the command profile. Each ACL parses with
// exactly one baseline, and a topology command elsewhere is an unmanaged rule.
func TestRBACReaderBaselines(t *testing.T) {
	domain := rbacACLName(1, 7)
	current, legacy := rbacReaderACL(domain), rbacLegacyReaderACL(domain)
	if current == legacy || strings.HasPrefix(current, legacy) || strings.HasPrefix(legacy, current) {
		t.Fatal("one reader baseline is a prefix of the other")
	}
	for _, base := range []string{current, legacy} {
		for _, prefixes := range [][]string{nil, {"0123456789abcdef0123456789abcdef~"}, {"b~", "a~"}} {
			acl := rbacACLString(prefixes, base)
			got, matched, err := rbacReaderPrefixes(acl, domain)
			if err != nil || matched != base {
				t.Fatalf("%q: baseline %q, %v", acl, matched, err)
			}
			if rbacACLString(got, matched) != acl {
				t.Fatalf("%q does not round-trip: %v", acl, got)
			}
			// The other baseline never claims this ACL.
			other := legacy
			if base == legacy {
				other = current
			}
			if _, err := rbacPrefixes(acl, other); err == nil {
				t.Fatalf("%q also parses with the other baseline", acl)
			}
		}
	}
	for _, acl := range []string{
		legacy + rbacClusterTopologyACL,
		legacy + " %R~a~*" + rbacClusterTopologyACL,
		current + rbacClusterTopologyACL,
		current + " +@all",
		rbacReaderACL(rbacACLName(1, 8)),
		rbacLegacyReaderACL(rbacACLName(1, 8)),
	} {
		if _, base, err := rbacReaderPrefixes(acl, domain); err == nil {
			t.Errorf("accepted %q with baseline %q", acl, base)
		}
	}
}

func TestRBACManagementBoundaries(t *testing.T) {
	for _, mode := range []string{"valid", "legacy-baseline", "shared-role", "shared-database", "missing-binding", "wrong-role", "wrong-acl-name", "extra-rule", "multiple-roles", "http-error"} {
		t.Run(mode, func(t *testing.T) {
			manager, _ := testRBAC(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				user, pass, ok := r.BasicAuth()
				if !ok || user != "manager" || pass != "management-secret" {
					t.Error("missing authentication")
				}
				if mode == "http-error" {
					w.WriteHeader(403)
					w.Write([]byte("management-secret"))
					return
				}
				var out any
				switch r.URL.Path {
				case "/v1/roles/7":
					name := "analyst"
					if mode == "wrong-role" {
						name = "other"
					}
					out = map[string]any{"uid": 7, "name": name}
				case "/v1/bdbs":
					perms := []rbacPermission{{7, 9}}
					dbs := []rbacDatabase{{1, perms}}
					if mode == "shared-role" {
						dbs[0].Permissions = append(perms, rbacPermission{8, 9})
					}
					if mode == "shared-database" {
						dbs = append(dbs, rbacDatabase{2, perms})
					}
					if mode == "missing-binding" {
						dbs[0].Permissions = nil
					}
					out = dbs
				case "/v1/users":
					roles := []int{7}
					if mode == "multiple-roles" {
						roles = append(roles, 8)
					}
					out = []map[string]any{{"role_uids": roles, "email": "reader@example.com"}}
				case "/v1/redis_acls/9":
					name := rbacACLName(1, 7)
					acl := rbacReaderACL(rbacACLName(1, 7))
					if mode == "wrong-acl-name" {
						name = "administrator-acl"
					}
					if mode == "extra-rule" {
						acl += " +@all"
					}
					if mode == "legacy-baseline" {
						acl = rbacLegacyReaderACL(rbacACLName(1, 7)) + " %R~a~*"
					}
					out = rbacACL{UID: 9, Name: name, ACL: acl}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				json.NewEncoder(w).Encode(out)
			})
			acl, prefixes, err := manager.readRole(context.Background(), "analyst")
			valid := mode == "valid" || mode == "legacy-baseline"
			if (err == nil) != valid {
				t.Fatal(err)
			}
			if valid {
				want, wantPrefixes := rbacReaderACL(rbacACLName(1, 7)), []string(nil)
				if mode == "legacy-baseline" {
					want, wantPrefixes = rbacLegacyReaderACL(rbacACLName(1, 7)), []string{"a~"}
				}
				// Grant writers rebuild the ACL from this baseline.
				if acl.Base != want || !slices.Equal(prefixes, wantPrefixes) || rbacACLString(prefixes, acl.Base) != acl.ACL {
					t.Fatalf("baseline %q, prefixes %v", acl.Base, prefixes)
				}
			}
			if err != nil && strings.Contains(err.Error(), "management-secret") {
				t.Fatal("leaked management secret")
			}
		})
	}
}

func TestRBACConfigAndTLS(t *testing.T) {
	manager, raw := testRBAC(t, func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(map[string]any{}) })
	var cfg map[string]any
	json.Unmarshal([]byte(raw), &cfg)
	for _, key := range []string{"api_url", "username", "password", "database_uid", "roles"} {
		t.Run(key, func(t *testing.T) {
			cp := map[string]any{}
			for k, v := range cfg {
				cp[k] = v
			}
			delete(cp, key)
			b, _ := json.Marshal(cp)
			if _, err := newRBAC(string(b)); err == nil {
				t.Fatal("accepted missing", key)
			}
		})
	}
	for _, origin := range []string{"http://localhost", "https://user:pass@localhost", "https://localhost/path", "https://localhost?secret=x"} {
		next := manager.cfg
		next.APIURL = origin
		b, _ := json.Marshal(next)
		if _, err := newRBAC(string(b)); err == nil {
			t.Fatal("accepted", origin)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := manager.request(ctx, "GET", "roles/7", nil, new(any)); !isStatus(err, adbc.StatusCancelled) {
		t.Fatal("lost cancellation status", err)
	}
	// Without the explicit test CA, the API certificate must not be trusted.
	next := manager.cfg
	next.CAFile = ""
	b, _ := json.Marshal(next)
	untrusted, err := newRBAC(string(b))
	if err != nil {
		t.Fatal(err)
	}
	defer untrusted.client.CloseIdleConnections()
	if err := untrusted.request(context.Background(), "GET", "roles/7", nil, new(any)); err == nil {
		t.Fatal("accepted untrusted certificate")
	}
	// Configuration cannot be fetched back with its embedded management password.
	db, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(context.Background(), map[string]string{OptionStringRBAC: raw})
	if err != nil {
		t.Fatal(err)
	}
	if value, err := db.GetOption(context.Background(), OptionStringRBAC); err == nil || strings.Contains(value, "management-secret") {
		t.Fatal("RBAC option must be write-only", value, err)
	}
	if _, err := ParseScript(`GRANT INSERT ON t TO analyst`); !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatal(err)
	}
}

func TestSnapshotRBACRefusesBeforeManagementMutation(t *testing.T) {
	calls := 0
	manager, _ := testRBAC(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Error("snapshot grant reached management API")
	})
	e := &executor{store: &store{snapshots: true, restrictedReader: true}, rbac: manager}
	for _, sql := range []string{"GRANT SELECT ON t TO analyst", "REVOKE SELECT ON t FROM analyst"} {
		statements, err := ParseScript(sql)
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.executeSnapshot(context.Background(), statements[0], nil, nil, nil)
		if !isStatus(err, adbc.StatusUnauthorized) || !strings.Contains(err.Error(), "cannot manage SQL grants") {
			t.Fatal(err)
		}
	}
	if calls != 0 {
		t.Fatal("unexpected management requests", calls)
	}
}
