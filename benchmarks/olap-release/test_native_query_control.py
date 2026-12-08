"""Native query controls must bind successful full results to the actual library."""
import copy
import unittest
from ec2.native_query_control import checked_record

class NativeQueryControlTest(unittest.TestCase):
    def record(self):
        row = {'query': '1', 'rows': 4}
        for engine in ('redis', 'duckdb'):
            row.update({engine+'_status': 'ok', engine+'_validated_executions': 4,
                        engine+'_worker': {'returncode': 0, 'oom_kills_delta': 0, 'status_artifact': 'ok',
                                          'provenance': {'process_cpu_affinity': [4,5,6,7], 'client_cgroup_memory_max_bytes': 8<<30,
                                                         'redis_library': {'sha256': 'a'*64}}},
                        engine+'_seconds': [1.,1.1,1.2], engine+'_median_seconds': 1.1, engine+'_result_artifacts': {str(i):{'bytes':1,'sha256':'c'*64} for i in range(4)}})
        return row
    def test_control_requires_real_library_validation_and_resource_proof(self):
        row = self.record();self.assertEqual(checked_record(row, 'a'*64)['rows'], 4)
        for engine in ('redis','duckdb'):
            for key,value in [('returncode',1),('oom_kills_delta',1)]:
                bad = copy.deepcopy(row);bad[engine+'_worker'][key] = value
                with self.assertRaises(ValueError):checked_record(bad, 'a'*64)
            bad=copy.deepcopy(row);bad[engine+'_validated_executions']=3
            with self.assertRaises(ValueError):checked_record(bad, 'a'*64)
        with self.assertRaisesRegex(ValueError,'library mismatch'):checked_record(row, 'b'*64)
        bad=copy.deepcopy(row);bad['redis_worker']['provenance']['process_cpu_affinity']=[0,1,2,3]
        with self.assertRaisesRegex(ValueError,'resource mismatch'):checked_record(bad,'a'*64)

    def test_control_labels_cannot_escape_the_owned_fixture(self):
        from pathlib import Path
        from ec2.native_query_control import run
        from ec2.audit_native_query_control import audit
        for label in ('../escape', '/tmp/escape', '', 'x'*41):
            with self.assertRaisesRegex(ValueError, 'invalid native control label'):
                run(Path('/unused'), 'a'*40, 'b'*40, '1', label)
            with self.assertRaisesRegex(ValueError, 'invalid native control folder'):
                audit(Path('/unused'), label)

class NativeControlAuditTest(unittest.TestCase):
    def test_audit_binds_raw_records_and_rejects_tampering_or_lost_validation(self):
        import hashlib
        import json
        from pathlib import Path
        import statistics
        import tempfile
        from ec2.audit_native_query_control import audit
        from ec2.native_query_control import ORDER
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp);folder=root/'native-query-control';(folder/'records').mkdir(parents=True)
            revisions={'baseline':'a'*40,'changed':'b'*40};hashes={'baseline':'a'*64,'changed':'b'*64}
            for mode in revisions:
                target=root/mode/'tpch';target.mkdir(parents=True)
                (target/'queries').mkdir();(target/'queries'/'1.sql').write_bytes(b'SELECT 1')
                (target/'dependency-proof.json').write_text(json.dumps({'driver_source_commit':revisions[mode],'native_library_sha256':hashes[mode]}))
            records=[];digests={}
            for i,mode in enumerate(ORDER):
                raw=NativeQueryControlTest().record()
                raw['redis_worker']['provenance']['redis_library']['sha256']=hashes[mode]
                name=f'{i}-{mode}.json';payload=json.dumps(raw).encode();(folder/'records'/name).write_bytes(payload)
                digests[name]=hashlib.sha256(payload).hexdigest()
                clean=checked_record(raw,hashes[mode]);clean.update(mode=mode,ordinal=i);records.append(clean)
            proof={'distribution':'Redis Software','mode':'RAM','status':'active','qpf':{'active':True,'scaling_factor':4},'search_workers':6,'sched_policy':'mnp','conns':32,'active_primary_shards':1,'resp_version':3,'tls_certificate_verification':True,'eviction_policy':'noeviction'}
            summary={'method':{'suite':'tpch','query':'1','query_sha256':hashlib.sha256(b'SELECT 1').hexdigest(),'order':list(ORDER),'driver_revisions':revisions,'native_library_sha256':hashes,'raw_record_sha256':digests},'records':records,'validated_executions':64,'preflight':proof,'postflight':proof,'redis_median_of_case_medians_seconds':{'baseline':1.1,'changed':1.1},'redis_time_change_percent':0.0}
            path=folder/'summary.json';path.write_text(json.dumps(summary))
            self.assertEqual(audit(root)['validated_executions'],64)
            sql_path=root/'changed'/'tpch'/'queries'/'1.sql';sql_path.write_bytes(b'SELECT 2')
            with self.assertRaisesRegex(ValueError,'SQL differs'):audit(root)
            sql_path.write_bytes(b'SELECT 1')

            from ec2.bind_native_query_control import bind
            script=root/'execution.py';script.write_text('# pinned execution script\n')
            actual=hashlib.sha256(script.read_bytes()).hexdigest()
            with self.assertRaisesRegex(ValueError,'script differs'):
                bind(root,'native-query-control',script,'0'*64)
            self.assertEqual(bind(root,'native-query-control',script,actual)['validated_executions'],64)
            summary=json.loads(path.read_text())
            self.assertEqual(summary['method']['execution_script_sha256'],actual)

            raw_path=folder/'records'/'0-baseline.json';original=raw_path.read_bytes()
            bad=json.loads(original);bad['redis_median_seconds']=0.5
            raw_path.write_text(json.dumps(bad));summary['method']['raw_record_sha256']['0-baseline.json']=hashlib.sha256(raw_path.read_bytes()).hexdigest();path.write_text(json.dumps(summary))
            with self.assertRaisesRegex(ValueError,'median differs'):audit(root)
            raw_path.write_bytes(original);summary['method']['raw_record_sha256']['0-baseline.json']=hashlib.sha256(original).hexdigest();path.write_text(json.dumps(summary))
            bad=json.loads(original);bad['redis_validated_executions']=3
            raw_path.write_text(json.dumps(bad))
            with self.assertRaisesRegex(ValueError,'digest mismatch'):audit(root)
            summary['method']['raw_record_sha256']['0-baseline.json']=hashlib.sha256(raw_path.read_bytes()).hexdigest();path.write_text(json.dumps(summary))
            with self.assertRaisesRegex(ValueError,'incomplete native control validation'):audit(root)
            original=path.read_bytes()
            with self.assertRaisesRegex(ValueError,'incomplete native control validation'):
                bind(root,'native-query-control',script,actual)
            self.assertEqual(path.read_bytes(),original)
