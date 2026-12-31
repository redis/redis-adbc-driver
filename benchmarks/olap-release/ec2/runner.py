"""Provision, run, collect and terminate an owned three-host SF 0.1 comparison.

Controller: Python >=3.12 and boto3. Configuration and state MUST be outside the
repository. This program never changes IAM policies, VPCs or security groups.
"""
import argparse
import base64
import concurrent.futures
import datetime as dt
import hashlib
import io
import json
from pathlib import Path
import re
import secrets
import shlex
import tarfile
import time
import uuid

SUITES = ('ssb', 'tpch', 'tpcds')
HERE = Path(__file__).resolve().parent
HARNESS = HERE.parent
REPO = HERE.parents[2]


def write_private(path, value):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    path.write_text(json.dumps(value, indent=2, default=str) + '\n')
    path.chmod(0o600)


def arrow_worker_config(scan, suite):
    profile = scan.get('profile', 'comparison')
    if profile not in ('comparison', 'fastest', 'all-features'):
        raise ValueError('arrow_scan profile must be comparison, fastest, or all-features')
    worker = {'backend': scan.get('backend', 'native'),
              'aggregate_pushdown': scan.get('aggregate_pushdown', 'none'),
              'compute': scan.get('compute', False),
              'module_revision': scan.get('module_revision')}
    if profile == 'comparison':
        return worker
    if any(key in scan and scan[key] != value for key, value in
           {'backend': 'arrow', 'aggregate_pushdown': 'exact', 'compute': True}.items()):
        raise ValueError('SQL performance profiles require the Arrow backend, exact pushdown, and compute')
    experimental = '1' if profile == 'all-features' else '0'
    env = {
        'REDIS_ARROW_MANAGED_SEGMENTS': '1',
        'REDIS_ARROW_SEGMENT_STAR_JOIN': '1',
        'REDIS_ARROW_SEGMENT_CTE': '1',
        'REDIS_ARROW_SEGMENT_CTE_FUSION': '1',
        'REDIS_ARROW_SEGMENT_COHORT': '1',
        'REDIS_ARROW_SEGMENT_FIXED_AGGREGATE': '1',
        'REDIS_ARROW_PLAN_COST': '1',
        'REDIS_ARROW_SEGMENT_UNION_GROUPS': '1',
        'REDIS_ARROW_SEGMENT_TABLE_JOIN': '1',
        'REDIS_ARROW_STAR_RANGE_DEMAND': '1',
        'REDIS_ARROW_NULL_CANDIDATES': '1',
        'REDIS_ARROW_SHARD_CURSOR': experimental,
        'REDIS_ARROW_FILTER_PLAN_HANDLES': experimental,
    }
    projections = {
        'ssb': (
            'public.lineorder:lo_orderdate,lo_orderkey,lo_partkey,lo_suppkey,lo_custkey,'
            'lo_revenue,lo_supplycost,lo_quantity,lo_extendedprice,lo_discount;'
            'public.date_:d_datekey,d_year,d_weeknuminyear,d_yearmonthnum;'
            'public.part:p_partkey,p_category,p_brand1,p_mfgr;'
            'public.supplier:s_suppkey,s_region,s_nation,s_city;'
            'public.customer:c_custkey,c_region,c_nation,c_city'
        ),
        'tpch': (
            'public.lineitem:l_shipdate,l_orderkey,l_partkey,l_suppkey,l_extendedprice,'
            'l_discount,l_quantity,l_tax,l_commitdate,l_receiptdate,l_returnflag,l_linestatus,l_shipmode:text;'
            'public.orders:o_orderdate,o_orderkey,o_custkey,o_shippriority,o_totalprice,o_comment:text,o_orderpriority:text,o_orderstatus:text;'
            'public.customer:c_custkey,c_nationkey,c_mktsegment,c_name:text,c_acctbal,'
            'c_address:text,c_phone:text,c_comment:text;'
            'public.supplier:s_suppkey,s_nationkey,s_name:text;'
            'public.nation:n_nationkey,n_regionkey,n_name;'
            'public.region:r_regionkey,r_name;'
            'public.part:p_partkey,p_name:text,p_type;'
            'public.partsupp:ps_partkey,ps_suppkey,ps_supplycost'
        ),
        'tpcds': ';'.join((
            'public.store_sales:ss_sold_date_sk,ss_quantity,ss_item_sk,ss_list_price,'
            'ss_ext_discount_amt,ss_net_paid,ss_ext_sales_price,ss_sales_price,ss_customer_sk,ss_store_sk,'
            'ss_cdemo_sk,ss_promo_sk,ss_coupon_amt,ss_sold_time_sk,ss_hdemo_sk',
            'public.catalog_sales:cs_sold_date_sk,cs_quantity,cs_item_sk,cs_list_price,'
            'cs_ext_sales_price,cs_bill_customer_sk,cs_ship_addr_sk,cs_ship_date_sk,cs_order_number,'
            'cs_bill_cdemo_sk,cs_bill_hdemo_sk,cs_promo_sk',
            'public.catalog_returns:cr_order_number,cr_item_sk',
            'public.date_dim:d_date_sk,d_year,d_moy,d_qoy,d_date,d_month_seq,d_week_seq',
            'public.item:i_item_sk,i_category_id,i_category,i_manager_id,i_brand_id,i_brand:text,i_manufact_id,i_item_id:text',
            'public.customer_demographics:cd_demo_sk,cd_gender,cd_marital_status,cd_education_status',
            'public.promotion:p_promo_sk,p_channel_email,p_channel_event',
            'public.time_dim:t_time_sk,t_hour,t_minute',
            'public.household_demographics:hd_demo_sk,hd_dep_count,hd_buy_potential',
            'public.store:s_store_sk,s_store_name',
            'public.inventory:inv_quantity_on_hand,inv_item_sk,inv_date_sk,inv_warehouse_sk',
            'public.web_sales:ws_sold_date_sk,ws_quantity,ws_item_sk,ws_list_price,'
            'ws_ext_sales_price,ws_sales_price,ws_bill_customer_sk,ws_ship_customer_sk,ws_ship_date_sk,ws_order_number',
        )),
    }
    env['REDIS_ARROW_SEGMENT_PROJECTION'] = projections[suite]
    if suite == 'tpcds':
        env['REDIS_ARROW_NULL_INDEX_FIELDS'] = 'ss_store_sk,ws_ship_customer_sk,cs_ship_addr_sk'
    worker.update(backend='arrow', aggregate_pushdown='exact', compute=True,
                  profile=profile, optimization_env=env)
    return worker


