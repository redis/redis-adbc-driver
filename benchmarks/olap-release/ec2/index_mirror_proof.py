"""Read back integer-key TAG mirrors after an owned RAM benchmark completes.

Run in the Redis Software network namespace using the fixture's private root.
Only schema/count evidence is exported; index names, credentials and paths stay
private. This does not alter indexes or benchmark data.
"""
import argparse
import datetime as dt
import json
from pathlib import Path
import subprocess

PREFIX = '__adbc_ktag_'


def fields(reply):
    if isinstance(reply, dict):
        return reply
    if isinstance(reply, (list, tuple)) and len(reply) % 2 == 0:
        return dict(zip(reply[::2], reply[1::2]))
    raise ValueError('invalid index information')


def summarize(infos):
    records = []
    for ordinal, reply in enumerate(infos):
        info = fields(reply)
        if not isinstance(info.get('attributes'), list):
            raise ValueError('missing index attributes')
        mirrors = []
        numeric = 0
        for item in info['attributes']:
            attr = fields(item)
            name, identifier, kind = attr.get('attribute'), attr.get('identifier'), attr.get('type')
            if not all(isinstance(x, str) for x in (name, identifier, kind)):
                raise ValueError('invalid index attribute')
            numeric += kind.upper() == 'NUMERIC'
            if name.startswith(PREFIX):
                if kind.upper() != 'TAG' or name != PREFIX+identifier:
                    raise ValueError('invalid integer-key TAG mirror')
                mirrors.append(identifier)
        docs = int(info['num_docs'])
        if docs < 0:
            raise ValueError('negative indexed row count')
        records.append({'index_ordinal': ordinal, 'indexed_documents': docs,
                        'attribute_count': len(info['attributes']), 'numeric_attributes': numeric,
                        'integer_key_tag_mirror_columns': sorted(mirrors)})
    count = sum(len(r['integer_key_tag_mirror_columns']) for r in records)
    if not records or count == 0:
        raise ValueError('no integer-key TAG mirrors on the loaded fixture')
    return {'indexes_checked': len(records), 'indexes_with_integer_key_tag_mirrors': sum(bool(r['integer_key_tag_mirror_columns']) for r in records),
            'total_integer_key_tag_mirrors': count, 'indexes': records}


def collect(root):
    import redis
    cfg = json.loads((root/'config.json').read_text())
    suite = cfg['suite']
    proof = json.loads((root/'public-export'/suite/'redis-postflight.json').read_text())
    if not (proof['distribution']=='Redis Software' and proof['mode']=='RAM'
            and proof['status']=='active' and proof['qpf']=={'active':True,'scaling_factor':4}):
        raise ValueError('missing verified Software RAM 4x QPF postflight')
    repo = root/'source'
    connection = json.loads((root/'private/connection.json').read_text())
    with redis.Redis.from_url(connection['uri'], protocol=3, decode_responses=True,
                             ssl_ca_certs=str(repo/'go/build/test-tls/ca.pem')) as client:
        if client.execute_command('HELLO', 3)['proto'] != 3:
            raise ValueError('RESP3 negotiation failed')
        indexes = client.execute_command('FT._LIST')
        if not isinstance(indexes, (list, tuple, set)) or not all(isinstance(i,str) for i in indexes):
            raise ValueError('invalid index inventory')
        result = summarize([client.execute_command('FT.INFO', i) for i in sorted(indexes)])
    result.update(suite=suite, captured_utc=dt.datetime.now(dt.timezone.utc).isoformat(),
                  driver_source_commit=subprocess.check_output(['git','-c','safe.directory='+str(repo),'-C',str(repo),'rev-parse','HEAD'],text=True).strip(),
                  evidence='FT.INFO attribute/identifier/type readback; physical index names omitted',
                  limits='Schema availability proof; it does not assert that every query selected a mirrored key demand.')
    return result


if __name__ == '__main__':
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--root',type=Path,required=True)
    print(json.dumps(collect(p.parse_args().root),indent=2,allow_nan=False))
