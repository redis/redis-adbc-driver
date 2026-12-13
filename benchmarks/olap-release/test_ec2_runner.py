"""Cloud safety boundaries; no AWS calls or real infrastructure identifiers."""
import datetime as dt
import ast
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import tarfile

from ec2.runner import arrow_worker_config, bundle, collect, provision, upload_bundle, validate_config, verify_owned
from ec2.repeat import launch
from ec2.profile_report import collect_script


def config():
    return {'region':'example','ami_id':'example-image','subnet_id':'example-subnet',
            'security_group_ids':['example-group'],'tags':{'Name':'example-owner-benchmark','owner':'example_owner','team':'example_team'},
            'policy_verified_utc':dt.datetime.now(dt.timezone.utc).isoformat(),'policy_reference':'private-test-reference',
            'approved_team_values':['example_team'],'driver_revision':'a'*40,
            **{k:'example/image@sha256:'+'b'*64 for k in ('redis_image','postgresql_image','clickhouse_image')}}


class EC2RunnerTests(unittest.TestCase):
    def test_arrow_performance_profiles_set_compute_and_suite_specific_ingest(self):
        all_features = arrow_worker_config({'profile': 'all-features'}, 'tpcds')
        fastest = arrow_worker_config({'profile': 'fastest'}, 'tpcds')
        self.assertEqual(all_features['backend'], 'arrow')
        self.assertEqual(all_features['aggregate_pushdown'], 'exact')
        self.assertIs(all_features['compute'], True)
        full_env, fast_env = all_features['optimization_env'], fastest['optimization_env']
        differences = {key for key in full_env if full_env[key] != fast_env[key]}
        self.assertEqual(differences, {'REDIS_ARROW_SHARD_CURSOR', 'REDIS_ARROW_FILTER_PLAN_HANDLES'})
        self.assertTrue(all(full_env[key] == '1' and fast_env[key] == '0' for key in differences))
        self.assertIn('public.store_sales:', full_env['REDIS_ARROW_SEGMENT_PROJECTION'])
        for required in ('ss_cdemo_sk', 'ss_promo_sk', 'ss_coupon_amt', 'ss_sold_time_sk', 'ss_hdemo_sk', 'i_item_id:text', 'public.customer_demographics:cd_demo_sk', 'public.promotion:p_promo_sk', 'public.time_dim:t_time_sk,t_hour,t_minute', 'public.household_demographics:hd_demo_sk,hd_dep_count', 'public.store:s_store_sk,s_store_name'):
            self.assertIn(required, full_env['REDIS_ARROW_SEGMENT_PROJECTION'])
        self.assertIn('ss_store_sk', full_env['REDIS_ARROW_NULL_INDEX_FIELDS'])
        for suite, table in (('ssb', 'lineorder'), ('tpch', 'lineitem')):
            env = arrow_worker_config({'profile': 'all-features'}, suite)['optimization_env']
            self.assertTrue(env['REDIS_ARROW_SEGMENT_PROJECTION'].startswith('public.' + table + ':'))
        self.assertNotIn('optimization_env', arrow_worker_config({'compute': True}, 'tpcds'))
        with self.assertRaises(ValueError):
            arrow_worker_config({'profile': 'fastest', 'compute': False}, 'tpcds')

    def test_bundle_includes_packaging_tests_when_the_module_provides_them(self):
        with tempfile.TemporaryDirectory() as tmp:
            module = Path(tmp)
            (module / 'src').mkdir()
            (module / 'tools').mkdir()
            for name in ('Cargo.toml', 'Cargo.lock', 'Dockerfile', '.dockerignore',
                         'Makefile', 'tools/package_module.py'):
                (module / name).touch()
            config = {'arrow_scan': {'module_source': str(module)}}
            test_path = 'tools/test_package_module.py'
            for provides_test in (False, True):
                with self.subTest(provides_test=provides_test):
                    if provides_test:
                        (module / test_path).write_bytes(b'packaging test source')
                    payload = io.BytesIO(base64.b64decode(bundle(config)))
                    with tarfile.open(fileobj=payload, mode='r:gz') as archive:
                        archived_test = 'arrow-module/' + test_path
                        self.assertIn('arrow-module/tools/package_module.py', archive.getnames())
                        self.assertEqual(archived_test in archive.getnames(), provides_test)
                        if provides_test:
                            self.assertEqual(archive.extractfile(archived_test).read(),
                                             b'packaging test source')

    def test_large_bootstrap_upload_is_bounded_and_rejects_corruption(self):
        buffer = io.BytesIO()
        data = os.urandom(90000)
        with tarfile.open(fileobj=buffer, mode='w:gz') as archive:
            entry = tarfile.TarInfo('payload.bin');entry.size = len(data)
            archive.addfile(entry, io.BytesIO(data))
        payload = base64.b64encode(buffer.getvalue()).decode()
        self.assertGreater(len(payload), 60000)
        for corrupt in (False, True):
            with self.subTest(corrupt=corrupt), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)/'uploaded'
                calls = []
                def execute(_ssm, _host, script, _private):
                    self.assertLessEqual(len(script.encode()), 60000)
                    calls.append(script)
                    if corrupt and script.startswith('python3 '):
                        p = root/'bootstrap.b64'
                        p.write_bytes(p.read_bytes()+b'x')
                    return subprocess.check_output(['bash', '-e', '-c', script], text=True, stderr=subprocess.PIPE)
                with patch('ec2.runner.command', side_effect=execute):
                    if corrupt:
                        with self.assertRaises(subprocess.CalledProcessError):
                            upload_bundle(None, {}, Path(tmp), str(root), payload)
                        self.assertFalse((root/'payload.bin').exists())
                    else:
                        upload_bundle(None, {}, Path(tmp), str(root), payload)
                        self.assertEqual((root/'payload.bin').read_bytes(), data)
                        self.assertFalse((root/'bootstrap.b64').exists())
                self.assertGreater(len(calls), 3)

    def test_profile_control_script_keeps_query_mode_and_source_explicit(self):
        script = launch({'root':'/example/private','prefix':'example'}, 'profile',
                        'q76-batched', None, '', '76', 'true', 3)
        code = script.split("\n", 1)[1].rsplit('\nPY', 1)[0]
        ast.parse(code)
        self.assertIn("query='76';batch_reads='true';repeats=3", code)
        self.assertIn("'REDIS_OLAP_HASH_BATCH_READS'", code)
        self.assertIn("'-test.count='+str(repeats)", code)
        self.assertIn("'ping_probe_interval_ms':10", code)
        self.assertIn("'execution-private.json'", code)

    def test_profile_collection_refuses_busy_or_incomplete_output_and_keeps_raw_data_private(self):
        script = collect_script({'root':'/example/private', 'prefix':'example'}, 'q1-legacy')
        code = script.split("\n", 1)[1].rsplit('\nPY', 1)[0]
        ast.parse(code)
        self.assertIn("'profile still active'", code)
        self.assertIn("'missing profile repetitions'", code)
        self.assertIn("'top_reports'", code)
        self.assertNotIn('execution-private.json', code)
        self.assertNotIn('read_bytes()', code.split('records=[]')[0])

    def test_partial_collection_does_not_claim_a_complete_report(self):
        buffer=io.BytesIO()
        with tarfile.open(fileobj=buffer,mode='w:gz') as archive:
            data=b'{}\n';info=tarfile.TarInfo('ssb/queries.jsonl');info.size=len(data)
            archive.addfile(info,io.BytesIO(data))
        encoded=base64.b64encode(buffer.getvalue()).decode()
        metadata={'encoded_bytes':len(encoded),'encoded_sha256':hashlib.sha256(encoded.encode()).hexdigest()}
        def reply(_ssm,_host,text,_private):
            return encoded if text.startswith('dd if=') else json.dumps(metadata)
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp);private=root/'private';private.mkdir();output=root/'output'
            state={'hosts':[{'suite':'ssb','root':'/example','prefix':'example'}]}
            with patch('ec2.runner.command',side_effect=reply):
                collect(object(),state,private,output)
            self.assertTrue((output/'ssb/queries.jsonl').exists())
            self.assertFalse((output/'RESULTS.md').exists())
            self.assertFalse((output/'summary.json').exists())
            metadata['encoded_sha256']='0'*64
            with patch('ec2.runner.command',side_effect=reply):
                with self.assertRaisesRegex(ValueError,'digest mismatch'):
                    collect(object(),state,private,root/'invalid')
            self.assertFalse((root/'invalid/ssb/queries.jsonl').exists())

    def test_expired_policy_and_unapproved_team_refuse_provisioning(self):
        cfg=config();cfg['policy_verified_utc']=(dt.datetime.now(dt.timezone.utc)-dt.timedelta(days=2)).isoformat()
        with self.assertRaisesRegex(ValueError,'reverify'):validate_config(cfg)
        cfg=config();cfg['tags']['team']='unapproved'
        with self.assertRaisesRegex(ValueError,'approved team'):validate_config(cfg)

    def test_instances_volumes_and_interfaces_receive_creation_time_ownership(self):
        class EC2:
            def __init__(self):self.calls=[]
            def run_instances(self,**kwargs):
                self.calls.append(kwargs)
                return {'Instances':[{'InstanceId':'owned-'+str(len(self.calls))}]}
        ec2=EC2();state={}
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)/'state.json'
            provision(config(),state,path,ec2)
            self.assertEqual(len(ec2.calls),3)
            for request in ec2.calls:
                self.assertEqual({t['ResourceType'] for t in request['TagSpecifications']},{'instance','volume','network-interface'})
                for entry in request['TagSpecifications']:
                    tags={t['Key']:t['Value'] for t in entry['Tags']}
                    self.assertEqual(tags['owner'],'example_owner')
                    self.assertEqual(tags['team'],'example_team')
                    self.assertEqual(tags['benchmark_run'],state['token'])
                self.assertTrue(request['BlockDeviceMappings'][0]['Ebs']['DeleteOnTermination'])
            self.assertEqual(path.stat().st_mode & 0o777,0o600)

    def test_ownership_mismatch_blocks_resource_operations(self):
        class EC2:
            def describe_instances(self,**kwargs):
                return {'Reservations':[{'Instances':[{'Tags':[{'Key':'benchmark_run','Value':'another-run'}]}]}]}
        with self.assertRaisesRegex(ValueError,'ownership token'):
            verify_owned(EC2(),{'hosts':[{'id':'owned-1'}],'token':'this-run'})


if __name__=='__main__':unittest.main()