def validate_config(cfg):
    required = ('region', 'ami_id', 'subnet_id', 'security_group_ids', 'tags',
                'policy_verified_utc', 'policy_reference',
                'driver_revision', 'redis_image', 'postgresql_image', 'clickhouse_image')
    for key in required:
        if not cfg.get(key):
            raise ValueError(f'missing private configuration: {key}')
    checked = dt.datetime.fromisoformat(cfg['policy_verified_utc'].replace('Z', '+00:00'))
    if checked.tzinfo is None:
        raise ValueError('policy verification timestamp must include its UTC offset')
    age = dt.datetime.now(dt.timezone.utc) - checked
    if not dt.timedelta() <= age <= dt.timedelta(days=1):
        raise ValueError('reverify current naming/tagging policy within 24 hours before provisioning')
    tags = cfg['tags']
    for key in ('Name', 'owner'):
        if not tags.get(key):
            raise ValueError(f'missing creation-time tag: {key}')
    if not re.fullmatch(r'[a-z0-9]+(?:_[a-z0-9]+)+', tags['owner']):
        raise ValueError('owner must use lowercase words separated by single underscores')
    teams = cfg.get('approved_team_values')
    if 'team' in tags or teams is not None:
        if (not isinstance(teams, list) or tags.get('team') not in teams
                or not re.fullmatch(r'[a-z0-9]+(?:_[a-z0-9]+)*', tags['team'])):
            raise ValueError('team must match the privately verified approved team list')
    arrow = cfg.get('arrow_scan')
    if arrow:
        arrow_worker_config(arrow, 'tpcds')
        if arrow.get('backend', 'native') not in ('native', 'arrow'):
            raise ValueError('arrow_scan backend must be native or arrow')
        if arrow.get('aggregate_pushdown', 'none') not in ('none', 'exact'):
            raise ValueError('arrow_scan aggregate_pushdown must be none or exact')
        if not isinstance(arrow.get('compute', False), bool):
            raise ValueError('arrow_scan compute must be boolean')
        if not Path(arrow['module_source']).is_dir():
            raise ValueError('Arrow scan mode requires a local module source directory')
        if arrow.get('driver_patch') and not Path(arrow['driver_patch']).is_file():
            raise ValueError('the optional Arrow driver patch must be a local file')
        if arrow.get('module_revision') and not re.fullmatch(r'[0-9a-f]{40}', arrow['module_revision']):
            raise ValueError('module_revision must be a full commit SHA')
    if not re.fullmatch(r'[0-9a-f]{40}', cfg['driver_revision']):
        raise ValueError('pin driver_revision to a full commit SHA')
    for key in ('redis_image', 'postgresql_image', 'clickhouse_image'):
        if not re.fullmatch(r'[a-zA-Z0-9./_:-]+@sha256:[0-9a-f]{64}', cfg[key]):
            raise ValueError(f'pin {key} by public image digest')
    if not isinstance(cfg['security_group_ids'], list) or not cfg['security_group_ids']:
        raise ValueError('supply existing restricted security groups with outbound SSM access')
    if not 1 <= cfg.get('shutdown_minutes', 360) <= 720:
        raise ValueError('shutdown_minutes must be between 1 and 720')


