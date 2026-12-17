#!/usr/bin/env bash
# Copyright (c) 2026 ADBC Drivers Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#         http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Starts a single-node Redis Software cluster with flash storage in Docker
# (the redis-flex service in compose.yaml), creates a Redis Flex database
# with Search on it, and prints the database's URI. Running it again reuses
# the cluster and the database.
#
# For testing only: the "flash" is a directory inside the container, the
# cluster runs on the built-in trial license, and the admin credentials are
# the fixed defaults below. Needs Docker, curl and jq.
#
#   ./flex-setup.sh; source build/flex-test.env
#   docker compose --profile flex down redis-flex  # removes the cluster
# Set FLEX_ARROW_MODULE_DIR at database creation to install the arrowflex package.
#
# A second checkout on the same Docker daemon selects its own fixture with
# COMPOSE_PROJECT_NAME, FLEX_CONTAINER_NAME and FLEX_API_PORT/FLEX_DB_PORT; setup
# refuses a fixture that another checkout or Compose project owns.
set -euo pipefail
cd "$(dirname "$0")"
for tool in docker curl jq openssl python3; do
    command -v "$tool" >/dev/null || { echo "Required tool not found: $tool" >&2; exit 1; }
done

# Compose's default project name is just "go" across all repository worktrees,
# and the container name is global to the Docker daemon, even for a stopped
# container. Refuse another checkout's (or another Compose project's) fixture
# before generating/replacing trust material or changing its database. Labels
# are read-only ownership evidence.
container_name=${FLEX_CONTAINER_NAME:-redis-adbc-flex}
project=$(docker compose --profile flex config --format json | jq -er .name)
refuse_fixture() {
    echo "Refusing Redis Flex container $1: it is owned by another checkout or Compose project, or its ownership is unverifiable. Select a dedicated COMPOSE_PROJECT_NAME, FLEX_CONTAINER_NAME and FLEX_API_PORT/FLEX_DB_PORT." >&2
    exit 1
}
owned_fixture() { # container
    local labels
    labels=$(docker inspect --format '{{json .Config.Labels}}' "$1") || return 1
    python3 - "$PWD" "$project" "$labels" <<'PYOWNER'
from pathlib import Path
import json, sys
here, project, labels = sys.argv[1], sys.argv[2], json.loads(sys.argv[3]) or {}
owner = labels.get("com.docker.compose.project.working_dir", "")
sys.exit(0 if owner and Path(here).resolve() == Path(owner).resolve()
         and labels.get("com.docker.compose.project") == project
         and labels.get("com.docker.compose.service") == "redis-flex" else 1)
PYOWNER
}
for fixture_id in $(docker compose --profile flex ps --all --quiet redis-flex); do
    owned_fixture "$fixture_id" || refuse_fixture "$fixture_id"
done
if docker container inspect "$container_name" >/dev/null 2>&1; then
    owned_fixture "$container_name" || refuse_fixture "$container_name"
fi

api_port=${FLEX_API_PORT:-9443}
db_port=${FLEX_DB_PORT:-12000}
admin_user=${FLEX_ADMIN_USER:-admin@example.com}
admin_pass=${FLEX_ADMIN_PASSWORD:-adbc-flex-test}
redis_version=${FLEX_REDIS_VERSION:-8.8}
# The database's size and the part of it kept in RAM; the rest is on flash.
memory_mb=${FLEX_MEMORY_MB:-1024}
ram_mb=${FLEX_RAM_MB:-256}
shards=${FLEX_SHARDS:-1}
case $shards in 1|3) ;; *) echo "FLEX_SHARDS must be 1 or 3" >&2; exit 1 ;; esac
db_name=adbc-flex
db_pass=${FLEX_DB_PASSWORD:-adbc-enterprise-test}
tls_dir="$PWD/build/flex-test-tls"
mkdir -p "$tls_dir"
umask 077
if [ ! -s "$tls_dir/server.key" ] || ! openssl x509 -checkend 86400 -noout -in "$tls_dir/ca.pem" >/dev/null 2>&1; then
    openssl req -x509 -newkey rsa:2048 -nodes -days 30 \
        -keyout "$tls_dir/server.key" -out "$tls_dir/ca.pem" \
        -subj '/CN=localhost' -addext 'subjectAltName=DNS:localhost,DNS:redis-software,IP:127.0.0.1' \
        -addext 'basicConstraints=critical,CA:TRUE' >&2
    chmod 600 "$tls_dir/server.key"
fi

# Public CA only; keep the private key at 0600.
chmod 644 "$tls_dir/ca.pem"

