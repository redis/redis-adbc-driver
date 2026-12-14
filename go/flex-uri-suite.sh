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

# Runs the root package's ordinary REDIS_URI suite against a dedicated
# single-node Redis Software Flex database (Flex v2 with Search on disk, #841).
# With adbc.redis.flex=auto, every harness connection there runs in Flex mode.
#
#   ./flex-uri-suite.sh [OUT_DIR]     # default build/flex-uri-suite
#   GO_TEST_RUN='^TestSQLTag' ./flex-uri-suite.sh   # a selection
#
# GO_TEST_RUN and GO_TEST_SKIP are go test -run and -skip patterns. With
# either, a listed known failure that didn't run is not an error. The test
# binary's timeout is GO_TEST_TIMEOUT (default 150m: whole runs took 64 to 89
# minutes on an EC2 m7i.4xlarge).
#
# It starts or reuses the fixture with flex-setup.sh (which also installs and
# verifies the management API certificate), verifies bigstore_version 2,
# search_on_bigstore, at least 512 MiB of RAM, noeviction
# and active 4x QPF through the management API, and runs `go test -count=1`
# for the root package (one package, so -p 1 holds) with REDIS_URI, the
# management API variables and the retained-control declaration set, and
# REDIS_FLEX_URI and the snapshot URIs unset. The test2json log is checked by
# ../scripts/flex_uri_suite.py against ../scripts/flex_uri_known_failures.txt:
# any other failure, and any listed test that no longer fails, fails the run.
# OUT_DIR gets the summary, sanitized results (names, outcomes, timings), the
# deployment's API facts, the raw log, and test.env for rerunning one test.
# The suite modifies data: use a dedicated fixture (see flex-setup.sh for
# selecting one in a concurrent checkout).
set -euo pipefail
cd "$(dirname "$0")"
out=${1:-build/flex-uri-suite}
mkdir -p "$out"
out=$(cd "$out" && pwd)

# Search on disk reserves a 3 MB write buffer for each index within 60% of
# the database's RAM. With flex-setup.sh's default 256 MiB of RAM, index
# creation fails (SEARCH_DISK_CREATION ... write-buffer budget exceeds Search
# disk maximum memory) at about 51 live indexes, and the suite has reached 51
# while dropped tables' indexes were still being reclaimed. A new fixture
# for the suite gets 512 MiB of RAM (about 100 indexes), and a reused one
# needs at least that much.
min_ram_mb=512
export FLEX_MEMORY_MB=${FLEX_MEMORY_MB:-2048} FLEX_RAM_MB=${FLEX_RAM_MB:-$min_ram_mb}
./flex-setup.sh

admin_user=${FLEX_ADMIN_USER:-admin@example.com}
admin_pass=${FLEX_ADMIN_PASSWORD:-adbc-flex-test}
api_port=${FLEX_API_PORT:-9443}
api="https://localhost:$api_port/v1"
call() { curl -sSk -u "$admin_user:$admin_pass" -H 'Content-Type: application/json' "$@"; }

# The deployment under test, from the management API.
uid=$(call -f "$api/bdbs" | jq -er '[.[] | select(.name == "adbc-flex") | .uid][0]')
# The API returns the Search settings only when asked for them (fields=search).
workers=$(call -f "$api/bdbs/$uid?fields=search" | jq '.search["search-workers"]')
call -f "$api/bdbs/$uid" | jq --argjson workers "$workers" '{name, version, redis_version, bigstore, bigstore_version,
    search_on_bigstore, memory_size, bigstore_ram_size, shards_count, eviction_policy, tls_mode,
    query_performance_factor, search_workers: $workers, sched_policy, conns,
    modules: [.module_list[] | {module_name, semantic_version}]}' > "$out/database.json"
call -f "$api/nodes" | jq '[.[] | {uid, software_version, architecture, total_memory, cores}]' > "$out/nodes.json"
# The same 4x QPF gate as flex-setup.sh and software-setup.sh, plus Flex v2
# with Search on disk and noeviction (for the retained-control declaration).
# shellcheck source=software-qpf.sh
source ./software-qpf.sh
if ! software_qpf_4x_ready || ! jq -e '.bigstore == true and .bigstore_version == 2
    and .search_on_bigstore == true and .eviction_policy == "noeviction"' "$out/database.json" >/dev/null; then
    echo "the fixture is not Flex v2 with Search on disk, noeviction and active 4x QPF:" >&2
    cat "$out/database.json" >&2
    exit 1
fi
if ! jq -e --argjson min "$((min_ram_mb * 1024 * 1024))" '.bigstore_ram_size >= $min' "$out/database.json" >/dev/null; then
    echo "the Flex database has $(jq '.bigstore_ram_size / 1048576' "$out/database.json") MiB of RAM; the suite needs at least $min_ram_mb MiB" \
        "for Search on disk's per-index write buffers. Remove the fixture (docker compose --profile flex down redis-flex) and rerun." >&2
    exit 1
fi
echo "Verified: $(jq -r '"Redis \(.version), bigstore_version \(.bigstore_version), search_on_bigstore, \(.shards_count) shard(s), \(.memory_size / 1048576) MiB with \(.bigstore_ram_size / 1048576) MiB in RAM, 4x QPF"' "$out/database.json"); Software $(jq -r '.[0].software_version' "$out/nodes.json")" >&2

# shellcheck disable=SC1091
source build/flex-test.env
export REDIS_URI="$REDIS_FLEX_URI"
unset REDIS_FLEX_URI REDIS_SNAPSHOT_URI REDIS_SNAPSHOT_CLUSTER_URI REDIS_SNAPSHOT_FLEX REDIS_ADMIN_URI
REDIS_SOFTWARE_CONTAINER=$(docker compose --profile flex ps --quiet redis-flex)
export SSL_CERT_FILE REDIS_SOFTWARE_CONTAINER
export REDIS_SOFTWARE_API="https://localhost:$api_port"
export SOFTWARE_ADMIN_USER="$admin_user" SOFTWARE_ADMIN_PASSWORD="$admin_pass"
# Verified above through the management API, as make test-software does.
export REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed
# The same environment, for rerunning single tests on this fixture.
for key in REDIS_URI SSL_CERT_FILE REDIS_SOFTWARE_API REDIS_SOFTWARE_CONTAINER SOFTWARE_ADMIN_USER \
    SOFTWARE_ADMIN_PASSWORD REDIS_RETAINED_CONTROL_PERSISTENCE; do
    printf 'export %s=%q\n' "$key" "${!key}"
done > "$out/test.env"
chmod 600 "$out/test.env"

go test -c -o "$out/root.test" .
args=(-test.v=test2json -test.count=1 -test.timeout="${GO_TEST_TIMEOUT:-150m}")
partial=()
if [ -n "${GO_TEST_RUN:-}" ]; then args+=(-test.run="$GO_TEST_RUN"); partial=(--partial); fi
if [ -n "${GO_TEST_SKIP:-}" ]; then args+=(-test.skip="$GO_TEST_SKIP"); partial=(--partial); fi
status=0
go tool test2json -t -p github.com/adbc-drivers/redis/go "$out/root.test" "${args[@]}" > "$out/run.json" || status=$?
echo "go test exited $status; checking its failures against the known ones" >&2
python3 ../scripts/flex_uri_suite.py check "$out/run.json" --known ../scripts/flex_uri_known_failures.txt \
    --summary "$out/summary.md" --results "$out/results.json" ${partial[@]+"${partial[@]}"}
