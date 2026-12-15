#!/usr/bin/env bash
# Bootstrap one fresh, dedicated Ubuntu EC2 host. All identifiers/secrets come
# from the owner-only config written by runner.py, never from this repository.
set -euo pipefail
run_root=$(realpath "$1")
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y docker.io docker-compose-v2 git make gcc g++ curl jq python3-venv cmake openssl
systemctl enable --now docker
# Assign only task-specific variables; quote every private configuration value.
eval "$(python3 - "$run_root/config.json" <<'PY'
import json,sys,shlex
c=json.load(open(sys.argv[1]));root=c['root']
values={'bench_suite':c['suite'],'bench_prefix':c['prefix'],'bench_revision':c['driver_revision'],
        'bench_repository':c.get('repository_url','https://github.com/redis/redis-adbc-driver.git'),
        'bench_redis_image':c['redis_image'],'bench_pg_image':c['postgresql_image'],
        'bench_pg_password':c['credentials']['postgresql'],
        'SOFTWARE_ADMIN_PASSWORD':c['credentials']['admin'],'SOFTWARE_DB_PASSWORD':c['credentials']['redis'],
        'SOFTWARE_API_PORT':str(c.get('api_port',19443)),'SOFTWARE_DB_PORT':str(c.get('db_port',6379))}
for k,v in values.items():print('export '+k+'='+shlex.quote(v))
PY
)"
repo="$run_root/source"
private="$run_root/private"
results="$run_root/results"
install -d -m 700 "$private"
mkdir -p "$results"
# Refuse reuse of a source tree or fixture. Reruns use a fresh owned host/root.
test ! -e "$repo"
git clone "$bench_repository" "$repo"
git -C "$repo" checkout --detach "$bench_revision"
export UV_INSTALL_DIR="$run_root/bin" UV_PYTHON_INSTALL_DIR="$run_root/python" UV_CACHE_DIR="$run_root/uv-cache"
curl -LsSf https://astral.sh/uv/install.sh | sh
export PATH="$run_root/bin:$run_root/go/bin:$PATH"
uv venv --python 3.14 "$run_root/venv"
uv pip install --python "$run_root/venv/bin/python" -r "$run_root/ec2/requirements.txt" "$repo/python"
bench_go_version=$(awk '$1 == "go" {print $2}' "$repo/go/go.mod")
[[ $bench_go_version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
case $(uname -m) in aarch64) bench_arch=arm64;; x86_64) bench_arch=amd64;; *) exit 1;; esac
curl -fsSL "https://go.dev/dl/go${bench_go_version}.linux-${bench_arch}.tar.gz" -o "$run_root/go.tar.gz"
tar -C "$run_root" -xzf "$run_root/go.tar.gz"
export GOCACHE="$run_root/go-cache" GOMODCACHE="$run_root/go-mod-cache"
make -C "$repo/go" build adbc-cli VERSION="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["driver_version"])' "$run_root/config.json")"
cat > "$run_root/compose.benchmark.yaml" <<EOF
services:
  redis-software:
    image: $bench_redis_image
    pull_policy: if_not_present
EOF
export COMPOSE_PROJECT_NAME="$bench_prefix" SOFTWARE_SHARDS=1
export COMPOSE_FILE="$repo/go/compose.yaml:$run_root/compose.benchmark.yaml"
export SOFTWARE_ARROW_MODULE_DIR="$run_root/arrow-build"
docker buildx version >/dev/null 2>&1 || apt-get install -y docker-buildx
make -C "$run_root/arrow-module" package PLATFORM="linux/$bench_arch" DIST_DIR="$SOFTWARE_ARROW_MODULE_DIR"
make -C "$repo/go" redis-up
bench_server=$(cd "$repo/go" && docker compose ps -q redis-software)
docker update --cpuset-cpus 0-3 --memory 16g --memory-swap 16g "$bench_server"
"$run_root/venv/bin/python" - "$run_root" <<'PY'
import pathlib,json,sys,urllib.request,urllib.error,base64,ssl,time
root=pathlib.Path(sys.argv[1]);c=json.loads((root/'config.json').read_text())
auth='Basic '+base64.b64encode(('admin@example.com:'+c['credentials']['admin']).encode()).decode()
url='https://localhost:'+str(c.get('api_port',19443))+'/v1/bdbs/1'
def call(suffix='',data=None):
 req=urllib.request.Request(url+suffix,data=None if data is None else json.dumps(data).encode(),
                           headers={'Authorization':auth,'Content-Type':'application/json'},method='GET' if data is None else 'PUT')
 with urllib.request.urlopen(req,context=ssl._create_unverified_context(),timeout=30) as r:return json.load(r)
# Docker limit changes can precede Software's node-capacity refresh.
for _ in range(120):
 try:
  call(data={'memory_size':4294967296});break
 except urllib.error.HTTPError as error:
  body=json.loads(error.read())
  if error.code!=406 or body.get('error_code')!='insufficient_resources':raise
  time.sleep(2)
else:raise TimeoutError('Software node capacity did not permit the database allocation')
for _ in range(120):
 r=call('?fields=status,query_performance_factor,search,sched_policy,conns,memory_size,version,shards_count,eviction_policy,bigstore')
 if r['status']=='active' and r['memory_size']==4294967296:break
 time.sleep(2)
else:raise TimeoutError('database memory resize did not become active')
assert r['query_performance_factor']['active'] and r['query_performance_factor']['scaling_factor']==4
assert r['search']['search-workers']==6 and r['sched_policy']=='mnp' and r['conns']==32
assert r['eviction_policy']=='noeviction' and not r.get('bigstore')
server={'distribution':'Redis Software','mode':'RAM','redis_version':r['version'],'shards':r['shards_count'],
        'query_performance_factor':r['query_performance_factor'],'search_workers':6,'sched_policy':'mnp','conns':32,
        'memory_size':r['memory_size'],'eviction_policy':'noeviction','tls':True,'qpf_verified_before_run':True}
(root/'private/server.json').write_text(json.dumps(server,indent=2))
PY

# The PostgreSQL endpoint stays inside the same Linux namespace; no public port.
docker run -d --name "$bench_prefix-postgresql" --network "container:$bench_server" \
    --cpuset-cpus 0-3 --memory 8g --memory-swap 8g \
    -e POSTGRES_PASSWORD="$bench_pg_password" "$bench_pg_image"
for attempt in $(seq 1 120); do
    if docker exec "$bench_prefix-postgresql" pg_isready -U postgres; then break; fi
    sleep 1
done
docker exec "$bench_prefix-postgresql" pg_isready -U postgres
mkdir -p "$run_root/work"
docker build -t "$bench_prefix-client" -f "$run_root/ec2/Dockerfile.client" "$run_root/ec2"
printf '%s\n' ready > "$run_root/fixture-ready"