api="https://localhost:$api_port/v1"
# The cluster's certificate is self-signed.
call() { curl -sSk -u "$admin_user:$admin_pass" -H 'Content-Type: application/json' "$@"; }
last_reply=
wait_for() { # what, command...
	local what=$1
	shift
	for _ in $(seq 120); do
		if "$@"; then return 0; fi
		sleep 2
	done
	echo "timed out waiting for $what${last_reply:+; last reply: $last_reply}" >&2
	exit 1
}

FLEX_CONTAINER_NAME=$container_name FLEX_API_PORT=$api_port FLEX_DB_PORT=$db_port docker compose --profile flex up --detach --wait redis-flex >&2

# Before the cluster exists the API rejects credentials; afterwards it may
# require them.
state() {
	{ curl -sSk --connect-timeout 5 --max-time 10 "$api/bootstrap" | jq -er '.bootstrap_status.state // empty' 2>/dev/null; } ||
		call --connect-timeout 5 --max-time 10 -f "$api/bootstrap" | jq -er '.bootstrap_status.state // empty'
}
# The container is healthy before its API answers (the healthcheck accepts
# any HTTP reply, a 503 included), so the state is read until it can be, and
# an idle node is asked to create the cluster then, as software-setup.sh does,
# rather than once before the API is up.
requested=
bootstrapped() {
	local s
	s=$(state) || return 1
	case $s in
	completed) call -f -o /dev/null "$api/cluster" ;;
	failed)
		call "$api/bootstrap" | jq .bootstrap_status >&2
		exit 1
		;;
	idle)
		if [ -z "$requested" ]; then
			echo "creating the cluster (flash in /var/opt/redislabs/flash)" >&2
			jq -n --arg user "$admin_user" --arg pass "$admin_pass" '{
				action: "create_cluster",
				cluster: {name: "cluster.local"},
				node: {
					bigstore_enabled: true,
					paths: {
						persistent_path: "/var/opt/redislabs/persist",
						ephemeral_path: "/var/opt/redislabs/tmp",
						bigstore_path: "/var/opt/redislabs/flash"
					}
				},
				credentials: {username: $user, password: $pass}
			}' | curl -sSkf -H 'Content-Type: application/json' -X POST "$api/bootstrap/create_cluster" -d @- >/dev/null &&
				requested=1
		fi
		return 1
		;;
	*) return 1 ;;
	esac
}
wait_for "the cluster" bootstrapped
# Use a locally trusted proxy and management API certificate, with hostname
# verification enabled: the ACL tests create users through the API when
# REDIS_SOFTWARE_API names this fixture, as software-setup.sh's does. A reused
# fixture already has the desired public certificates. Avoid an unnecessary
# reload (and a management response that can hang during it): only the PUT,
# which is idempotent, is retried. Never print the certificate response: it
# also contains private key material.
if ! call -f "$api/cluster/certificates" | jq -e --rawfile cert "$tls_dir/ca.pem" \
    '[.proxy_cert, .api_cert] | all((. // "" | gsub("\\s"; "")) == ($cert | gsub("\\s"; "")))' >/dev/null; then
    jq -n --rawfile cert "$tls_dir/ca.pem" --rawfile key "$tls_dir/server.key" \
        '{certificates: [{name: "proxy", certificate: $cert, key: $key}, {name: "api", certificate: $cert, key: $key}]}' | \
        call -f --connect-timeout 5 --max-time 10 --retry 5 --retry-delay 1 --retry-max-time 30 --retry-all-errors \
            -X PUT "$api/cluster/certificates" -d @- >/dev/null
fi
# Prove the API trust before continuing, for a reused fixture too.
verified_api() { curl -s --connect-timeout 5 --max-time 10 --cacert "$tls_dir/ca.pem" -u "$admin_user:$admin_pass" -o /dev/null -f "$api/cluster"; }
wait_for 'management API certificate' verified_api

arrow_module_id=
if [ -n "${FLEX_ARROW_MODULE_DIR:-}" ]; then
    source ./software-arrow-module.sh
    arrow_module_id=$(software_install_arrow_module "$FLEX_ARROW_MODULE_DIR" arrowflex         '["arrow.flex.info", "arrow.hmget", "arrow.hgetall"]')
fi

