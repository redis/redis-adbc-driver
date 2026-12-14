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

// Redis Software refuses ACL SETUSER and ACL LOG on the data path: its
// management API owns users, and every shard enforces the resulting rules for
// an internal user named user:<uid>. The ACL harness creates the same users
// through that API (a role, a Redis ACL, the database's role binding and a
// user) when REDIS_SOFTWARE_API names the owned fixture's management endpoint.
// It reads each primary shard's ACL LOG, and waits for rule changes to reach
// every primary, with shard-cli inside REDIS_SOFTWARE_CONTAINER.
// software-setup.sh writes both variables to build/test.env.
//
// Commands that the Software proxy answers itself (HELLO, CLIENT, ACL WHOAMI)
// are refused at the proxy and never reach a shard's ACL LOG; the client sees
// those refusals directly.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adbc-drivers/redis/go/internal/tlstrust"
	"github.com/google/uuid"
)

// softwareACLs manages users of one owned, single-database Software fixture.
type softwareACLs struct {
	t              *testing.T
	ctx            context.Context
	api            string // https://host:port of the management API
	user, password string
	client         *http.Client
	container      string // the fixture's container, for shard-cli
	bdb            int
}

// softwarePrincipal is one user created through the management API.
type softwarePrincipal struct {
	email     string // the AUTH username
	uid       int    // shards log and check the user as user:<uid>
	role, acl int
	rules     []string
}

func (p *softwarePrincipal) shardUser() string { return "user:" + strconv.Itoa(p.uid) }

func newSoftwareACLs(t *testing.T, ctx context.Context) (*softwareACLs, error) {
	api, container := os.Getenv("REDIS_SOFTWARE_API"), os.Getenv("REDIS_SOFTWARE_CONTAINER")
	if api == "" || container == "" {
		return nil, fmt.Errorf("set REDIS_SOFTWARE_API and REDIS_SOFTWARE_CONTAINER to the owned fixture (make redis-up writes them to build/test.env)")
	}
	roots, err := tlstrust.Roots()
	if err != nil {
		return nil, err
	}
	s := &softwareACLs{t: t, ctx: ctx, api: strings.TrimSuffix(api, "/"), container: container,
		user: os.Getenv("SOFTWARE_ADMIN_USER"), password: os.Getenv("SOFTWARE_ADMIN_PASSWORD"),
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}}
	if s.user == "" {
		s.user = "admin@example.com"
	}
	if s.password == "" {
		s.password = "adbc-software-test"
	}
	var dbs []rbacDatabase
	if err := s.request("GET", "bdbs", nil, &dbs); err != nil {
		return nil, err
	}
	if len(dbs) != 1 {
		return nil, fmt.Errorf("ACL tests need an owned, single-database Software fixture, found %d databases", len(dbs))
	}
	s.bdb = dbs[0].UID
	return s, nil
}

// searchOnFlex reports whether the fixture's database is Redis Flex with
// Search on disk (bigstore with search_on_bigstore), as the management API
// configures it, independently of the driver's Flex detection.
func (s *softwareACLs) searchOnFlex() bool {
	s.t.Helper()
	var db struct {
		Bigstore         bool `json:"bigstore"`
		SearchOnBigstore bool `json:"search_on_bigstore"`
	}
	if err := s.request("GET", "bdbs/"+strconv.Itoa(s.bdb), nil, &db); err != nil {
		s.t.Fatal(err)
	}
	return db.Bigstore && db.SearchOnBigstore
}

// request calls the management API. Software refuses a database update that
// overlaps another one (HTTP 409) for a moment after it reports active again,
// so only a database PUT is retried; a create is never sent twice.
func (s *softwareACLs) request(method, path string, body, out any) error {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		req, err := http.NewRequestWithContext(s.ctx, method, s.api+"/v1/"+path, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.SetBasicAuth(s.user, s.password)
		req.Header.Set("Content-Type", "application/json")
		res, err := s.client.Do(req)
		if err != nil {
			return fmt.Errorf("Software API %s %s: %w", method, path, err)
		}
		reply, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return fmt.Errorf("Software API %s %s: %w", method, path, err)
		}
		if res.StatusCode == http.StatusConflict && method == "PUT" && strings.HasPrefix(path, "bdbs/") && time.Now().Before(deadline) {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		// Reply bodies can echo credentials; report only the status.
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("Software API %s %s: HTTP %d", method, path, res.StatusCode)
		}
		if out != nil && len(reply) > 0 {
			return json.Unmarshal(reply, out)
		}
		return nil
	}
}

