"""Verify canonical go-redis in a native benchmark library; emit public-safe JSON."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess

MODULE = 'github.com/redis/go-redis/v9'
SETTINGS = {'GOOS', 'GOARCH', 'CGO_ENABLED', '-buildmode', 'vcs', 'vcs.revision', 'vcs.time', 'vcs.modified'}


def proof(repo, library, go, revision, version):
    def run(*args):
        return subprocess.check_output([str(x) for x in args], cwd=repo/'go', text=True)
    assert run('git', '-c', 'safe.directory='+str(repo), 'rev-parse', 'HEAD').strip() == revision
    mod = json.loads(run(go, 'mod', 'edit', '-json'))
    required = next(x for x in mod['Require'] if x['Path'] == MODULE)
    assert required['Version'] == version
    replacements = [x for x in mod.get('Replace') or [] if x['Old']['Path'] == MODULE]
    assert not replacements, 'canonical dependency must have no replacement'
    resolved = json.loads(run(go, 'list', '-m', '-json', MODULE))
    assert resolved['Path'] == MODULE and resolved['Version'] == version and not resolved.get('Replace')
    text = run(go, 'version', '-m', library)
    dep = None; replacement = None; take = False; settings = {}
    for line in text.splitlines()[1:]:
        parts = line.strip().split()
        if not parts:
            continue
        if parts[0] == 'dep':
            take = len(parts) > 2 and parts[1] == MODULE
            if take:
                dep = {'path': parts[1], 'version': parts[2], 'sum': parts[3] if len(parts) > 3 else ''}
        elif parts[0] == '=>' and take:
            replacement = parts[1:];take = False
        elif parts[0] == 'build' and len(parts) > 1:
            key, _, value = parts[1].partition('=')
            if key in SETTINGS:
                settings[key] = value
    assert dep and not replacement
    assert dep['version'] == version and dep['sum'] == resolved['Sum']
    assert settings.get('vcs.revision') == revision and settings.get('vcs.modified') == 'false'
    assert settings.get('GOOS') == 'linux' and settings.get('GOARCH') == 'arm64'
    assert settings.get('-buildmode') == 'c-shared' and settings.get('CGO_ENABLED') == '1'
    return {'driver_source_commit': revision,
            'native_library_sha256': hashlib.sha256(library.read_bytes()).hexdigest(),
            'go_version': text.splitlines()[0].split(': ', 1)[-1],
            'native_build_settings': settings,
            'go_mod_sha256': hashlib.sha256((repo/'go/go.mod').read_bytes()).hexdigest(),
            'go_mod_require': required, 'go_mod_replace': replacements,
            'native_go_redis_dependency': dep, 'native_go_redis_replacement': None,
            'go_module_sum': resolved['Sum'], 'go_mod_sum': resolved['GoModSum'],
            'resolved_reader_go_sha256': hashlib.sha256((Path(resolved['Dir'])/'internal/proto/reader.go').read_bytes()).hexdigest(),
            'dependency_status': 'Canonical accepted upstream merge; exact pseudo-version, no replacement'}


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--repo', type=Path, required=True)
    p.add_argument('--library', type=Path, required=True)
    p.add_argument('--go', default='go')
    p.add_argument('--revision', required=True)
    p.add_argument('--version', required=True)
    a = p.parse_args()
    print(json.dumps(proof(a.repo.resolve(), a.library.resolve(), a.go, a.revision, a.version), indent=2))
