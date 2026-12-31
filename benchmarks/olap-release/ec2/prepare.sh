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
        'bench_redis_image':c['redis_image'],'bench_pg_image':c['postgresql_image'],'bench_ch_image':c['clickhouse_image'],
        'SOFTWARE_ADMIN_PASSWORD':c['credentials']['admin'],'SOFTWARE_DB_PASSWORD':c['credentials']['redis'],
        'bench_pg_password':c['credentials']['postgresql'],'bench_ch_password':c['credentials']['clickhouse'],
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
if [ -f "$run_root/driver.patch" ]; then
    git -C "$repo" apply --check "$run_root/driver.patch"
    git -C "$repo" apply "$run_root/driver.patch"
fi
for file in run.py isolation.py ordering.py supervise.py comparison_adapters.py diagnostics.py flex_compaction.py; do
    cp "$run_root/$file" "$repo/benchmarks/olap-release/$file"
done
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
make -C "$repo/go" build
cat > "$run_root/compose.benchmark.yaml" <<EOF
services:
  redis-software:
    image: $bench_redis_image
    pull_policy: if_not_present
EOF
export COMPOSE_PROJECT_NAME="$bench_prefix" SOFTWARE_SHARDS=1
export COMPOSE_FILE="$repo/go/compose.yaml:$run_root/compose.benchmark.yaml"
if [ -d "$run_root/arrow-module" ]; then
    docker buildx version >/dev/null 2>&1 || apt-get install -y docker-buildx
    export SOFTWARE_ARROW_MODULE_DIR="$run_root/arrow-build"
    make -C "$run_root/arrow-module" package PLATFORM="linux/$bench_arch" DIST_DIR="$SOFTWARE_ARROW_MODULE_DIR"
fi
make -C "$repo/go" redis-up
bench_server=$(cd "$repo/go" && docker compose ps -q redis-software)
docker update --cpuset-cpus 0-3 --memory 16g --memory-swap 16g "$bench_server"
"$run_root/venv/bin/python" - "$run_root" <<'PY'
import pathlib,json,sys,urllib.request,base64,ssl,time
root=pathlib.Path(sys.argv[1]);c=json.loads((root/'config.json').read_text())
auth='Basic '+base64.b64encode(('admin@example.com:'+c['credentials']['admin']).encode()).decode()
url='https://localhost:'+str(c.get('api_port',19443))+'/v1/bdbs/1'
def call(suffix='',data=None):
 req=urllib.request.Request(url+suffix,data=None if data is None else json.dumps(data).encode(),
                           headers={'Authorization':auth,'Content-Type':'application/json'},method='GET' if data is None else 'PUT')
 with urllib.request.urlopen(req,context=ssl._create_unverified_context(),timeout=30) as r:return json.load(r)
call(data={'memory_size':4294967296})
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
# No host ports are exposed for the comparison databases.
docker run -d --name "$bench_prefix-pg" --cpuset-cpus 0-3 --memory 8g --memory-swap 8g \
    --network "container:$bench_server" -e "POSTGRES_PASSWORD=$bench_pg_password" "$bench_pg_image" \
    -c shared_buffers=2GB -c max_parallel_workers=4 -c max_worker_processes=8
docker run -d --name "$bench_prefix-ch" --cpuset-cpus 0-3 --memory 8g --memory-swap 8g \
    --network "container:$bench_server" -e "CLICKHOUSE_PASSWORD=$bench_ch_password" "$bench_ch_image"
for i in $(seq 1 120); do docker exec "$bench_prefix-pg" pg_isready -U postgres && break; sleep 2; done
for i in $(seq 1 120); do docker exec "$bench_prefix-ch" clickhouse-client --password "$bench_ch_password" -q 'SELECT 1' && break; sleep 2; done
if [ "$bench_suite" = ssb ]; then
    git clone https://github.com/eyalroz/ssb-tools.git "$private/ssb-tools"
    git -C "$private/ssb-tools" checkout 1414741686b32bbd70c250a4056ebf38866e6a84
