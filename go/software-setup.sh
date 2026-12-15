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

# Starts a disposable Redis Software RAM test database with Search and 4x QPF.
# Three shards (default) use TLS and explicit username/password authentication.
# The primary shards share one Software node and its proxy endpoint.
# Requires Docker Compose, curl and jq. Fixed credentials and a trial license
# are for local testing only; both published ports bind to localhost.
set -euo pipefail
# Run a command only after this exact owned endpoint's policy and QPF gates.
# Do not infer a guarantee from an empty CONFIG reply at the data proxy.
if [ "$#" -gt 0 ]; then
    if [ "$1" != --exec ] || [ "$#" -lt 2 ]; then
        echo "Usage: software-setup.sh [--exec command [args...]]" >&2
        exit 2
    fi
    shift
fi
cd "$(dirname "$0")"
for tool in docker curl jq openssl python3; do
    command -v "$tool" >/dev/null || { echo "Required tool not found: $tool" >&2; exit 1; }
done
# Compose's default project name is just "go" across all repository worktrees.
# Refuse another checkout's fixture before generating/replacing trust material
# or changing its database policy. Labels are read-only ownership evidence.
fixture_ids=$(docker compose ps --all --quiet redis-software)
for fixture_id in $fixture_ids; do
    fixture_owner=$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$fixture_id")
    if ! python3 - "$PWD" "$fixture_owner" <<'PYOWNER'
from pathlib import Path
import sys
sys.exit(0 if sys.argv[2] and Path(sys.argv[1]).resolve() == Path(sys.argv[2]).resolve() else 1)
PYOWNER
    then
        echo 'Refusing a Redis Software fixture owned by another checkout or with unverifiable ownership. Select a dedicated COMPOSE_PROJECT_NAME and SOFTWARE_API_PORT/SOFTWARE_DB_PORT.' >&2
        exit 1
    fi
done
api_port=${SOFTWARE_API_PORT:-19443}
redis_version=${SOFTWARE_REDIS_VERSION:-8.8}
shards=${SOFTWARE_SHARDS:-3}
case $shards in
    1|3) ;;
    *) echo 'SOFTWARE_SHARDS must be 1 or 3' >&2; exit 1 ;;
esac
# SOFTWARE_OSS_CLUSTER=1 enables the OSS Cluster API (#675): the database
# reports cluster_enabled:1 and CLUSTER SLOTS advertises the node's external
# address, 127.0.0.1, with the database's own port. Clients connect to that
# advertised endpoint, so the database listens on the published host port
# itself (SOFTWARE_BDB_PORT, default 12000 in this mode).
oss_cluster=${SOFTWARE_OSS_CLUSTER:-0}
case $oss_cluster in
    0) db_port=${SOFTWARE_DB_PORT:-6379}; bdb_port=12000 ;;
    1)
        db_port=${SOFTWARE_DB_PORT:-12000}
        bdb_port=$db_port
        if ! [[ $db_port =~ ^[0-9]+$ ]] || [ "$db_port" -lt 10000 ] || [ "$db_port" -gt 19999 ]; then
            echo 'SOFTWARE_OSS_CLUSTER=1 needs SOFTWARE_DB_PORT in 10000-19999: the database listens on its published port' >&2
            exit 1
        fi
        ;;
    *) echo 'SOFTWARE_OSS_CLUSTER must be 0 or 1' >&2; exit 1 ;;
esac
export SOFTWARE_DB_PORT=$db_port SOFTWARE_BDB_PORT=$bdb_port
admin_user=${SOFTWARE_ADMIN_USER:-admin@example.com}
admin_pass=${SOFTWARE_ADMIN_PASSWORD:-adbc-software-test}
db_pass=${SOFTWARE_DB_PASSWORD:-adbc-enterprise-test}
tls_dir="$PWD/build/test-tls"
mkdir -p "$tls_dir"
umask 077
if [ ! -s "$tls_dir/server.key" ] || ! openssl x509 -checkend 86400 -noout -in "$tls_dir/ca.pem" >/dev/null 2>&1; then
    openssl req -x509 -newkey rsa:2048 -nodes -days 30 \
        -keyout "$tls_dir/server.key" -out "$tls_dir/ca.pem" \
        -subj '/CN=localhost' -addext 'subjectAltName=DNS:localhost,DNS:redis-software,IP:127.0.0.1' \
        -addext 'basicConstraints=critical,CA:TRUE' >&2
    chmod 600 "$tls_dir/server.key"
