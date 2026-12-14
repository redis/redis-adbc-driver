#!/usr/bin/env bash
# Run after prepare.sh and after uploading the three saved Python harness files
# to PRIVATE_ROOT/harness. The complete root directory remains private.
set -euo pipefail
bench_root=$(realpath "$1")
test -f "$bench_root/fixture-ready"
test ! -e "$bench_root/work/results.json"
eval "$(python3 - "$bench_root/config.json" <<'PY'
import json,shlex,sys
from urllib.parse import quote
c=json.load(open(sys.argv[1]));root=c['root']
values={'bench_prefix':c['prefix'],'bench_version':c['driver_version'],
        'REDIS_BENCH_URI':'rediss://default:'+quote(c['credentials']['redis'],safe='')+'@localhost:12000/0?protocol=3',
        'REDIS_BENCH_API_URL':'https://localhost:9443/v1',
        'REDIS_BENCH_API_USER':'admin@example.com',
        'REDIS_BENCH_API_PASSWORD':c['credentials']['admin'],
        'SSL_CERT_FILE':root+'/source/go/build/test-tls/ca.pem'}
for k,v in values.items(): print('export '+k+'='+shlex.quote(v))
PY
)"
bench_server=$(docker inspect -f '{{.Id}}' "$bench_prefix-redis-software-1")
exec docker run --rm --name "$bench_prefix-client" \
    --network "container:$bench_server" --user 1000:1000 \
    --cpuset-cpus 4-7 --memory 4g --memory-swap 4g \
    -v "$bench_root:$bench_root" -w "$bench_root/harness" \
    -e HOME=/tmp -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory \
    -e GIT_CONFIG_VALUE_0="$bench_root/source" -e GOMAXPROCS=4 -e REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed \
    -e SSL_CERT_FILE -e REDIS_BENCH_URI -e REDIS_BENCH_API_URL \
    -e REDIS_BENCH_API_USER -e REDIS_BENCH_API_PASSWORD \
    "$bench_prefix-client" "$bench_root/venv/bin/python" -u \
    "$bench_root/harness/slide4_live.py" \
    --source "$bench_root/work/source-private.arrow" \
    --driver "$bench_root/source/go/build/libadbc_driver_redis.so" \
    --cli "$bench_root/source/go/build/redis-adbc" \
    --version "$bench_version" --work "$bench_root/work" --dedicated-empty-server