def clients(region):
    import boto3
    return boto3.client('ec2', region_name=region), boto3.client('ssm', region_name=region)


def command(ssm, host, text, private, timeout=600):
    if len(text.encode()) > 60000:
        raise ValueError('SSM command exceeds the supported payload size')
    cid = ssm.send_command(InstanceIds=[host['id']], DocumentName='AWS-RunShellScript',
                           Parameters={'commands': [text], 'executionTimeout': [str(timeout)]})['Command']['CommandId']
    for _ in range(timeout * 2):
        try:
            answer = ssm.get_command_invocation(CommandId=cid, InstanceId=host['id'])
        except ssm.exceptions.InvocationDoesNotExist:
            time.sleep(.5)
            continue
        if answer['Status'] in ('Pending', 'InProgress', 'Delayed'):
            time.sleep(.5)
            continue
        write_private(private / (host['suite'] + '-last-command.json'), answer)
        if answer['Status'] != 'Success':
            raise RuntimeError(f"{host['suite']} command failed; inspect private command receipt")
        return answer['StandardOutputContent']
    raise TimeoutError(f"{host['suite']} SSM command deadline")


def provision(cfg, state, path, ec2):
    validate_config(cfg)
    if path.exists():
        raise ValueError('refusing to overwrite an existing run state')
    state.update(config=cfg, token=str(uuid.uuid4()), hosts=[], started_utc=dt.datetime.now(dt.timezone.utc).isoformat())
    write_private(path, state)
    for suite in SUITES:
        tags = {**cfg['tags'], 'Name': cfg['tags']['Name'] + '-' + suite,
                'benchmark_run': state['token'], 'benchmark_suite': suite}
        spec = dict(ImageId=cfg['ami_id'], InstanceType=cfg.get('instance_type', 'm7g.2xlarge'),
                    MinCount=1, MaxCount=1, SubnetId=cfg['subnet_id'], SecurityGroupIds=cfg['security_group_ids'],
                    MetadataOptions={'HttpTokens': 'required', 'HttpEndpoint': 'enabled'},
                    InstanceInitiatedShutdownBehavior='terminate',
                    UserData='#!/bin/bash\nshutdown -h +' + str(cfg.get('shutdown_minutes', 360)) + '\n',
                    BlockDeviceMappings=[{'DeviceName': cfg.get('root_device', '/dev/sda1'),
                                          'Ebs': {'VolumeSize': 100, 'VolumeType': 'gp3', 'Encrypted': True,
                                                  'DeleteOnTermination': True}}],
                    TagSpecifications=[{'ResourceType': kind, 'Tags': [{'Key': k, 'Value': v} for k, v in tags.items()]}
                                       for kind in ('instance', 'volume', 'network-interface')])
        if cfg.get('ssm_instance_profile'):
            spec['IamInstanceProfile'] = {'Name': cfg['ssm_instance_profile']}
        reply = ec2.run_instances(**spec)['Instances'][0]
        state['hosts'].append({'suite': suite, 'id': reply['InstanceId']})
        write_private(path, state)
    print('Provisioned three owned benchmark hosts; private state saved.')


