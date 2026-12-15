"""Untimed wide HASH protocol and native-command ACL checks on owned Software."""
import argparse
import json
import os
from pathlib import Path
import secrets
import struct
import time
from urllib.parse import quote
import uuid

import pyarrow as pa
import redis
import requests
import urllib3

urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)


class TypedRedis(redis.Redis):
    def execute_command(self, *args, **kwargs):
        if args and str(args[0]).upper() == 'ARROW.HMGET':
            packed = args[1]
            count = offset = 0
            while offset < len(packed):
                size = struct.unpack_from('!H', packed, offset)[0]
                offset += 2 + size
                count += 1
            args = ('ARROW.HMGET.TYPED', packed, bytes(count), *args[2:])
        return super().execute_command(*args, **kwargs)


redis.Redis = TypedRedis


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('root', type=Path)
    args = parser.parse_args()
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    if (root / 'work/results.json').exists():
        assert json.loads((root / 'work/results.json').read_text())['status'] == 'complete'
    endpoint = 'rediss://default:' + quote(cfg['credentials']['redis'], safe='') + '@localhost:12000/0'
    ca = str(root / 'source/go/build/test-tls/ca.pem')
    admin = redis.Redis.from_url(endpoint, protocol=3, ssl_ca_certs=ca)
    api = requests.Session()
    api.auth = ('admin@example.com', cfg['credentials']['admin'])
    api.verify = False  # local disposable management API, separate from data TLS

    def call(method, path, value=None):
        deadline = time.monotonic() + 120
        while True:
            r = api.request(method, 'https://localhost:9443/v1/' + path, json=value, timeout=30)
            if method == 'PUT' and path.startswith('bdbs/') and r.status_code == 409 and time.monotonic() < deadline:
                time.sleep(.2)
                continue
            r.raise_for_status()
            return r.json() if r.content else None

    def active():
        for _ in range(600):
            if call('GET', 'bdbs/1?fields=status')['status'] == 'active':
                return
            time.sleep(.2)
        raise TimeoutError('Software activation')

    state = call('GET', 'bdbs/1?fields=status,query_performance_factor,search,sched_policy,conns')
    assert state['query_performance_factor']['active'] and state['query_performance_factor']['scaling_factor'] == 4
    assert state['search']['search-workers'] == 6 and state['sched_policy'] == 'mnp' and state['conns'] == 32
    prefix = uuid.uuid4().hex + '~wideprobe:{meta}:snapshot:17:rows:' + uuid.uuid4().hex + ':'
    keys = [prefix + str(n) for n in range(1, 5)]
    assert not any(admin.exists(k) for k in keys)
    checks = []
    role = acl = user = None
    try:
        for width in [12, 13, 24, 25, 105, 512]:
            fields = ['__rowid'] + [f'f{i}' for i in range(width - 1)]
            packed = b''.join(struct.pack('!H', len(f.encode())) + f.encode() for f in fields)
            expected = []
            for row in range(2):
                values = [str(row + 1).encode()] + [bytes([0, 255, 13, 10]) if i % 4 == 0 else b'' if i % 4 == 1 else None if i % 4 == 2 else str(9007199254740993 + i + row).encode() for i in range(width - 1)]
                admin.delete(keys[row])
                admin.hset(keys[row], mapping={f: v for f, v in zip(fields, values) if v is not None})
                expected.append(values)
            payload = admin.execute_command('ARROW.HMGET', packed, *keys[:3])
            table = pa.ipc.open_stream(payload).read_all()
            assert table.shape == (3, width + 1)
            assert table.column(0).to_pylist() == [k.encode() for k in keys[:3]]
            for col in range(width):
                assert table.column(col + 1).to_pylist() == [expected[0][col], expected[1][col], None]
            checks.append({'fields': width, 'rows': 3, 'binary_empty_null_exact_integer_missing': True})
        # A large unselected value forces hashtable encoding; selected bytes
        # and absent fields must retain the same wide result.
        admin.hset(keys[0], 'unselected', b'x' * 65)
        table = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET', packed, keys[0])).read_all()
        for col in range(width):
            assert table.column(col + 1).to_pylist() == [expected[0][col]]
        checks.append({'wide_hashtable_and_unselected_field': True, 'fields': width})
        duplicate_fields = ['__rowid'] + ['f0'] * 13
        duplicate_packed = b''.join(struct.pack('!H', len(f)) + f.encode() for f in duplicate_fields)
        admin.delete(keys[0])
        admin.hset(keys[0], mapping={'__rowid': b'1', 'f0': bytes([0, 255])})
        table = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET', duplicate_packed, keys[0])).read_all()
        assert [table.column(i).to_pylist() for i in range(2, 15)] == [[bytes([0, 255])]] * 13
        checks.append({'duplicate_requested_fields': True})
        long_name = 'long_' + 'x' * 1100
        nul_name = 'field' + chr(0) + 'name'
        custom_fields = ['__rowid', long_name, nul_name] + [f'absent{i}' for i in range(11)]
        custom_packed = b''.join(struct.pack('!H', len(f)) + f.encode() for f in custom_fields)
        admin.hset(keys[0], mapping={long_name: bytes([0, 255, 10]), nul_name: bytes([1, 0, 2])})
        table = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET', custom_packed, keys[0])).read_all()
        assert table.column(2).to_pylist() == [bytes([0, 255, 10])]
        assert table.column(3).to_pylist() == [bytes([1, 0, 2])]
        assert all(table.column(i).null_count == 1 for i in range(4, 15))
        admin.hset(keys[0], mapping={f'unselected{i}': b'x' for i in range(700)})
        table = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET', custom_packed, keys[0])).read_all()
        assert table.column(2).to_pylist() == [bytes([0, 255, 10])]
        checks.append({'long_field_and_sparse_hash_fallback': True})
        ttl_fields = ['__rowid'] + [f'f{i}' for i in range(13)]
        ttl_packed = b''.join(struct.pack('!H', len(f)) + f.encode() for f in ttl_fields)
        admin.delete(keys[0])
        admin.hset(keys[0], mapping={f: b'1' for f in ttl_fields})
        assert admin.execute_command('HPEXPIRE', keys[0], 60000, 'FIELDS', 1, 'f0') == [1]
        table = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET', ttl_packed, keys[0])).read_all()
        assert table.column(2).to_pylist() == [b'1']
        assert admin.execute_command('HPEXPIRE', keys[0], 1, 'FIELDS', 1, 'f0') == [1]
        time.sleep(.02)
        table = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET', ttl_packed, keys[0])).read_all()
        assert table.column(2).to_pylist() == [None]
        checks.append({'hash_field_expiration_fallback': True})
        admin.set(keys[3], b'wrong-type')
        try:
            admin.execute_command('ARROW.HMGET', packed, keys[3])
            raise AssertionError('Wrong-type HASH accepted')
        except redis.ResponseError as error:
            assert 'WRONGTYPE' in str(error), str(error)
        checks.append({'wrong_type_retains_native_error': True})
        one = struct.pack('!H', 7) + b'__rowid'
        batch = pa.ipc.open_stream(admin.execute_command('ARROW.HMGET.TYPED', one, bytes(1), *([keys[0]] * 1024))).read_all()
        assert batch.num_rows == 1024
        try:
            admin.execute_command('ARROW.HMGET.TYPED', one, bytes(1), *([keys[0]] * 1025))
            raise AssertionError('Oversized typed row request accepted')
        except redis.ResponseError as error:
            assert 'request budget' in str(error)
        checks.append({'typed_1024_row_limit_and_1025_refusal': True})

        # A module-command grant alone must never authorize native HASH access.
        name = 'wide-read-' + uuid.uuid4().hex[:12]
        password = secrets.token_urlsafe(32)
        role = call('POST', 'roles', {'name': name, 'management': 'none'})['uid']
        rules = '~' + prefix + '* +hello +ping +arrow.hmget.typed'
        acl = call('POST', 'redis_acls', {'name': name, 'acl': rules})['uid']
        permissions = call('GET', 'bdbs/1?fields=roles_permissions')['roles_permissions']
        call('PUT', 'bdbs/1', {'roles_permissions': permissions + [{'role_uid': role, 'redis_acl_uid': acl}]})
        active()
        user = call('POST', 'users', {'name': name, 'email': name + '@example.com', 'password': password, 'role_uids': [role]})['uid']
        limited_uri = 'rediss://' + quote(name + '@example.com', safe='') + ':' + quote(password, safe='') + '@localhost:12000/0'
        limited = redis.Redis.from_url(limited_uri, protocol=3, ssl_ca_certs=ca)
        for _ in range(600):
            try:
                limited.ping()
                break
            except redis.AuthenticationError:
                time.sleep(.2)
        else:
            raise TimeoutError('ACL user propagation')
        try:
            limited.execute_command('ARROW.HMGET', packed, keys[0])
            raise AssertionError('Module command bypassed native HMGET permission')
        except redis.ResponseError as error:
            assert 'permission' in str(error).lower() or 'NOPERM' in str(error), str(error)
        checks.append({'native_hmget_permission_denial': True, 'fields': 512})
        call('PUT', 'redis_acls/' + str(acl), {'acl': rules + ' +hmget'})
        for _ in range(600):
            try:
                authorized = limited.execute_command('ARROW.HMGET', packed, keys[0])
                break
            except redis.ResponseError as error:
                assert 'permission' in str(error).lower() or 'NOPERM' in str(error)
                time.sleep(.2)
        else:
            raise TimeoutError('Native HASH grant propagation')
        assert pa.ipc.open_stream(authorized).read_all().num_columns == 513
        checks.append({'native_hmget_grant_allows_wide_read': True, 'fields': 512})
        limited.close()
    finally:
        if user is not None:
            call('DELETE', 'users/' + str(user))
        if role is not None:
            permissions = call('GET', 'bdbs/1?fields=roles_permissions')['roles_permissions']
            call('PUT', 'bdbs/1', {'roles_permissions': [p for p in permissions if p['role_uid'] != role]})
            active()
        if acl is not None:
            call('DELETE', 'redis_acls/' + str(acl))
        if role is not None:
            call('DELETE', 'roles/' + str(role))
        admin.delete(*keys)
        admin.close()
    result = {'status': 'passed', 'redis_software_4x_qpf_verified': True, 'checks': checks, 'temporary_acl_resources_removed': True, 'skips': []}
    (root / 'work/typed-module-validation.json').write_text(json.dumps(result, indent=2) + '\n')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
