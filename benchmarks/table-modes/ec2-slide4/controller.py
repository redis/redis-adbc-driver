"""One-host EC2 lifecycle for the four-mode slide 4 benchmark.

Keep configuration/state outside Git. Reverify current company policy and the
approved team list before provisioning; caller declarations are not verification.
Existing security groups/network/IAM resources are never deleted or modified.
"""
import argparse
import base64
import datetime as dt
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import re
import secrets
import shlex
import tarfile
import time
import uuid

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
spec = importlib.util.spec_from_file_location('olap_ec2_runner', HERE.parents[1] / 'olap-release/ec2/runner.py')
common = importlib.util.module_from_spec(spec)
spec.loader.exec_module(common)


def owned(ec2, state):
    rows = common.verify_owned(ec2, state)
    assert len(rows) == 1
    tags = {t['Key']: t['Value'] for t in rows[0]['Tags']}
    assert all(tags[k] == state['config']['tags'][k] for k in ['owner', 'team'])
    return rows[0]


def validate(cfg):
    for name in ['region', 'ami_id', 'subnet_id', 'security_group_ids', 'tags',
                 'driver_revision', 'redis_image', 'policy_reference', 'approved_team_values']:
        if not cfg.get(name):
            raise ValueError('Missing private configuration field: ' + name)
    checked = dt.datetime.fromisoformat(cfg['policy_verified_utc'].replace('Z', '+00:00'))
    assert checked.tzinfo and dt.timedelta() <= dt.datetime.now(dt.timezone.utc) - checked <= dt.timedelta(days=1)
    assert cfg['tags']['team'] in cfg['approved_team_values']
    assert cfg['tags']['Name']
    assert all(len(cfg['tags'][k]) <= 63 for k in ['owner', 'team'])
    assert isinstance(cfg['security_group_ids'], list)
    assert all(re.fullmatch('[a-z0-9]+(?:_[a-z0-9]+)*', cfg['tags'][k]) for k in ['owner', 'team'])
    assert re.fullmatch('[0-9a-f]{40}', cfg['driver_revision'])
    assert re.fullmatch(r'[a-zA-Z0-9./_:-]+@sha256:[0-9a-f]{64}', cfg['redis_image'])
    assert cfg.get('instance_type', 'm7g.2xlarge') == 'm7g.2xlarge'
    assert 1 <= cfg.get('shutdown_minutes', 180) <= 720


def provision(cfg, path, ec2):
    validate(cfg)
    if path.exists():
        raise ValueError('Use a fresh private state directory')
    state = {'config': cfg, 'token': str(uuid.uuid4()), 'hosts': [],
             'started_utc': dt.datetime.now(dt.timezone.utc).isoformat()}
    common.write_private(path, state)
    tags = {**cfg['tags'], 'Name': cfg['tags']['Name'] + '-slide4',
            'benchmark_run': state['token'], 'benchmark_suite': 'slide4'}
    args = dict(ImageId=cfg['ami_id'], InstanceType='m7g.2xlarge', MinCount=1, MaxCount=1,
        SubnetId=cfg['subnet_id'], SecurityGroupIds=cfg['security_group_ids'],
        MetadataOptions={'HttpTokens': 'required', 'HttpEndpoint': 'enabled'},
        InstanceInitiatedShutdownBehavior='terminate',
        UserData='#!/bin/bash\nshutdown -h +' + str(cfg.get('shutdown_minutes', 180)) + '\n',
        BlockDeviceMappings=[{'DeviceName': cfg.get('root_device', '/dev/sda1'),
            'Ebs': {'VolumeSize': 100, 'VolumeType': 'gp3', 'Encrypted': True, 'DeleteOnTermination': True}}],
        TagSpecifications=[{'ResourceType': kind, 'Tags': [{'Key': k, 'Value': v} for k, v in tags.items()]}
                           for kind in ['instance', 'volume']])
    if cfg.get('ssm_instance_profile'):
        args['IamInstanceProfile'] = {'Name': cfg['ssm_instance_profile']}
    row = ec2.run_instances(**args)['Instances'][0]
    state['hosts'] = [{'suite': 'slide4', 'id': row['InstanceId']}]
    common.write_private(path, state)
    ec2.get_waiter('instance_running').wait(InstanceIds=[row['InstanceId']],
                                          WaiterConfig={'Delay': 5, 'MaxAttempts': 60})
    row = owned(ec2, state)
    state['root_volumes'] = [b['Ebs']['VolumeId'] for b in row['BlockDeviceMappings']]
    assert len(state['root_volumes']) == 1
    for volume in ec2.describe_volumes(VolumeIds=state['root_volumes'])['Volumes']:
        actual = {t['Key']: t['Value'] for t in volume['Tags']}
        assert all(actual[k] == tags[k] for k in ['owner', 'team', 'benchmark_run'])
    common.write_private(path, state)
    print('Provisioned one ownership-tagged host and encrypted delete-on-termination root.')


