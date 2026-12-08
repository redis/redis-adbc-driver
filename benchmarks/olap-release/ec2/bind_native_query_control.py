"""Bind exported native control records to the script actually executed on EC2.

Copy the standard query records without rewriting their bytes. Supply the
execution script and its SHA-256 from the execution/transfer receipt. A fresh
owned-host hash readback is recommended when collecting future runs.
This is offline evidence binding; it does not rerun any benchmark.
"""
import argparse
import hashlib
import json
from pathlib import Path
import re

if __package__:
    from .audit_native_query_control import audit
    from .native_query_control import ORDER
else:
    from audit_native_query_control import audit
    from native_query_control import ORDER


def bind(study, control, execution_script, executed_sha256):
    if not re.fullmatch(r'[a-z0-9][a-z0-9-]{0,39}', control):
        raise ValueError('invalid native control folder')
    if (not re.fullmatch(r'[0-9a-f]{64}', executed_sha256)
            or hashlib.sha256(execution_script.read_bytes()).hexdigest() != executed_sha256):
        raise ValueError('execution script differs from execution receipt')
    folder = study/control
    path = folder/'summary.json'
    original = path.read_bytes()
    data = json.loads(original)
    if data['method']['order'] != list(ORDER):
        raise ValueError('incomplete balanced control order')
    data['method']['raw_record_sha256'] = {
        name: hashlib.sha256((folder/'records'/name).read_bytes()).hexdigest()
        for ordinal, mode in enumerate(ORDER)
        for name in [str(ordinal)+'-'+mode+'.json']
    }
    data['method']['execution_script_sha256'] = executed_sha256
    try:
        path.write_text(json.dumps(data, indent=2, allow_nan=False)+'\n')
        receipt = audit(study, control)
    except BaseException:
        path.write_bytes(original)
        raise
    (folder/'audit.json').write_text(json.dumps(receipt, indent=2, allow_nan=False)+'\n')
    return receipt


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('study', type=Path)
    p.add_argument('--control', default='native-query-control')
    p.add_argument('--execution-script', type=Path, required=True)
    p.add_argument('--executed-script-sha256', required=True)
    a = p.parse_args()
    result = bind(a.study, a.control, a.execution_script, a.executed_script_sha256)
    print('Bound and audited native control outputs:', result['validated_executions'])