fi
# This public certificate must be readable by the container's Redis CLI user.
# Keep the private key at 0600; docker compose cp preserves the file modes.
chmod 644 "$tls_dir/ca.pem"
api="https://localhost:$api_port/v1"
call() {
    local method=GET i
    local args=("$@")
    for ((i=0; i<${#args[@]}; i++)); do
        if [ "${args[i]}" = -X ]; then method=${args[i+1]}; fi
    done
    # Container health can precede management readiness. Retry only reads and
    # idempotent updates, including temporary authentication failures while the
    # new cluster propagates credentials. A create POST must never be replayed.
    case $method in
        GET|PUT) set -- --connect-timeout 5 --max-time 10 --retry 5 --retry-delay 1 --retry-max-time 30 --retry-all-errors "$@" ;;
    esac
    curl -sSk -u "$admin_user:$admin_pass" -H 'Content-Type: application/json' "$@" || {
        local status=$?
        echo "Management API $method request failed after readiness retries" >&2
        return "$status"
    }
}
wait_for() {
    local what=$1
    shift
    for _ in $(seq 120); do
        if "$@"; then return 0; fi
        sleep 2
    done
    echo "Timed out waiting for $what" >&2
    exit 1
}
docker compose up --detach --wait redis-software >&2
state() {
    { curl -sSk --connect-timeout 5 --max-time 10 "$api/bootstrap" | jq -er '.bootstrap_status.state // empty' 2>/dev/null; } ||
        call -f "$api/bootstrap" | jq -er '.bootstrap_status.state // empty'
}
# The container is healthy before its API answers (the healthcheck accepts
# a 503), so the state is read until it can be, and an idle node is asked
# to create the cluster then, rather than once before the API is up.
requested=
bootstrapped() {
    local s
    s=$(state) || return 1
    case $s in
    completed) call -f -o /dev/null "$api/cluster" ;;
    failed)
        call "$api/bootstrap" >&2
        exit 1
        ;;
    idle)
        if [ -z "$requested" ]; then
            jq -n --arg user "$admin_user" --arg pass "$admin_pass" '{
                action: "create_cluster", cluster: {name: "adbc-test.local"}, node: {},
                credentials: {username: $user, password: $pass}
            }' | curl -sSkf -H 'Content-Type: application/json' -X POST "$api/bootstrap/create_cluster" -d @- >/dev/null &&
                requested=1
        fi
        return 1
        ;;
    *) return 1 ;;
    esac
}
wait_for 'Redis Software cluster' bootstrapped
# Use a locally trusted proxy and management API certificate, with hostname
# verification enabled: the ACL tests create users through the API. A reused
# fixture already has the desired public certificates. Avoid an unnecessary
# reload (and a management response that can hang during it). Never print the
# certificate response: it also contains private key material.
if ! call -f "$api/cluster/certificates" | jq -e --rawfile cert "$tls_dir/ca.pem" \
    '[.proxy_cert, .api_cert] | all((. // "" | gsub("\\s"; "")) == ($cert | gsub("\\s"; "")))' >/dev/null; then
    jq -n --rawfile cert "$tls_dir/ca.pem" --rawfile key "$tls_dir/server.key" \
        '{certificates: [{name: "proxy", certificate: $cert, key: $key}, {name: "api", certificate: $cert, key: $key}]}' | \
        call -f -X PUT "$api/cluster/certificates" -d @- >/dev/null
    verified_api() { curl -s --connect-timeout 5 --max-time 10 --cacert "$tls_dir/ca.pem" -u "$admin_user:$admin_pass" -o /dev/null -f "$api/cluster"; }
    wait_for 'management API certificate' verified_api
