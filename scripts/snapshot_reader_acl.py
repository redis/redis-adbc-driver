"""Use the driver's canonical reader policy for owned native fixtures.

Fixture controllers need Go for the configuration-only CLI, including installed-
wheel validation jobs. This helper does not rebuild the native driver.
No URI, credential or descriptor is passed to the configuration-only CLI.
"""
import functools
import json
from pathlib import Path
import re
import subprocess


@functools.lru_cache(maxsize=128)
def reader_policy(domain, live_tables=False):
    """Print the policy with `redis-adbc reader-acl`, so it is the CLI's exactly.

    live_tables adds `-live-tables`: reads of live HASH table definitions. The
    caller still grants the application's source pattern and +scan.
    """
    flags = ['-live-tables'] if live_tables else []
    result = subprocess.run(
        ['go', 'run', './cmd/redis-adbc', 'reader-acl', '-domain', domain, *flags],
        cwd=Path(__file__).resolve().parents[1] / 'go',
        capture_output=True, text=True, timeout=120)
    if result.returncode:
        raise RuntimeError('canonical snapshot reader policy generation failed')
    policy = json.loads(result.stdout)
    assert policy['format'] == 17
    assert re.fullmatch('[0-9a-f]{64}', policy['namespace'])
    return policy


def reader_rules(domain, prefixes=(), live_tables=False):
    policy = reader_policy(domain, live_tables)
    # Each ACL selector remains a single argument for protocol ACL SETUSER.
    rules = re.findall(r'\([^)]*\)|\S+', policy['acl'])
    for prefix in prefixes:
        assert re.fullmatch('[0-9a-f]{32}~', prefix)
        rules.append('%R~' + prefix + '*')
    return rules


def register_reader(control, domain):
    policy = reader_policy(domain)
    control.sadd(policy['registry'], policy['namespace'])


def unregister_reader(control, domain):
    policy = reader_policy(domain)
    control.srem(policy['registry'], policy['namespace'])


def access_prefix(physical):
    prefix = physical.split('~', 1)[0] + '~'
    assert re.fullmatch('[0-9a-f]{32}~', prefix)
    assert ':{meta}:snapshot:17:rows:' in physical
    return prefix