uid=$(call -f "$api/bdbs" | jq --arg name "$db_name" '[.[] | select(.name == $name) | .uid][0] // empty')
if [ -z "$uid" ]; then
	echo "creating Flex database $db_name: ${memory_mb} MB, ${ram_mb} MB of it in RAM, Redis $redis_version" >&2
	# Redis 8 databases get Search, JSON and Bloom without a module_list
	# (passing one fails with an internal error on 8.2.0-78). Search on
	# Flex on Software 8.2.6 needs Redis 8.8 or later.
	# The port is the container's; compose maps FLEX_DB_PORT to it.
	body=$(jq -n --arg name "$db_name" --arg version "$redis_version" --arg pass "$db_pass" \
		--argjson memory "$((memory_mb * 1024 * 1024))" --argjson ram "$((ram_mb * 1024 * 1024))" --argjson shards "$shards" --arg arrow "$arrow_module_id" '{
		name: $name,
		type: "redis",
		redis_version: $version,
		port: 12000,
		memory_size: $memory,
		query_performance_factor: {active: true, scaling_factor: 4},
		bigstore: true, eviction_policy: "noeviction",
        tls_mode: "enabled", enforce_client_authentication: "disabled",
        authentication_redis_pass: $pass,
		bigstore_ram_size: $ram,
		shards_count: $shards, sharding: ($shards > 1),
		search_on_bigstore: true
	} + if $arrow != "" then {module_list: [{module_id: $arrow, module_args: ""}]} else {} end + if $shards > 1 then {shard_key_regex:[{regex:".*\\{(?<tag>.*)\\}.*"},{regex:"(?<tag>.*)"}]} else {} end')
	# A just-created cluster refuses new databases (406) for a few seconds.
	create() {
		last_reply=$(call -X POST "$api/bdbs" -d "$body") || return 1
		uid=$(jq -er .uid <<<"$last_reply" 2>/dev/null)
	}
	wait_for "database $db_name to be accepted" create
	last_reply=
fi
active() { [ "$(call -f "$api/bdbs/$uid" | jq -r .status)" = active ]; }
wait_for "database $db_name" active
if ! call -f "$api/bdbs/$uid" | jq -e --argjson shards "$shards" '.shards_count == $shards' >/dev/null; then
    echo 'Existing Flex database has a different shard count; use a fresh owned fixture.' >&2
    exit 1
fi
if ! call -f "$api/bdbs/$uid" | jq -e '.eviction_policy == "noeviction"' >/dev/null; then
    echo 'Existing Flex test fixture must use noeviction; use a fresh owned fixture.' >&2
    exit 1
fi
if [ -n "$arrow_module_id" ] && ! software_arrow_api "$api/bdbs/$uid" |
    jq -e --arg id "$arrow_module_id" 'any(.module_list[]; .module_id == $id)' >/dev/null; then
    echo 'Existing Flex database lacks the requested Arrow package; use a fresh owned fixture.' >&2
    exit 1
fi
if ! call -f "$api/bdbs/$uid" |
    jq -e '.bigstore == true and .bigstore_version == 2 and .search_on_bigstore == true' >/dev/null; then
    echo 'The fixture must be Redis Flex v2 with Search on disk.' >&2
    exit 1
fi
source ./software-qpf.sh
software_qpf_4x

call -f "$api/bdbs/$uid" | jq -r '"\(.name): Redis \(.version), bigstore \(.bigstore) (version \(.bigstore_version)), " +
	"\(.memory_size / 1048576) MB with \(.bigstore_ram_size / 1048576) MB in RAM, " +
	"modules: \([.module_list[].module_name] | join(", "))"' >&2
if ! call -f "$api/bdbs/$uid" | jq -e '.tls_mode == "enabled"' >/dev/null; then
    echo 'Existing Flex database must require TLS; remove it and rerun setup.' >&2
    exit 1
fi
docker compose cp "$tls_dir/ca.pem" redis-flex:/tmp/adbc-test-ca.pem >&2
ready() {
    docker compose exec -T -e REDISCLI_AUTH="$db_pass" redis-flex \
        /opt/redislabs/bin/redis-cli --tls --cacert /tmp/adbc-test-ca.pem \
        --user default -e -p 12000 FT._LIST >/dev/null
}
wait_for 'Search endpoint' ready
# Shell-safe exports for local commands, including custom passwords and ports.
SOFTWARE_TEST_PASSWORD="$db_pass" python3 - "$db_port" "$tls_dir/ca.pem" > build/flex-test.env <<'PYENV'
import os, shlex, sys
from urllib.parse import quote
uri = f"rediss://default:{quote(os.environ['SOFTWARE_TEST_PASSWORD'], safe='')}@localhost:{sys.argv[1]}/0"
for key, value in {"REDIS_FLEX_URI": uri, "SSL_CERT_FILE": sys.argv[2]}.items():
    print(f"export {key}={shlex.quote(value)}")
    if os.environ.get("GITHUB_ENV"):
        with open(os.environ["GITHUB_ENV"], "a") as env:
            env.write(f"{key}={value}\n")
PYENV
chmod 600 build/flex-test.env
echo 'Test environment ready. Run: source go/build/flex-test.env (or source build/flex-test.env from go/).' >&2