func (s *softwareACLs) must(method, path string, body, out any) {
	s.t.Helper()
	if err := s.request(method, path, body, out); err != nil {
		s.t.Fatal(err)
	}
}

// waitActive waits for the database to finish applying a configuration change.
func (s *softwareACLs) waitActive() error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		var db struct {
			Status string `json:"status"`
		}
		if err := s.request("GET", "bdbs/"+strconv.Itoa(s.bdb), nil, &db); err != nil {
			return err
		}
		if db.Status == "active" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Software database stayed %q after an ACL change", db.Status)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// bind adds or removes the role's ACL binding, keeping every other binding.
func (s *softwareACLs) bind(p *softwarePrincipal, add bool) error {
	path := "bdbs/" + strconv.Itoa(s.bdb)
	var db rbacDatabase
	if err := s.request("GET", path, nil, &db); err != nil {
		return err
	}
	keep := slices.DeleteFunc(slices.Clone(db.Permissions), func(m rbacPermission) bool { return m.RoleUID == p.role })
	if add {
		keep = append(keep, rbacPermission{p.role, p.acl})
	}
	if err := s.request("PUT", path, map[string]any{"roles_permissions": keep}, nil); err != nil {
		return err
	}
	return s.waitActive()
}

// create makes a user with exactly these rules. Names get a random suffix, so
// a failed cleanup can't collide with a later test. Cleanup removes the user,
// its binding, ACL and role, in that order.
func (s *softwareACLs) create(name string, rules []string, password string) *softwarePrincipal {
	s.t.Helper()
	unique := strings.ReplaceAll(name, "_", "-") + "-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	p := &softwarePrincipal{email: unique + "@example.com", rules: slices.Clone(rules)}
	var created struct {
		UID int `json:"uid"`
	}
	s.must("POST", "roles", map[string]any{"name": unique, "management": "none"}, &created)
	p.role = created.UID
	s.t.Cleanup(func() { s.remove("roles", p.role) })
	s.must("POST", "redis_acls", map[string]any{"name": unique, "acl": strings.Join(p.rules, " ")}, &created)
	p.acl = created.UID
	s.t.Cleanup(func() { s.remove("redis_acls", p.acl) })
	s.t.Cleanup(func() {
		if err := s.bind(p, false); err != nil {
			s.t.Errorf("remove the Software ACL binding: %v", err)
		}
	})
	if err := s.bind(p, true); err != nil {
		s.t.Fatal(err)
	}
	s.must("POST", "users", map[string]any{"name": unique, "email": p.email, "password": password, "role_uids": []int{p.role}}, &created)
	p.uid = created.UID
	s.t.Cleanup(func() { s.remove("users", p.uid) })
	return p
}

func (s *softwareACLs) remove(kind string, uid int) {
	if err := s.request("DELETE", kind+"/"+strconv.Itoa(uid), nil, nil); err != nil {
		s.t.Errorf("remove a Software %s entry: %v", kind, err)
	}
}