def upload(ssm, host, private, paths):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode='w:gz') as archive:
        for source, destination in paths:
            archive.add(source, arcname=destination)
    common.upload_bundle(ssm, host, private, host['root'], base64.b64encode(buf.getvalue()).decode())
    common.command(ssm, host, 'chmod 755 ' + shlex.quote(host['root']), private)


def start(ssm, state, private, state_path, phase):
    host = state['hosts'][0]
    if phase == 'prepare':
        if host.get('started'):
            raise ValueError('Preparation already started; use a fresh owned host')
        for _ in range(120):
            rows = ssm.describe_instance_information(Filters=[{'Key': 'InstanceIds', 'Values': [host['id']]}])['InstanceInformationList']
            if rows and rows[0]['PingStatus'] == 'Online':
                break
            time.sleep(5)
        else:
            raise TimeoutError('Owned host did not register with SSM')
        prefix = 'slide4-' + state['token'][:8]
        host.update(prefix=prefix, root='/opt/' + prefix, started=True)
        cfg = {**state['config'], 'suite': 'slide4', 'prefix': prefix, 'root': host['root'],
               'driver_version': 'v0.1.0-dev.slide4-' + state['config']['driver_revision'][:8],
               'credentials': {k: secrets.token_urlsafe(32) for k in ['admin', 'redis']}}
        upload(ssm, host, private, [(HERE / n, 'ec2/' + n) for n in
                                   ['prepare.sh', 'requirements.txt', 'Dockerfile.client']])
        value = base64.b64encode(json.dumps(cfg).encode()).decode()
        common.command(ssm, host, 'printf %s ' + shlex.quote(value) + ' | base64 -d > ' +
                       shlex.quote(host['root'] + '/config.json') + '\nchmod 600 ' +
                       shlex.quote(host['root'] + '/config.json'), private)
    else:
        if host.get('run_started'):
            raise ValueError('Benchmark already started; existing evidence will not be overwritten')
        common.command(ssm, host, 'test -f ' + shlex.quote(host['root'] + '/fixture-ready'), private)
        upload(ssm, host, private, [(HERE.parent / n, 'harness/' + n) for n in
               ['slide4_live.py', 'run.py', 'scenarios.py']] + [(HERE / 'run.sh', 'ec2/run.sh')])
        host['run_started'] = True
    unit = host['prefix'] + '-' + phase
    script = 'prepare.sh' if phase == 'prepare' else 'run.sh'
    log = host['root'] + ('/prepare.log' if phase == 'prepare' else '/run.log')
    common.command(ssm, host, 'systemd-run --unit ' + shlex.quote(unit) +
        ' --property StandardOutput=append:' + log + ' --property StandardError=append:' + log +
        ' /bin/bash ' + shlex.quote(host['root'] + '/ec2/' + script) + ' ' + shlex.quote(host['root']), private)
    common.write_private(state_path, state)
    print('Started ' + phase + '; inspect status before the next lifecycle step.')


def status(ssm, host, private):
    code = '''import json,pathlib,subprocess
r=pathlib.Path(ROOT);p=r/'work/results.json';d=json.loads(p.read_text()) if p.exists() else {}
print(json.dumps({'fixture_ready':(r/'fixture-ready').exists(),'status':d.get('status'),'trials':{k:len(d.get(k,[])) for k in ['points','reads','writes']},'failures':d.get('failures',[]),'services':{phase:subprocess.check_output(['systemctl','show',PREFIX+'-'+phase,'--property=ActiveState,Result'],text=True).splitlines() for phase in ['prepare','run']}}))
'''.replace('ROOT', repr(host['root'])).replace('PREFIX', repr(host['prefix']))
    print(common.command(ssm, host, "python3 - <<'PY'\n" + code + '\nPY', private))


