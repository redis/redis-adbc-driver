#!/usr/bin/env bash
# Runs ClickBench through Redis ADBC on Redis Software Flex v2 (Search on disk,
# verified 4x QPF) on a host prepared by host-setup.sh. Run as root from a copy
# of this repository, one stage at a time:
#
#   run-pilot.sh fixture             build the driver, fetch sources, start Flex
#   run-pilot.sh run <results-dir> [<published run.json>]
#                                    load, verify and time all 43 queries; with
#                                    a prior run.json whose managed load published
#                                    every row, validate and time that table instead
#   run-pilot.sh validate <results-dir>
#   run-pilot.sh backup [<results-dir>]  export the database to local NVMe
#   run-pilot.sh manifest [<results-dir>]  (re)write the manifest of a finished export
#   run-pilot.sh upload s3://bucket/prefix/  copy the export; AWS credentials
#                                    on stdin (key id, secret, session token)
#
# Credentials, host identifiers and logs stay under $CLICKBENCH_WORK/private
# and $CLICKBENCH_WORK; the results directory holds only publishable records.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Run as root: trial isolation uses system transient services" >&2; exit 1; }
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../.." && pwd)
nvme_root=${CLICKBENCH_NVME_ROOT:-/mnt/nvme}
work=${CLICKBENCH_WORK:-$nvme_root/work}
private=$work/private
rows=${CLICKBENCH_ROWS:-10000000}
upstream_commit=${CLICKBENCH_UPSTREAM_COMMIT:-e90045879276f75cc398f1ab8a73541a7716058d}
memory_mb=${FLEX_MEMORY_MB:-65536}
ram_mb=${FLEX_RAM_MB:-8192}
query_timeout=${CLICKBENCH_QUERY_TIMEOUT:-300}
budget_hours=${CLICKBENCH_BUDGET_HOURS:-10}
validation_timeout=${CLICKBENCH_VALIDATION_TIMEOUT:-7200}
shutdown_reserve_minutes=${CLICKBENCH_SHUTDOWN_RESERVE_MINUTES:-90}
export PATH=/usr/local/go/bin:/usr/local/bin:$PATH
export COMPOSE_PROJECT_NAME=${COMPOSE_PROJECT_NAME:-clickbench-flex}
export FLEX_CONTAINER_NAME=${FLEX_CONTAINER_NAME:-clickbench-flex}
export COMPOSE_FILE="$repo/go/compose.yaml:$work/compose.flash.yaml"
api=https://localhost:${FLEX_API_PORT:-9443}/v1
ca=$repo/go/build/flex-test-tls/ca.pem
mkdir -p "$work" "$private"
chmod 700 "$private"
# run.py records the source commit; a copy without .git needs SOURCE_COMMIT.
if ! git -C "$repo" rev-parse HEAD >/dev/null 2>&1 && [ ! -s "$repo/SOURCE_COMMIT" ]; then
    echo "No git metadata: write the copied source's commit to $repo/SOURCE_COMMIT" >&2
    exit 1
fi
venv=$work/venv
python_env=("$venv/bin/python")

# The run environment points SSL_CERT_FILE at the fixture's private CA, which
# cannot verify PyPI or GitHub: install packages without it, then run the
# harness from the environment with the CA set.
ensure_venv() {
    [ ! -x "$venv/bin/python" ] || return 0
    env -u SSL_CERT_FILE -u SSL_CERT_DIR uv venv -q --python 3.14 "$venv"
    env -u SSL_CERT_FILE -u SSL_CERT_DIR uv pip install -q --python "$venv/bin/python" \
        pyarrow==26.0.1 redis==8.1.0 adbc-driver-manager==1.13.0 duckdb==1.5.6
}

