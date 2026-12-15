"""Exploratory HASH layout control on the owned Software primary only.

Restore the original parameter in finally. This is not a driver default change.
"""
import argparse
import json
from pathlib import Path
import re
import statistics
import subprocess
import time

import benchmark as b
import supplement as s


def main():
    import redis
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', type=Path, required=True)
    args = parser.parse_args()
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    container = (root / 'container-id-private').read_text().strip()

    def config(*command):
        raw = subprocess.check_output(['docker', 'exec', container, '/opt/redislabs/bin/shard-cli',
                                       '--master', 'bdb:' + str(cfg['database_uid']), '--', '-3',
                                       '--json', '-e', 'CONFIG', *command], text=True)
        match = re.search(r'redis:\d+:\s*(.*)', raw, re.S)
        assert match, 'Missing physical-primary reply'
        return json.loads(match.group(1).strip())

    original = config('GET', 'hash-max-listpack-entries')
    if isinstance(original, list):
        original = dict(zip(original[::2], original[1::2]))
    original = int(original['hash-max-listpack-entries'])
    r = redis.Redis(host='localhost', port=6379, username='default', password=cfg['password'],
                    ssl=True, ssl_ca_certs=cfg['ca'], ssl_check_hostname=True, protocol=3)
    r.flushdb()
    target = b.RedisTarget(cfg)
    rows = b.dataset(10000)
    size = 128
    packets = [s.resp_packet(['ARROW.HINSERT', s.packed_chunk(rows[start:start + size]),
                              *[b.PREFIX + str(row[0]) for row in rows[start:start + size]]])
               for start in range(0, len(rows), size)]
    result = {'scope': 'Exploratory preencoded HINSERT layout control; one warmup and three measured runs per cell; memory figures describe one representative HASH, not total server memory',
              'original_hash_max_listpack_entries': original, 'fixture_sha256': b.digest_rows(rows),
              'preflight': target.gate(), 'trials': []}
    try:
        for repeat in range(-1, 3):
            limits = (original, 0) if repeat % 2 else (0, original)
            for limit in limits:
                assert config('SET', 'hash-max-listpack-entries', str(limit)) == 'OK'
                for indexed in (False, True):
                    target.gate()
                    target.setup(indexed)
                    start = time.perf_counter_ns()
                    for number, packet in enumerate(packets):
                        reply = s.send_one(target, packet)
                        assert reply[:3] == [min(size, len(rows) - number * size), b'ok', -1]
                    ack = time.perf_counter_ns()
                    target.ready(indexed, len(rows))
                    ready = time.perf_counter_ns()
                    target.validate(rows)
                    encoding = r.object('ENCODING', b.PREFIX + '1').decode()
                    assert encoding == ('hashtable' if limit == 0 else 'listpack')
                    result['trials'].append({'repeat': repeat, 'warmup': repeat < 0, 'indexed': indexed,
                        'hash_max_listpack_entries': limit, 'encoding': encoding,
                        'ack_seconds': (ack - start) / 1e9, 'ready_seconds': (ready - start) / 1e9,
                        'representative_hash_bytes': r.memory_usage(b.PREFIX + '1', samples=0), 'validated': True})
                    b.save(root / 'hash-encoding-probe.json', result)
    finally:
        assert config('SET', 'hash-max-listpack-entries', str(original)) == 'OK'
        result['original_parameter_restored'] = True
        b.save(root / 'hash-encoding-probe.json', result)
    result['complete'] = True
    b.save(root / 'hash-encoding-probe.json', result)
    for indexed in (False, True):
        for encoding in ('listpack', 'hashtable'):
            trials = [r for r in result['trials'] if r['repeat'] >= 0 and r['indexed'] == indexed and r['encoding'] == encoding]
            print(indexed, encoding, statistics.median(r['ready_seconds'] for r in trials), trials[0]['representative_hash_bytes'], flush=True)


if __name__ == '__main__':
    main()