def verify_owned(ec2, state):
    ids = [h['id'] for h in state['hosts']]
    if not ids:
        return []
    instances = [i for r in ec2.describe_instances(InstanceIds=ids)['Reservations'] for i in r['Instances']]
    if len(instances) != len(ids):
        raise ValueError('owned instance inventory is incomplete')
    for instance in instances:
        tags = {t['Key']: t['Value'] for t in instance.get('Tags', [])}
        if tags.get('benchmark_run') != state['token']:
            raise ValueError('refusing an instance without this run ownership token')
    return instances


def bundle(config=None):
    buffer = io.BytesIO()
    files = ['run.py', 'isolation.py', 'ordering.py', 'supervise.py', 'comparison_adapters.py', 'diagnostics.py', 'flex_compaction.py']
    with tarfile.open(fileobj=buffer, mode='w:gz') as archive:
        for name in files:
            archive.add(HARNESS / name, arcname=name)
        for name in ('prepare.sh', 'export.py', 'Dockerfile.client', 'requirements.txt'):
            archive.add(HERE / name, arcname='ec2/' + name)
        if arrow := (config or {}).get('arrow_scan'):
            if arrow.get('driver_patch'):
                archive.add(arrow['driver_patch'], arcname='driver.patch')
            module = Path(arrow['module_source'])
            for name in ('Cargo.toml', 'Cargo.lock', 'Dockerfile', '.dockerignore', 'Makefile',
                         'src', 'tools/package_module.py'):
                archive.add(module / name, arcname='arrow-module/' + name)
            package_test = 'tools/test_package_module.py'
            if (module / package_test).is_file():
                archive.add(module / package_test, arcname='arrow-module/' + package_test)
    return base64.b64encode(buffer.getvalue()).decode()


def upload_bundle(ssm, host, private, root, payload):
    """Keep every SSM request bounded and verify the complete upload before use."""
    target = root + '/bootstrap.b64'
    command(ssm, host, f'install -d -m 700 {shlex.quote(root)}\n: > {shlex.quote(target)}\nchmod 600 {shlex.quote(target)}', private)
    for offset in range(0, len(payload), 40000):
        command(ssm, host, f'printf %s {shlex.quote(payload[offset:offset + 40000])} >> {shlex.quote(target)}', private)
    digest = hashlib.sha256(payload.encode()).hexdigest()
    code = f'''import base64,hashlib,io,pathlib,tarfile
p=pathlib.Path({target!r})
data=p.read_bytes()
assert len(data)=={len(payload)} and hashlib.sha256(data).hexdigest()=={digest!r}, 'bootstrap upload digest mismatch'
with tarfile.open(fileobj=io.BytesIO(base64.b64decode(data,validate=True)),mode='r:gz') as archive:
    archive.extractall({root!r},filter='data')
p.unlink()
'''
    command(ssm, host, "python3 - <<'PY'\n" + code + '\nPY', private)