fi
if [ "$bench_suite" = ssb ]; then
    git clone https://github.com/eyalroz/ssb-dbgen.git "$private/ssb-generator"
    git -C "$private/ssb-generator" checkout ae1e254aa4d603d8ef1f44078e5abed011634b23
    cmake -S "$private/ssb-generator" -B "$private/ssb-generator/build" -DEOL_HANDLING=ON
    cmake --build "$private/ssb-generator/build" -j4
    mkdir -p "$private/ssb-dbgen"
    (cd "$private/ssb-dbgen" && "$private/ssb-generator/build/dbgen" -b "$private/ssb-generator/dists.dss" -s 0.1)
    # Fixed calendar only; no SF 1 dataset or benchmark is generated/run.
    (cd "$private/ssb-dbgen" && "$private/ssb-generator/build/dbgen" -b "$private/ssb-generator/dists.dss" -T d -f)
fi
"$run_root/venv/bin/python" - "$run_root" <<'PY'
import pathlib,json,sys,os,shlex
from urllib.parse import quote
root=pathlib.Path(sys.argv[1]);c=json.loads((root/'config.json').read_text());pwd=c['credentials']
conn={'uri':'rediss://default:'+quote(pwd['redis'],safe='')+'@localhost:12000/0',
      'client_threads':4,'db_kwargs':{'adbc.redis.flex':'false','adbc.redis.backend':'native'},
      'postgresql_uri':'postgresql://postgres:'+quote(pwd['postgresql'],safe='')+'@localhost:5432/postgres',
       'clickhouse':{'host':'localhost','port':8123,'username':'default','password':pwd['clickhouse']}}
if c.get('arrow_scan'):
    conn['scan_transport']='arrow'
    if isinstance(c['arrow_scan'], dict):
        if c['arrow_scan'].get('backend') == 'arrow':
            conn['db_kwargs']['adbc.redis.backend']='arrow'
        conn['arrow_aggregate_pushdown']=c['arrow_scan'].get('aggregate_pushdown','none')
        conn['arrow_compute']=c['arrow_scan'].get('compute',False)
        if profile := c['arrow_scan'].get('profile'):
            conn['arrow_profile']=profile
            conn['arrow_optimization_env']=c['arrow_scan']['optimization_env']
p=root/'private/connection.json';p.write_text(json.dumps(conn));p.chmod(0o600)
PY
chmod 755 "$run_root"
chown -R 1000:1000 "$private" "$results"
docker build -t "$bench_prefix-client" -f "$run_root/ec2/Dockerfile.client" "$run_root/ec2"
"$run_root/venv/bin/python" - "$run_root" "$bench_server" <<'PY'
import pathlib,json,sys,shlex
root=pathlib.Path(sys.argv[1]);c=json.loads((root/'config.json').read_text());repo=root/'source'
args=['docker','run','--rm','--name',c['prefix']+'-client','--network','container:'+sys.argv[2],
      '--user','1000:1000','--cpuset-cpus','4-7','--memory','8g','--memory-swap','8g',
      '-v',str(root)+':'+str(root),'-w',str(repo)]
for k,v in {'HOME':'/tmp','SSL_CERT_FILE':str(repo/'go/build/test-tls/ca.pem'),
            'REDIS_ADBC_LIBRARY':str(repo/'go/build/libadbc_driver_redis.so'),
            'REDIS_RETAINED_CONTROL_PERSISTENCE':'guaranteed','GOMAXPROCS':'4',
            'QUERY_FARM_TELEMETRY_OPT_OUT':'1','TMPDIR':str(root/'private')}.items():args+=['-e',k+'='+v]
for k,v in c.get('arrow_scan', {}).get('optimization_env', {}).items():args+=['-e',k+'='+v]
args += [c['prefix']+'-client',str(root/'venv/bin/python'),'-u',
         'benchmarks/olap-release/supervise.py',c['suite'],'--scale-factor','0.1',
         '--private',str(root/'private'),'--output',str(root/'results'),
         '--include-postgresql','--include-clickhouse']
p=root/'run.sh';p.write_text('#!/bin/bash\nset -euo pipefail\nexec '+shlex.join(args)+'\n');p.chmod(0o700)
PY
systemd-run --unit "$bench_prefix-run" --property "StandardOutput=append:$run_root/run.log" \
    --property "StandardError=append:$run_root/run.log" /bin/bash "$run_root/run.sh"