imds() {
    local token
    token=$(curl -sf -X PUT http://169.254.169.254/latest/api/token -H 'X-aws-ec2-metadata-token-ttl-seconds: 60')
    curl -sf -H "X-aws-ec2-metadata-token: $token" "http://169.254.169.254/latest/meta-data/$1"
}
load_private() {
    set -a
    # shellcheck disable=SC1091
    . "$private/fixture.env"
    [ ! -s "$private/run.env" ] || . "$private/run.env"
    set +a
}
api_call() { curl -sSf --cacert "$ca" -u "admin@example.com:$FLEX_ADMIN_PASSWORD" -H 'Content-Type: application/json' "$@"; }

stage_fixture() {
    make -C "$repo/go" build
    if [ ! -d "$work/ClickBench/.git" ]; then
        git clone -q https://github.com/ClickHouse/ClickBench.git "$work/ClickBench"
    fi
    git -C "$work/ClickBench" checkout -q "$upstream_commit"
    if [ ! -s "$work/hits.parquet" ]; then
        curl --fail -sSL -o "$work/hits.parquet.part" https://datasets.clickhouse.com/hits_compatible/hits.parquet
        mv "$work/hits.parquet.part" "$work/hits.parquet"
    fi
    docker pull -q redislabs/redis:latest
    # Host networking: clients reach the proxy directly, without docker-proxy,
    # NAT or a bridge. Software's DNS needs port 53 (host-setup.sh frees it).
    # The security group still limits inbound traffic to SSH from the operator.
    if ss -Hlntu | awk '{print $5}' | grep -qE ':53$'; then
        echo "Port 53 is in use; rerun host-setup.sh to turn off the systemd-resolved stub listener" >&2
        exit 1
    fi
    # Flash and exports on a dedicated NVMe filesystem, not the container's overlay layer.
    owner=$(docker run --rm --entrypoint id redislabs/redis:latest -u redislabs):$(docker run --rm --entrypoint id redislabs/redis:latest -g redislabs)
    chown "$owner" "$nvme_root/flash" "$nvme_root/backup"
    cat > "$work/compose.flash.yaml" <<YAML
services:
  redis-flex:
    network_mode: host
    ports: !reset []
    volumes:
      - $nvme_root/flash:/var/opt/redislabs/flash
      - $nvme_root/backup:/var/opt/redislabs/backup
YAML
    if [ ! -s "$private/fixture.env" ]; then
        umask 077
        printf 'FLEX_ADMIN_PASSWORD=%s\nFLEX_DB_PASSWORD=%s\n' "$(openssl rand -hex 16)" "$(openssl rand -hex 16)" > "$private/fixture.env"
    fi
    load_private
    FLEX_MEMORY_MB=$memory_mb FLEX_RAM_MB=$ram_mb FLEX_SHARDS=1 "$repo/go/flex-setup.sh"
    # shellcheck disable=SC1091
    . "$repo/go/build/flex-test.env"
    uid=$(api_call "$api/bdbs" | jq -er '[.[] | select(.name == "adbc-flex") | .uid][0]')
    umask 077
    {
        printf 'REDIS_URI=%q\nSSL_CERT_FILE=%q\n' "$REDIS_FLEX_URI" "$SSL_CERT_FILE"
        printf 'REDIS_SOFTWARE_API=%q\nREDIS_SOFTWARE_API_USER=admin@example.com\n' "$api"
        printf 'REDIS_SOFTWARE_API_PASSWORD=%q\nREDIS_SOFTWARE_BDB_UID=%q\n' "$FLEX_ADMIN_PASSWORD" "$uid"
    } > "$private/run.env"
    api_call "$api/bdbs/$uid" | jq '{version, bigstore, bigstore_version, search_on_bigstore, memory_size,
        bigstore_ram_size, shards_count, query_performance_factor, sched_policy, conns,
        modules: [.module_list[] | {module_name, semantic_version}]}'
    api_call "$api/nodes" | jq '[.[] | {software_version, architecture, os_version}]'
}

