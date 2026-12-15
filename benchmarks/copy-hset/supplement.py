"""Matched 128-row controls, including existing ARROW.INGEST HASH.

Run after benchmark.py completes, with the Arrow module registered. The native
benchmark source stays frozen; this follow-up never relabels its measurements.
"""
import argparse
import hashlib
import importlib.metadata
import json
from pathlib import Path
import random
import struct
import time

import benchmark as b


def ipc_chunk(rows):
    import pyarrow as pa
    fields = [[str(b.native(row[col])).encode() for row in rows] for col in range(len(b.NAMES))]
    record = pa.record_batch([pa.array(values, type=pa.binary()) for values in fields], names=b.NAMES)
    sink = pa.BufferOutputStream()
    with pa.ipc.new_stream(sink, record.schema) as writer:
        writer.write_batch(record)
    payload = sink.getvalue().to_pybytes()
    assert len(payload) <= 512 * 1024
    return payload



def packed_chunk(rows):
    payload = bytearray(b'\x01' + struct.pack('>H', len(b.NAMES)))
    for name in b.NAMES:
        value = name.encode()
        payload.extend(struct.pack('>H', len(value)))
        payload.extend(value)
    for row in rows:
        for value in row:
            raw = str(b.native(value)).encode()
            payload.extend(struct.pack('>I', len(raw)))
            payload.extend(raw)
    assert len(payload) <= 1 << 20
    return bytes(payload)




def resp_packet(arguments):
    encoded = [value if isinstance(value, bytes) else str(value).encode() for value in arguments]
    return b'*' + str(len(encoded)).encode() + b'\r\n' + b''.join(
        b'$' + str(len(value)).encode() + b'\r\n' + value + b'\r\n' for value in encoded)


def send_one(target, packet):
    conn = target.r.connection_pool.get_connection()
    try:
        conn.send_packed_command([packet], check_health=False)
        return conn.read_response()
    except BaseException:
        conn.disconnect()
        raise
    finally:
        target.r.connection_pool.release(conn)


def transaction_ingest(target, rows, batch_rows, encoding, prepared):
    for number, start in enumerate(range(0, len(rows), batch_rows)):
        chunk = rows[start:start + batch_rows]
        if encoding == 'typed':
            with target.r.pipeline(transaction=True) as pipe:
                for row in chunk:
                    pipe.hset(b.PREFIX + str(row[0]), mapping=b.mapping(row))
                assert pipe.execute() == [105] * len(chunk)
        else:
            conn = target.r.connection_pool.get_connection()
            try:
                conn.send_packed_command([b'*1\r\n$5\r\nMULTI\r\n', prepared[number],
                                          b'*1\r\n$4\r\nEXEC\r\n'], check_health=False)
                assert conn.read_response() == b'OK'
                for _ in chunk:
                    assert conn.read_response() == b'QUEUED'
                assert conn.read_response() == [105] * len(chunk)
            except BaseException:
                conn.disconnect()
                raise
            finally:
                target.r.connection_pool.release(conn)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--config', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    cfg = json.loads(args.config.read_text())
    rows = b.dataset(10000)
    engine = cfg['engine']
    target = b.RedisTarget(cfg) if engine == 'redis' else b.PostgreSQLTarget(cfg)
    batch_rows = 128
    native = {size: [b''.join(b.resp_command(row) for row in rows[start:start + size]) if engine == 'redis'
              else b.copy_text(rows[start:start + size]) for start in range(0, len(rows), size)]
              for size in ((128, 1000, 10000) if engine == 'redis' else (128,))}
    arrow = [ipc_chunk(rows[start:start + batch_rows]) for start in range(0, len(rows), batch_rows)] if engine == 'redis' else None
    result = {'engine': engine, 'fixture_sha256': b.digest_rows(rows), 'rows': len(rows), 'columns': len(b.NAMES),
              'source_sha256': hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
              'native_source_sha256': hashlib.sha256(Path(b.__file__).read_bytes()).hexdigest(),
              'pyarrow': importlib.metadata.version('pyarrow'), 'preflight': target.gate(), 'trials': []}
    packed = [packed_chunk(rows[start:start + batch_rows]) for start in range(0, len(rows), batch_rows)] if engine == 'redis' else None
    packets = {}
    if engine == 'redis':
        for method, payloads in (('arrow_ingest', arrow), ('packed_hinsert', packed)):
            packets[method] = []
            for number, start in enumerate(range(0, len(rows), 128)):
                keys = [b.PREFIX + str(row[0]) for row in rows[start:start + 128]]
                command_args = ['ARROW.INGEST', 'HASH', payloads[number], *keys] if method == 'arrow_ingest' else ['ARROW.HINSERT', payloads[number], *keys]
                packets[method].append(resp_packet(command_args))
    methods = ('native', 'transaction', 'arrow_ingest', 'packed_hinsert') if engine == 'redis' else ('native',)
    for repeat in range(-1, 7):
        cells = [(indexed, encoding, method, 128) for indexed in (False, True) for encoding in ('typed', 'preencoded') for method in methods]
        if engine == 'redis':
            cells += [(indexed, encoding, 'transaction', size) for indexed in (False, True) for encoding in ('typed', 'preencoded') for size in (1000, 10000)]
        random.Random(33429 + repeat).shuffle(cells)
        for indexed, encoding, method, batch_rows in cells:
            target.gate()
            target.setup(indexed)
            begin = time.perf_counter_ns()
            if method == 'native':
                target.ingest(rows, batch_rows, encoding, native[batch_rows])
            elif method == 'transaction':
                transaction_ingest(target, rows, batch_rows, encoding, native[batch_rows])
            else:
                for number, start in enumerate(range(0, len(rows), batch_rows)):
                    chunk = rows[start:start + batch_rows]
                    payload = ((ipc_chunk(chunk) if method == 'arrow_ingest' else packed_chunk(chunk)) if encoding == 'typed' else (arrow[number] if method == 'arrow_ingest' else packed[number]))
                    keys = [b.PREFIX + str(row[0]) for row in chunk]
                    if method == 'arrow_ingest':
                        reply = target.r.execute_command('ARROW.INGEST', 'HASH', payload, *keys) if encoding == 'typed' else send_one(target, packets[method][number])
                        assert reply == len(chunk)
                    else:
                        reply = target.r.execute_command('ARROW.HINSERT', payload, *keys) if encoding == 'typed' else send_one(target, packets[method][number])
                        assert reply[:3] == [len(chunk), b'ok', -1], repr(reply)
            ack = time.perf_counter_ns()
            target.ready(indexed, len(rows))
            ready = time.perf_counter_ns()
            target.validate(rows)
            target.gate()
            result['trials'].append({'repeat': repeat, 'warmup': repeat < 0, 'indexed': indexed,
                        'encoding': encoding, 'method': method, 'batch_rows': batch_rows,
                        'ack_seconds': (ack - begin) / 1e9, 'ready_seconds': (ready - begin) / 1e9,
                        'visibility_wait_seconds': (ready - ack) / 1e9, 'validated': True})
            b.save(args.output, result)
            print(json.dumps(result['trials'][-1]), flush=True)
    result['postflight'] = target.gate()
    result['complete'] = True
    b.save(args.output, result)


if __name__ == '__main__':
    main()
