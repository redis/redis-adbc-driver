#!/usr/bin/env bash
# Run after prepare.sh and after uploading benchmark.py to PRIVATE_ROOT/harness.
# Configuration, source data and outputs remain private.
set -euo pipefail
bench_root=$(realpath "$1")
test -f "$bench_root/fixture-ready"
bench_phase=${2:-baseline}
bench_args=()
case "$bench_phase" in
    baseline) test ! -e "$bench_root/work/results.json"; bench_name=client ;;
    fallback)
        test -f "$bench_root/work/results.json"
        test ! -e "$bench_root/work/fallback-results.json"
        bench_name=client-fallback
        bench_args=(--read-only --result-file fallback-results.json)
        ;;
    candidate)
        test -f "$bench_root/work/results.json"
        test -f "$bench_root/work/source-private.arrow"
        test ! -e "$bench_root/work/candidate-results.json"
        bench_name=client-candidate
        bench_args=(--read-only --library "$bench_root/candidate/libadbc_driver_redis.so" --result-file candidate-results.json)
        ;;
    *) echo 'Expected baseline, fallback or candidate' >&2; exit 2 ;;
esac
eval "$(python3 - "$bench_root/config.json" <<'PY'
import json,shlex,sys
from urllib.parse import quote
c=json.load(open(sys.argv[1]));root=c['root']
values={'bench_prefix':c['prefix'],'bench_runtime_root':c.get('runtime_root',root),'SSL_CERT_FILE':root+'/source/go/build/test-tls/ca.pem'}
for k,v in values.items(): print('export '+k+'='+shlex.quote(v))
PY
)"
bench_mounts=(-v "$bench_root:$bench_root")
if [ "$bench_runtime_root" != "$bench_root" ]; then
    bench_mounts+=(-v "$bench_runtime_root:$bench_runtime_root")
fi
bench_server=$(docker inspect -f '{{.Id}}' "$bench_prefix-redis-software-1")
exec docker run --name "$bench_prefix-$bench_name" \
    --network "container:$bench_server" --cpuset-cpus 4-7 --memory 4g --memory-swap 4g \
    "${bench_mounts[@]}" -w "$bench_root/harness" \
    -e GOMAXPROCS=4 -e REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed \
    -e WIDE_REPO="$bench_root/source" -e SSL_CERT_FILE \
    "$bench_prefix-client" "$bench_root/venv/bin/python" -u \
    "$bench_root/harness/benchmark.py" "$bench_root" "${bench_args[@]}"