def start(ec2, ssm, state, private, path):
    verify_owned(ec2, state)
    expected = {h['id'] for h in state['hosts']}
    for _ in range(120):
        online = {r['InstanceId'] for r in ssm.describe_instance_information(
            Filters=[{'Key': 'InstanceIds', 'Values': sorted(expected)}])['InstanceInformationList']
                  if r['PingStatus'] == 'Online'}
        if expected <= online:
            break
        time.sleep(5)
    else:
        raise TimeoutError('hosts did not register with SSM; verify the existing instance profile/default SSM management')
    payload = bundle(state['config'])

    def launch(host):
        if host.get('started'):
            raise ValueError('a host was already started; use a fresh run for another benchmark')
        prefix = 'sf01-' + state['token'][:8]
        root = '/opt/' + prefix
        cfg = {**state['config'], 'suite': host['suite'], 'prefix': prefix, 'root': root,
               'credentials': {name: secrets.token_urlsafe(32) for name in ('admin', 'redis', 'postgresql', 'clickhouse')}}
        if cfg.get('arrow_scan'):
            cfg['arrow_scan'] = arrow_worker_config(cfg['arrow_scan'], host['suite'])
        for key in ('policy_reference', 'approved_team_values', 'tags'):
            cfg.pop(key, None)
        encoded = base64.b64encode(json.dumps(cfg).encode()).decode()
        upload_bundle(ssm, host, private, root, payload)
        text = f"set -eu\necho {shlex.quote(encoded)} | base64 -d > {shlex.quote(root + '/config.json')}\nchmod 600 {shlex.quote(root + '/config.json')}\nsystemd-run --unit {prefix}-prepare --property StandardOutput=append:{root}/prepare.log --property StandardError=append:{root}/prepare.log /bin/bash {root}/ec2/prepare.sh {root}"
        command(ssm, host, text, private)
        return dict(started=True, root=root, prefix=prefix)

    with concurrent.futures.ThreadPoolExecutor(len(state['hosts'])) as pool:
        jobs = [(host, pool.submit(launch, host)) for host in state['hosts']]
        errors = []
        for host, job in jobs:
            try:
                host.update(job.result())
                write_private(path, state)
            except Exception as exc:
                errors.append(exc)
        if errors:
            raise errors[0]
    print('Started the three suite jobs. No dataset above SF 0.1 is generated or tested.')


def status(ssm, state, private):
    answers = []
    for host in state['hosts']:
        root, prefix = host['root'], host['prefix']
        code = """import json,pathlib,subprocess
root=pathlib.Path(ROOT)
def unit(s):
 p=subprocess.run(['systemctl','show',PREFIX+s,'-p','ActiveState','-p','Result'],capture_output=True,text=True)
 return dict(line.split('=',1) for line in p.stdout.splitlines() if '=' in line)
f=root/'results'/SUITE/'queries.jsonl'
rows=[json.loads(x) for x in f.read_text().splitlines()] if f.exists() else []
print(json.dumps({'suite':SUITE,'prepare':unit('-prepare'),'run':unit('-run'),'queries':len(rows),'nonpassing':sum(r.get(e+'_status')!='ok' for r in rows for e in ['duckdb','redis','postgresql','clickhouse'])}))
""".replace('ROOT', repr(root)).replace('PREFIX', repr(prefix)).replace('SUITE', repr(host['suite']))
        answer = json.loads(command(ssm, host, 'python3 - <<\'PY\'\n' + code + '\nPY', private))
        answers.append(answer)
    return answers


