import datetime as dt
import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('slide4_ec2', Path(__file__).parent / 'ec2-slide4/controller.py')
controller = importlib.util.module_from_spec(spec)
spec.loader.exec_module(controller)


def config():
    return {'region': 'us-west-2', 'ami_id': 'verified-private-image', 'subnet_id': 'verified-private-subnet',
            'security_group_ids': ['existing-restricted-group'], 'instance_type': 'm7g.2xlarge',
            'tags': {'Name': 'example-owner-slide4', 'owner': 'example_owner', 'team': 'approved_team'},
            'approved_team_values': ['approved_team'], 'policy_reference': 'privately verified current policy',
            'policy_verified_utc': dt.datetime.now(dt.timezone.utc).isoformat(),
            'driver_revision': 'a' * 40, 'redis_image': 'redislabs/redis@sha256:' + 'b' * 64}


class FakeEC2:
    def __init__(self):
        self.request = None
        self.terminated = False

    def run_instances(self, **kwargs):
        self.request = kwargs
        return {'Instances': [{'InstanceId': 'owned-instance'}]}

    def get_waiter(self, name):
        class Waiter:
            def wait(self, **kwargs):
                pass
        return Waiter()

    def describe_instances(self, **kwargs):
        return {'Reservations': [{'Instances': [{'InstanceId': 'owned-instance',
            'Tags': self.request['TagSpecifications'][0]['Tags'],
            'BlockDeviceMappings': [{'Ebs': {'VolumeId': 'owned-root'}}]}]}]}

    def describe_volumes(self, **kwargs):
        return {'Volumes': [{'VolumeId': 'owned-root', 'Tags': self.request['TagSpecifications'][1]['Tags']}]}

    def terminate_instances(self, **kwargs):
        self.terminated = True


class ControllerTests(unittest.TestCase):
    def test_creation_tags_cover_instance_and_root_and_require_encryption(self):
        ec2 = FakeEC2()
        with tempfile.TemporaryDirectory() as directory:
            controller.provision(config(), Path(directory) / 'state.json', ec2)
        request = ec2.request
        self.assertEqual((request['MinCount'], request['MaxCount']), (1, 1))
        self.assertEqual([v['ResourceType'] for v in request['TagSpecifications']], ['instance', 'volume'])
        for resource in request['TagSpecifications']:
            tags = {t['Key']: t['Value'] for t in resource['Tags']}
            self.assertEqual(tags['owner'], 'example_owner')
            self.assertEqual(tags['team'], 'approved_team')
            self.assertEqual(tags['benchmark_suite'], 'slide4')
            self.assertTrue(tags['benchmark_run'])
        disk = request['BlockDeviceMappings'][0]['Ebs']
        self.assertTrue(disk['Encrypted'] and disk['DeleteOnTermination'])
        self.assertEqual(request['InstanceInitiatedShutdownBehavior'], 'terminate')
        self.assertEqual(request['MetadataOptions']['HttpTokens'], 'required')

    def test_stale_policy_or_unapproved_owner_team_cannot_create_resources(self):
        mutations = [lambda c: c.update(policy_verified_utc='2020-01-01T00:00:00+00:00'),
                     lambda c: c['tags'].update(team='unapproved'),
                     lambda c: c['tags'].update(owner='WrongCase'),
                     lambda c: c['tags'].update(owner='x' * 64)]
        for mutate in mutations:
            ec2 = FakeEC2()
            with self.subTest(mutation=mutate), tempfile.TemporaryDirectory() as directory:
                cfg = config()
                mutate(cfg)
                with self.assertRaises(AssertionError):
                    controller.provision(cfg, Path(directory) / 'state.json', ec2)
                self.assertIsNone(ec2.request)

    def test_existing_state_and_results_are_not_overwritten(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'state.json'
            path.write_text('preserved')
            with self.assertRaises(ValueError):
                controller.provision(config(), path, FakeEC2())
            self.assertEqual(path.read_text(), 'preserved')
            with self.assertRaises(ValueError):
                controller.collect(None, {}, None, Path(directory))

    def test_wrong_run_ownership_cannot_terminate_an_instance(self):
        ec2 = FakeEC2()
        ec2.request = {'TagSpecifications': [{'Tags': [{'Key': 'benchmark_run', 'Value': 'other-run'}]}]}
        with self.assertRaises(ValueError):
            controller.terminate(ec2, {'token': 'this-run', 'hosts': [{'id': 'owned-instance'}]}, None)
        self.assertFalse(ec2.terminated)


if __name__ == '__main__':
    unittest.main()
