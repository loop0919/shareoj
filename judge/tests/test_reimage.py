import base64
import copy
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import reimage
from verify import AWSOperationError

REGION, ZONE, DEVICE = 'ap-northeast-1', 'ap-northeast-1c', '/dev/sda1'
NODE, OLD = 'i-0123456789abcdef0', 'vol-0123456789abcdef0'
AMI, SNAPSHOT = 'ami-0123456789abcdef0', 'snap-0123456789abcdef0'
KEY = 'arn:aws:kms:ap-northeast-1:123456789012:key/01234567-89ab-4def-8123-456789abcdef'
DEFAULT_KEY = 'arn:aws:kms:ap-northeast-1:123456789012:key/fedcba98-7654-4321-8fed-cba987654321'
RUN = '0123456789abcdef' * 2
DIGEST = 'sha256:' + 'a' * 64
OLD_TAGS = {'Name': 'judge-dev-burst-1', 'Environment': 'dev', 'aws:dlm:lifecycle-policy-id': 'policy-0123456789abcdef0'}
AGENT = 'b' * 64
CONFIG = dict(region=REGION, pool='judge-dev', release='judge/.build/worker.tar.gz', runtime_archive='judge/.build/runtime.tar.gz',
              reimage=dict(volume_size=34, cloudwatch_agent=dict(key='agents/' + AGENT + '/amazon-cloudwatch-agent.deb', sha256=AGENT)))


class Crash(Exception):
    """The process died here; the test resumes from the saved state."""


def refuse(code):
    raise AWSOperationError('ec2', 'An error occurred (' + code + ') when calling the operation')


def options(args):
    """Group CLI arguments by flag: ['--a', 'x', '--b'] -> {'--a': ['x'], '--b': []}."""
    parsed = {}
    for arg in args:
        if arg.startswith('--'):
            values = parsed[arg] = []
        else:
            values.append(arg)
    return parsed


def shorthand(text):
    """'Key=K,Value=V' -> {'Key': 'K', 'Value': 'V'}"""
    return dict(part.split('=', 1) for part in text.split(','))


def tag_list(tags):
    return [dict(Key=key, Value=value) for key, value in tags.items()]