def collect(ssm, state, private, output):
    def one(host):
        root = host['root']
        text = f"set -eu\npid=$(docker inspect -f '{{{{.State.Pid}}}}' {shlex.quote(host['prefix'] + '-redis-software-1')})\nnsenter -t \"$pid\" -n {shlex.quote(root + '/venv/bin/python')} {shlex.quote(root + '/ec2/export.py')} {shlex.quote(root)}"
        meta = json.loads(command(ssm, host, text, private))
        pieces = []
        for offset in range(0, meta['encoded_bytes'], 18000):
            pieces.append(command(ssm, host, f'dd if={shlex.quote(root + "/public-export.b64")} bs=1 skip={offset} count=18000 status=none', private))
        data = ''.join(pieces).encode()
        if len(data) != meta['encoded_bytes'] or hashlib.sha256(data).hexdigest() != meta['encoded_sha256']:
            raise ValueError('SSM artifact transport digest mismatch')
        archive = base64.b64decode(data)
        (private / (host['suite'] + '-public.tar.gz')).write_bytes(archive)
        with tarfile.open(fileobj=io.BytesIO(archive), mode='r:gz') as tar:
            tar.extractall(output, filter='data')
        return host['suite']
    output.mkdir(parents=True, exist_ok=True)
    with concurrent.futures.ThreadPoolExecutor(3) as pool:
        for suite in pool.map(one, state['hosts']):
            print('Collected and verified:', suite)
    if not all((output / suite / 'queries.jsonl').exists() for suite in SUITES):
        print('Collected selected suite; full report waits for all three suites.')
        return
    import sys
    sys.path.insert(0, str(HARNESS))
    from comparison_report import report
    markdown, summary = report(output)
    (output / 'RESULTS.md').write_text(markdown + '\n')
    (output / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
    if not (output / 'README.md').exists():
        (output / 'README.md').write_text(
            '# SF 0.1 EC2 comparison artifacts\n\n'
            'See [every query and status](RESULTS.md) and [summary](summary.json).\n'
            'Review validation counts and failures before claiming completion.\n\n'
            'Each query uses one warm-up and three timed complete fetches; source preparation, '
            'loading and independent result validation stay outside timing. Validation compares '
            'full multisets with duplicates/NULLs preserved and numeric relative tolerance 1e-7, '
            'absolute 1e-6; output ordering/exact Arrow types are not asserted.\n\n'
            'Per-suite metadata/environment files record actual revisions, resource profiles, '
            'versions and Software settings. SQL/source manifests and result-file digests '
            'are retained. Native DuckDB is embedded; profiles are not equal-cost comparisons. '
            'These are informal query comparisons, not official TPC scores.\n')


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--private', type=Path, required=True, help='private state directory outside the repository')
    p.add_argument('--config', type=Path)
    p.add_argument('--output', type=Path)
    p.add_argument('--wait', action='store_true')
    p.add_argument('--suite', choices=SUITES, help='collect one completed suite without waiting for other hosts')
    p.add_argument('action', choices=['provision', 'start', 'status', 'collect', 'terminate', 'check-config'])
    args = p.parse_args()
    if args.suite and args.action != 'collect':
        p.error('--suite applies only to collect; fleet lifecycle actions retain all owned hosts')
    private = args.private.resolve()
    if private.is_relative_to(REPO):
        p.error('private state must be outside the repository')
    private.mkdir(parents=True, exist_ok=True, mode=0o700)
    private.chmod(0o700)
    path = private / 'state.json'
    state = json.loads(path.read_text()) if path.exists() else {}
    if args.action in ('provision', 'check-config'):
        if not args.config:
            p.error('--config is required')
        cfg = json.loads(args.config.read_text())
        validate_config(cfg)
        if args.action == 'check-config':
            print('Configuration shape and policy declaration checked; no AWS calls made.')
            return
    else:
        cfg = state['config']
    ec2, ssm = clients(cfg['region'])
    if args.action == 'provision':
        provision(cfg, state, path, ec2)
    elif args.action == 'start':
        start(ec2, ssm, state, private, path)
    elif args.action == 'status':
        while True:
            answers = status(ssm, state, private)
            print(json.dumps(answers), flush=True)
            if not args.wait or all(a['queries'] == {'ssb':13,'tpch':22,'tpcds':99}[a['suite']] for a in answers):
                return
            if any(a['prepare'].get('Result') not in (None, 'success') or a['run'].get('Result') not in (None, 'success') for a in answers):
                raise RuntimeError('a suite failed; inspect private host logs, collect available evidence, then terminate')
            time.sleep(15)
    elif args.action == 'collect':
        if not args.output:
            p.error('--output is required')
        verify_owned(ec2, state)
        selected = state if not args.suite else {**state, 'hosts': [h for h in state['hosts'] if h['suite'] == args.suite]}
        collect(ssm, selected, private, args.output)
    else:
        instances = verify_owned(ec2, state)
        ids = [i['InstanceId'] for i in instances if i['State']['Name'] != 'terminated']
        if ids:
            ec2.terminate_instances(InstanceIds=ids)
            ec2.get_waiter('instance_terminated').wait(InstanceIds=ids, WaiterConfig={'Delay':5,'MaxAttempts':120})
        state['termination_requested_utc'] = dt.datetime.now(dt.timezone.utc).isoformat()
        write_private(path, state)
        print('Verified owned run instances terminated; root volumes delete on termination.')


if __name__ == '__main__':
    main()