sample_resources() { # output file; runs until killed
    echo 'utc,container_cpu_percent,container_memory,flash_used_bytes,nvme_used_bytes' > "$1"
    while sleep 30; do
        stats=$(docker stats --no-stream --format '{{.CPUPerc}},{{.MemUsage}}' "$FLEX_CONTAINER_NAME" | sed 's/ \/ .*//')
        echo "$(date -u +%FT%TZ),$stats,$(du -sb "$nvme_root/flash" | cut -f1),$(df -B1 --output=used "$nvme_root" | tail -1 | tr -d ' ')" >> "$1"
    done
}

stage_run() {
    out=$(realpath -m "${1:?results directory}")
    reuse=()
    if [ -n "${2:-}" ]; then
        reuse=(--reuse-published-result "$(realpath "$2")")
    fi
    [ ! -e "$out/run.json" ] || { echo "$out/run.json exists; choose a new results directory" >&2; exit 1; }
    mkdir -p "$out"
    ensure_venv
    load_private
    region=$(imds placement/region)
    az=$(imds placement/availability-zone-id)
    instance_type=$(imds instance-type)
    route="Linux client on the same EC2 instance; loopback TLS endpoint, server container on host networking (no docker-proxy or NAT); RESP3"
    jq -n --arg region "$region" --arg az "$az" --arg route "$route" '{
        database: {provider: "aws", region: $region, az: $az,
                   evidence: "Redis Software container on the runner host; IMDSv2 placement/availability-zone-id (instance identifier kept private)"},
        runner: {provider: "aws", region: $region, az: $az, network_route: $route,
                 evidence: "IMDSv2 placement/availability-zone-id on the runner (instance identifier kept private)"}}' > "$out/placement.json"
    machine="$instance_type; Redis Software Flex v2 with Search on disk in Docker, 1 shard, $((memory_mb / 1024)) GiB database with $((ram_mb / 1024)) GiB RAM, flash on local NVMe (XFS), host networking, verified 4x QPF, TLS, noeviction; client on the same host"
    deadline=$(( $(date +%s) + budget_hours * 3600 ))
    # Stop timing early enough to export the database before a scheduled
    # safety shutdown (which terminates an instance launched to do so).
    scheduled=$(sed -n 's/^USEC=//p' /run/systemd/shutdown/scheduled 2>/dev/null || true)
    if [ -n "$scheduled" ]; then
        stop=$(( scheduled / 1000000 - shutdown_reserve_minutes * 60 ))
        [ "$stop" -gt "$(date +%s)" ] || { echo "Scheduled shutdown leaves no time to run" >&2; exit 1; }
        [ "$stop" -ge "$deadline" ] || deadline=$stop
    fi
    sample_resources "$work/resources.csv" &
    sampler=$!
    trap 'kill $sampler 2>/dev/null || true' EXIT
    mkdir -p "$work/validation-tmp"
    "${python_env[@]}" "$repo/benchmarks/clickbench/run.py" --deployment software --storage flex \
        --upstream "$work/ClickBench" --parquet "$work/hits.parquet" --placement "$out/placement.json" \
        --machine "$machine" --rows "$rows" --load-strategy managed-streams --load-workers 1 \
        --load-validation-temp-directory "$work/validation-tmp" --load-validation-timeout "$validation_timeout" \
        --query-timeout "$query_timeout" --skip-repeats-after-timeout --deadline "$deadline" \
        "${reuse[@]}" --output "$out/run.json" 2>&1 | tee -a "$work/run.log"
}

stage_validate() {
    out=$(realpath "${1:?results directory}")
    ensure_venv
    mkdir -p "$work/tie-tmp"
    "${python_env[@]}" "$repo/benchmarks/clickbench/validate.py" "$out/run.json" \
        --parquet "$work/hits.parquet" --upstream "$work/ClickBench" \
        --tie-temp-directory "$work/tie-tmp" 2>&1 | tee -a "$work/validate.log"
}