class FakeEC2:
    """EC2 and the AMI parameter as dictionaries. Refuses what real EC2 refuses, so a wrong order fails a test."""

    def __init__(self):
        self.instances, self.volumes, self.calls = {}, {}, []
        self.fail_at, self.fail_after, self.created = None, False, 0
        # How many of the next create-volume calls give a volume EC2 then fails to make.
        self.failing_creates = 0

    def add_instance(self, node, tags=None, zone=ZONE):
        self.instances[node] = dict(State='running', Zone=zone, RootDeviceName=DEVICE, Devices={}, Tags=dict(tags or {}))

    def add_volume(self, volume_id, size=60, tags=None, node=None, device=DEVICE):
        self.volumes[volume_id] = dict(Size=size, VolumeType='gp3', Encrypted=True, KmsKeyId=KEY, AvailabilityZone=ZONE,
                                       SnapshotId=None, State='available', Tags=dict(tags or {}))
        if node:
            self.instances[node]['Devices'][device] = dict(VolumeId=volume_id, Status='attached', DeleteOnTermination=True)
            self.volumes[volume_id]['State'] = 'in-use'

    def __call__(self, region, service, operation, *args):
        assert region == REGION
        assert service == ('ssm' if operation == 'get-parameter' else 'ec2'), (service, operation)
        index = len(self.calls)
        self.calls.append((operation, *args))
        if index == self.fail_at and not self.fail_after:
            raise Crash(operation)
        result = getattr(self, operation.replace('-', '_'))(*args)
        # The call took effect, but the process died before it read the answer.
        if index == self.fail_at:
            raise Crash(operation)
        return result

    def attachment(self, volume_id):
        for node, instance in self.instances.items():
            for device, mapping in instance['Devices'].items():
                if mapping['VolumeId'] == volume_id:
                    return node, device, mapping
        return None

    def instance_view(self, node):
        instance = self.instances[node]
        view = dict(InstanceId=node, State=dict(Name=instance['State']), RootDeviceName=instance['RootDeviceName'],
                    Placement=dict(AvailabilityZone=instance['Zone']),
                    BlockDeviceMappings=[dict(DeviceName=device, Ebs=dict(mapping)) for device, mapping in instance['Devices'].items()])
        # EC2 leaves Tags out of an untagged resource.
        if instance['Tags']:
            view['Tags'] = tag_list(instance['Tags'])
        return view

    def volume_view(self, volume_id):
        volume = self.volumes[volume_id]
        found = self.attachment(volume_id)
        view = dict(VolumeId=volume_id, Size=volume['Size'], VolumeType=volume['VolumeType'], Encrypted=volume['Encrypted'],
                    AvailabilityZone=volume['AvailabilityZone'], State=volume['State'],
                    Attachments=[dict(VolumeId=volume_id, InstanceId=found[0], Device=found[1], State=found[2]['Status'])] if found else [])
        if volume['KmsKeyId']:
            view['KmsKeyId'] = volume['KmsKeyId']
        if volume['Tags']:
            view['Tags'] = tag_list(volume['Tags'])
        return view

    def field(self, volume_id, name):
        if name == 'volume-id':
            return volume_id
        if name == 'attachment.status':
            found = self.attachment(volume_id)
            return found and found[2]['Status']
        assert name.startswith('tag:'), name
        return self.volumes[volume_id]['Tags'].get(name.removeprefix('tag:'))

    def tags_of(self, resource):
        found = self.instances.get(resource) or self.volumes.get(resource)
        if not found:
            refuse('InvalidID')
        return found['Tags']

    def get_parameter(self, *args):
        assert options(args) == {'--name': [reimage.UBUNTU_AMI_PARAMETER]}
        return dict(Parameter=dict(Name=reimage.UBUNTU_AMI_PARAMETER, Type='String', Value=AMI))

    def describe_images(self, *args):
        assert options(args) == {'--image-ids': [AMI]}
        return dict(Images=[dict(ImageId=AMI, RootDeviceName=DEVICE, BlockDeviceMappings=[
            dict(DeviceName='/dev/sdb', VirtualName='ephemeral0'),
            dict(DeviceName=DEVICE, Ebs=dict(SnapshotId=SNAPSHOT, VolumeSize=8, VolumeType='gp3', Encrypted=False))])])

    def describe_instances(self, *args):
        nodes = options(args)['--instance-ids']
        if any(node not in self.instances for node in nodes):
            refuse('InvalidInstanceID.NotFound')
        return dict(Reservations=[dict(Instances=[self.instance_view(node) for node in nodes])])

    def describe_volumes(self, *args):
        parsed = options(args)
        if '--volume-ids' in parsed:
            # Unlike a filter, an unknown ID is an error.
            if any(volume_id not in self.volumes for volume_id in parsed['--volume-ids']):
                refuse('InvalidVolume.NotFound')
            selected = parsed['--volume-ids']
        else:
            selected = list(self.volumes)
            for item in map(shorthand, parsed['--filters']):
                selected = [v for v in selected if self.field(v, item['Name']) in item['Values'].split(',')]
        return dict(Volumes=[self.volume_view(volume_id) for volume_id in selected])

    def create_volume(self, *args):
        parsed = options(args)
        assert set(parsed) <= {'--availability-zone', '--snapshot-id', '--volume-type', '--size', '--encrypted',
                               '--kms-key-id', '--tag-specifications'}, parsed
        if '--kms-key-id' in parsed and '--encrypted' not in parsed:
            refuse('InvalidParameterDependency')
        if parsed.get('--snapshot-id') != [SNAPSHOT]:
            refuse('InvalidSnapshot.NotFound')
        if int(parsed['--size'][0]) < 8:
            refuse('InvalidParameterValue')
        tags = {}
        for spec in json.loads(parsed['--tag-specifications'][0]) if '--tag-specifications' in parsed else []:
            assert spec['ResourceType'] == 'volume'
            tags.update((tag['Key'], tag['Value']) for tag in spec['Tags'])
        if any(key.startswith('aws:') for key in tags):
            refuse('InvalidParameterValue')
        self.created += 1
        volume_id = 'vol-%017x' % (0xfedcba9876543210 + self.created)
        encrypted = '--encrypted' in parsed
        self.volumes[volume_id] = dict(Size=int(parsed['--size'][0]), VolumeType=parsed.get('--volume-type', ['gp2'])[0],
                                       Encrypted=encrypted, KmsKeyId=parsed.get('--kms-key-id', [DEFAULT_KEY if encrypted else None])[0],
                                       AvailabilityZone=parsed['--availability-zone'][0], SnapshotId=SNAPSHOT,
                                       State='error' if self.failing_creates else 'creating', Tags=tags)
        self.failing_creates = max(self.failing_creates - 1, 0)
        return self.volume_view(volume_id)

    def create_tags(self, *args):
        parsed = options(args)
        tags = dict((item['Key'], item['Value']) for item in map(shorthand, parsed['--tags']))
        if any(key.startswith('aws:') for key in tags):
            refuse('InvalidParameterValue')
        for resource in parsed['--resources']:
            self.tags_of(resource).update(tags)
        return {}

    def delete_tags(self, *args):
        parsed = options(args)
        for resource in parsed['--resources']:
            tags = self.tags_of(resource)
            for item in map(shorthand, parsed['--tags']):
                if 'Value' not in item or tags.get(item['Key']) == item['Value']:
                    tags.pop(item['Key'], None)
        return {}

    def stop_instances(self, *args):
        for node in options(args)['--instance-ids']:
            if self.instances[node]['State'] in ('pending', 'running'):
                self.instances[node]['State'] = 'stopping'
        return {}

    def start_instances(self, *args):
        for node in options(args)['--instance-ids']:
            instance = self.instances[node]
            if instance['State'] == 'stopping':
                refuse('IncorrectInstanceState')
            if instance['State'] == 'stopped':
                root = instance['Devices'].get(instance['RootDeviceName'])
                if not root or root['Status'] != 'attached':
                    refuse('IncorrectInstanceState')
                instance['State'] = 'pending'
        return {}

    def detach_volume(self, *args):
        volume_id, = options(args)['--volume-id']
        found = self.attachment(volume_id)
        if not found or found[2]['Status'] != 'attached':
            refuse('IncorrectState')
        node, device, mapping = found
        if device == self.instances[node]['RootDeviceName'] and self.instances[node]['State'] != 'stopped':
            refuse('IncorrectState')
        mapping['Status'] = 'detaching'
        return {}

    def attach_volume(self, *args):
        parsed = options(args)
        (volume_id,), (node,), (device,) = parsed['--volume-id'], parsed['--instance-id'], parsed['--device']
        volume, instance = self.volumes[volume_id], self.instances[node]
        if volume['State'] != 'available':
            refuse('VolumeInUse' if volume['State'] == 'in-use' else 'IncorrectState')
        if volume['AvailabilityZone'] != instance['Zone']:
            refuse('InvalidVolume.ZoneMismatch')
        if device in instance['Devices']:
            refuse('InvalidParameterValue')
        if instance['State'] not in (('stopped',) if device == instance['RootDeviceName'] else ('running', 'stopped')):
            refuse('IncorrectInstanceState')
        instance['Devices'][device] = dict(VolumeId=volume_id, Status='attaching', DeleteOnTermination=False)
        volume['State'] = 'in-use'
        return {}

    def modify_instance_attribute(self, *args):
        parsed = options(args)
        assert set(parsed) == {'--instance-id', '--block-device-mappings'}, parsed
        devices = self.instances[parsed['--instance-id'][0]]['Devices']
        for mapping in json.loads(parsed['--block-device-mappings'][0]):
            if mapping['DeviceName'] not in devices:
                refuse('InvalidInstanceAttributeValue')
            devices[mapping['DeviceName']]['DeleteOnTermination'] = mapping['Ebs']['DeleteOnTermination']
        return {}

    def delete_volume(self, *args):
        volume_id, = options(args)['--volume-id']
        if volume_id not in self.volumes:
            refuse('InvalidVolume.NotFound')
        # A volume EC2 failed to make can only be deleted.
        if self.volumes[volume_id]['State'] not in ('available', 'error'):
            refuse('VolumeInUse' if self.volumes[volume_id]['State'] == 'in-use' else 'IncorrectState')
        del self.volumes[volume_id]
        return {}

    def wait(self, waiter, *args):
        """Let time pass until the waiter's condition holds; refuse when it never would (the waiter times out)."""
        parsed = options(args)
        if waiter in ('instance-stopped', 'instance-running'):
            target, passing = ('stopped', 'stopping') if waiter == 'instance-stopped' else ('running', 'pending')
            for node in parsed['--instance-ids']:
                if self.instances[node]['State'] == passing:
                    self.instances[node]['State'] = target
                if self.instances[node]['State'] != target:
                    refuse('WaiterTimeout')
            return {}
        filters = {item['Name']: item['Values'] for item in map(shorthand, parsed['--filters'])}
        assert set(parsed) == {'--filters'}, parsed
        volume_id = filters.pop('volume-id')
        volume, found = self.volumes.get(volume_id), self.attachment(volume_id)
        if waiter == 'volume-available':
            assert not filters, filters
            if volume and volume['State'] == 'creating':
                volume['State'] = 'available'
            if found and found[2]['Status'] == 'detaching':
                del self.instances[found[0]]['Devices'][found[1]]
                volume['State'] = 'available'
            if not volume or volume['State'] != 'available':
                refuse('WaiterTimeout')
            return {}
        assert waiter == 'volume-in-use' and filters == {'attachment.status': 'attached'}, (waiter, filters)
        if found and found[2]['Status'] == 'attaching':
            found[2]['Status'] = 'attached'
        if not found or found[2]['Status'] != 'attached':
            refuse('WaiterTimeout')
        return {}