// shards runs a command on every primary shard of the database and returns
// each shard's reply.
func (s *softwareACLs) shards(args ...string) ([]string, error) {
	what := strings.Join(args, " ")
	cmd := exec.CommandContext(s.ctx, "docker", append([]string{"exec", s.container, "/opt/redislabs/bin/shard-cli",
		"--master", "bdb:" + strconv.Itoa(s.bdb), "--"}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("shard-cli %s: %w", what, err)
	}
	var replies []string
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	for scanner.Scan() {
		// Each line is "redis:<shard>: <reply>"; an empty reply has no space.
		line := scanner.Text()
		rest, ok := strings.CutPrefix(line, "redis:")
		if !ok {
			return nil, fmt.Errorf("shard-cli %s: unexpected output line %q", what, line)
		}
		_, reply, _ := strings.Cut(rest, ": ")
		replies = append(replies, reply)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("shard-cli %s: %w", what, err)
	}
	if len(replies) == 0 {
		return nil, fmt.Errorf("shard-cli %s: no primary shard replied", what)
	}
	return replies, nil
}

// resetLog clears every primary's ACL LOG, as the harness does with ACL LOG
// RESET on Redis Open Source.
func (s *softwareACLs) resetLog() {
	s.t.Helper()
	replies, err := s.shards("ACL", "LOG", "RESET")
	if err != nil {
		s.t.Fatal(err)
	}
	for _, r := range replies {
		if r != "OK" {
			s.t.Fatalf("ACL LOG RESET on a Software shard: %q", r)
		}
	}
}

// denials returns what the primaries' ACL LOGs recorded for the user, as
// "reason object".
func (s *softwareACLs) denials(p *softwarePrincipal) []string {
	s.t.Helper()
	replies, err := s.shards("--json", "ACL", "LOG", "1000")
	if err != nil {
		s.t.Fatal(err)
	}
	var out []string
	for _, r := range replies {
		var entries []struct {
			Reason   string `json:"reason"`
			Object   string `json:"object"`
			Username string `json:"username"`
		}
		if err := json.Unmarshal([]byte(r), &entries); err != nil {
			s.t.Fatalf("ACL LOG of a Software shard: %v", err)
		}
		for _, e := range entries {
			if e.Username == p.shardUser() {
				out = append(out, e.Reason+" "+e.Object)
			}
		}
	}
	return out
}

// waitKnown waits until every primary shard knows the new user. ACL DRYRUN
// then either allows PING or refuses it; it reports an unknown user as not
// found.
func (s *softwareACLs) waitKnown(p *softwarePrincipal) {
	s.t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		replies, err := s.shards("ACL", "DRYRUN", p.shardUser(), "PING")
		if err != nil {
			s.t.Fatal(err)
		}
		if !slices.ContainsFunc(replies, func(r string) bool { return strings.Contains(r, "not found") }) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("Software shards did not create %s: %q", p.shardUser(), replies)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// setRules appends rules to the user's ACL and waits until every primary
// applies them. Only command rules (+cmd, -cmd) can be awaited exactly, with
// ACL DRYRUN; any other rule fails the test instead of racing.
func (s *softwareACLs) setRules(p *softwarePrincipal, rules ...string) {
	s.t.Helper()
	for _, rule := range rules {
		if len(rule) < 2 || (rule[0] != '+' && rule[0] != '-') || strings.ContainsAny(rule, "@~&%") {
			s.t.Fatalf("the Software ACL harness can only await command rules, not %q", rule)
		}
	}
	p.rules = append(p.rules, rules...)
	s.must("PUT", "redis_acls/"+strconv.Itoa(p.acl), map[string]any{"acl": strings.Join(p.rules, " ")}, nil)
	for _, rule := range rules {
		command := strings.ToLower(rule[1:])
		args, err := s.dryRunArgs(command)
		if err != nil {
			s.t.Fatal(err)
		}
		refused := "no permissions to run the '" + command + "' command"
		deadline := time.Now().Add(2 * time.Minute)
		for {
			replies, err := s.shards(append([]string{"ACL", "DRYRUN", p.shardUser()}, args...)...)
			if err != nil {
				s.t.Fatal(err)
			}
			applied := 0
			for _, r := range replies {
				if strings.Contains(strings.ToLower(r), refused) == (rule[0] == '-') {
					applied++
				}
			}
			if applied == len(replies) {
				break
			}
			if time.Now().After(deadline) {
				s.t.Fatalf("Software shards did not apply ACL rule %s: %q", rule, replies)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
}

// dryRunArgs is the command (or container|subcommand) with placeholder
// arguments of a valid arity, so ACL DRYRUN reaches the permission check.
func (s *softwareACLs) dryRunArgs(command string) ([]string, error) {
	name := strings.Fields(strings.ReplaceAll(command, "|", " "))
	replies, err := s.shards(append([]string{"--json", "COMMAND", "INFO"}, strings.Join(name, "|"))...)
	if err != nil {
		return nil, err
	}
	var info [][]any
	if err := json.Unmarshal([]byte(replies[0]), &info); err != nil || len(info) != 1 || len(info[0]) < 2 {
		return nil, fmt.Errorf("COMMAND INFO %s on a Software shard: %q", command, replies[0])
	}
	arity, ok := info[0][1].(float64)
	if !ok {
		return nil, fmt.Errorf("COMMAND INFO %s: no arity", command)
	}
	n := int(arity)
	if n < 0 {
		n = -n
	}
	args := slices.Clone(name)
	for len(args) < n {
		args = append(args, "acl-probe")
	}
	return args, nil
}
