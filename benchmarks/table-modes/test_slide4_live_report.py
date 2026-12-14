import copy
import unittest

from slide4_live_report import summarize


def evidence():
    server = {'distribution': 'Redis Software', 'mode': 'RAM', 'factor': 4, 'workers': 6,
              'routing': 'mnp', 'connections': 32, 'memory_bytes': 4294967296,
              'primary_shards': 1, 'noeviction': True}
    data = {'status': 'complete', 'failures': [], 'owned_database_verified_empty': True,
            'client_memory_events': {'oom_kill': 0}, 'final_server': server,
            'metadata': {'modes': ['managed', 'unmanaged', 'live', 'redis_py'],
                         'driver_source_commit': 'a' * 40, 'driver_sha256': 'b' * 64,
                         'old_private_source_reused': False, 'client_cpus': [4, 5, 6, 7],
                         'client_memory_limit_bytes': 4294967296, 'gomaxprocs': '4',
                         'tls': True, 'protocol': 3, 'initial_server': server},
            'live_registration_proofs': [{'case': case, 'data_owner': 'application',
                'index_owner': 'driver', 'live_tables_option': True,
                'sql_values_and_types_verified': True} for case in ['point_read', 'full_scan']]}
    for case, key, count in [('point_read', 'points', 3), ('full_scan', 'reads', 6), ('sql_insert', 'writes', 3)]:
        data[key] = []
        for mode in data['metadata']['modes']:
            for repeat in range(-1, count):
                row = {'case': case, 'mode': mode, 'repeat': repeat, 'warmup': repeat == -1,
                       'validated': True, 'exact_arrow_types': True}
                value = 999 if repeat == -1 else repeat + 1
                if case == 'point_read':
                    row.update(operations=32, rows_per_result=1, columns=4, latency_ns=[value * 1000000] * 32)
                else:
                    row.update(seconds=value, rows=100000 if case == 'full_scan' else 10000,
                               columns=105, readers=1, writers=1,
                               batch_rows=4096 if case == 'full_scan' else 1000,
                               api='hset' if mode == 'redis_py' else 'sql')
                data[key].append(row)
    return data


class EvidenceAuditTests(unittest.TestCase):
    def test_pools_point_observations_and_excludes_warmups(self):
        result = summarize(evidence())
        self.assertEqual((result['validated_trials'], result['warmup_trials']), (60, 12))
        self.assertEqual(result['cases']['point_read']['live']['value'], 2)
        self.assertEqual(result['cases']['point_read']['live']['observations'], 96)
        self.assertEqual(result['cases']['full_scan']['live']['value'], 3.5)

    def test_rejects_missing_live_trial(self):
        data = evidence()
        data['reads'] = [r for r in data['reads'] if not (r['mode'] == 'live' and r['repeat'] == 0)]
        with self.assertRaises(AssertionError):
            summarize(data)

    def test_rejects_duplicate_trial_even_when_count_matches(self):
        data = evidence()
        data['writes'][1] = copy.deepcopy(data['writes'][0])
        with self.assertRaises(AssertionError):
            summarize(data)

    def test_rejects_failed_or_incomplete_evidence(self):
        for status in ['running', 'failed']:
            with self.subTest(status=status), self.assertRaises(ValueError):
                data = evidence()
                data['status'] = status
                summarize(data)

    def test_rejects_wrong_types_or_incomplete_validation(self):
        for field in ['exact_arrow_types', 'validated']:
            with self.subTest(field=field), self.assertRaises(AssertionError):
                data = evidence()
                data['points'][0][field] = False
                summarize(data)

    def test_rejects_live_hset_mislabeled_as_sql(self):
        data = evidence()
        next(r for r in data['writes'] if r['mode'] == 'live')['api'] = 'hset'
        with self.assertRaises(AssertionError):
            summarize(data)

    def test_rejects_ram_qpf_resource_or_ownership_mismatch(self):
        mutations = [lambda d: d['final_server'].update(factor=1),
                     lambda d: d['final_server'].update(mode='Flex'),
                     lambda d: d['metadata'].update(client_memory_limit_bytes=8589934592),
                     lambda d: d['live_registration_proofs'][0].update(index_owner='application')]
        for mutate in mutations:
            with self.subTest(mutation=mutate), self.assertRaises(AssertionError):
                data = evidence()
                mutate(data)
                summarize(data)


if __name__ == '__main__':
    unittest.main()
