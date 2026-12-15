"""Separate syscall-count diagnostic, run only on the owned Linux host as root."""
import argparse
import json
from pathlib import Path
import re
import signal
import subprocess
import time

import benchmark as b
import supplement as s


def primary_pid(root, uid):
    container = (root / 'container-id-private').read_text().strip()
    output = subprocess.check_output(['docker', 'exec', container, '/opt/redislabs/bin/shard-cli',
                                      '--master', 'bdb:' + str(uid), '--', 'INFO', 'server'], text=True)
    pid = int(re.search(r'process_id:(\d+)', output).group(1))
    output = subprocess.check_output(['docker', 'top', container, '-eo', 'pid,args'], text=True)
    for line in output.splitlines()[1:]:
        host_pid = int(line.split()[0])
        status = Path('/proc', str(host_pid), 'status').read_text()
        match = re.search(r'^NSpid:\s+([\d\s]+)$', status, re.M)
        if match and int(match.group(1).split()[-1]) == pid:
            return host_pid
    raise RuntimeError('Could not identify the owned primary process')


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', type=Path, required=True)
    args = parser.parse_args()
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    import redis
    r = redis.Redis(host='localhost', port=6379, username='default', password=cfg['password'],
                    ssl=True, ssl_ca_certs=cfg['ca'], ssl_check_hostname=True, protocol=3)
    r.flushdb()
    target = b.RedisTarget(cfg)
    pid = primary_pid(root, cfg['database_uid'])
    rows = b.dataset(10000)
    result = {'scope': 'Separate strace diagnostic; syscall tracing changes elapsed times; no performance medians taken from this run',
              'fixture_sha256': b.digest_rows(rows), 'preflight': target.gate(), 'cases': []}
    for method, batch_rows in (('native', 1000), ('transaction', 1000), ('transaction', 10000), ('packed_hinsert', 128)):
        target.setup(False)
        native = [b''.join(b.resp_command(row) for row in rows[start:start + batch_rows])
                  for start in range(0, len(rows), batch_rows)]
        packets = [s.resp_packet(['ARROW.HINSERT', s.packed_chunk(rows[start:start + batch_rows]),
                                 *[b.PREFIX + str(row[0]) for row in rows[start:start + batch_rows]]])
                   for start in range(0, len(rows), batch_rows)] if method == 'packed_hinsert' else None
        name = f'{method}-{batch_rows}'
        trace = root / ('strace-' + name + '-private.txt')
        with (root / ('strace-' + name + '-stderr-private.txt')).open('w') as error:
            process = subprocess.Popen(['strace', '-f', '-c', '-e', 'trace=fsync,fdatasync',
                                         '-o', str(trace), '-p', str(pid)], stderr=error)
            for _ in range(100):
                status = Path('/proc', str(pid), 'status').read_text()
                if int(re.search(r'^TracerPid:\s+(\d+)', status, re.M).group(1)):
                    break
                if process.poll() is not None:
                    raise RuntimeError('Could not attach syscall observer; inspect private trace error')
                time.sleep(.02)
            else:
                raise RuntimeError('Syscall observer attachment deadline')
            try:
                if method == 'native':
                    target.ingest(rows, batch_rows, 'preencoded', native)
                elif method == 'transaction':
                    s.transaction_ingest(target, rows, batch_rows, 'preencoded', native)
                else:
                    for number, packet in enumerate(packets):
                        reply = s.send_one(target, packet)
                        assert reply[:3] == [min(batch_rows, len(rows) - number * batch_rows), b'ok', -1]
            finally:
                process.send_signal(signal.SIGINT)
                process.wait(timeout=20)
        counts = {'fsync': 0, 'fdatasync': 0}
        for line in trace.read_text().splitlines():
            fields = line.split()
            if fields and fields[-1] in counts:
                counts[fields[-1]] = int(fields[3])
        assert sum(counts.values()) > 0, 'No sync observed; do not infer a batching result'
        target.validate(rows)
        result['cases'].append({'method': method, 'batch_rows': batch_rows, 'rows': len(rows),
                                'sync_syscalls': counts, 'validated': True})
        b.save(root / 'redis-diagnostic.json', result)
        print(json.dumps(result['cases'][-1]), flush=True)
    result['complete'] = True
    b.save(root / 'redis-diagnostic.json', result)


if __name__ == '__main__':
    main()