stage_backup() {
    load_private
    uid=$REDIS_SOFTWARE_BDB_UID
    api_call -X POST "$api/bdbs/$uid/actions/export" \
        -d '{"export_location": {"type": "mount_point", "path": "/var/opt/redislabs/backup"}, "email_notification": false}' >/dev/null
    # Software 8.2 reports a finished export as "succeeded".
    for _ in $(seq 720); do
        status=$(api_call "$api/bdbs/$uid?fields=export_status,export_progress,export_failure_reason")
        case $(jq -r .export_status <<<"$status") in
            succeeded|exported) break ;;
            failed) echo "Export failed: $status" >&2; exit 1 ;;
        esac
        sleep 5
    done
    jq -e '.export_status | IN("succeeded", "exported")' <<<"$status" >/dev/null || { echo "Export did not finish: $status" >&2; exit 1; }
    write_manifest "${1:-}"
}

# Hashes the files of a finished export and records what it holds.
write_manifest() {
    load_private
    uid=$REDIS_SOFTWARE_BDB_UID
    status=$(api_call "$api/bdbs/$uid?fields=export_status")
    jq -e '.export_status | IN("succeeded", "exported")' <<<"$status" >/dev/null || { echo "No finished export: $status" >&2; exit 1; }
    (cd "$nvme_root/backup" && ls -l && sha256sum -- * > "$work/backup.sha256" && cat "$work/backup.sha256")
    results=${1:-}
    namespace=null rows=null
    if [ -n "$results" ] && [ -s "$results/run.json" ]; then
        namespace=$(jq '.metadata.namespace' "$results/run.json")
        rows=$(jq '.metadata.loaded_rows' "$results/run.json")
    fi
    api_call "$api/bdbs/$uid" | jq --rawfile sums "$work/backup.sha256" --argjson namespace "$namespace" \
        --argjson rows "$rows" --argjson bytes "$(du -cb "$nvme_root"/backup/* | tail -1 | cut -f1)" --argjson nodes "$(api_call "$api/nodes" | jq '[.[] | .software_version] | unique')" '{
        created_utc: (now | todate), software_versions: $nodes, database_version: .version,
        modules: [.module_list[] | {module_name, semantic_version}],
        bigstore_version, search_on_bigstore, memory_size, bigstore_ram_size, shards_count,
        clickbench_namespace: $namespace, loaded_rows: $rows, total_bytes: $bytes,
        files: [$sums | split("\n")[] | select(length > 0) | split("  ") | {sha256: .[0], name: .[1]}]}' \
        > "$work/backup-manifest.json"
    cat "$work/backup-manifest.json"
}

stage_upload() {
    dest=${1:-}
    case $dest in s3://?*/?*/) ;; *) echo "Destination must be s3://bucket/prefix/" >&2; exit 2 ;; esac
    [ -s "$work/backup-manifest.json" ] || { echo "Run the backup stage first" >&2; exit 1; }
    # Credentials arrive on stdin only: never in arguments, files or logs.
    read -r AWS_ACCESS_KEY_ID; read -r AWS_SECRET_ACCESS_KEY; read -r AWS_SESSION_TOKEN
    export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN
    # The fixture's private CA cannot verify AWS endpoints.
    aws() { env -u SSL_CERT_FILE -u SSL_CERT_DIR uvx --from awscli aws "$@"; }
    aws s3 cp --recursive --only-show-errors "$nvme_root/backup/" "$dest"
    aws s3 cp --only-show-errors "$work/backup-manifest.json" "${dest}manifest.json"
    echo "Uploaded $(jq '.files | length' "$work/backup-manifest.json") backup files and manifest.json"
}

case ${1:-} in
    fixture) stage_fixture ;;
    run) stage_run "${2:-}" "${3:-}" ;;
    validate) stage_validate "${2:-}" ;;
    backup) stage_backup "${2:-}" ;;
    manifest) write_manifest "${2:-}" ;;
    upload) stage_upload "${2:-}" ;;
    *) echo "usage: $0 fixture | run <results-dir> | validate <results-dir> | backup [<results-dir>] | manifest [<results-dir>] | upload s3://bucket/prefix/" >&2; exit 2 ;;
esac
