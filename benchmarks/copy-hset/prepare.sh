#!/usr/bin/env bash
# Run as root only on a fresh task-exclusive Ubuntu 24.04 ARM64 host.
set -euo pipefail
root=$(realpath "$1")
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y docker.io docker-compose-v2 make curl jq openssl python3-venv
systemctl enable --now docker
python3 -m venv "$root/venv"
"$root/venv/bin/pip" install -r "$root/harness/requirements.txt"
eval "$(python3 - "$root/config.json" <<'PY'
import json,sys,shlex
c=json.load(open(sys.argv[1]))
for k in ('engine','redis_image','postgresql_image','password','admin'):
 print('export BENCH_'+k.upper()+'='+shlex.quote(c[k]))
PY
)"
if [ "$BENCH_ENGINE" = redis ]; then
 export COMPOSE_PROJECT_NAME=copyhset SOFTWARE_SHARDS=1
 export SOFTWARE_ADMIN_PASSWORD="$BENCH_ADMIN" SOFTWARE_DB_PASSWORD="$BENCH_PASSWORD"
 cat > "$root/override.yaml" <<EOF
services:
  redis-software:
    image: $BENCH_REDIS_IMAGE
    pull_policy: if_not_present
    cpuset: '0-3'
    mem_limit: 16g
    memswap_limit: 16g
EOF
 export COMPOSE_FILE="$root/source/go/compose.yaml:$root/override.yaml"
 make -C "$root/source/go" redis-up
 cp "$root/source/go/build/test-tls/ca.pem" "$root/ca.pem"
 "$root/venv/bin/python" - "$root" <<'PY'
import base64,json,pathlib,ssl,sys,time,urllib.request
p=pathlib.Path(sys.argv[1]);c=json.loads((p/'config.json').read_text())
auth=base64.b64encode(('admin@example.com:'+c['admin']).encode()).decode()
def call(data=None):
 req=urllib.request.Request('https://localhost:19443/v1/bdbs/1',data=None if data is None else json.dumps(data).encode(),headers={'Authorization':'Basic '+auth,'Content-Type':'application/json'},method='GET' if data is None else 'PUT')
 with urllib.request.urlopen(req,context=ssl.create_default_context(cafile=str(p/'ca.pem')),timeout=30) as r:return json.load(r)
for _ in range(120):
 try:
  call({'memory_size':4294967296,'data_persistence':'aof','aof_policy':'appendfsync-always','master_persistence':True});break
 except urllib.error.HTTPError as e:
  if e.code!=406:raise
  time.sleep(2)
else:raise TimeoutError('Could not enable durable database policy')
for _ in range(120):
 d=call()
 if d['status']=='active' and d['memory_size']==4294967296 and d['data_persistence']=='aof' and d['aof_policy']=='appendfsync-always':break
 time.sleep(2)
else:raise TimeoutError('Durable database not active')
c['ca']=str(p/'ca.pem');(p/'config.json').write_text(json.dumps(c))
PY
 docker compose -f "$root/source/go/compose.yaml" -f "$root/override.yaml" -p copyhset ps -q redis-software > "$root/container-id-private"
else
 openssl req -x509 -newkey rsa:2048 -nodes -days 3 -keyout "$root/server.key" -out "$root/ca.pem" -subj '/CN=localhost' -addext 'subjectAltName=DNS:localhost,IP:127.0.0.1' -addext 'basicConstraints=critical,CA:TRUE'
 chmod 600 "$root/server.key"
 docker pull "$BENCH_POSTGRESQL_IMAGE"
 pg_uid=$(docker run --rm --entrypoint id "$BENCH_POSTGRESQL_IMAGE" -u postgres)
 chown "$pg_uid" "$root/server.key"
 docker run -d --name copyhset-postgresql --cpuset-cpus 0-3 --memory 16g --memory-swap 16g \
  -p 127.0.0.1:5432:5432 -e POSTGRES_PASSWORD="$BENCH_PASSWORD" \
  -v "$root/server.key:/tls/server.key:ro" -v "$root/ca.pem:/tls/server.crt:ro" \
  "$BENCH_POSTGRESQL_IMAGE" \
  -c ssl=on -c ssl_cert_file=/tls/server.crt -c ssl_key_file=/tls/server.key \
  -c fsync=on -c synchronous_commit=on -c full_page_writes=on \
  -c shared_buffers=1GB -c max_wal_size=4GB -c checkpoint_timeout=15min
 for _ in $(seq 1 120); do
  if docker exec copyhset-postgresql pg_isready -U postgres; then break; fi
  sleep 2
 done
 docker inspect -f '{{.Id}}' copyhset-postgresql > "$root/container-id-private"
 python3 - "$root" <<'PY'
import json,pathlib,sys
p=pathlib.Path(sys.argv[1]);c=json.loads((p/'config.json').read_text());c['ca']=str(p/'ca.pem');(p/'config.json').write_text(json.dumps(c))
PY
fi
chmod 600 "$root/config.json"
python3 - "$root" <<'PY'
import json,pathlib,subprocess,sys,platform,os
p=pathlib.Path(sys.argv[1]);cid=(p/'container-id-private').read_text().strip()
d=json.loads(subprocess.check_output(['docker','inspect',cid]))[0]
h=d['HostConfig'];assert h['CpusetCpus']=='0-3' and h['Memory']==16*1024**3 and h['MemorySwap']==16*1024**3
out={'instance_type':'m7g.2xlarge','architecture':platform.machine(),'host_logical_cpus':os.cpu_count(),'server_cpu_set':h['CpusetCpus'],'server_memory_limit_bytes':h['Memory'],'server_memory_swap_limit_bytes':h['MemorySwap'],'client_cpu_set':'4-7','client_memory_limit_bytes':4*1024**3,'server_image':d['Config']['Image'],'network_route':'Linux loopback via Docker published port; certificate/hostname-verified TLS','aws_tenancy':'default (task-exclusive instances, shared AWS tenancy)'}
(p/'resources.json').write_text(json.dumps(out,indent=2))
PY
touch "$root/fixture-ready"
