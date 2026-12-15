"""Exercise fail-closed checks with complete exports and realistic bad evidence."""
import copy
import unittest
import audit


def fixture():
    gate = {'distribution': 'Redis Software', 'mode': 'RAM', 'qpf_active': True,
            'qpf_scaling_factor': 4, 'search_workers': 6, 'routing': 'mnp',
            'connections': 32, 'resp': 3, 'tls': True, 'modules': ['arrow', 'search']}
    trials = [{'engine': e, 'repeat': i, 'warmup': i < 0, 'validated': True,
               'rows': 100000, 'seconds': 2.0, 'first_batch_seconds': 1.0,
               'execute_fetch_ipc_seconds': 1.5, 'ipc_file_bytes': 100,
               'output_batches': 25,
               'arrow_metrics': {'rows': 100000, 'ipc_bytes': 100, 'wire_batches': 1, 'hmget_pages': 1, 'hgetall_pages': 0}}
              for e in audit.ENGINES for i in range(-1, 6)]
    return {'status': 'complete', 'fixture': {'rows': 100000, 'columns': 105},
            'warmups_per_engine': 1, 'measured_trials_per_engine': 6,
            'preflight': gate, 'postflight': copy.deepcopy(gate), 'trials': trials,
            'medians_seconds': {e: 2.0 for e in audit.ENGINES}}


class AuditTests(unittest.TestCase):
    def test_accepts_complete_evidence(self):
        self.assertEqual(audit.audit(fixture())['redis_arrow']['median_seconds'], 2.0)

    def test_rejects_incomplete_duplicate_fallback_and_invalid_trials(self):
        mutations = [lambda d: d['trials'].pop(),
                     lambda d: d['trials'][0].update(repeat=0),
                     lambda d: d['trials'][0]['arrow_metrics'].update(wire_batches=0),
                     lambda d: d['trials'][0].update(validated=False),
                     lambda d: d['trials'][0].update(rows=99999),
                     lambda d: d['trials'][0].update(seconds=float('nan')),
                     lambda d: d['postflight'].update(qpf_scaling_factor=1),
                     lambda d: d['medians_seconds'].update(redis_arrow=1.0)]
        for mutate in mutations:
            with self.subTest(mutation=mutate):
                d = fixture()
                mutate(d)
                with self.assertRaises(AssertionError):
                    audit.audit(d)


if __name__ == '__main__':
    unittest.main()