class ReimageTests(unittest.TestCase):
    def setUp(self):
        self.reset()
        patcher = patch.object(reimage, 'aws', lambda *args: self.fake(*args))
        patcher.start()
        self.addCleanup(patcher.stop)

    def reset(self, size=60):
        self.fake = FakeEC2()
        self.fake.add_instance(NODE, tags={'Name': 'judge-dev-burst-1', 'JudgeInstalledDigest': DIGEST})
        self.fake.add_volume(OLD, size=size, tags=OLD_TAGS, node=NODE)
        self.saved = dict(reimage=dict(run=RUN, ami=AMI, snapshot=SNAPSHOT, hosts={}))
        self.crash_on_persist = None

    def call(self, function, *args, **kwargs):
        """Run one invocation as a resumed process would: from the saved state.json, saving through persist."""
        state = copy.deepcopy(self.saved)

        def persist():
            if self.crash_on_persist and self.crash_on_persist():
                self.crash_on_persist = None
                raise Crash('persist')
            self.saved = copy.deepcopy(state)
        return function(CONFIG, state, *args, persist=persist, **kwargs)

    def ec2(self):
        return copy.deepcopy((self.fake.instances, self.fake.volumes))

    def operations(self):
        return [call[0] for call in self.fake.calls]

    def interrupted(self, total):
        """Every call index, once with the call refused and once with its effect done but its answer lost."""
        return [(index, after) for after in (False, True) for index in range(total)]

    def test_swap_in_replaces_the_root_volume(self):
        self.call(reimage.swap_in, NODE)
        new, = set(self.fake.volumes) - {OLD}
        self.assertEqual(self.fake.instances[NODE]['Devices'], {DEVICE: dict(VolumeId=new, Status='attached', DeleteOnTermination=True)})
        volume = self.fake.volumes[new]
        self.assertEqual((volume['Size'], volume['VolumeType'], volume['Encrypted'], volume['AvailabilityZone'], volume['KmsKeyId'],
                          volume['SnapshotId']), (34, 'gp3', True, ZONE, KEY, SNAPSHOT))
        self.assertEqual(volume['Tags'], {key: value for key, value in OLD_TAGS.items() if not key.startswith('aws:')})
        self.assertEqual(self.fake.instances[NODE]['State'], 'running')
        self.assertEqual(self.fake.volumes[OLD]['State'], 'available')
        self.assertIsNone(self.fake.attachment(OLD))
        self.assertEqual(self.fake.volumes[OLD]['Tags'], {**OLD_TAGS, 'JudgeReimageRun': RUN, 'JudgeReimageHost': NODE, 'JudgeReimageRole': 'old'})
        self.assertLess(self.operations().index('create-volume'), self.operations().index('stop-instances'))
        self.assertEqual(self.saved['reimage']['hosts'], {NODE: dict(old=OLD, new=new, device=DEVICE, swapped=True, started=True)})

    def test_untag_removes_the_digest_tag_before_the_stop(self):
        self.call(reimage.swap_in, NODE, untag=True)
        untags = [i for i, call in enumerate(self.fake.calls) if call[0] == 'delete-tags' and NODE in call and 'Key=JudgeInstalledDigest' in call]
        self.assertEqual(len(untags), 1)
        self.assertLess(untags[0], self.operations().index('stop-instances'))
        self.assertNotIn('JudgeInstalledDigest', self.fake.instances[NODE]['Tags'])
        self.reset()
        self.call(reimage.swap_in, NODE)
        self.assertFalse(any('Key=JudgeInstalledDigest' in call for call in self.fake.calls))
        self.assertEqual(self.fake.instances[NODE]['Tags']['JudgeInstalledDigest'], DIGEST)

    def test_a_crash_between_create_and_save_reuses_the_volume(self):
        self.crash_on_persist = lambda: self.fake.calls[-1][0] == 'create-volume'
        with self.assertRaises(Crash):
            self.call(reimage.swap_in, NODE)
        self.assertIsNone(self.saved['reimage']['hosts'][NODE]['new'])
        self.call(reimage.swap_in, NODE)
        self.assertEqual(self.operations().count('create-volume'), 1)
        new, = set(self.fake.volumes) - {OLD}
        self.assertEqual(self.saved['reimage']['hosts'][NODE]['new'], new)
        self.assertEqual(self.fake.instances[NODE]['Devices'][DEVICE]['VolumeId'], new)

    def test_a_resume_from_any_call_ends_in_the_same_state(self):
        self.call(reimage.swap_in, NODE, untag=True)
        expected, calls = (self.ec2(), self.saved), self.operations()
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                self.reset()
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.swap_in, NODE, untag=True)
                self.fake.fail_at = None
                self.call(reimage.swap_in, NODE, untag=True)
                self.assertEqual((self.ec2(), self.saved), expected)
                self.assertEqual(self.fake.created, 1)

    def test_a_started_host_is_never_stopped_again(self):
        self.call(reimage.swap_in, NODE)
        before = (self.ec2(), self.saved)
        self.fake.calls.clear()
        self.call(reimage.swap_in, NODE, untag=True)
        self.assertNotIn('stop-instances', self.operations())
        self.assertEqual(self.fake.calls, [])
        self.assertEqual((self.ec2(), self.saved), before)

    def test_a_host_already_at_the_size_is_skipped(self):
        self.reset(size=34)
        before = (self.ec2(), self.saved)
        self.call(reimage.swap_in, NODE)
        self.assertNotIn('create-volume', self.operations())
        self.assertEqual((self.ec2(), self.saved), before)
        self.reset(size=33)
        before = (self.ec2(), self.saved)
        with self.assertRaises(ValueError):
            self.call(reimage.swap_in, NODE)
        self.assertEqual((self.ec2(), self.saved), before)

    def call_refreshing(self, function, *args, **kwargs):
        """Like call, with reimage.refresh set."""
        with patch.dict(CONFIG, reimage=dict(CONFIG['reimage'], refresh=True)):
            return self.call(function, *args, **kwargs)

    def test_refresh_swaps_a_host_already_at_the_size(self):
        # Hosts that join the pool start from a new disk; refresh gives every other host one of the same image.
        self.reset(size=34)
        self.call_refreshing(reimage.swap_in, NODE)
        new, = set(self.fake.volumes) - {OLD}
        self.assertEqual(self.fake.instances[NODE]['Devices'], {DEVICE: dict(VolumeId=new, Status='attached', DeleteOnTermination=True)})
        self.assertEqual((self.fake.volumes[new]['Size'], self.fake.volumes[new]['SnapshotId']), (34, SNAPSHOT))
        self.assertEqual(self.saved['reimage']['hosts'], {NODE: dict(old=OLD, new=new, device=DEVICE, swapped=True, started=True)})
        # Within the run a swapped host is left alone, as without refresh.
        calls = len(self.fake.calls)
        self.call_refreshing(reimage.swap_in, NODE)
        self.assertNotIn('create-volume', self.operations()[calls:])
        self.assertNotIn('stop-instances', self.operations()[calls:])

    def test_refresh_still_refuses_a_smaller_volume(self):
        self.reset(size=33)
        before = (self.ec2(), self.saved)
        with self.assertRaises(ValueError):
            self.call_refreshing(reimage.swap_in, NODE)
        self.assertEqual((self.ec2(), self.saved), before)

    def test_check_config_takes_refresh_only_as_a_boolean(self):
        for value in (True, False):
            reimage.check_config(dict(CONFIG, reimage=dict(CONFIG['reimage'], refresh=value)))
        for value in (1, 0, 'true', 'yes', None, []):
            with self.subTest(refresh=value), self.assertRaises(ValueError):
                reimage.check_config(dict(CONFIG, reimage=dict(CONFIG['reimage'], refresh=value)))

    def test_swap_back_restores_the_old_volume_and_deletes_the_new(self):
        original = self.ec2()
        self.call(reimage.swap_in, NODE)
        self.fake.calls.clear()
        swapped = copy.deepcopy((self.fake, self.saved))
        self.call(reimage.swap_back, NODE)
        self.assertEqual(self.fake.instances[NODE]['Devices'], {DEVICE: dict(VolumeId=OLD, Status='attached', DeleteOnTermination=True)})
        self.assertEqual(self.fake.instances[NODE]['State'], 'running')
        self.assertEqual(set(self.fake.volumes), {OLD})
        self.assertEqual(self.fake.volumes[OLD]['Tags'], OLD_TAGS)
        self.assertEqual(self.saved['reimage']['hosts'], {})
        self.assertEqual(self.ec2(), original)
        expected, calls = (self.ec2(), self.saved), self.operations()
        # A host without a record is left alone.
        self.fake.calls.clear()
        self.call(reimage.swap_back, NODE)
        self.assertEqual(self.fake.calls, [])
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                self.fake, self.saved = copy.deepcopy(swapped)
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.swap_back, NODE)
                applied = self.operations()[:index + (1 if after else 0)]
                self.fake.fail_at = None
                self.call(reimage.swap_back, NODE)
                self.assertEqual((self.ec2(), self.saved), expected)
                if 'start-instances' in applied:
                    # Resumed after the start, it does not stop the host again.
                    self.assertNotIn('stop-instances', self.operations()[index + 1:])

    def test_swap_back_after_an_interrupted_swap_in_restores_the_host(self):
        original = self.ec2()
        self.call(reimage.swap_in, NODE)
        calls = self.operations()
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                self.reset()
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.swap_in, NODE)
                applied = self.operations()[:index + (1 if after else 0)]
                self.fake.fail_at = None
                self.call(reimage.swap_back, NODE)
                self.assertEqual(self.ec2(), original)
                self.assertEqual(self.saved['reimage']['hosts'], {})
                if 'stop-instances' not in applied:
                    # A host swap_in never stopped is not stopped to be put back.
                    self.assertNotIn('stop-instances', self.operations()[index + 1:])

    def run_tags(self, role='new'):
        return dict(JudgeReimageRun=RUN, JudgeReimageHost=NODE, JudgeReimageRole=role)

    def record(self, **values):
        return dict(dict(old=OLD, new=None, device=DEVICE, swapped=False, started=False), **values)

    def assert_swapped_onto(self, new):
        self.assertEqual(self.fake.instances[NODE]['Devices'], {DEVICE: dict(VolumeId=new, Status='attached', DeleteOnTermination=True)})
        self.assertEqual(self.fake.instances[NODE]['State'], 'running')
        self.assertEqual(self.saved['reimage']['hosts'], {NODE: self.record(new=new, swapped=True, started=True)})
        self.assertEqual(set(self.fake.volumes), {OLD, new})

    def test_a_new_volume_ec2_failed_to_make_is_replaced_before_the_host_is_stopped(self):
        failed = 'vol-0123456789abcdef9'
        # Found by its ID in the record (a resumed run), and by its tags alone (the run died before saving the ID).
        for recorded in (failed, None):
            with self.subTest(recorded=recorded):
                self.reset()
                self.fake.add_volume(failed, size=34, tags={**OLD_TAGS, **self.run_tags()})
                self.fake.volumes[failed]['State'] = 'error'
                self.saved['reimage']['hosts'][NODE] = self.record(new=recorded)
                self.call(reimage.swap_in, NODE, untag=True)
                new, = set(self.fake.volumes) - {OLD}
                self.assertNotEqual(new, failed)
                self.assert_swapped_onto(new)
                calls = self.fake.calls
                made = self.operations().index('create-volume')
                # The failed volume goes, and another is made and available, before the tag comes off or the host stops.
                self.assertLess(calls.index(('delete-volume', '--volume-id', failed)), made)
                ready = calls.index(('wait', 'volume-available', '--filters', 'Name=volume-id,Values=' + new))
                untagged = calls.index(('delete-tags', '--resources', NODE, '--tags', 'Key=JudgeInstalledDigest'))
                self.assertLess(made, ready)
                self.assertLess(ready, untagged)
                self.assertLess(untagged, self.operations().index('stop-instances'))

    def test_a_volume_that_fails_while_it_is_made_leaves_the_host_running(self):
        self.fake.failing_creates = 1
        with self.assertRaisesRegex(ValueError, 'is error'):
            self.call(reimage.swap_in, NODE, untag=True)
        # Nothing was taken from the host: it runs on its own disk and keeps its digest tag.
        self.assertNotIn('stop-instances', self.operations())
        self.assertEqual(self.fake.instances[NODE]['State'], 'running')
        self.assertEqual(self.fake.instances[NODE]['Tags']['JudgeInstalledDigest'], DIGEST)
        self.assertEqual(self.fake.instances[NODE]['Devices'][DEVICE]['VolumeId'], OLD)
        # The next pass makes another volume and finishes the swap.
        self.call(reimage.swap_in, NODE, untag=True)
        self.assertEqual(self.fake.created, 2)
        new, = set(self.fake.volumes) - {OLD}
        self.assert_swapped_onto(new)

    def test_a_volume_being_deleted_is_not_adopted(self):
        going = 'vol-0123456789abcdef9'
        self.fake.add_volume(going, size=34, tags={**OLD_TAGS, **self.run_tags()})
        self.fake.volumes[going]['State'] = 'deleting'
        self.saved['reimage']['hosts'][NODE] = self.record()
        self.call(reimage.swap_in, NODE)
        self.assertEqual(self.fake.created, 1)
        new, = set(self.fake.volumes) - {OLD, going}
        self.assertEqual(self.fake.instances[NODE]['Devices'][DEVICE]['VolumeId'], new)
        self.assertFalse(any(going in call for call in self.fake.calls if call[0] != 'describe-volumes'))

    def test_a_new_volume_in_use_elsewhere_stops_the_swap_before_the_host(self):
        other, taken = 'i-0123456789abcdef1', 'vol-0123456789abcdef9'
        self.fake.add_instance(other)
        self.fake.add_volume(taken, size=34, tags=self.run_tags(), node=other, device='/dev/sdf')
        self.saved['reimage']['hosts'][NODE] = self.record(new=taken)
        before = self.ec2()
        with self.assertRaisesRegex(ValueError, 'is in-use'):
            self.call(reimage.swap_in, NODE, untag=True)
        self.assertEqual(self.ec2(), before)

    def test_a_root_this_run_did_not_record_is_refused_before_anything_changes(self):
        stranger = 'vol-0123456789abcdef9'
        self.saved['reimage']['hosts'][NODE] = self.record(old=stranger)
        self.fake.add_volume(stranger)
        before = self.ec2()
        with self.assertRaisesRegex(ValueError, 'did not record'):
            self.call(reimage.swap_in, NODE, untag=True)
        self.assertEqual(self.ec2(), before)
        self.assertEqual(set(self.operations()), {'describe-instances'})

    def test_a_resume_from_any_call_replaces_a_failed_volume_once(self):
        failed = 'vol-0123456789abcdef9'

        def start():
            self.reset()
            self.fake.add_volume(failed, size=34, tags={**OLD_TAGS, **self.run_tags()})
            self.fake.volumes[failed]['State'] = 'error'
            self.saved['reimage']['hosts'][NODE] = self.record(new=failed)
        start()
        self.call(reimage.swap_in, NODE, untag=True)
        expected, calls = (self.ec2(), self.saved), self.operations()
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                start()
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.swap_in, NODE, untag=True)
                self.fake.fail_at = None
                self.call(reimage.swap_in, NODE, untag=True)
                self.assertEqual((self.ec2(), self.saved), expected)
                self.assertEqual(self.fake.created, 1)

    def discarded(self):
        """What discard_new leaves: the host stopped without the new volume, and its record as before the swap."""
        self.assertEqual(self.fake.instances[NODE]['State'], 'stopped')
        self.assertEqual(set(self.fake.volumes), {OLD})
        self.assertEqual(self.saved['reimage']['hosts'], {NODE: self.record()})
        # The original volume is never detached, attached, deleted or retagged by a discard.
        self.assertFalse([call for call in self.fake.calls if OLD in ' '.join(call) and not call[0].startswith('describe')
                          and call[0] != 'wait'])

    def test_discard_new_takes_the_new_volume_off_and_deletes_it(self):
        self.call(reimage.swap_in, NODE, untag=True)
        first, = set(self.fake.volumes) - {OLD}
        old = copy.deepcopy(self.fake.volumes[OLD])
        swapped = copy.deepcopy((self.fake, self.saved))
        self.fake.calls.clear()
        self.call(reimage.discard_new, NODE)
        self.discarded()
        # The host is left without a root volume; its original stays as the swap left it, for delete-old-volumes.
        self.assertEqual(self.fake.instances[NODE]['Devices'], {})
        self.assertEqual(self.fake.volumes[OLD], old)
        self.assertEqual(self.operations().index('stop-instances') < self.operations().index('detach-volume')
                         < self.operations().index('delete-volume'), True)
        expected, calls = (self.ec2(), self.saved), self.operations()
        # Repeating it changes nothing more.
        self.fake.calls.clear()
        self.call(reimage.discard_new, NODE)
        self.assertEqual((self.ec2(), self.saved), expected)
        self.assertFalse({'stop-instances', 'detach-volume', 'delete-volume'} & set(self.operations()))
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                self.fake, self.saved = copy.deepcopy(swapped)
                self.fake.calls.clear()
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.discard_new, NODE)
                self.fake.fail_at = None
                self.call(reimage.discard_new, NODE)
                self.assertEqual((self.ec2(), self.saved), expected)
                self.discarded()
        # The next swap makes and attaches a fresh volume.
        self.fake, self.saved = copy.deepcopy(swapped)
        self.call(reimage.discard_new, NODE)
        self.call(reimage.swap_in, NODE, untag=True)
        second, = set(self.fake.volumes) - {OLD}
        self.assertNotEqual(second, first)
        self.assert_swapped_onto(second)
        self.assertEqual(self.fake.volumes[OLD], old)

    def test_discard_new_after_an_interrupted_swap_in_lets_the_swap_start_over(self):
        self.call(reimage.swap_in, NODE, untag=True)
        calls = self.operations()
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                self.reset()
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.swap_in, NODE, untag=True)
                self.fake.fail_at = None
                recorded = NODE in self.saved['reimage']['hosts']
                before = self.ec2()
                self.fake.calls.clear()
                self.call(reimage.discard_new, NODE)
                if recorded:
                    self.discarded()
                else:
                    # A host without a record was never touched by the swap, and is left alone.
                    self.assertEqual((self.ec2(), self.fake.calls), (before, []))
                self.call(reimage.swap_in, NODE, untag=True)
                new, = set(self.fake.volumes) - {OLD}
                self.assert_swapped_onto(new)
                self.assertEqual(self.fake.volumes[OLD]['State'], 'available')

    def test_swap_back_after_a_discard_restores_the_host(self):
        # The operator gives the run up after a redo: reimage-restore still finds the original volume.
        original = self.ec2()
        self.call(reimage.swap_in, NODE)
        self.call(reimage.discard_new, NODE)
        self.call(reimage.swap_back, NODE)
        self.assertEqual(self.ec2(), original)
        self.assertEqual(self.saved['reimage']['hosts'], {})

    def test_discard_new_refuses_a_volume_it_must_not_delete(self):
        other, taken = 'i-0123456789abcdef1', 'vol-0123456789abcdef9'
        self.fake.add_instance(other)
        self.fake.add_volume(taken, size=34, node=other, device='/dev/sdf')
        # A record that names the original volume as the new one, and a new volume another host uses.
        for new, message in ((OLD, 'original'), (taken, 'in-use')):
            with self.subTest(new=new):
                self.saved['reimage']['hosts'][NODE] = self.record(new=new)
                with self.assertRaisesRegex(ValueError, message):
                    self.call(reimage.discard_new, NODE)
                self.assertEqual(set(self.fake.volumes), {OLD, taken})
                self.assertNotIn('delete-volume', self.operations())
                self.assertNotIn('detach-volume', self.operations())

    def test_start_run_fixes_the_ami_and_the_snapshot_once(self):
        self.saved = {}
        self.call(reimage.start_run)
        run = self.saved['reimage']
        self.assertRegex(run['run'], '^[0-9a-f]{32}$')
        self.assertEqual(run, dict(run=run['run'], ami=AMI, snapshot=SNAPSHOT, hosts={}))
        self.assertEqual(self.operations(), ['get-parameter', 'describe-images'])
        before = copy.deepcopy(self.saved)
        self.fake.calls.clear()
        self.call(reimage.start_run)
        self.assertEqual(self.fake.calls, [])
        self.assertEqual(self.saved, before)

    def test_delete_old_volumes_skips_attached_and_untagged_volumes(self):
        def old(run=RUN, role='old'):
            return dict(JudgeReimageRun=run, JudgeReimageHost=NODE, JudgeReimageRole=role)
        volumes = ['vol-0123456789abcde%02x' % n for n in range(1, 8)]
        deletable, attached, other_run, untagged, new_role, unswapped, missing = volumes
        self.fake.add_instance('i-0123456789abcdef1')
        self.fake.add_volume(deletable, tags=old())
        self.fake.add_volume(attached, tags=old(), node='i-0123456789abcdef1', device='/dev/sdf')
        self.fake.add_volume(other_run, tags=old(run='f' * 32))
        self.fake.add_volume(untagged)
        self.fake.add_volume(new_role, tags=old(role='new'))
        self.fake.add_volume(unswapped, tags=old())
        self.saved['reimage']['hosts'] = {
            'i-0123456789abcd%03x' % n: dict(old=volume, new='vol-0fedcba98765432%02x' % n, device=DEVICE,
                                            swapped=volume != unswapped, started=volume != unswapped)
            for n, volume in enumerate(volumes)}
        self.assertEqual(self.call(reimage.delete_old_volumes), [deletable])
        self.assertEqual(self.saved['reimage']['deleted'], [deletable])
        self.assertEqual(self.saved['reimage']['kept'], {
            attached: 'volume is in-use', other_run: 'JudgeReimageRun is not this run', untagged: 'JudgeReimageRun is not this run',
            new_role: 'JudgeReimageRole is not old', unswapped: 'host not swapped', missing: 'volume not found'})
        self.assertEqual(set(self.fake.volumes), {OLD, attached, other_run, untagged, new_role, unswapped})
        before = (self.ec2(), self.saved)
        self.assertEqual(self.call(reimage.delete_old_volumes), [])
        self.assertEqual(self.operations().count('delete-volume'), 1)
        self.assertEqual((self.ec2(), self.saved), before)

    def test_delete_old_volumes_resumed_from_any_call_reports_the_volume_as_deleted(self):
        gone, attached = 'vol-0123456789abcde01', 'vol-0123456789abcde02'

        def start():
            self.reset()
            tags = dict(JudgeReimageRun=RUN, JudgeReimageHost=NODE, JudgeReimageRole='old')
            self.fake.add_instance('i-0123456789abcdef1')
            self.fake.add_volume(gone, tags=tags)
            self.fake.add_volume(attached, tags=tags, node='i-0123456789abcdef1', device='/dev/sdf')
            self.saved['reimage']['hosts'] = {
                'i-0123456789abcd%03x' % n: dict(old=volume, new='vol-0fedcba98765432%02x' % n, device=DEVICE, swapped=True, started=True)
                for n, volume in enumerate((gone, attached))}
        start()
        self.assertEqual(self.call(reimage.delete_old_volumes), [gone])
        expected, calls = (self.ec2(), self.saved), self.operations()
        self.assertEqual((self.saved['reimage']['deleted'], self.saved['reimage']['kept']), ([gone], {attached: 'volume is in-use'}))
        for index, after in self.interrupted(len(calls)):
            with self.subTest(index=index, call=calls[index], after=after):
                start()
                self.fake.fail_at, self.fake.fail_after = index, after
                with self.assertRaises(Crash):
                    self.call(reimage.delete_old_volumes)
                self.fake.fail_at = None
                self.call(reimage.delete_old_volumes)
                # A delete that took effect before the process died is not reported as a volume that was kept; the
                # fake, like EC2, would refuse a second delete of it.
                self.assertEqual((self.ec2(), self.saved), expected)

    def test_a_volume_that_vanished_without_a_delete_of_this_run_is_reported_as_kept(self):
        missing, going = 'vol-0123456789abcde01', 'vol-0123456789abcde02'
        self.fake.add_volume(going, tags=dict(JudgeReimageRun=RUN, JudgeReimageHost=NODE, JudgeReimageRole='old'))
        self.fake.volumes[going]['State'] = 'deleting'
        self.saved['reimage']['hosts'] = {
            'i-0123456789abcd%03x' % n: dict(old=volume, new='vol-0fedcba98765432%02x' % n, device=DEVICE, swapped=True, started=True)
            for n, volume in enumerate((missing, going))}
        # Nobody of this run sent a delete for them, so the run does not claim them.
        self.assertEqual(self.call(reimage.delete_old_volumes), [])
        self.assertEqual(self.saved['reimage']['deleted'], [])
        self.assertEqual(self.saved['reimage']['kept'], {missing: 'volume not found', going: 'volume is deleting'})
        # With the mark of a delete this run sent, both count as deleted.
        self.saved['reimage']['deleting'] = [missing, going]
        self.assertEqual(self.call(reimage.delete_old_volumes), [missing, going])
        self.assertEqual((self.saved['reimage']['deleted'], self.saved['reimage']['kept'], self.saved['reimage']['deleting']),
                         ([missing, going], {}, []))
        self.assertNotIn('delete-volume', self.operations())

    def test_check_config_rejects_bad_values(self):
        reimage.check_config(CONFIG)
        agent = CONFIG['reimage']['cloudwatch_agent']
        bad = [dict(volume_size=size) for size in (29, 201, 34.0, '34', True, None)] + \
            [dict(cloudwatch_agent=dict(agent, key=key)) for key in (
                'agents/' + 'b' * 63 + '/amazon-cloudwatch-agent.deb', 'agents/' + 'B' * 64 + '/amazon-cloudwatch-agent.deb',
                'x/agents/' + AGENT + '/amazon-cloudwatch-agent.deb', 'agents/' + AGENT + '/other.deb', None)] + \
            [dict(cloudwatch_agent=dict(agent, sha256='c' * 64)), dict(cloudwatch_agent=dict(key=agent['key']))]
        for change in bad:
            with self.subTest(change=change), self.assertRaises(ValueError):
                reimage.check_config(dict(CONFIG, reimage={**CONFIG['reimage'], **change}))
        for name in ('pool', 'release', 'runtime_archive'):
            with self.subTest(missing=name), self.assertRaises(ValueError):
                reimage.check_config({key: value for key, value in CONFIG.items() if key != name})

    def test_user_data_differences_ignores_lane_and_digest(self):
        template = 'echo ${region}\ncat > worker.env <<ENV\n${worker_environment}\nENV\n'

        def environment(queue, digest, role='burst'):
            return 'JUDGE_POOL_ROLE=' + role + '\nJUDGE_REQUEST_QUEUE_URL=' + queue + '\nJUDGE_RUNTIME_DIGEST=' + digest
        stored = reimage.render_user_data(template, REGION, environment('queue-a', 'sha256:' + 'c' * 64))
        self.assertEqual(stored, 'echo ap-northeast-1\ncat > worker.env <<ENV\n' + environment('queue-a', 'sha256:' + 'c' * 64) + '\nENV\n')
        self.assertEqual(reimage.render_user_data('${other} ${region}', REGION, ''), '${other} ap-northeast-1')
        self.assertEqual(reimage.user_data_differences(stored, reimage.render_user_data(template, REGION, environment('queue-b', DIGEST))), [])
        changed = reimage.render_user_data(template, REGION, environment('queue-b', DIGEST, role='primary'))
        self.assertEqual(reimage.user_data_differences(stored, changed), ['- JUDGE_POOL_ROLE=burst', '+ JUDGE_POOL_ROLE=primary'])

    def test_the_fake_refuses_what_ec2_refuses(self):
        self.fake.add_instance('i-0123456789abcdef1', zone='ap-northeast-1a')
        self.fake.add_volume('vol-0123456789abcdef1')
        refused = [('detach-volume', '--volume-id', OLD),  # the root of a running host
                   ('attach-volume', '--volume-id', OLD, '--instance-id', 'i-0123456789abcdef1', '--device', '/dev/sdf'),  # in use
                   ('attach-volume', '--volume-id', 'vol-0123456789abcdef1', '--instance-id', 'i-0123456789abcdef1', '--device', '/dev/sdf'),
                   ('delete-volume', '--volume-id', OLD),  # attached
                   ('create-tags', '--resources', OLD, '--tags', 'Key=aws:x,Value=y')]
        for operation, *args in refused:
            with self.subTest(operation=operation, args=args), self.assertRaises(AWSOperationError):
                self.fake(REGION, 'ec2', operation, *args)


