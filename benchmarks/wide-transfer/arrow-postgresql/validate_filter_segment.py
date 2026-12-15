"""Untimed additive typed-filter/segment protocol checks on owned Software."""
import argparse
import json
from pathlib import Path
import struct
import uuid
import secrets
import time
import requests
import urllib3
urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)
from urllib.parse import quote

import pyarrow as pa
import redis


def packed(fields):
    return b''.join(struct.pack('!H', len(f)) + f for f in fields)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('root', type=Path)
    root = parser.parse_args().root
    cfg = json.loads((root / 'config.json').read_text())
    endpoint = 'rediss://default:' + quote(cfg['credentials']['redis'], safe='') + '@localhost:12000/0'
    client = redis.Redis.from_url(endpoint, protocol=3, ssl_ca_certs=str(root / 'source/go/build/test-tls/ca.pem'))
    prefix = uuid.uuid4().hex + '~filter:{meta}:snapshot:17:rows:' + uuid.uuid4().hex + ':'
    keys = [prefix + str(i + 1) for i in range(5)]
    segment = prefix + 'arrow-segment:0'
    checks = []
    def query(command, *args):
        return pa.ipc.open_stream(client.execute_command(command, *args)).read_all()
    def fails(command, *args):
        try:
            client.execute_command(command, *args)
        except redis.ResponseError:
            return
        raise AssertionError('expected native refusal: ' + command)
    try:
        # Binary exceptions include empty and actual NUL/0xff; n remains strict
        # or SQL NULL so existing filter semantics determine selection.
        for width in [12, 13, 24, 25, 105, 512]:
            fields = [b'__rowid', b'__adbc_snapshot_deleted', b'n', b'exception'] + [f'f{i}'.encode() for i in range(width - 4)]
            kinds = bytes([0, 0, 1, 1] + [0] * (width - 4))
            exceptions = [b'1.0', b'', bytes([0, 255]), b'9223372036854775808', b'+001']
            for i, key in enumerate(keys):
                client.delete(key)
                mapping = {b'__rowid': str(i + 1).encode(), b'__adbc_snapshot_deleted': b'1' if i == 4 else b'0', b'exception': exceptions[i]}
                if i != 1:
                    mapping[b'n'] = str(9007199254740993 + i).encode()
                mapping.update({f: b'value' for f in fields[4:]})
                client.hset(key, mapping=mapping)
            plans = [
                [{'fields': [2], 'op': 'not_null'}],
                [{'fields': [2], 'op': 'null'}],
                [{'fields': [2], 'op': 'range', 'min': 9007199254740995}],
                [{'fields': [2], 'op': 'member', 'keys': [[9007199254740993], [9007199254740996]]}],
            ]
            for plan in plans:
                raw = query('ARROW.HASHFILTER', packed(fields), json.dumps(plan), *keys)
                typed = query('ARROW.HASHFILTER.TYPED', packed(fields), kinds, json.dumps(plan), *keys)
                assert raw.column(0).to_pylist() == typed.column(0).to_pylist()
                at = 1
                for col, kind in enumerate(kinds):
                    fallback = typed.column(at).to_pylist()
                    if kind:
                        numeric = typed.column(at + 1).to_pylist()
                        # Strict parsing preserves exact values; only unparsed
                        # fallback bytes must retain their original spelling.
                        expected = raw.column(col + 1).to_pylist()
                        for original, b, n in zip(expected, fallback, numeric):
                            if n is not None:
                                assert b is None and int(original) == n
                            else:
                                assert b == original
                        at += 1
                    else:
                        assert fallback == raw.column(col + 1).to_pylist()
                    at += 1
            checks.append({'typed_filter_fields': width, 'plans': len(plans), 'exact_null_binary_legacy': True})
        # Reject invalid identity even if a predicate could have hidden it.
        client.hset(keys[0], b'__rowid', b'999')
        fails('ARROW.HASHFILTER.TYPED', packed(fields), kinds, json.dumps(plans[0]), keys[0])
        client.delete(keys[0]); client.set(keys[0], b'wrong')
        fails('ARROW.HASHFILTER.TYPED', packed(fields), kinds, json.dumps(plans[0]), keys[0])
        fails('ARROW.HASHFILTER.TYPED', packed(fields), kinds[1:], json.dumps(plans[0]), keys[1])
        checks.append({'identity_wrong_type_kinds_refused': True})
        schema = pa.schema([pa.field('n', pa.int64()), pa.field('label', pa.dictionary(pa.int32(), pa.string()))])
        source = pa.record_batch([pa.array([2**63 - 1, None, -(2**63)], pa.int64()), pa.array(['a', None, '\x00z']).dictionary_encode()], schema=schema)
        sink = pa.BufferOutputStream()
        with pa.ipc.new_stream(sink, schema) as writer:
            writer.write_batch(source)
        assert client.execute_command('ARROW.SEGMENT.PUT.V2', segment, sink.getvalue().to_pybytes()) == 3
        plan = {'fields': ['label', 'n'], 'offset': 1, 'rows': 2}
        result = query('ARROW.SEGMENT.PROJECT', segment, json.dumps(plan))
        expected = pa.Table.from_batches([source]).select(['label', 'n']).slice(1, 2)
        assert result.equals(expected)
        for bad in [dict(plan, offset=3), dict(plan, rows=4097), dict(plan, fields=['n', 'n']), dict(plan, fields=['missing']), dict(plan, unexpected=True)]:
            fails('ARROW.SEGMENT.PROJECT', segment, json.dumps(bad))
        checks.append({'segment_exact_int64_dictionary_nul_null_slice_order_bounds': True})
        wide_key, restored_key = segment + '-wide', segment + '-restored'
        try:
            for width in (105, 128):
                arrays = [pa.array([9007199254740993, None, -7], type=pa.int64()).cast(pa.timestamp(unit, tz=tz))
                          for unit, tz in ([('s', None), ('ms', 'UTC'), ('us', 'America/Los_Angeles'), ('ns', 'UTC')] * 32)[:width]]
                wide = pa.Table.from_arrays(arrays, names=[f'c{i}' for i in range(width)])
                sink = pa.BufferOutputStream()
                with pa.ipc.new_stream(sink, wide.schema) as writer: writer.write_table(wide)
                payload = sink.getvalue().to_pybytes()
                fails('ARROW.SEGMENT.PUT.V2', wide_key, payload)
                assert client.execute_command('ARROW.SEGMENT.PUT.V3', wide_key, payload) == 3
                wide_plan = {'fields': list(reversed(wide.column_names)), 'offset': 1, 'rows': 2}
                expected_wide = wide.select(wide_plan['fields']).slice(1, 2)
                assert query('ARROW.SEGMENT.PROJECT', wide_key, json.dumps(wide_plan)).equals(expected_wide)
                # Exercise the actual native RDB save/load callbacks, not just IPC export.
                dump = client.dump(wide_key)
                client.restore(restored_key, 0, dump)
                assert query('ARROW.SEGMENT.PROJECT', restored_key, json.dumps(wide_plan)).equals(expected_wide)
                client.delete(wide_key, restored_key)
                checks.append({'wide_segment_fields': width, 'timestamp_units_timezones_exact_null_slice_rdb_roundtrip': True})
            oversized = pa.Table.from_arrays([pa.array([1], pa.int64())] * 129, names=[f'c{i}' for i in range(129)])
            sink = pa.BufferOutputStream()
            with pa.ipc.new_stream(sink, oversized.schema) as writer: writer.write_table(oversized)
            fails('ARROW.SEGMENT.PUT.V3', wide_key, sink.getvalue().to_pybytes())
            checks.append({'v3_129_fields_refused': True})
        finally:
            client.delete(wide_key, restored_key)
        api = requests.Session()
        api.auth = ('admin@example.com', cfg['credentials']['admin'])
        api.verify = False  # disposable management plane; data TLS stays verified
        def call(method, path, value=None):
            for attempt in range(600):
                response = api.request(method, 'https://localhost:9443/v1/' + path, json=value, timeout=30)
                if response.status_code == 409 and attempt < 599:
                    time.sleep(.2)
                    continue
                response.raise_for_status()
                return response.json() if response.content else None
        def active():
            for _ in range(600):
                if call('GET', 'bdbs/1?fields=status')['status'] == 'active': return
                time.sleep(.2)
            raise TimeoutError('Software activation')
        state = call('GET', 'bdbs/1?fields=status,query_performance_factor,search,sched_policy,conns')
        assert state['query_performance_factor']['active'] and state['query_performance_factor']['scaling_factor'] == 4
        assert state['search']['search-workers'] == 6 and state['sched_policy'] == 'mnp' and state['conns'] == 32
        role = acl = user = limited = None
        name = 'typed-filter-' + uuid.uuid4().hex[:12]
        password = secrets.token_urlsafe(32)
        rules = '~' + keys[1] + ' +hello +ping +arrow.hashfilter.typed +arrow.segment.project'
        try:
            role = call('POST', 'roles', {'name': name, 'management': 'none'})['uid']
            acl = call('POST', 'redis_acls', {'name': name, 'acl': rules})['uid']
            permissions = call('GET', 'bdbs/1?fields=roles_permissions')['roles_permissions']
            call('PUT', 'bdbs/1', {'roles_permissions': permissions + [{'role_uid': role, 'redis_acl_uid': acl}]})
            active()
            user = call('POST', 'users', {'name': name, 'email': name + '@example.com', 'password': password, 'role_uids': [role]})['uid']
            uri = 'rediss://' + quote(name + '@example.com', safe='') + ':' + quote(password, safe='') + '@localhost:12000/0'
            limited = redis.Redis.from_url(uri, protocol=3, ssl_ca_certs=str(root / 'source/go/build/test-tls/ca.pem'))
            for _ in range(600):
                try:
                    limited.ping()
                    break
                except redis.AuthenticationError: time.sleep(.2)
            else: raise TimeoutError('ACL propagation')
            active()
            def denied(command, *args):
                try: limited.execute_command(command, *args)
                except redis.ResponseError as error:
                    assert 'permission' in str(error).lower() or 'NOPERM' in str(error)
                    return
                raise AssertionError('ACL bypass: ' + command)
            null_plan = json.dumps([{'fields': [2], 'op': 'null'}])
            denied('ARROW.HASHFILTER.TYPED', packed(fields), kinds, null_plan, keys[1])
            denied('ARROW.SEGMENT.PROJECT', segment, json.dumps(plan))
            call('PUT', 'redis_acls/' + str(acl), {'acl': rules + ' +hmget ~' + segment})
            active()
            for _ in range(600):
                try:
                    result = limited.execute_command('ARROW.HASHFILTER.TYPED', packed(fields), kinds, null_plan, keys[1])
                    assert pa.ipc.open_stream(result).read_all().num_rows == 1
                    result = limited.execute_command('ARROW.SEGMENT.PROJECT', segment, json.dumps(plan))
                    assert pa.ipc.open_stream(result).read_all().equals(expected)
                    break
                except redis.ResponseError as error:
                    assert 'permission' in str(error).lower() or 'NOPERM' in str(error)
                    time.sleep(.2)
            else: raise TimeoutError('Native grant propagation')
            checks.append({'typed_filter_native_hmget_acl_and_segment_key_acl_denial_grant': True})
        finally:
            if limited is not None: limited.close()
            if user is not None: call('DELETE', 'users/' + str(user))
            if role is not None:
                permissions = call('GET', 'bdbs/1?fields=roles_permissions')['roles_permissions']
                call('PUT', 'bdbs/1', {'roles_permissions': [p for p in permissions if p['role_uid'] != role]})
                active()
            if acl is not None: call('DELETE', 'redis_acls/' + str(acl))
            if role is not None: call('DELETE', 'roles/' + str(role))
            api.close()
    finally:
        client.delete(*keys, segment)
        client.close()
    result = {'status': 'passed', 'checks': checks, 'skips': [], 'temporary_keys_removed': True,
              'redis_software_4x_qpf_verified': True, 'temporary_acl_resources_removed': True}
    (root / 'work/filter-segment-validation.json').write_text(json.dumps(result, indent=2) + '\n')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