fi
if [ "$oss_cluster" = 1 ]; then
    # The Cluster API advertises each node's external address. The container's
    # own address is not reachable from a macOS host and is not in the test
    # certificate, so the single node advertises 127.0.0.1 (in the certificate).
    node_uid=$(call -f "$api/nodes" | jq -er '.[0].uid')
    if ! call -f "$api/nodes/$node_uid" | jq -e '.external_addr == ["127.0.0.1"]' >/dev/null; then
        call -f -o /dev/null -X PUT "$api/nodes/$node_uid" -d '{"external_addr": ["127.0.0.1"]}'
    fi
fi
# Register the pinned Arrow package before database creation. This Compose
# cluster has one node, even when the database uses three shards.
arrow_module_id=
if [ -n "${SOFTWARE_ARROW_MODULE_DIR:-}" ]; then
    arrow_config="$SOFTWARE_ARROW_MODULE_DIR/redis-arrow.config.json"
    arrow_artifact="$SOFTWARE_ARROW_MODULE_DIR/redis-arrow.zip"
    arrow_version=$(jq -er '
        select(.module_name == "arrow")
        | select((.version == 3 and .semantic_version == "0.3.0")
              or (.version == 4 and .semantic_version == "0.4.0")
              or (.version == 5 and .semantic_version == "0.5.0")
              or (.version == 6 and .semantic_version == "0.6.0")
              or (.version == 7 and .semantic_version == "0.7.0")
              or (.version == 8 and .semantic_version == "0.8.0")
              or (.version == 9 and .semantic_version == "0.9.0")
              or (.version == 10 and .semantic_version == "0.10.0")
              or (.version == 11 and .semantic_version == "0.11.0")
              or (.version == 12 and .semantic_version == "0.12.0"))
        | .version' "$arrow_config")
    test -s "$arrow_artifact"

    arrow_api() {
        call -f --no-insecure --cacert "$tls_dir/ca.pem" "$@"
    }
    api_v2="${api%/v1}/v2"
    arrow_module_id=$(arrow_api "$api/modules" | jq -r --argjson version "$arrow_version" '
        [.[] | select(.module_name == "arrow" and .version == $version) | .uid][0] // empty')
    if [ -z "$arrow_module_id" ] || ! arrow_api "$api_v2/local/modules/user-defined/artifacts" |
        jq -e --argjson version "$arrow_version" 'any(.[]; .module_name == "arrow" and .version == $version)' >/dev/null; then
        arrow_module_id=$(
            set -e
            disable_arrow_uploads() {
                arrow_api -X PUT "$api/cluster" -d '{"allow_modules_upload":false}' >/dev/null
            }
            uploads_allowed=$(arrow_api "$api/cluster" | jq -er '.allow_modules_upload | tostring')
            if [ "$uploads_allowed" = false ]; then
                arrow_api -X PUT "$api/cluster" -d '{"allow_modules_upload":true}' >/dev/null
                trap disable_arrow_uploads EXIT
            fi
            if [ -z "$arrow_module_id" ]; then
                arrow_module_id=$(arrow_api -X POST "$api_v2/modules/user-defined" \
                    --data-binary "@$arrow_config" | jq -er .uid)
            fi
            curl --silent --show-error --fail --connect-timeout 5 --max-time 60 \
                --cacert "$tls_dir/ca.pem" -u "$admin_user:$admin_pass" \
                -F "module=@$arrow_artifact" "$api_v2/local/modules/user-defined/artifacts" >/dev/null
            if [ "$uploads_allowed" = false ]; then
                disable_arrow_uploads
                trap - EXIT
            fi
            printf '%s\n' "$arrow_module_id"
        )
    fi
fi
uid=$(call -f "$api/bdbs" | jq -r '[.[] | select(.name == "adbc-test") | .uid][0] // empty')
if [ -z "$uid" ]; then
    # Redis 8 supplies Search and JSON. Only explicitly requested add-ons go into module_list.
    body=$(jq -n --argjson shards "$shards" --arg pass "$db_pass" --arg version "$redis_version" \
        --argjson port "$bdb_port" --argjson oss "$oss_cluster" --arg arrow "$arrow_module_id" '{
        name: "adbc-test", type: "redis", redis_version: $version, port: $port,
        memory_size: 1073741824, replication: false,
        query_performance_factor: {active: true, scaling_factor: 4},
        tls_mode: "enabled", enforce_client_authentication: "disabled",
        authentication_redis_pass: $pass,
        data_persistence: "disabled", eviction_policy: "noeviction",
        shards_count: $shards, sharding: ($shards > 1), shards_placement: "dense"
    } + if $shards > 1 then {
        shard_key_regex: [{regex: ".*\\{(?<tag>.*)\\}.*"}, {regex: "(?<tag>.*)"}]
    } else {} end + if $oss == 1 then {
        oss_cluster: true, oss_cluster_api_preferred_ip_type: "external",
        proxy_policy: "all-master-shards"
    } else {} end + if $arrow != "" then {
        module_list: [{module_id: $arrow, module_args: ""}]
    } else {} end')
    create() {
        local reply code
        reply=$(call -w '\n%{http_code}' -X POST "$api/bdbs" -d "$body") || return 1
        code=${reply##*$'\n'}
        reply=${reply%$'\n'*}
        # A newly bootstrapped cluster briefly refuses database creation.
        if [ "$code" = 406 ]; then return 1; fi
        if [[ "$code" != 2* ]]; then
            echo "Database creation failed (HTTP $code): $reply" >&2
            exit 1
        fi
        uid=$(jq -er .uid <<<"$reply")
    }
    wait_for 'database creation' create
fi
active() { [ "$(call -f "$api/bdbs/$uid" | jq -r .status)" = active ]; }
wait_for 'RAM database' active
# Check the reused database rather than silently accepting a different setup.
if ! call -f "$api/bdbs/$uid" | jq -e --argjson shards "$shards" --argjson port "$bdb_port" --argjson oss "$oss_cluster" '
    .port == $port and .bigstore != true and .replication == false
    and .eviction_policy == "noeviction"
    and .shards_count == $shards and .sharding == ($shards > 1)
    and .tls_mode == "enabled"
    and (.oss_cluster == true) == ($oss == 1)
' >/dev/null; then
    echo "Existing database does not match the requested $shards-shard RAM/noeviction topology (SOFTWARE_OSS_CLUSTER=$oss_cluster); run make redis-down before changing topology." >&2
    exit 1
fi
if [ -n "$arrow_module_id" ] && ! arrow_api "$api/bdbs/$uid" |
    jq -e --arg id "$arrow_module_id" 'any(.module_list[]; .module_id == $id)' >/dev/null; then
    echo 'Existing database does not have the Arrow module; use a fresh Compose fixture.' >&2
    exit 1
fi
source ./software-qpf.sh
software_qpf_4x
shards_ready() {
    call -f "$api/bdbs/$uid/shards" | jq -e --argjson shards "$shards" '
        [.[] | select(.role == "master" and .status == "active")] | length == $shards
    ' >/dev/null
}
wait_for 'primary shards' shards_ready
docker compose cp "$tls_dir/ca.pem" redis-software:/tmp/adbc-test-ca.pem >&2
cli() {
    docker compose exec -T -e REDISCLI_AUTH="$db_pass" redis-software \
        /opt/redislabs/bin/redis-cli --tls --cacert /tmp/adbc-test-ca.pem \
        --user default -e -p "$bdb_port" "$@"
}
ready() { cli FT._LIST >/dev/null; }
wait_for 'Search endpoint' ready
if [ -n "$arrow_module_id" ]; then
    arrow_ready() { cli --json COMMAND INFO ARROW.SEARCH | jq -e '.[0][0] == "arrow.search"' >/dev/null; }
    wait_for 'Arrow Search endpoint' arrow_ready
    if [ "$arrow_version" -ge 4 ]; then
        arrow_hmget_ready() { cli --json COMMAND INFO ARROW.HMGET | jq -e '.[0][0] == "arrow.hmget"' >/dev/null; }
        wait_for 'Arrow HASH scan endpoint' arrow_hmget_ready
    fi
    if [ "$arrow_version" -ge 5 ]; then
        arrow_hgetall_ready() { cli --json COMMAND INFO ARROW.HGETALL | jq -e '.[0][0] == "arrow.hgetall"' >/dev/null; }
        wait_for 'Arrow full HASH scan endpoint' arrow_hgetall_ready
    fi
    if [ "$arrow_version" -ge 6 ]; then
        arrow_compute_ready() { cli --json COMMAND INFO ARROW.HASHCOMPUTE | jq -e '.[0][0] == "arrow.hashcompute"' >/dev/null; }
        wait_for 'Arrow HASH compute endpoint' arrow_compute_ready
    fi
    if [ "$arrow_version" -ge 7 ]; then
        arrow_aggregate_ready() { cli --json COMMAND INFO ARROW.HASHAGGREGATE | jq -e '.[0][0] == "arrow.hashaggregate"' >/dev/null; }
        wait_for 'Arrow HASH aggregate endpoint' arrow_aggregate_ready
    fi
    if [ "$arrow_version" -ge 8 ]; then
        arrow_aggregate_bulk_ready() { cli --json COMMAND INFO ARROW.HASHAGGREGATE.BULK | jq -e '.[0][0] == "arrow.hashaggregate.bulk"' >/dev/null; }
        wait_for 'Arrow bulk HASH aggregate endpoint' arrow_aggregate_bulk_ready
    fi
    if [ "$arrow_version" -ge 9 ]; then
        arrow_filter_ready() { cli --json COMMAND INFO ARROW.HASHFILTER | jq -e '.[0][0] == "arrow.hashfilter"' >/dev/null; }
        wait_for 'Arrow HASH filter endpoint' arrow_filter_ready
    fi
fi
if [ "$oss_cluster" = 1 ]; then
    # Clients follow CLUSTER SLOTS: every slot must be served at the published
    # 127.0.0.1 endpoint, so the driver's auto mode selects a cluster client.
    cluster_ready() {
        cli INFO cluster | tr -d '\r' | grep -qx 'cluster_enabled:1' &&
            cli --json CLUSTER SLOTS | jq -e --argjson port "$bdb_port" '
                (map(.[1] - .[0] + 1) | add) == 16384
                and all(.[]; .[2][0] == "127.0.0.1" and .[2][1] == $port)
            ' >/dev/null
    }
    wait_for 'OSS Cluster API slots at 127.0.0.1' cluster_ready
fi
call -f "$api/bdbs/$uid" | jq -r '"Redis Software database: Redis \(.version), \(.shards_count) shard(s), modules \([.module_list[].module_name] | join(", "))"' >&2
# Shell-safe exports for local commands, including custom passwords and ports.
# The ACL tests manage users through the API and read each shard's ACL LOG
# with shard-cli in the container, because the proxy refuses ACL SETUSER/LOG.
container=$(docker compose ps --quiet redis-software)
SOFTWARE_TEST_PASSWORD="$db_pass" python3 - "$db_port" "$tls_dir/ca.pem" "$api_port" "$container" "$oss_cluster" > build/test.env <<'PYENV'
import os, shlex, sys
from urllib.parse import quote
uri = f"rediss://default:{quote(os.environ['SOFTWARE_TEST_PASSWORD'], safe='')}@localhost:{sys.argv[1]}/0"
for key, value in {"REDIS_URI": uri, "SSL_CERT_FILE": sys.argv[2],
                   "REDIS_SOFTWARE_API": f"https://localhost:{sys.argv[3]}", "REDIS_SOFTWARE_CONTAINER": sys.argv[4],
                   "REDIS_EXPECT_OSS_CLUSTER": sys.argv[5]}.items():
    print(f"export {key}={shlex.quote(value)}")
    if os.environ.get("GITHUB_ENV"):
        with open(os.environ["GITHUB_ENV"], "a") as env:
            env.write(f"{key}={value}\n")
PYENV
chmod 600 build/test.env
echo 'Test environment ready. Run: source go/build/test.env (or source build/test.env from go/).' >&2

if [ "$#" -gt 0 ]; then
    source build/test.env
    export REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed
    exec "$@"
fi