class HostScriptTest(unittest.TestCase):
    def test_host_scripts_parse_and_carry_their_inputs(self):
        check = reimage.bootstrap_check_command(34)
        for shell in ('bash', 'sh'):
            subprocess.run([shell, '-n'], input=check, text=True, check=True)
        self.assertIn(str(int((34 * 1024 - 1024) * 0.95)), check)
        install = reimage.observability_command("https://example.com/a?x=1&y='2'", 'a' * 64, '{"agent": {}}', '#!/bin/bash\necho ok\n')
        for shell in ('bash', 'sh'):
            subprocess.run([shell, '-n'], input=install, text=True, check=True)
        self.assertIn(base64.b64encode(b'{"agent": {}}').decode(), install)
        self.assertIn(' ec2', install)
        with self.assertRaises(ValueError):
            reimage.observability_command('https://example.com/a', '$(id)', '{}', '')

    def run_check(self, shell, **stub):
        """Run the check script under shell with stub cloud-init, df, swapon and systemctl first on PATH."""
        good = dict(CI_OUT='status: done\n', CI_RC='0', DF_OUT='1M-blocks\n32102M\n', DF_RC='0', SW_OUT='', SW_RC='0', SYS_RC='0')
        good.update(stub)
        with tempfile.TemporaryDirectory() as directory:
            for name, out, rc in (('cloud-init', 'CI_OUT', 'CI_RC'), ('df', 'DF_OUT', 'DF_RC'), ('swapon', 'SW_OUT', 'SW_RC'),
                                  ('systemctl', None, 'SYS_RC')):
                path = Path(directory) / name
                path.write_text('#!/bin/sh\n' + ('printf %s "$' + out + '"\n' if out else '') + 'exit "$' + rc + '"\n')
                path.chmod(0o755)
            env = dict(good, PATH=directory + ':/usr/bin:/bin')
            return subprocess.run([shell], input=reimage.bootstrap_check_command(34), text=True, capture_output=True, env=env)

    def assert_passes_the_stubbed_checks(self, result):
        # /opt/judge/worker.env is read by absolute path and is the last check, so without it only that check may fail.
        # Its presence is pinned on the script text in test_bootstrap_check_reads_worker_env_last.
        if Path('/opt/judge/worker.env').is_file() and Path('/opt/judge/worker.env').stat().st_size:
            self.assertEqual(result.returncode, 0, result.stderr)
        else:
            self.assertEqual(result.returncode, 1)
            self.assertEqual(result.stderr, '/opt/judge/worker.env is missing or empty\n')

    def assert_fails_naming(self, result, reason):
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn(reason, result.stderr)
        self.assertNotIn('worker.env', result.stderr)

    def test_bootstrap_check_behaviour(self):
        for shell in ('sh', 'bash'):
            with self.subTest(shell=shell):
                run = lambda **stub: self.run_check(shell, **stub)
                self.assert_passes_the_stubbed_checks(run())
                self.assert_passes_the_stubbed_checks(run(CI_OUT='status: done\nextended_status: degraded done\n', CI_RC='2'))
                self.assert_passes_the_stubbed_checks(run(DF_OUT='1M-blocks\n99999M\n'))
                self.assert_fails_naming(run(CI_OUT='status: error\n', CI_RC='1'), 'status: error')
                self.assert_fails_naming(run(CI_OUT='status: running\n'), 'status: running')
                self.assert_fails_naming(run(CI_OUT='status: error\n'), 'status: error')
                self.assert_fails_naming(run(DF_OUT='1M-blocks\n32101M\n'), 'root file system')
                self.assert_fails_naming(run(DF_RC='1'), 'root file system')
                self.assert_fails_naming(run(DF_OUT=''), 'root file system')
                self.assert_fails_naming(run(DF_OUT='1M-blocks\nlots\n'), 'root file system')
                self.assert_fails_naming(run(SW_OUT='/dev/zram0\n'), 'swap')
                self.assert_fails_naming(run(SW_RC='1'), 'swap')
                self.assert_fails_naming(run(SYS_RC='3'), 'nftables')

    def test_bootstrap_check_reads_worker_env_last(self):
        check = reimage.bootstrap_check_command(34)
        self.assertIn('test -s /opt/judge/worker.env ||', check)
        self.assertGreater(check.index('/opt/judge/worker.env'), check.index('nftables'))
        self.assertNotIn('pipefail', check)

    def test_observability_command_pins_download_install_and_check(self):
        install = reimage.observability_command('https://example.com/a.deb', 'a' * 64, '{}', '#!/bin/bash\n')
        for text in ("curl --fail --silent --show-error --location --proto '=https'", 'bash install-observability.sh', 'a' * 64,
                     'systemctl is-active --quiet amazon-cloudwatch-agent', 'trap', 'rm -rf',
                     base64.b64encode(b'#!/bin/bash\n').decode()):
            self.assertIn(text, install)
        self.assertTrue(install.startswith('set -eu\n'))
        self.assertIn('install-observability.sh "$dir/agent.deb" ' + 'a' * 64 + ' "$dir/agent.json" ec2\n', install)
        self.assertIn("--output agent.deb 'https://example.com/a?x=1&y=2'", reimage.observability_command('https://example.com/a?x=1&y=2', 'a' * 64, '{}', ''))


if __name__ == '__main__':
    unittest.main()