def collect(ssm, host, private, output):
    if output.exists():
        raise ValueError('Use a new output directory')
    dependency = HERE.parents[1] / 'olap-release/ec2/dependency_proof.py'
    upload(ssm, host, private, [(HERE / 'export.py', 'export_slide4.py'), (dependency, 'dependency_proof.py')])
    root = host['root']
    script = ('pid=$(docker inspect -f ' + shlex.quote('{{.State.Pid}}') + ' ' +
        shlex.quote(host['prefix'] + '-redis-software-1') + ')\nnsenter -t "$pid" -n ' +
        shlex.quote(root + '/venv/bin/python') + ' ' + shlex.quote(root + '/export_slide4.py') + ' ' + shlex.quote(root))
    meta = json.loads(common.command(ssm, host, script, private))
    encoded = ''.join(common.command(ssm, host, 'dd if=' + shlex.quote(root + '/public-export.b64') +
        ' bs=1 skip=' + str(i) + ' count=18000 status=none', private)
        for i in range(0, meta['encoded_bytes'], 18000)).encode()
    assert len(encoded) == meta['encoded_bytes'] and hashlib.sha256(encoded).hexdigest() == meta['encoded_sha256']
    output.mkdir(parents=True)
    with tarfile.open(fileobj=io.BytesIO(base64.b64decode(encoded, validate=True)), mode='r:gz') as archive:
        archive.extractall(output, filter='data')
    print('Collected sanitized evidence after fresh Software RAM/4x QPF and compiled dependency checks.')


def terminate(ec2, state, private):
    row = owned(ec2, state)
    ec2.terminate_instances(InstanceIds=[row['InstanceId']])
    ec2.get_waiter('instance_terminated').wait(InstanceIds=[row['InstanceId']],
                                             WaiterConfig={'Delay': 5, 'MaxAttempts': 60})
    remaining = 0
    for volume_id in state.get('root_volumes', []):
        try:
            volume = ec2.describe_volumes(VolumeIds=[volume_id])['Volumes'][0]
        except ec2.exceptions.ClientError as error:
            if error.response['Error']['Code'] != 'InvalidVolume.NotFound':
                raise
            continue
        tags = {t['Key']: t['Value'] for t in volume['Tags']}
        assert tags['benchmark_run'] == state['token']
        assert all(tags[k] == state['config']['tags'][k] for k in ['owner', 'team'])
        assert not volume['Attachments'] and volume['State'] in ['available', 'deleting']
        try:
            common.write_private(private / 'root-delete-response.json', ec2.delete_volume(VolumeId=volume_id))
            remaining += 1
        except ec2.exceptions.ClientError as error:
            if error.response['Error']['Code'] != 'InvalidVolume.NotFound':
                raise
    common.write_private(private / 'termination.json', {
        'verified_utc': dt.datetime.now(dt.timezone.utc).isoformat(), 'instance_verified_terminated': True,
        'roots_requiring_provider_deletion_recheck': remaining})
    print('Owned instance verified terminated. Recheck physical root-volume deletion; existing network/IAM resources preserved.')


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--private', type=Path, required=True)
    p.add_argument('--config', type=Path)
    p.add_argument('--output', type=Path)
    p.add_argument('action', choices=['provision', 'prepare', 'run', 'status', 'collect', 'terminate'])
    a = p.parse_args()
    private = a.private.resolve()
    if private.is_relative_to(REPO):
        p.error('Private configuration/state must remain outside the repository')
    private.mkdir(mode=0o700, parents=True, exist_ok=True)
    path = private / 'state.json'
    if a.action == 'provision':
        if not a.config:
            p.error('Provisioning requires --config')
        cfg = json.loads(a.config.read_text())
        e, _ = common.clients(cfg['region'])
        provision(cfg, path, e)
        return
    state = json.loads(path.read_text())
    e, m = common.clients(state['config']['region'])
    owned(e, state)
    if a.action in ['prepare', 'run']:
        start(m, state, private, path, a.action)
    elif a.action == 'status':
        status(m, state['hosts'][0], private)
    elif a.action == 'collect':
        if not a.output:
            p.error('Collection requires --output')
        collect(m, state['hosts'][0], private, a.output)
    else:
        terminate(e, state, private)


if __name__ == '__main__':
    main()
