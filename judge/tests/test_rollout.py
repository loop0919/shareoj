import base64
import contextlib
import datetime
import hashlib
import io
import json
import os
import subprocess
from pathlib import Path
import sys
import tempfile
import time
import unittest
import unittest.mock
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import rollout
import test_reimage  # Its strict EC2 fake; the module, not its test case, so its tests are not loaded twice.
import verify

REQUIRE_RUNTIME_OBJECT = rollout.require_runtime_object  # The test classes patch the module attribute.


class PublishedFixture:
    """A fake S3 holding the archives and releases/published.json, for both test classes."""

    DIGEST = 'sha256:' + 'c' * 64

    def fake_s3(self, objects, published=None, published_at=1000):
        """Fake AWS for release cleanup; objects maps a key to its versions, published is the body of releases/published.json.

        The fake keeps using `objects` itself, so a test can upload to it later.
        """
        config = dict(region='test', account='123', api='api', bridge='bridge', bucket='bucket')
        deleted, written = [], []
        clock = [published_at]
        if published is not None:
            objects['releases/published.json'] = [dict(VersionId='pub', IsLatest=True, Size=1, LastModified=self.iso(published_at), Body=published)]
        def aws(region, service, operation, *args):
            if service == 'sts':
                return dict(Account='123')
            if service == 'lambda':
                variable = 'JUDGE_CPP_IMAGE' if args[-1] == 'api' else 'JUDGE_RUNTIME_DIGEST'
                return dict(Environment=dict(Variables={variable: self.DIGEST}))
            key = args[args.index('--key') + 1] if '--key' in args else None
            if operation == 'head-object':
                latest = next(v for v in objects[key] if v['IsLatest'])
                return dict(VersionId=latest['VersionId'], LastModified=latest['LastModified'])
            if operation == 'list-object-versions':
                prefix = args[args.index('--prefix') + 1]
                return dict(Versions=[dict(Key=k, **{n: v[n] for n in ('VersionId', 'IsLatest', 'Size', 'LastModified')})
                                      for k, versions in objects.items() if k.startswith(prefix) for v in versions])
            if operation == 'get-object':
                if key not in objects:
                    raise rollout.AWSOperationError('s3api get-object', 'An error occurred (NoSuchKey) when calling the GetObject operation')
                Path(args[-1]).write_text(next(v['Body'] for v in objects[key] if v['IsLatest']))
                return {}
            if operation == 'put-object':
                body = Path(args[args.index('--body') + 1]).read_text()
                written.append((key, json.loads(body)))
                # Every write of the record is later than the one before it.
                clock[0] += 1000
                objects[key] = [dict(VersionId='new', IsLatest=True, Size=1, LastModified=self.iso(clock[0]), Body=body)]
                return {}
            if operation == 'delete-objects':
                removed = json.loads(args[-1])['Objects']
                deleted.extend(removed)
                for item in removed:
                    objects[item['Key']] = [v for v in objects[item['Key']] if v['VersionId'] != item['VersionId']]
                    if not objects[item['Key']]:
                        del objects[item['Key']]
                return {}
            raise AssertionError(operation)
        return config, aws, deleted, written

    def iso(self, seconds):
        return datetime.datetime.fromtimestamp(seconds, datetime.timezone.utc).isoformat()

    def passed(self, release, runtime, live_at=2000):
        """The state of a passed rollout whose all-host API smoke passed at `live_at` (None: it never did)."""
        state = dict(status='passed', step='complete', releaseSHA256=release * 64, runtimeArchiveSHA256=runtime * 64, runtimeDigest=self.DIGEST)
        return state if live_at is None else dict(state, liveAt=live_at)

    def entry(self, release, runtime, live_at):
        return dict(release=release * 64, runtime=runtime * 64, liveAt=live_at)

    def release_versions(self, release, runtime, modified):
        return {f'releases/{release * 64}/worker.tar.gz': [dict(VersionId='r' + release, IsLatest=True, Size=10, LastModified=modified)],
                f'runtimes/{runtime * 64}/runtime.tar.gz': [dict(VersionId='t' + runtime, IsLatest=True, Size=100, LastModified=modified)]}

    def published_body(self, current, previous):
        """(release, runtime) or (release, runtime, liveAt); current went live at 1000 and previous at 500 unless given."""
        entry = lambda value, live_at: None if value is None else self.entry(*value[:2], value[2] if len(value) > 2 else live_at)
        return json.dumps(dict(current=entry(current, 1000), previous=entry(previous, 500)))


class RolloutTests(PublishedFixture, unittest.TestCase):
    def setUp(self):
        # The fake release files are not tarballs; the reference the real release carries is covered in test_deploy_ssm.
        patcher = patch.object(rollout, 'runtime_reference', return_value='e' * 64)
        patcher.start()
        self.addCleanup(patcher.stop)
        patcher = patch.object(rollout, 'require_runtime_object')
        patcher.start()
        self.addCleanup(patcher.stop)

    def test_rolling_additions_require_ready_reports_from_every_host(self):
        digest = 'sha256:' + 'a' * 64
        config = dict(region='test', bridge='bridge', api='api', nodes=['first', 'rest'],
                      runtimes=['python314'], publish_runtimes=['python314', 'whitespace13'])
        state = dict(runtimeDigest=digest, previousDigest='old')
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            reports = {}
            for index, node in enumerate(config['nodes']):
                run_id = str(index) * 32
                host = dict(runtimeDigest=digest, passedRuntimes=['python314-isolate', 'whitespace13-isolate'],
                            failedRuntimes=[], ready=True, runId=run_id)
                reports[node] = dict(host, hosts={node: host})
                (directory / ('verify-' + node)).mkdir()
            for fault in ('not-ready', 'missing-language', 'wrong-digest', 'missing-host', None):
                first, rest = json.loads(json.dumps([reports['first'], reports['rest']]))
                if fault == 'not-ready':
                    rest['hosts']['rest']['ready'] = False
                elif fault == 'missing-language':
                    rest['hosts']['rest']['passedRuntimes'] = ['python314-isolate']
                elif fault == 'wrong-digest':
                    rest['runtimeDigest'] = rest['hosts']['rest']['runtimeDigest'] = 'sha256:' + 'b' * 64
                elif fault == 'missing-host':
                    rest['hosts'] = {'other': rest['hosts']['rest']}
                for node, report in [('first', first), ('rest', rest)]:
                    (directory / ('verify-' + node) / 'report.json').write_text(json.dumps(report))
                with patch.object(rollout, 'update_env') as update, patch.object(rollout, 'sync_settings') as sync:
                    if fault:
                        with self.assertRaises(ValueError):
                            rollout.publish_rolling_runtimes(config, directory, state)
                        update.assert_not_called()
                        sync.assert_not_called()
                    else:
                        result = rollout.publish_rolling_runtimes(config, directory, state)
                        self.assertEqual(result['runtimes'], config['publish_runtimes'])
                        self.assertEqual([c.args[1] for c in update.call_args_list], ['bridge', 'api'])
                        self.assertTrue(all(c.args[2] == {'JUDGE_ENABLED_RUNTIMES': 'python314,whitespace13'} for c in update.call_args_list))
                        sync.assert_called_once_with(config, directory, digest, config['publish_runtimes'], previous='old')

    def test_bridge_only_checks_the_contest_and_leaves_the_lane_and_runtime_in_place(self):
        live = dict(nextContestWindowAt=None, requestQueueUrl='a', runtimeDigest='current',
                    previousRuntimeDigest='old', dispatchPaused=False, previousInFlight=0)
        with tempfile.TemporaryDirectory() as tmp, patch.object(rollout, 'database_status') as status, \
                patch.object(rollout, 'lanes', return_value=dict(active_url='a')), patch.object(rollout, 'aws') as aws, \
                patch.object(rollout, 'deploy_bridge') as deploy:
            directory = Path(tmp)
            package = directory / 'test.zip'
            package.write_bytes(b'bridge')
            config = dict(bridge_package=str(package), bridge='bridge', region='test', result_mapping='test')
            state = {}
            for blocked in (dict(nextContestWindowAt='2020-01-01T00:00:00Z'), dict(dispatchPaused=True), dict(requestQueueUrl='b')):
                status.return_value = {**live, **blocked}
                with self.assertRaises(ValueError):
                    rollout.bridge_only(config, directory, state)
            status.return_value = live
            aws.return_value = dict(State='Disabled', FunctionArn='function:bridge')
            with self.assertRaisesRegex(ValueError, 'result delivery'):
                rollout.bridge_only(config, directory, state)
            aws.return_value = dict(State='Enabled', FunctionArn='function:bridge')
            deploy.assert_not_called()
            status.side_effect = [live, dict(live, runtimeDigest='other'), live, live]
            with self.assertRaisesRegex(ValueError, 'runtimeDigest'):
                rollout.bridge_only(config, directory, state)
            self.assertEqual(rollout.verdict(directory)['verdict'], 'unfinished')
            deploy.reset_mock()
            rollout.bridge_only(config, directory, state)
            self.assertEqual(rollout.verdict(directory)['verdict'], 'passed')
            rollout.bridge_only(config, directory, state)
            package.write_bytes(b'changed')
            with self.assertRaisesRegex(ValueError, 'package changed'):
                rollout.bridge_only(config, directory, state)
            deploy.assert_called_once_with(config, directory, state, maintenance=False)

    def test_legacy_bridge_null_is_not_an_empty_database(self):
        def invoke(region, *args):
            Path(args[-1]).write_text('null')
            return {}
        with patch.object(rollout, 'aws', side_effect=invoke), self.assertRaises(ValueError):
            rollout.database_status(dict(region='test', bridge='bridge'))

    def test_empty_queue_does_not_hide_pending_database_rows(self):
        attributes = dict.fromkeys(('ApproximateNumberOfMessages', 'ApproximateNumberOfMessagesNotVisible', 'ApproximateNumberOfMessagesDelayed'), '0')
        statuses = [dict(pending=1, undispatched=1)] + [dict(pending=0, undispatched=0)] * 3
        with patch.object(rollout, 'database_status', side_effect=statuses) as status, \
                patch.object(rollout, 'aws', return_value=dict(Attributes=attributes)), patch.object(rollout.time, 'sleep'):
            rollout.wait_empty(dict(region='test', queues=['queue']))
            self.assertEqual(status.call_count, 4)

    def test_lanes_follow_the_live_bridge(self):
        config = dict(region='test', bridge='bridge', queues=['qa', 'r', 'da', 'dr'], request_queue_b='qb')
        for url, expected in [('qb', dict(active='b', active_url='qb', standby_url='qa')),
                              ('qa', dict(active='a', active_url='qa', standby_url='qb'))]:
            bridge = dict(Environment=dict(Variables=dict(JUDGE_REQUEST_QUEUE_URL=url)))
            with patch.object(rollout, 'aws', return_value=bridge):
                self.assertEqual(rollout.lanes(config), expected)
        bridge = dict(Environment=dict(Variables=dict(JUDGE_REQUEST_QUEUE_URL='other')))
        with patch.object(rollout, 'aws', return_value=bridge), self.assertRaises(ValueError):
            rollout.lanes(config)

    def test_lanes_without_a_second_queue(self):
        config = dict(region='test', bridge='bridge', queues=['qa', 'r', 'da', 'dr'])
        bridge = dict(Environment=dict(Variables=dict(JUDGE_REQUEST_QUEUE_URL='qa')))
        with patch.object(rollout, 'aws', return_value=bridge):
            self.assertEqual(rollout.lanes(config), dict(active='a', active_url='qa', standby_url=None))
        self.assertEqual(rollout.all_queues(config), config['queues'])

    def test_wait_empty_watches_both_lanes(self):
        config = dict(region='test', queues=['qa', 'r', 'da', 'dr'], request_queue_b='qb')
        def attributes(region, service, operation, *args):
            busy = args[args.index('--queue-url') + 1] == 'qb'
            return dict(Attributes=dict(ApproximateNumberOfMessages='1' if busy else '0',
                                        ApproximateNumberOfMessagesNotVisible='0', ApproximateNumberOfMessagesDelayed='0'))
        with patch.object(rollout, 'database_status', return_value=dict(pending=0, undispatched=0)), \
                patch.object(rollout, 'aws', side_effect=attributes), \
                patch.object(rollout.time, 'monotonic', side_effect=[0, 1, 2, 4000]), patch.object(rollout.time, 'sleep'):
            with self.assertRaises(TimeoutError):
                rollout.wait_empty(config)

    def test_preflight_syncs_the_lane_before_terraform(self):
        config = dict(region='test', account='1', api_url='https://x', runtimes=['python314'], smoke_runtime='python314',
                      nodes=['i-0123456789abcdef0'], queues=['qa', 'r', 'da', 'dr'], request_queue_b='qb', bridge='bridge',
                      bucket='bucket', result_mapping='m', dispatch_rule='rule', worker_alarms=['alarm'],
                      repository='o/r', github_environment='dev')
        arns = {'qa': 'arn:qa', 'qb': 'arn:qb', 'r': 'arn:r', 'da': 'arn:da', 'dr': 'arn:dr'}
        def aws(region, service, operation, *args):
            if operation == 'get-caller-identity':
                return dict(Account='1')
            if operation == 'get-function-configuration':
                return dict(FunctionArn='arn:bridge', Environment=dict(Variables=dict(JUDGE_REQUEST_QUEUE_URL='qb', JUDGE_JOB_BUCKET='bucket')))
            if operation == 'get-event-source-mapping':
                return dict(FunctionArn='arn:bridge', EventSourceArn='arn:r')
            if operation == 'list-targets-by-rule':
                return dict(Targets=[dict(Arn='arn:bridge')])
            if operation == 'get-queue-attributes':
                url = args[args.index('--queue-url') + 1]
                dead = 'arn:da' if url in ('qa', 'qb') else 'arn:dr'
                return dict(Attributes=dict(QueueArn=arns[url], RedrivePolicy=json.dumps(dict(deadLetterTargetArn=dead))))
            if operation == 'describe-alarms':
                return dict(MetricAlarms=[dict(AlarmName='alarm')])
            return dict(InstanceInformationList=[dict(PingStatus='Online')])
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            for path in ('infra/api/.terraform', 'infra/judge/.terraform'):
                (root / path).mkdir(parents=True)
            tfvars = root / 'infra/judge/zz-rollout.auto.tfvars.json'
            tfvars.write_text('{"request_lane":"a","worker_count":2}')
            seen = []
            def command(*args):
                if args[0] == 'terraform':
                    seen.append(json.loads(tfvars.read_text()))
                return '[]'
            with patch.object(rollout, 'ROOT', root), patch.object(rollout, 'aws', side_effect=aws), \
                    patch.object(rollout, 'run', side_effect=command):
                rollout.preflight(config)
            self.assertEqual(seen, [dict(request_lane='b', worker_count=2)] * 2)
            # A standby lane that does not redrive to the request dead letter queue is refused.
            arns['da'], arns['dr'] = 'arn:dr', 'arn:da'
            with patch.object(rollout, 'ROOT', root), patch.object(rollout, 'aws', side_effect=aws), \
                    patch.object(rollout, 'run', side_effect=command), self.assertRaises(ValueError):
                rollout.preflight(config)

    def test_sync_lane_changes_only_the_lane_and_settings_can_carry_it(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            (root / 'infra/judge').mkdir(parents=True)
            path = root / 'infra/judge/zz-rollout.auto.tfvars.json'
            with patch.object(rollout, 'ROOT', root):
                rollout.sync_lane({}, 'b')
                self.assertEqual(json.loads(path.read_text()), dict(request_lane='b'))
                path.write_text('{"request_lane":"a","worker_count":2}')
                rollout.sync_lane({}, 'b')
                self.assertEqual(json.loads(path.read_text()), dict(request_lane='b', worker_count=2))
                (root / 'infra/api').mkdir(parents=True)
                (root / 'run').mkdir()
                values = {}
                def command(*args):
                    if args[2] == 'set':
                        values[args[3]] = args[args.index('--body') + 1]
                        return ''
                    return json.dumps([dict(name=n, value=v) for n, v in values.items()])
                config = dict(repository='o/r', github_environment='dev')
                with patch.object(rollout, 'run', side_effect=command):
                    rollout.sync_settings(config, root / 'run', 'sha256:fixed', ['python314'], lane='a')
            self.assertEqual(json.loads(path.read_text())['request_lane'], 'a')
            self.assertEqual(json.loads(path.read_text())['worker_count'], 2)
            self.assertNotIn('request_lane', json.loads((root / 'infra/api/zz-rollout.auto.tfvars.json').read_text()))

    def test_settings_sync_keeps_a_lane_written_after_the_backup(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            for path in ('infra/api', 'infra/judge', 'run'):
                (root / path).mkdir(parents=True)
            tfvars = root / 'infra/judge/zz-rollout.auto.tfvars.json'
            tfvars.write_text('{"worker_count":2}')
            values = {}
            def command(*args):
                if args[2] == 'set':
                    values[args[3]] = args[args.index('--body') + 1]
                    return ''
                return json.dumps([dict(name=n, value=v) for n, v in values.items()])
            config = dict(repository='o/r', github_environment='dev')
            with patch.object(rollout, 'ROOT', root), patch.object(rollout, 'run', side_effect=command):
                rollout.sync_settings(config, root / 'run', 'sha256:one', ['python314'], lane='a')
                rollout.sync_lane(config, 'b')
                rollout.sync_settings(config, root / 'run', 'sha256:two', ['python314'])
            self.assertEqual(json.loads(tfvars.read_text()),
                             dict(worker_count=2, request_lane='b', runtime_digest='sha256:two', enabled=True,
                                  enabled_runtimes=['python314']))

    def test_prepare_drains_before_stopping_workers(self):
        events = []
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            package = directory / 'bridge.zip'
            package.write_bytes(b'package')
            digest = base64.b64encode(hashlib.sha256(b'package').digest()).decode()
            config = dict(region='test', api='api', bridge='bridge', bridge_package=str(package), nodes=['mi-a', 'mi-b'], worker_alarms=['alarm'])
            def aws(region, service, operation, *args):
                if operation == 'get-function-configuration':
                    return dict(CodeSha256=digest, Timeout=0)
                if operation == 'describe-alarms':
                    return dict(MetricAlarms=[dict(AlarmName='alarm', ActionsEnabled=True)])
                return {}
            receipt = dict(runId='a' * 32, instances=config['nodes'], commands={})
            with patch.object(rollout, 'preflight'), patch.object(rollout, 'backup_lambda'), \
                    patch.object(rollout, 'aws', side_effect=aws), patch.object(rollout, 'database_status'), \
                    patch.object(rollout, 'update_env', side_effect=lambda *a: events.append('pause')), \
                    patch.object(rollout, 'wait_empty', side_effect=lambda *a: events.append('drain')), \
                    patch.object(rollout, 'delivery', side_effect=lambda *a: events.append('disable')), \
                    patch.object(rollout.time, 'sleep'), patch.object(rollout, 'new_run', return_value=receipt), \
                    patch.object(rollout, 'submit', side_effect=lambda *a: events.append('stop')), \
                    patch.object(rollout, 'collect', return_value=0):
                state = {}
                rollout.prepare(config, directory, state)
            self.assertEqual(events, ['pause', 'drain', 'disable', 'drain', 'stop', 'stop'])
            self.assertTrue(state['prepared'])
            self.assertEqual(state['alarm_actions'], {'alarm': True})

    def test_prepare_also_stops_retired_hosts(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            package = directory / 'bridge.zip'
            package.write_bytes(b'package')
            digest = base64.b64encode(hashlib.sha256(b'package').digest()).decode()
            config = dict(region='test', api='api', bridge='bridge', bridge_package=str(package),
                          nodes=['i-0123456789abcdef0'], retire_nodes=['mi-a', 'mi-b'], worker_alarms=['alarm'])
            def aws(region, service, operation, *args):
                if operation == 'get-function-configuration':
                    return dict(CodeSha256=digest, Timeout=0)
                if operation == 'describe-alarms':
                    return dict(MetricAlarms=[dict(AlarmName='alarm', ActionsEnabled=True)])
                return {}
            stopped = []
            with patch.object(rollout, 'preflight'), patch.object(rollout, 'backup_lambda'), \
                    patch.object(rollout, 'aws', side_effect=aws), patch.object(rollout, 'database_status'), \
                    patch.object(rollout, 'update_env'), patch.object(rollout, 'wait_empty'), patch.object(rollout, 'delivery'), \
                    patch.object(rollout.time, 'sleep'), \
                    patch.object(rollout, 'new_run', side_effect=lambda d, r, nodes, p: dict(runId='a' * 32, instances=nodes, commands={})), \
                    patch.object(rollout, 'submit', side_effect=lambda d, receipt, node, script: stopped.append(node)), \
                    patch.object(rollout, 'collect', return_value=0):
                rollout.prepare(config, directory, {})
            self.assertEqual(stopped, ['i-0123456789abcdef0', 'mi-a', 'mi-b'])

    def test_enabled_retired_worker_blocks_finish(self):
        commands = {}
        with tempfile.TemporaryDirectory() as name, \
                patch.object(rollout, 'new_run', side_effect=lambda d, r, nodes, p: dict(runId='a' * 32, instances=nodes, commands={})), \
                patch.object(rollout, 'submit', side_effect=lambda d, receipt, node, script: commands.setdefault(node, script)), \
                patch.object(rollout, 'collect', return_value=1):
            rollout.retired_workers_stopped(dict(region='test'), Path(name))
            with self.assertRaises(RuntimeError):
                rollout.retired_workers_stopped(dict(region='test', retire_nodes=['mi-a']), Path(name))
        self.assertIn('systemctl is-enabled', commands['mi-a'])
        subprocess.run(['bash', '-n', '-c', commands['mi-a']], check=True)

    def pool_aws(self, states, calls):
        def aws(region, service, operation, *args):
            calls.append((operation, *args))
            if operation == 'describe-instances':
                return dict(Reservations=[dict(Instances=[dict(InstanceId=node, State=dict(Name=state))]) for node, state in states.items()])
            if operation == 'describe-instance-information':
                return dict(InstanceInformationList=[dict(PingStatus='Online')] * len(states))
            return {}
        return aws

    def test_pool_must_match_deployment_targets(self):
        calls = []
        config = dict(region='test', pool='judge-dev', nodes=['i-0123456789abcdef0', 'i-0123456789abcdef1'])
        with patch.object(rollout, 'aws', side_effect=self.pool_aws({'i-0123456789abcdef0': 'running'}, calls)), \
                patch.object(rollout, 'run') as run, self.assertRaises(ValueError):
            rollout.ensure_pool(config)
        self.assertEqual([c[0] for c in calls], ['describe-instances'])
        run.assert_not_called()

    def test_pool_hosts_are_held_started_and_online_before_maintenance(self):
        calls, waits = [], []
        states = {'i-0123456789abcdef0': 'running', 'i-0123456789abcdef1': 'stopped', 'i-0123456789abcdef2': 'stopping'}
        config = dict(region='test', pool='judge-dev', nodes=list(states))
        with patch.object(rollout, 'aws', side_effect=self.pool_aws(states, calls)), \
                patch.object(rollout, 'run', side_effect=lambda *args: waits.append(args[3]) or calls.append(('wait', args[3]))):
            rollout.ensure_pool(config)
        self.assertEqual([c[0] for c in calls], ['describe-instances', 'create-tags', 'wait', 'start-instances', 'wait', 'describe-instance-information'])
        self.assertTrue(calls[1][-1].startswith('Key=JudgeMaintenanceHoldUntil,Value=20'))
        self.assertEqual(calls[3][2:], ('i-0123456789abcdef1', 'i-0123456789abcdef2'))
        self.assertEqual(waits, ['instance-stopped', 'instance-running'])
        with patch.object(rollout, 'aws') as aws:
            rollout.ensure_pool(dict(region='test', nodes=['mi-a']))
        aws.assert_not_called()

    def test_settings_failure_never_enables_delivery_or_publishes(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            digest = 'sha256:' + 'a' * 64
            host = dict(runtimeDigest=digest, passedRuntimes=['python314-isolate'], failedRuntimes=[], ready=True, runId='b' * 32)
            report = {**host, 'hosts': {'mi-a': host, 'mi-b': host}}
            report_path = directory / 'report.json'
            report_path.write_text(json.dumps(report))
            config = dict(region='test', api='api', bridge='bridge', nodes=['mi-a', 'mi-b'], runtimes=['python314'])
            with patch.object(rollout, 'update_env') as update, patch.object(rollout, 'wait_empty'), \
                    patch.object(rollout, 'aws', return_value=dict(Timeout=0)), patch.object(rollout.time, 'sleep'), \
                    patch.object(rollout, 'healthy_workers'), patch.object(rollout, 'database_status', return_value=dict(runtimeDigest=digest)), \
                    patch.object(rollout, 'sync_settings', side_effect=RuntimeError('denied')), patch.object(rollout, 'delivery') as delivery:
                with self.assertRaises(RuntimeError):
                    rollout.finish(config, directory, dict(prepared=True), report_path)
            delivery.assert_not_called()
            updates = [c.args[2] for c in update.call_args_list if c.args[1] == config['api']]
            update.assert_any_call('test', 'bridge', dict(JUDGE_RUNTIME_DIGEST=digest, JUDGE_ENABLED_RUNTIMES='python314'))
            self.assertFalse(any(v.get('JUDGE_ENABLED_RUNTIMES') == 'python314' for v in updates))

    def test_failure_repauses_admission_and_records_recovery_state(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            package = root / 'package'
            package.write_bytes(b'fixed')
            config = dict(account='123', region='test', api='api', release=str(package), bridge_package=str(package))
            config_path = root / 'config.json'
            config_path.write_text(json.dumps(config))
            directory = root / 'run'
            directory.mkdir()
            (directory / 'state.json').write_text(json.dumps(dict(prepared=True, maintenance=True)))
            argv = ['rollout.py', 'finish', '--config', str(config_path), '--run-dir', str(directory)]
            with patch.object(sys, 'argv', argv), patch.object(rollout, 'ROOT', root), patch.object(rollout.os, 'chdir'), \
                    patch.object(rollout, 'LOG_DIRECTORY', None), patch.object(rollout, 'aws', return_value=dict(Account='123')), \
                    patch.object(rollout, 'update_env') as update:
                with self.assertRaises(ValueError):
                    rollout.main()  # Missing --report is a failure, never an implicit publication.
            self.assertEqual(update.call_args.args[2]['JUDGE_ENABLED_RUNTIMES'], 'none')
            state = json.loads((directory / 'state.json').read_text())
            self.assertEqual(state['status'], 'failed')
            self.assertTrue(state['admissionPaused'])

    def run_finish(self, count=3, state=None, **extra):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            digest = 'sha256:' + 'a' * 64
            host = dict(runtimeDigest=digest, passedRuntimes=['python314-isolate'], failedRuntimes=[], ready=True, runId='b' * 32)
            report_path = directory / 'report.json'
            nodes = ['i-0123456789abcdef' + str(i) for i in range(count)]
            report_path.write_text(json.dumps({**host, 'hosts': dict.fromkeys(nodes, host)}))
            config = dict(region='test', api='api', bridge='bridge', nodes=nodes, runtimes=['python314'],
                          smoke_runtime='python314', api_url='https://test.invalid', **extra)
            calls, events = [], []
            def command(*args):
                calls.append(args)
                if 'judge/smoke-api.py' in args:
                    Path(args[args.index('--report') + 1]).write_text('{"status":"passed"}')
                return ''
            def aws(region, service, operation, *args):
                events.append((operation, *args))
                return dict(Timeout=0)
            catalog = io.BytesIO(b'{"maintenance":false,"items":[{"id":"python314"}]}')
            with patch.object(rollout, 'update_env'), patch.object(rollout, 'wait_empty'), \
                    patch.object(rollout, 'aws', side_effect=aws), patch.object(rollout.time, 'sleep'), \
                    patch.object(rollout, 'healthy_workers', side_effect=lambda *a: events.append(('healthy',) + a[3:])), \
                    patch.object(rollout, 'database_status', return_value=dict(runtimeDigest=digest)), \
                    patch.object(rollout, 'sync_settings'), patch.object(rollout, 'delivery', side_effect=lambda *a: events.append(('delivery',))), \
                    patch.object(rollout.urllib.request, 'urlopen', return_value=catalog), patch.object(rollout, 'run', side_effect=command):
                state = dict(prepared=True, alarm_actions={'enabled': True, 'disabled': False}, **(state or {}))
                rollout.finish(config, directory, state, report_path)
            return state, calls, events, nodes, digest

    def test_finish_reaches_complete_only_after_api_smoke_and_state_refresh(self):
        state, calls, events, nodes, _ = self.run_finish()
        self.assertEqual(state['status'], 'passed')
        self.assertEqual(state['step'], 'complete')
        self.assertFalse(state['maintenance'])
        self.assertFalse(state['admissionPaused'])
        self.assertFalse(any(e[0] == 'create-tags' for e in events))
        smoke = next(args for args in calls if 'judge/smoke-api.py' in args)
        self.assertEqual([smoke[i + 1] for i, arg in enumerate(smoke) if arg == '--instance'], nodes)
        plans = [args for args in calls if args[0] == 'terraform' and 'plan' in args]
        self.assertEqual(len(plans), 2)
        self.assertTrue(all('-refresh-only' in args for args in plans))

    def test_finish_restores_the_alarms_after_delivery_and_applies_each_refreshed_plan(self):
        _, calls, events, _, _ = self.run_finish()
        alarms = [e for e in events if e[0].endswith('-alarm-actions')]
        self.assertEqual(alarms, [('enable-alarm-actions', '--alarm-names', 'enabled'),
                                  ('disable-alarm-actions', '--alarm-names', 'disabled')])
        self.assertLess(events.index(('delivery',)), events.index(alarms[0]))
        terraform = [args for args in calls if args[0] == 'terraform']
        self.assertEqual([args[1:3] for args in terraform], [('-chdir=infra/api', 'plan'), ('-chdir=infra/api', 'apply'),
                                                             ('-chdir=infra/judge', 'plan'), ('-chdir=infra/judge', 'apply')])
        for plan, apply in zip(terraform[::2], terraform[1::2]):
            self.assertEqual(plan[3:5], ('-input=false', '-refresh-only'))
            self.assertEqual(apply[3:], ('-input=false', plan[5].removeprefix('-out=')))
            self.assertTrue(plan[5].endswith(plan[1].removeprefix('-chdir=').replace('/', '-') + '.tfplan'))

    def test_finish_tags_the_pool_after_health_and_releases_the_hold(self):
        state, _, events, nodes, digest = self.run_finish(pool='judge-dev')
        names = [e[0] for e in events]
        tags = [e for e in events if e[0] == 'create-tags']
        self.assertEqual(tags[0], ('create-tags', '--resources', *nodes, '--tags', 'Key=JudgeInstalledDigest,Value=' + digest))
        self.assertLess(names.index('healthy'), names.index('create-tags'))
        self.assertLess(names.index('create-tags'), names.index('delivery'))
        self.assertTrue(tags[1][-1].startswith('Key=JudgeMaintenanceHoldUntil,Value=20'))
        self.assertTrue(state['maintenanceHoldReleased'])

    def test_finish_passes_instances_only_with_several_hosts(self):
        for count in (1, 2):
            with self.subTest(count=count):
                state, calls, _, nodes, _ = self.run_finish(count=count)
                smoke = next(args for args in calls if 'judge/smoke-api.py' in args)
                self.assertEqual([smoke[i + 1] for i, arg in enumerate(smoke) if arg == '--instance'],
                                 nodes if count > 1 else [])
                self.assertEqual(state['apiReport'], smoke[smoke.index('--report') + 1])
                self.assertEqual((state['status'], state['step']), ('passed', 'complete'))

    def test_release_cleanup_keeps_only_published_worker_version(self):
        active_key = f'releases/{"a" * 64}/worker.tar.gz'
        old_key = f'releases/{"b" * 64}/worker.tar.gz'
        objects = {
            active_key: [dict(VersionId='active', IsLatest=True, Size=10, LastModified='2026-09-21'),
                         dict(VersionId='duplicate', IsLatest=False, Size=10, LastModified='2026-09-20')],
            old_key: [dict(VersionId='old', IsLatest=True, Size=20, LastModified='2026-09-19')],
            'releases/bridge.zip': [dict(VersionId='bridge', IsLatest=True, Size=30, LastModified='2026-09-18')],
            f'runtimes/{"1" * 64}/runtime.tar.gz': [dict(VersionId='t1', IsLatest=True, Size=100, LastModified='2026-09-21')],
        }
        config, aws, deleted, _ = self.fake_s3(objects, self.published_body(('a', '1'), None))
        state = dict(status='passed', step='complete', releaseSHA256='a' * 64, runtimeArchiveSHA256='1' * 64, runtimeDigest=self.DIGEST)
        with patch.object(rollout, 'aws', side_effect=aws):
            self.assertEqual(rollout.prune_worker_releases(config, state), (2, 30))
        self.assertEqual(deleted, [dict(Key=active_key, VersionId='duplicate'), dict(Key=old_key, VersionId='old')])

    # @ADR-0050
    def test_prune_keeps_the_current_and_previous_versions(self):
        objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-20'),
                   **self.release_versions('c', '3', '2026-09-21')}
        config, aws, deleted, _ = self.fake_s3(objects, self.published_body(('c', '3'), ('b', '2')))
        state = dict(status='passed', step='complete', releaseSHA256='c' * 64, runtimeArchiveSHA256='3' * 64, runtimeDigest=self.DIGEST)
        with patch.object(rollout, 'aws', side_effect=aws):
            self.assertEqual(rollout.prune_worker_releases(config, state), (2, 110))
        self.assertEqual(deleted, [dict(Key=f'releases/{"a" * 64}/worker.tar.gz', VersionId='ra'),
                                   dict(Key=f'runtimes/{"1" * 64}/runtime.tar.gz', VersionId='t1')])

    def test_first_publication_has_no_previous(self):
        objects = {**self.release_versions('e', '9', '2026-09-10'), **self.release_versions('a', '1', '2026-09-21')}
        config, aws, deleted, written = self.fake_s3(objects)
        state = self.passed('a', '1')
        with patch.object(rollout, 'aws', side_effect=aws):
            self.assertEqual(rollout.record_published(config, state), dict(current=self.entry('a', '1', 2000), previous=None))
            self.assertEqual(rollout.prune_worker_releases(config, state), (2, 110))
        self.assertEqual(written, [('releases/published.json', dict(current=self.entry('a', '1', 2000), previous=None))])
        self.assertEqual(deleted, [dict(Key=f'releases/{"e" * 64}/worker.tar.gz', VersionId='re'),
                                   dict(Key=f'runtimes/{"9" * 64}/runtime.tar.gz', VersionId='t9')])
        self.assertEqual(sorted(objects), sorted([f'releases/{"a" * 64}/worker.tar.gz', f'runtimes/{"1" * 64}/runtime.tar.gz', 'releases/published.json']))

    def test_republishing_the_same_release_keeps_the_previous_one(self):
        objects = {**self.release_versions('a', '1', '2026-09-20'), **self.release_versions('b', '2', '2026-09-21')}
        config, aws, _, written = self.fake_s3(objects, self.published_body(('b', '2'), ('a', '1')))
        state = self.passed('b', '2')
        with patch.object(rollout, 'aws', side_effect=aws):
            self.assertEqual(rollout.record_published(config, state), json.loads(self.published_body(('b', '2'), ('a', '1'))))
        self.assertEqual(written, [])

    def test_publishing_a_new_pair_moves_the_current_one_to_previous(self):
        objects = {**self.release_versions('b', '2', '2026-09-21'), **self.release_versions('c', '3', '2026-09-22')}
        # The record object was written long after this run went live (a late retry of the run before it): the entries'
        # own times decide, not the object's.
        config, aws, _, written = self.fake_s3(objects, self.published_body(('b', '2'), ('a', '1')), published_at=9000)
        with patch.object(rollout, 'aws', side_effect=aws):
            rollout.record_published(config, self.passed('c', '3'))
        self.assertEqual(written[-1][1], json.loads(self.published_body(('c', '3', 2000), ('b', '2', 1000))))

    def test_a_release_that_keeps_the_runtime_keeps_one_runtime_archive(self):
        objects = {**self.release_versions('a', '1', '2026-09-20'), **self.release_versions('b', '1', '2026-09-21'),
                   **self.release_versions('c', '1', '2026-09-22')}
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('b', '1'), ('a', '1')))
        state = self.passed('c', '1')
        with patch.object(rollout, 'aws', side_effect=aws):
            rollout.record_published(config, state)
            rollout.prune_worker_releases(config, state)
        self.assertEqual(written[-1][1], json.loads(self.published_body(('c', '1', 2000), ('b', '1', 1000))))
        self.assertEqual(deleted, [dict(Key=f'releases/{"a" * 64}/worker.tar.gz', VersionId='ra')])
        self.assertIn(f'runtimes/{"1" * 64}/runtime.tar.gz', objects)

    def test_prune_deletes_nothing_when_published_json_is_malformed(self):
        objects = {**self.release_versions('a', '1', '2026-09-20'), **self.release_versions('b', '2', '2026-09-21')}
        state = dict(status='passed', step='complete', releaseSHA256='b' * 64, runtimeArchiveSHA256='2' * 64, runtimeDigest=self.DIGEST)
        current = self.entry('b', '2', 1000)
        for body in ('not json', '[]', json.dumps(dict(current=dict(release='b' * 64), previous=None)),
                     json.dumps(dict(current=current)),
                     # Entries carry the time they went live; nothing was deployed with the shape before it.
                     json.dumps(dict(current=dict(release='b' * 64, runtime='2' * 64), previous=None)),
                     json.dumps(dict(current=dict(current, liveAt='1000'), previous=None)),
                     json.dumps(dict(current=dict(current, liveAt=True), previous=None)),
                     json.dumps(dict(current=dict(current, liveAt=float('nan')), previous=None)),
                     json.dumps(dict(current=current, previous=dict(release='a' * 64, runtime='1' * 64))),
                     json.dumps(dict(current=dict(current, extra=1), previous=None)),
                     self.published_body(('a', '1'), None)):
            with self.subTest(body=body):
                config, aws, deleted, written = self.fake_s3(dict(objects), body)
                with patch.object(rollout, 'aws', side_effect=aws), self.assertRaises(ValueError):
                    rollout.prune_worker_releases(config, state)
                self.assertEqual(deleted, [])
                if body != self.published_body(('a', '1'), None):
                    with patch.object(rollout, 'aws', side_effect=aws), self.assertRaises(ValueError):
                        rollout.record_published(config, state)
                    self.assertEqual(written, [])

    def test_release_cleanup_refuses_newer_upload(self):
        objects = {**self.release_versions('a', '1', '2026-09-21'), **self.release_versions('b', '2', '2026-09-22')}
        config, aws, deleted, _ = self.fake_s3(objects, self.published_body(('a', '1'), None))
        state = dict(status='passed', step='complete', releaseSHA256='a' * 64, runtimeArchiveSHA256='1' * 64, runtimeDigest=self.DIGEST)
        with patch.object(rollout, 'aws', side_effect=aws), self.assertRaises(ValueError):
            rollout.prune_worker_releases(config, state)
        self.assertEqual(deleted, [])

    def test_release_cleanup_error_keeps_successful_rollout(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state = dict(status='passed', step='complete', releaseSHA256='a' * 64)
            with patch.object(rollout, 'record_published'), \
                    patch.object(rollout, 'prune_worker_releases', side_effect=RuntimeError('temporary AWS error')):
                rollout.cleanup_after_success({}, directory, state)
            saved = json.loads((directory / 'state.json').read_text())
            self.assertEqual(saved['status'], 'passed')
            self.assertEqual(saved['releasePruneError'], 'temporary AWS error')
            self.assertNotIn('releasePruned', saved)

    def test_a_run_that_never_went_live_on_every_host_writes_nothing(self):
        objects = {**self.release_versions('a', '1', '2026-09-20'), **self.release_versions('b', '2', '2026-09-21')}
        # Reverted, failed before its all-host smoke, or passed by a version that stamped no time: none has liveAt.
        for changes in (dict(status='reverted', step='reverted'), dict(status='failed', step='prepare-rest'), {}):
            with self.subTest(changes=changes), tempfile.TemporaryDirectory() as name:
                config, aws, deleted, written = self.fake_s3(dict(objects), self.published_body(('a', '1'), None))
                state = {**self.passed('b', '2', live_at=None), **changes}
                with patch.object(rollout, 'aws', side_effect=aws), self.assertRaisesRegex(ValueError, 'liveAt'):
                    rollout.cleanup_after_success(config, Path(name), state, strict=True)
                self.assertEqual((deleted, written), ([], []))
                self.assertNotIn('publishedRecorded', state)

    def test_a_live_run_that_did_not_pass_is_recorded_but_prunes_nothing(self):
        objects = {**self.release_versions('e', '9', '2026-09-10'), **self.release_versions('a', '1', '2026-09-20'),
                   **self.release_versions('b', '2', '2026-09-21')}
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('a', '1'), None))
        state = dict(self.passed('b', '2'), status='failed', step='switch-watch-failed')
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws):
            # prune on such a run records what is live, then refuses to delete and says so.
            with self.assertRaisesRegex(ValueError, 'recorded in published.json.*nothing was deleted'):
                rollout.cleanup_after_success(config, Path(name), state, strict=True)
            self.assertEqual(written, [('releases/published.json', json.loads(self.published_body(('b', '2', 2000), ('a', '1', 1000))))])
            self.assertEqual(deleted, [])
            self.assertTrue(state['publishedRecorded'])
            self.assertNotIn('releasePruned', state)
            # Repeating it writes nothing more, and still deletes nothing.
            with self.assertRaisesRegex(ValueError, 'nothing was deleted'):
                rollout.cleanup_after_success(config, Path(name), state, strict=True)
            self.assertEqual((len(written), deleted), (1, []))
            # Called directly, the pruning keeps its own check.
            with self.assertRaisesRegex(ValueError, 'passed and complete'):
                rollout.prune_worker_releases(config, state)
            self.assertEqual(deleted, [])

    def test_an_older_run_cannot_take_the_published_record_back(self):
        objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-21'),
                   **self.release_versions('f', '3', '2026-09-20')}
        # Live before the recorded one, at the same moment, and never: the last gets its own message.
        for live_at, message in ((900, 'went live later'), (1000, 'went live later'), (None, 'liveAt')):
            with self.subTest(liveAt=live_at), tempfile.TemporaryDirectory() as name:
                config, aws, deleted, written = self.fake_s3(dict(objects), self.published_body(('b', '2'), ('a', '1')))
                with patch.object(rollout, 'aws', side_effect=aws), self.assertRaisesRegex(ValueError, message) as caught:
                    rollout.cleanup_after_success(config, Path(name), self.passed('f', '3', live_at=live_at), strict=True)
                self.assertEqual((deleted, written), ([], []))
                if live_at is None:
                    self.assertNotIn('later', str(caught.exception))

    def test_a_stale_run_of_the_previous_pair_cannot_take_the_record_back(self):
        objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-21')}
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('b', '2'), ('a', '1')))
        # The run that made A live, retried after B: its pair is the recorded previous, and its time is A's own.
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws), \
                self.assertRaisesRegex(ValueError, 'went live later'):
            rollout.cleanup_after_success(config, Path(name), self.passed('a', '1', live_at=500), strict=True)
        self.assertEqual((deleted, written), ([], []))

    def test_going_back_to_the_previous_version_swaps_the_record(self):
        objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-21')}
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('b', '2'), ('a', '1')))
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws):
            rollout.cleanup_after_success(config, Path(name), self.passed('a', '1', live_at=2000), strict=True)
        self.assertEqual(written[-1][1], json.loads(self.published_body(('a', '1', 2000), ('b', '2', 1000))))
        self.assertEqual(deleted, [])

    def test_a_live_rollback_to_a_mixed_pair_is_recorded(self):
        objects = {**self.release_versions('a', '1', '2026-09-16'), **self.release_versions('b', '2', '2026-09-19'),
                   **self.release_versions('c', '3', '2026-09-21')}
        # The runtime 2 archive was uploaded before the release B worker that is live again.
        objects[f'runtimes/{"2" * 64}/runtime.tar.gz'][0]['LastModified'] = '2026-09-17'
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('c', '3'), ('b', '2')))
        state = self.passed('b', '3', live_at=2000)
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws):
            rollout.cleanup_after_success(config, Path(name), state, strict=True)
        self.assertEqual(written[-1][1], json.loads(self.published_body(('b', '3', 2000), ('c', '3', 1000))))
        self.assertTrue(state['publishedRecorded'])
        self.assertEqual(deleted, [dict(Key=f'releases/{"a" * 64}/worker.tar.gz', VersionId='ra'),
                                   dict(Key=f'runtimes/{"1" * 64}/runtime.tar.gz', VersionId='t1'),
                                   dict(Key=f'runtimes/{"2" * 64}/runtime.tar.gz', VersionId='t2')])

    def test_two_missed_records_end_the_same_in_either_order(self):
        objects = {**self.release_versions('d', '7', '2026-09-18'), **self.release_versions('f', '8', '2026-09-19'),
                   **self.release_versions('a', '1', '2026-09-21')}
        start = self.published_body(('d', '7'), None)
        z, a = self.passed('f', '8', live_at=2000), self.passed('a', '1', live_at=3000)
        # Oldest first: each takes its place.
        config, aws, _, written = self.fake_s3(dict(objects), start)
        with patch.object(rollout, 'aws', side_effect=aws):
            rollout.record_published(config, z)
            rollout.record_published(config, a)
        self.assertEqual(written[-1][1], json.loads(self.published_body(('a', '1', 3000), ('f', '8', 2000))))
        # Newest first: the older run is refused, and the record keeps naming the live pair.
        config, aws, _, written = self.fake_s3(dict(objects), start)
        with patch.object(rollout, 'aws', side_effect=aws):
            rollout.record_published(config, a)
            with self.assertRaisesRegex(ValueError, 'went live later'):
                rollout.record_published(config, z)
        self.assertEqual([body['current'] for _, body in written], [self.entry('a', '1', 3000)])

    def test_checkpoint_stamps_no_time(self):
        with tempfile.TemporaryDirectory() as name, contextlib.redirect_stdout(io.StringIO()):
            directory, state = Path(name), {}
            rollout.checkpoint(directory, state, 'complete', status='passed')
            self.assertEqual(state, dict(step='complete', status='passed'))

    def test_the_live_time_is_stamped_once_and_saved(self):
        with tempfile.TemporaryDirectory() as name:
            directory, state = Path(name), dict(step='api-smoke')
            with patch.object(rollout.time, 'time', return_value=1234.5):
                rollout.mark_live(directory, state)
            with patch.object(rollout.time, 'time', return_value=9999.0):
                rollout.mark_live(directory, state)
            self.assertEqual(state['liveAt'], 1234.5)
            self.assertEqual(json.loads((directory / 'state.json').read_text()), dict(step='api-smoke', liveAt=1234.5))

    def test_recording_inside_the_run_never_fails_it(self):
        with tempfile.TemporaryDirectory() as name, contextlib.redirect_stdout(io.StringIO()) as printed:
            directory = Path(name)
            # A run without a release (an OS-only rolling) has nothing to record.
            state = dict(liveAt=2000)
            with patch.object(rollout, 'record_published') as record:
                rollout.record_live(dict(), directory, state)
            record.assert_not_called()
            self.assertEqual(state, dict(liveAt=2000))
            state = dict(liveAt=2000, releaseSHA256='a' * 64)
            with patch.object(rollout, 'record_published', side_effect=RuntimeError('S3 is down')):
                rollout.record_live(dict(), directory, state)
            self.assertEqual((state['step'], state['publishRecordError']), ('record-published', 'S3 is down'))
            self.assertNotIn('publishedRecorded', state)
            self.assertIn('publication record pending: S3 is down', printed.getvalue())
            self.assertEqual(json.loads((directory / 'state.json').read_text()), state)
            # A later success clears the error, and a recorded run does not record again.
            with patch.object(rollout, 'record_published') as record:
                rollout.record_live(dict(), directory, state)
                rollout.record_live(dict(), directory, state)
            self.assertEqual(record.call_count, 1)
            self.assertTrue(state['publishedRecorded'])
            self.assertNotIn('publishRecordError', state)
            self.assertEqual(json.loads((directory / 'state.json').read_text()), state)

    def test_cleanup_retries_a_record_the_run_could_not_write(self):
        objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-21')}
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('a', '1'), None))
        state = dict(self.passed('b', '2'), publishRecordError='S3 is down')
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws), contextlib.redirect_stdout(io.StringIO()):
            rollout.cleanup_after_success(config, Path(name), state)
        self.assertEqual(written[-1][1], json.loads(self.published_body(('b', '2', 2000), ('a', '1', 1000))))
        self.assertTrue(state['publishedRecorded'] and state['releasePruned'])
        self.assertNotIn('publishRecordError', state)

    def test_finish_records_the_live_pair_before_the_state_refresh(self):
        seen = []

        def record(config, state):
            seen.append((state['step'], state['liveAt'], state.get('status')))
        before = time.time()
        with patch.object(rollout, 'record_published', side_effect=record):
            state, calls, _, _, _ = self.run_finish(state=dict(releaseSHA256='a' * 64, runtimeArchiveSHA256='1' * 64))
        self.assertEqual(len(seen), 1)
        step, live_at, status = seen[0]
        # Recorded once the API smoke over every host passed, while the run is not yet passed.
        self.assertEqual((step, status), ('record-published', 'running'))
        self.assertGreaterEqual(live_at, before)
        self.assertEqual((state['status'], state['step'], state['liveAt']), ('passed', 'complete', live_at))
        self.assertTrue(state['publishedRecorded'])
        self.assertNotIn('completedAt', state)
        # A failure to record leaves the run passed.
        with patch.object(rollout, 'record_published', side_effect=RuntimeError('S3 is down')):
            state, _, _, _, _ = self.run_finish(state=dict(releaseSHA256='a' * 64, runtimeArchiveSHA256='1' * 64))
        self.assertEqual((state['status'], state['step'], state['publishRecordError']), ('passed', 'complete', 'S3 is down'))
        self.assertNotIn('publishedRecorded', state)
        # Without a release there is nothing to record, but the time is stamped all the same.
        with patch.object(rollout, 'record_published') as untouched:
            state, _, _, _, _ = self.run_finish()
        untouched.assert_not_called()
        self.assertIn('liveAt', state)

    def test_a_digest_that_is_no_longer_live_blocks_the_record(self):
        objects = self.release_versions('a', '1', '2026-09-19')
        config, aws, deleted, written = self.fake_s3(objects)
        state = {**self.passed('a', '1'), 'runtimeDigest': 'sha256:' + 'd' * 64}
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws), \
                self.assertRaisesRegex(ValueError, 'not the published one'):
            rollout.cleanup_after_success(config, Path(name), state, strict=True)
        self.assertEqual((deleted, written), ([], []))

    def test_a_recorded_run_does_not_rewrite_the_record(self):
        objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-21')}
        config, aws, deleted, written = self.fake_s3(objects, self.published_body(('b', '2'), ('a', '1')))
        state = {**self.passed('a', '1', live_at=5000), 'publishedRecorded': True}
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws), self.assertRaises(ValueError):
            rollout.cleanup_after_success(config, Path(name), state, strict=True)
        self.assertEqual((deleted, written), ([], []))

    def test_three_rollouts_keep_the_live_version_and_the_one_before(self):
        objects = self.release_versions('a', '1', '2026-09-19')
        config, aws, deleted, written = self.fake_s3(objects)
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws):
            rollout.cleanup_after_success(config, Path(name), self.passed('a', '1'), strict=True)
            objects.update(self.release_versions('b', '2', '2026-09-20'))
            rollout.cleanup_after_success(config, Path(name), self.passed('b', '2', live_at=4000), strict=True)
            self.assertEqual(deleted, [])
            objects.update(self.release_versions('c', '3', '2026-09-21'))
            rollout.cleanup_after_success(config, Path(name), self.passed('c', '3', live_at=6000), strict=True)
        self.assertEqual(sorted(objects), sorted([f'releases/{r * 64}/worker.tar.gz' for r in 'bc'] + [f'runtimes/{r * 64}/runtime.tar.gz' for r in '23']
                                                 + ['releases/published.json']))
        self.assertEqual(json.loads(objects['releases/published.json'][0]['Body']), json.loads(self.published_body(('c', '3', 6000), ('b', '2', 4000))))

    def test_an_upload_newer_than_the_published_release_blocks_the_cleanup(self):
        for newer in (self.release_versions('d', '4', '2026-09-22'), {f'runtimes/{"4" * 64}/runtime.tar.gz': [
                dict(VersionId='t4', IsLatest=True, Size=100, LastModified='2026-09-22')]}):
            with self.subTest(newer=sorted(newer)):
                objects = {**self.release_versions('a', '1', '2026-09-19'), **self.release_versions('b', '2', '2026-09-21'), **newer}
                config, aws, deleted, _ = self.fake_s3(objects, self.published_body(('b', '2'), ('a', '1')))
                with patch.object(rollout, 'aws', side_effect=aws), self.assertRaises(ValueError):
                    rollout.prune_worker_releases(config, self.passed('b', '2'))
                self.assertEqual(deleted, [])

    def test_a_malformed_record_keeps_the_rollout_passed(self):
        objects = self.release_versions('a', '1', '2026-09-19')
        config, aws, deleted, written = self.fake_s3(objects, 'not json')
        state = self.passed('a', '1')
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=aws), \
                patch('sys.stderr', new_callable=io.StringIO):
            rollout.cleanup_after_success(config, Path(name), state)
        self.assertEqual(state['status'], 'passed')
        self.assertIn('published.json', state['releasePruneError'])
        self.assertEqual((deleted, written), ([], []))

    def test_release_cleanup_records_the_publication_before_pruning(self):
        with tempfile.TemporaryDirectory() as name:
            calls = []
            state = dict(status='passed', step='complete', releaseSHA256='a' * 64)
            with patch.object(rollout, 'record_published', side_effect=lambda *a: calls.append('record')), \
                    patch.object(rollout, 'prune_worker_releases', side_effect=lambda *a: calls.append('prune') or (0, 0)):
                rollout.cleanup_after_success({}, Path(name), state)
            self.assertEqual(calls, ['record', 'prune'])

    def test_settings_sync_checks_github_and_keeps_previous_local_values(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            for path in ('infra/api', 'infra/judge', 'run'):
                (root / path).mkdir(parents=True)
            previous = root / 'infra/judge/zz-rollout.auto.tfvars.json'
            previous.write_text('{"runtime_digest":"old","worker_count":2}')
            values = {}
            def command(*args):
                if args[2] == 'set':
                    values[args[3]] = args[args.index('--body') + 1]
                    return ''
                return json.dumps([dict(name=name, value=value) for name, value in values.items()])
            config = dict(repository='owner/repo', github_environment='dev', nodes=['i-0a', 'i-0b', 'i-0c'])
            with patch.object(rollout, 'ROOT', root), patch.object(rollout, 'run', side_effect=command):
                rollout.sync_settings(config, root / 'run', 'sha256:fixed', ['python314'])
                # A resumed sync merges into the saved original, not into its own earlier output.
                rollout.sync_settings(config, root / 'run', 'sha256:fixed', ['python314'])
            self.assertEqual(json.loads(previous.read_text()),
                             dict(runtime_digest='sha256:fixed', enabled=True, enabled_runtimes=['python314'], worker_count=2))
            backup = json.loads((root / 'run/infra-judge-variables.json').read_text())
            self.assertEqual(json.loads(backup['content'])['runtime_digest'], 'old')

    def test_fresh_worker_health_command_parses_without_touching_hosts(self):
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), \
                patch.object(rollout, 'submit') as submit, patch.object(rollout, 'collect', return_value=0):
            rollout.healthy_workers(dict(region='test', nodes=['mi-a', 'mi-b']), Path(name), 'sha256:' + 'a' * 64)
            self.assertEqual(submit.call_count, 2)
            script = submit.call_args.args[-1]
            subprocess.run(['bash', '-n'], input=script, text=True, check=True)
            compile(script.split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<worker health>', 'exec')

    def test_worker_health_ignores_judge_code_failures_but_not_platform_failures(self):
        digest = 'sha256:' + 'a' * 64
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), \
                patch.object(rollout, 'submit') as submit, patch.object(rollout, 'collect', return_value=0):
            rollout.healthy_workers(dict(region='test', nodes=['mi-a']), Path(name), digest)
        code = compile(submit.call_args.args[-1].split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<worker health>', 'exec')

        def check(*failures):
            journal = '\n'.join(json.dumps(event) for event in [dict(event='worker_started'), *failures])
            outputs = {'MainPID': '42\n', 'InvocationID': 'abc\n'}
            def check_output(args, text=False):
                return journal if args[0] == 'journalctl' else outputs[args[4]]
            host = type(sys)('host')
            host.verify_assets = lambda: digest
            with patch.dict(sys.modules, host=host), patch.object(sys, 'argv', ['-', digest]), \
                    patch('subprocess.check_output', side_effect=check_output), patch('subprocess.run'), \
                    patch.object(Path, 'read_bytes', return_value=b'JUDGE_RUNTIME_DIGEST=' + digest.encode() + b'\0'), \
                    patch('builtins.print'):
                exec(code, {'__name__': '__main__'})

        check(dict(event='failure', category='judge_code', reason='checker_execution_failed', verdict='JE'))
        for category in ('platform', 'unknown'):
            with self.assertRaisesRegex(SystemExit, 'worker reported failures'):
                check(dict(event='failure', category=category, reason='x'))

    def test_worker_health_can_require_the_lane(self):
        digest, url = 'sha256:' + 'a' * 64, 'https://sqs.ap-northeast-1.amazonaws.com/123456789012/judge-dev-judge-requests-b'
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), \
                patch.object(rollout, 'submit') as submit, patch.object(rollout, 'collect', return_value=0):
            rollout.healthy_workers(dict(region='test', nodes=['mi-a']), Path(name), digest, url)
        script = submit.call_args.args[-1]
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        self.assertIn(digest + ' ' + url + " <<'PY'", script)
        code = compile(script.split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<worker health>', 'exec')

        def check(queue):
            journal = json.dumps(dict(event='worker_started'))
            outputs = {'MainPID': '42\n', 'InvocationID': 'abc\n'}
            host = type(sys)('host')
            host.verify_assets = lambda: digest
            environ = b'JUDGE_RUNTIME_DIGEST=' + digest.encode() + b'\0JUDGE_REQUEST_QUEUE_URL=' + queue.encode() + b'\0'
            with patch.dict(sys.modules, host=host), patch.object(sys, 'argv', ['-', digest, url]), \
                    patch('subprocess.check_output', side_effect=lambda args, text=False: journal if args[0] == 'journalctl' else outputs[args[4]]), \
                    patch('subprocess.run'), patch.object(Path, 'read_bytes', return_value=environ), patch('builtins.print'):
                exec(code, {'__name__': '__main__'})

        check(url)
        # A worker idling on the lane the bridge does not send to is no capacity.
        with self.assertRaisesRegex(SystemExit, 'another request queue'):
            check(url.removesuffix('-b'))

    def test_finish_checks_the_workers_on_the_live_lane(self):
        lane = dict(active='b', active_url='qb', standby_url='qa')
        with patch.object(rollout, 'lanes', return_value=lane):
            _, _, events, _, digest = self.run_finish(request_queue_b='qb')
        self.assertIn(('healthy', 'qb'), events)
        # A configuration with one request queue checks no lane, as before.
        _, _, events, _, _ = self.run_finish()
        self.assertIn(('healthy', None), events)

    def run_main(self, root, action, config, state=None, patches=None, options=()):
        """Run main() for `action` (with further command-line `options`) against the fakes in `patches`; returns stdout."""
        config_path = root / 'config.json'
        config_path.write_text(json.dumps(config))
        directory = root / 'run'
        directory.mkdir(exist_ok=True)
        if state is not None:
            (directory / 'state.json').write_text(json.dumps(state))
        argv = ['rollout.py', action, '--config', str(config_path), '--run-dir', str(directory), *options]
        with contextlib.ExitStack() as stack:
            for patcher in (patch.object(sys, 'argv', argv), patch.object(rollout, 'ROOT', root), patch.object(rollout.os, 'chdir'),
                            patch.object(rollout, 'LOG_DIRECTORY', None)):
                stack.enter_context(patcher)
            for name, fake in (patches or {}).items():
                stack.enter_context(patch.object(rollout, name, side_effect=fake))
            output = stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
            rollout.main()
        return output.getvalue()

    def test_run_starts_every_host_on_the_live_lane(self):
        # A worker.env can name the other lane (rolling-revert leaves the prepared burst so); run must not keep it there.
        for second, expected in (('qb', 'qb'), (None, None)):
            with self.subTest(second=second), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', bridge='bridge', release=str(artifact), bridge_package=str(artifact),
                              nodes=['mi-a', 'mi-b'], bucket='bucket', queues=['qa', 'r', 'da', 'dr'],
                              **({} if second is None else dict(request_queue_b=second)))
                directory = root / 'run'
                for path in ('install-1', 'install-2', 'verify'):
                    (directory / path).mkdir(parents=True)
                (directory / 'verify/receipt.json').write_text('{"phase":"smoke"}')
                starts = []

                def aws(region, service, operation, *args):
                    if operation == 'get-caller-identity':
                        return dict(Account='123')
                    variables = dict(JUDGE_ENABLED_RUNTIMES='none') if args[-1] == 'api' else dict(JUDGE_REQUEST_QUEUE_URL='qb')
                    return dict(Environment=dict(Variables=variables))
                self.run_main(root, 'run', config, dict(prepared=True), dict(
                    aws=aws, ensure_pool=lambda c, hold: None, wait_empty=lambda c: None, run=lambda *a: '',
                    start_workers=lambda v, request_queue=None: starts.append((v.name, request_queue)),
                    finish=lambda c, d, s, report: None))
                self.assertEqual(starts, [('verify', expected)])

    def test_a_rolling_refused_by_its_configuration_starts_no_host(self):
        # An old pause-era run directory saved a configuration without request_queue_b.
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            artifact = root / 'artifact'
            artifact.write_bytes(b'x')
            config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact), pool='judge-dev')
            pool = []
            with self.assertRaisesRegex(ValueError, 'a rolling update needs request_queue_b'):
                self.run_main(root, 'rolling', config, dict(step='drain', status='failed'), dict(
                    aws=lambda *a: dict(Account='123'), ensure_pool=lambda c, hold: pool.append(hold)))
            self.assertEqual(pool, [])


class Interrupted(Exception):
    pass


class Interrupt(list):
    """An event list that stops the run right after the first event starting with `at`, like a killed process."""

    def __init__(self, at=None):
        super().__init__()
        self.at = at

    def append(self, event):
        super().append(event)
        if self.at is not None and event[:len(self.at)] == self.at:
            self.at = None
            raise Interrupted(event)


class RollingTests(PublishedFixture, unittest.TestCase):
    def setUp(self):
        # The fake release files are not tarballs; the reference the real release carries is covered in test_deploy_ssm.
        patcher = patch.object(rollout, 'runtime_reference', return_value='e' * 64)
        patcher.start()
        self.addCleanup(patcher.stop)
        patcher = patch.object(rollout, 'require_runtime_object')
        patcher.start()
        self.addCleanup(patcher.stop)

    first, primary, other = 'i-0123456789abcdef1', 'i-0123456789abcdef0', 'i-0123456789abcdef2'
    old, new = 'sha256:' + 'a' * 64, 'sha256:' + 'b' * 64
    window = 'revert is only possible between the lane switch and the old worker stop'
    reimage = dict(volume_size=34, cloudwatch_agent=dict(key='agents/' + 'd' * 64 + '/amazon-cloudwatch-agent.deb', sha256='d' * 64))
    # The real guard, kept before any test patches it; it reads the faked bridge status.
    contest_guard = staticmethod(rollout.contest_guard)

    def live_lambdas(self, url='qa'):
        """The live Lambda environments; update_env writes to them and the bridge status reads them."""
        return dict(bridge=dict(JUDGE_RUNTIME_DIGEST=self.old, JUDGE_PREVIOUS_RUNTIME_DIGEST='', JUDGE_REQUEST_QUEUE_URL=url,
                                JUDGE_ENABLED_RUNTIMES='python314'),
                    api=dict(JUDGE_CPP_IMAGE=self.old, JUDGE_ENABLED_RUNTIMES='python314'))

    def run_rolling(self, state=None, events=None, live=None, directory=None, queues=None, in_flight=(0,), requeued=0,
                    prepared=None, action=None, clock=None, purges=None, watch=None, contest_at=None, extra=None, s3=None,
                    instance_tags=None, **overrides):
        """Run rolling (or another action) against fakes; lane a is 'qa' (queues[0]) and lane b is 'qb' (request_queue_b).

        Pass the same live, queues, clock and purges to a resumed run: they are the AWS side, which outlives a process.
        A run in a directory that already holds state.json resumes from that file, as the command does.
        `contest_at` is the bridge's next contest window; `extra` replaces any fake; `s3` (the aws fake of fake_s3) answers
        the account and S3 calls; `instance_tags` maps a host to its JudgeInstalledDigest tag (None: no tag) where it is
        not the published digest.
        """
        events = [] if events is None else events
        prepared = prepared or self.new
        config = dict(region='test', api='api', bridge='bridge', pool='judge-dev', nodes=[self.primary, self.first, self.other],
                      worker_alarms=['alarm'], runtimes=['python314'], queues=['qa', 'r', 'da', 'dr'], request_queue_b='qb')
        config = {key: value for key, value in {**config, **overrides}.items() if value is not None}
        state = {} if state is None else state
        if directory and (directory / 'state.json').exists():
            # A resumed process knows only what the stopped one saved, so a change that was never saved must not
            # carry over in the caller's dict.
            saved = json.loads((directory / 'state.json').read_text())
            state.clear()
            state.update(saved)
        live = self.live_lambdas() if live is None else live
        queues = {} if queues is None else queues
        counted, clock = [], [0.0] if clock is None else clock
        purges = {} if purges is None else purges

        def aws(region, service, operation, *args):
            if s3 is not None and service in ('sts', 's3api'):
                return s3(region, service, operation, *args)
            if operation == 'get-function-configuration':
                variables = live[args[args.index('--function-name') + 1]]
                return dict(Environment=dict(Variables=dict(variables)), Timeout=120)
            if operation == 'describe-instances':
                tags = {} if instance_tags is None else instance_tags
                digests = {node: tags.get(node, self.old) for node in args[args.index('--instance-ids') + 1:]}
                return dict(Reservations=[dict(Instances=[
                    dict(InstanceId=node, Tags=[] if digest is None else [dict(Key='JudgeInstalledDigest', Value=digest)])
                    for node, digest in digests.items()])])
            if operation == 'describe-alarms':
                return dict(MetricAlarms=[dict(AlarmName='alarm', ActionsEnabled=True)])
            if operation == 'purge-queue':
                url = args[args.index('--queue-url') + 1]
                # SQS rejects a second purge of the same queue within 60 seconds.
                if url in purges and clock[0] - purges[url] < 60:
                    raise RuntimeError('PurgeQueueInProgress')
                purges[url] = clock[0]
                queues.pop(url, None)
            events.append((operation, *args))
            return {}

        def update_env(region, function, changes, remove=()):
            live[function].update(changes)
            for name in remove:
                live[function].pop(name, None)
            events.append(('env', function, changes))

        def requeue(config, digest):
            # The bridge requeues only its current previous digest.
            if digest != live['bridge']['JUDGE_PREVIOUS_RUNTIME_DIGEST']:
                raise RuntimeError('bridge did not requeue the previous digest')
            events.append(('requeue', digest))
            return requeued

        def prepare_hosts(config, directory, state, nodes, label, expected_digest=None):
            events.append(('prepare', label, tuple(nodes), expected_digest))
            verification = directory / ('verify-' + label)
            verification.mkdir(exist_ok=True)
            host = dict(runtimeDigest=prepared, passedRuntimes=['python314-isolate'], failedRuntimes=[], ready=True, runId='a' * 32)
            (verification / 'report.json').write_text(json.dumps(dict(host, hosts=dict.fromkeys(nodes, host))))
            state.setdefault('packages', 'c' * 64)
            return verification

        def queue_counts(config, url):
            counted.append(url)
            events.append(('count', url))
            return queues.get(url, 0)

        def status(config):
            bridge = live['bridge']
            # in_flight[k] is what the bridge reports at the (k+1)-th check of the previous lane.
            checks = counted.count(state.get('previousQueue'))
            return dict(kind='judge-deployment-status', pending=0, undispatched=0, dispatchPaused=False, nextContestWindowAt=contest_at,
                        runtimeDigest=bridge['JUDGE_RUNTIME_DIGEST'], previousRuntimeDigest=bridge['JUDGE_PREVIOUS_RUNTIME_DIGEST'],
                        requestQueueUrl=bridge['JUDGE_REQUEST_QUEUE_URL'],
                        previousInFlight=in_flight[min(max(checks - 1, 0), len(in_flight) - 1)])

        def sleep(seconds):
            events.append(('sleep', seconds))
            clock[0] += seconds

        def reimage_hosts(config, directory, state, nodes, label, untag=False):
            # Like swap_in, each host is recorded as swapped and started, and saved.
            for node in nodes:
                state['reimage']['hosts'][node] = dict(swapped=True, started=True)
            rollout.save(directory / 'state.json', state)
            events.append(('reimage', label, tuple(nodes), untag))

        def swap_back(config, state, node, persist):
            # Like reimage.swap_back: the host record goes, and is saved, as its last act; a host without one is left
            # alone, and a state without a reimage block raises KeyError.
            if state['reimage']['hosts'].pop(node, None) is not None:
                persist()
            events.append(('swap-back', node))

        def discard_new(config, state, node, persist):
            # Like reimage.discard_new: the record goes back to what it was before the swap, and is saved.
            state['reimage']['hosts'][node].update(new=None, swapped=False, started=False)
            persist()
            events.append(('discard', node))

        fakes = dict(
            preflight=lambda c: events.append(('preflight',)), pool_bursts=lambda c: [self.first, self.other], aws=aws,
            update_env=update_env, deploy_bridge=lambda *a, **k: events.append(('bridge-code',)),
            # A guard that checks only the bridge's fields, not the contest window, is recorded apart.
            contest_guard=lambda c, window=True: events.append(('contest',) if window else ('contest-fields',)),
            ssm_step=lambda d, step, c, nodes, script: events.append(('ssm', step, tuple(nodes))),
            prepare_hosts=prepare_hosts, database_status=status, queue_counts=queue_counts,
            set_dispatch=lambda c, d, s, paused: events.append(('dispatch', paused)), requeue=requeue,
            standby_ready=lambda c, d, node, url: events.append(('standby', node, url)),
            lane_worker_ready=lambda c, d, nodes, url, digest=None, **k: events.append(('ready', tuple(nodes), url, digest)),
            start_workers=lambda v, request_queue=None: events.append(('start', v.name, request_queue)),
            sync_settings=lambda c, d, digest, runtimes, **k: events.append(('sync', digest, k.get('previous'), k.get('lane'))),
            api_smoke=lambda c, d, nodes: events.append(('api', tuple(nodes))) or d / 'api.json',
            healthy_workers=lambda c, d, digest, queue=None: events.append(('healthy', digest)),
            run=lambda *a: events.append(('cmd',) + a[:3]),
            # Root volume swaps; a dotted name is patched on that module of rollout.
            reimage_hosts=reimage_hosts, wait_ssm_online=lambda region, nodes: events.append(('online', tuple(nodes))),
            plan_gate=lambda d: events.append(('plan-gate',)), reimage_preflight=lambda c: events.append(('reimage-preflight',)),
            # The hosts no rollout has installed a worker on; none unless a test adds one.
            new_hosts=lambda c, d, nodes: [],
            **{'reimage.start_run': lambda c, s, persist: s.setdefault('reimage', dict(run='r', hosts={})),
               'reimage.delete_old_volumes': lambda c, s, persist: events.append(('delete-old',)) or [],
               'reimage.swap_back': swap_back, 'reimage.discard_new': discard_new},
            # By default the watcher is silent and passes; `watch` replaces any of these.
            **{'start_watch': lambda c, d, s: object(), 'stop_watch': lambda h, d: dict(status='passed', maxWaitMs=1200),
               'collect_stale_watch': lambda c, d, s: None, 'wait_for_baseline': lambda h, d: None,
               'abort_watch': lambda c, d, s, h: None, **(watch or {})})
        fakes.update(extra or {})
        with contextlib.ExitStack() as stack:
            name = stack.enter_context(tempfile.TemporaryDirectory())
            stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
            for function, fake in fakes.items():
                module, _, attribute = function.rpartition('.')
                stack.enter_context(patch.object(getattr(rollout, module) if module else rollout, attribute, side_effect=fake))
            stack.enter_context(patch.object(rollout.time, 'sleep', side_effect=sleep))
            stack.enter_context(patch.object(rollout.time, 'monotonic', side_effect=lambda: clock[0]))
            (action or rollout.rolling)(config, directory or Path(name), state)
        return state, events

    def stopped_rolling(self, directory, at=None, **overrides):
        """Run rolling until it stops at the event `at`, or else at the drain timeout with the old workers on lane a."""
        state, live = {}, self.live_lambdas()
        with self.assertRaises(Interrupted if at else TimeoutError):
            self.run_rolling(state, Interrupt(at), live=live, directory=directory, in_flight=(2,), **overrides)
        return state, live

    def run_revert(self, state, live, directory, events=None, **kwargs):
        return self.run_rolling(state, events, live=live, directory=directory, action=rollout.revert, **kwargs)

    def reverted(self):
        """The bridge configuration a revert sets: the previous lane and digest, with the new digest as the previous one."""
        return dict(JUDGE_REQUEST_QUEUE_URL='qa', JUDGE_RUNTIME_DIGEST=self.old, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.new)

    def assertInOrder(self, events, *expected):
        position = 0
        for item in expected:
            try:
                position = events.index(item, position) + 1
            except ValueError:
                self.fail(f'{item} not found after event {position}: {events[position:]}')

    def parallel(self, events):
        bursts = [self.first, self.other, 'i-0123456789abcdef3', 'i-0123456789abcdef4']
        spare = 'i-0123456789abcdef5'
        layout = dict(primary=self.primary, spare=spare, bursts=bursts)
        extra = dict(rotation=lambda c: layout, promote=lambda c, s: events.append(('promote', s['oldWorkersStopped'])),
                     park=lambda c, n: events.append(('park', n)),
                     start_workers=lambda v, request_queue=None, exclude=None: events.append(('start', v.name, request_queue, exclude)))
        return dict(parallel_pool=True, release='worker.tar.gz', nodes=[self.primary, spare, *bursts], extra=extra)

    # @ADR-0056
    def test_retry_keeps_successful_and_in_progress_install_receipts(self):
        with tempfile.TemporaryDirectory() as name:
            for result in ('Success', 'InProgress', 'Failed'):
                path = Path(name) / result
                path.mkdir()
                rollout.save(path / 'status.json', dict(status='failed' if result == 'Failed' else 'pending',
                                                        states={self.first: result}))
                rollout.save(path / 'receipt.json', dict(phase='install', instances=[self.first], releaseSHA256='release'))
                rollout.retry_install(path, self.first, 'release')
                self.assertEqual(path.exists(), result != 'Failed')
            self.assertEqual(len(list(Path(name).glob('Failed-failed-*/receipt.json'))), 1)

    # @ADR-0056
    def test_parallel_pool_only_stops_primary_after_all_candidates_pass(self):
        events = []
        options = self.parallel(events)
        group = tuple(options['nodes'][1:])
        state, _ = self.run_rolling(events=events, **options)
        self.assertEqual(state['status'], 'passed')
        self.assertInOrder(events, ('ssm', 'hold-bursts', group), ('prepare', 'first', group, None),
                           ('ready', group, 'qb', self.new), ('api', group), ('healthy', self.new),
                           ('ssm', 'switch-stop', (self.primary,)), ('promote', True), ('api', group))
        self.assertEqual(len([e for e in events if e[0] == 'prepare']), 1)

    # @ADR-0056
    def test_parallel_bootstrap_installs_spare_but_keeps_it_disabled(self):
        events = []
        options = self.parallel(events)
        spare = options['nodes'][1]
        options['extra']['new_hosts'] = lambda *a: [spare]
        state, _ = self.run_rolling(events=events, reimage=dict(self.reimage, refresh=True), **options)
        self.assertEqual(state['status'], 'passed')
        self.assertInOrder(events, ('start', 'verify-rest', 'qb', spare), ('park', spare),
                           ('api', tuple(n for n in options['nodes'] if n != spare)))
        self.assertNotIn('candidates', state)

    # @ADR-0056
    def test_parallel_unchanged_restores_bursts_and_parks_spare(self):
        events = []
        options = self.parallel(events)
        spare = options['nodes'][1]
        state, _ = self.run_rolling(events=events, prepared=self.old, **options)
        self.assertEqual(state['status'], 'unchanged')
        self.assertInOrder(events, ('start', 'verify-first', 'qa', spare), ('park', spare))
        self.assertFalse(any(e[0] in ('env', 'promote') for e in events))

    # @ADR-0056
    def test_parallel_revert_stops_all_overwritten_hosts(self):
        events = []
        options = self.parallel(events)
        with tempfile.TemporaryDirectory() as name:
            state, live = self.stopped_rolling(Path(name), **options)
            self.run_revert(state, live, Path(name), events, **options)
        self.assertEqual(state['status'], 'reverted')
        self.assertIn(('ssm', 'revert-stop', tuple(options['nodes'][1:])), events)
        self.assertFalse(any(e[:2] == ('ssm', 'revert-bursts') for e in events))
        self.assertIn(('api', (self.primary,)), events)

    # @ADR-0056
    def test_bad_candidate_or_package_difference_prevents_switch(self):
        events = []
        options = self.parallel(events)
        def ready(config, directory, nodes, url, digest, label):
            if label == 'standby':
                raise RuntimeError('bad standby')
        options['extra']['lane_worker_ready'] = ready
        with self.assertRaisesRegex(RuntimeError, 'bad standby'):
            self.run_rolling(events=events, **options)
        self.assertFalse(any(e[0] == 'env' or e[:2] == ('ssm', 'switch-stop') for e in events))
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'ssm_step'), patch.object(
                rollout, 'command_output', side_effect=['packages=' + 'a' * 64 + ' kernel=' + k for k in ('old', 'new')]):
            with self.assertRaisesRegex(ValueError, 'kernels differ'):
                rollout.prepare_hosts({}, Path(name), {}, [self.first, self.other], 'first')

    # @ADR-0056
    def test_rotation_updates_both_roles_alarms_and_preserves_lane(self):
        names = ['judge-dev-judge-' + name for name in ('primary', 'spare', 'burst-1', 'burst-2', 'burst-3', 'burst-4')]
        nodes = self.parallel([])['nodes']
        config = dict(pool='judge-dev', region='test', nodes=nodes, worker_alarms=names)
        roles = ['primary', 'spare'] + ['burst'] * 4
        alarms = {}
        def aws(region, service, operation, *args):
            if operation == 'describe-instances':
                return dict(Reservations=[dict(Instances=[dict(InstanceId=node, Tags=[dict(Key='Name', Value=names[i]),
                            dict(Key='JudgeRole', Value=roles[i])]) for i, node in enumerate(nodes)])])
            if operation == 'create-tags':
                roles[nodes.index(args[1])] = args[-1].split('=')[-1]
            if operation == 'describe-alarms':
                return dict(MetricAlarms=[dict(AlarmName=name, MetricName='procstat_lookup_pid_count', ActionsEnabled=False,
                            Dimensions=[dict(Name='Worker', Value=name)], AlarmActions=['action']) for name in names[:2]])
            if operation == 'put-metric-alarm':
                saved = json.loads(args[-1])
                self.assertEqual(saved['AlarmActions'], ['action'])
                alarms[saved['AlarmName']] = saved['TreatMissingData']
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'ROOT', Path(name)), patch.object(
                rollout, 'aws', side_effect=aws), patch.object(rollout, 'park') as park:
            path = Path(name) / 'infra/judge/zz-rollout.auto.tfvars.json'
            path.parent.mkdir(parents=True)
            path.write_text('{"request_lane":"b"}')
            for swap in (True, False):
                state = dict(rotation=rollout.rotation(config), oldWorkersStopped=True)
                state['candidates'] = [state['rotation']['spare'], *nodes[2:]]
                rollout.promote(config, state)
                self.assertEqual(roles[int(swap)], 'primary')
                self.assertEqual(alarms[names[int(swap)]], 'breaching')
                self.assertEqual(alarms[names[int(not swap)]], 'notBreaching')
                self.assertEqual(json.loads(path.read_text()), dict(request_lane='b', spare_is_primary=swap))
                park.assert_called_with(config, nodes[int(not swap)])
            roles[1] = 'primary'
            with self.assertRaises(ValueError):
                rollout.rotation(config)

    # @ADR-0039
    def test_rolling_switches_lanes_without_pausing_dispatch(self):
        state, events = self.run_rolling()
        rest = (self.primary, self.other)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertEqual((state['previousDigest'], state['runtimeDigest']), (self.old, self.new))
        # "active" names the lane in use after the switch (the standby before it); "previous" the lane in use before it.
        self.assertEqual((state['previousLane'], state['previousQueue'], state['activeLane'], state['activeQueue']), ('a', 'qa', 'b', 'qb'))
        self.assertEqual((state['digestSwitched'], state['apiSwitched'], state['oldWorkersStopped'], state['requeued']), (True, True, True, 0))
        switch = dict(JUDGE_REQUEST_QUEUE_URL='qb', JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        self.assertInOrder(events, ('ssm', 'hold-bursts', (self.first, self.other)), ('prepare', 'first', (self.first,), None),
                           ('count', 'qb'), ('start', 'verify-first', 'qb'), ('sleep', 35), ('standby', self.first, 'qb'),
                           ('contest',), ('env', 'bridge', switch), ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.new)),
                           ('sync', self.new, self.old, 'b'), ('api', (self.first,)), ('count', 'qa'), ('ssm', 'switch-stop', rest),
                           ('prepare', 'rest', rest, self.new), ('start', 'verify-rest', 'qb'), ('healthy', self.new),
                           ('api', (self.primary, self.first, self.other)))
        # One bridge update switches the lane, the digest and the previous digest together; dispatch is never paused.
        self.assertEqual([e for e in events if e[:2] == ('env', 'bridge')], [('env', 'bridge', switch)])
        self.assertFalse(any(e[0] == 'dispatch' for e in events))
        # Admission is never paused by a rolling update.
        self.assertFalse(any(e[:2] == ('env', 'api') and e[2].get('JUDGE_ENABLED_RUNTIMES') == 'none' for e in events))
        self.assertFalse(any(e[0] == 'requeue' for e in events))
        tags = [e for e in events if e[0] == 'create-tags' and 'JudgeInstalledDigest' in e[-1]]
        self.assertEqual([t[2:-2] for t in tags], [(self.first,), rest])

    def watching(self, events, report=None, start=None):
        """Watcher fakes that leave their place in the event list; `report` is what the stopped watcher wrote."""
        def stop(handle, directory):
            events.append(('watch-stop',))
            return report

        def begin(config, directory, state):
            events.append(('watch-start',))
            if start:
                raise start
            return object()
        return dict(start_watch=begin, stop_watch=stop, wait_for_baseline=lambda h, d: events.append(('watch-baseline',)))

    def test_rolling_watches_the_switch(self):
        events = []
        with tempfile.TemporaryDirectory() as name:
            state, events = self.run_rolling(events=events, directory=Path(name),
                                             watch=self.watching(events, dict(status='passed', maxWaitMs=1200)))
            switch_at = float((Path(name) / 'switch-at').read_text())
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertEqual(state['switchAt'], switch_at)
        self.assertEqual((state['switchWatch']['status'], state['switchWatch']['maxWaitMs']), ('passed', 1200))
        self.assertFalse(state.get('switchWatchFailed'))
        bridge = [e for e in events if e[:2] == ('env', 'bridge')][0]
        self.assertInOrder(events, ('standby', self.first, 'qb'), ('watch-start',), ('watch-baseline',), ('contest',), bridge,
                           ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.new)), ('sleep', rollout.WATCH_TAIL),
                           ('watch-stop',), ('sync', self.new, self.old, 'b'))

    def test_a_failed_watch_finishes_every_step_but_never_reaches_complete(self):
        events, state = [], {}
        failed = dict(status='failed', maxWaitMs=30000)
        with tempfile.TemporaryDirectory() as name:
            directory, live, queues, clock = Path(name), self.live_lambdas(), {}, [0.0]
            with self.assertRaisesRegex(ValueError, r'switch latency check failed; see switch-watch\.json'):
                self.run_rolling(state, events, live=live, directory=directory, queues=queues, clock=clock,
                                 watch=self.watching(events, failed))
            self.assertTrue(state['switchWatchFailed'])
            self.assertNotEqual(state['step'], 'complete')
            self.assertNotEqual(state.get('status'), 'passed')
            self.assertInOrder(events, ('watch-stop',), ('prepare', 'rest', (self.primary, self.other), self.new),
                               ('healthy', self.new), ('api', (self.primary, self.first, self.other)),
                               ('enable-alarm-actions', '--alarm-names', 'alarm'), ('cmd', 'terraform', '-chdir=infra/api', 'apply'),
                               ('cmd', 'terraform', '-chdir=infra/judge', 'apply'))
            self.assertTrue(any(e[0] == 'create-tags' and 'JudgeMaintenanceHoldUntil' in e[-1] for e in events[events.index(('watch-stop',)):]))
            # Resuming reaches the same error without redoing a step or starting another watcher.
            again = []
            with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
                self.run_rolling(state, again, live=live, directory=directory, queues=queues, clock=clock,
                                 watch=self.watching(again, failed))
            self.assertEqual([e for e in again if e[0] in ('prepare', 'start', 'api', 'env', 'watch-start', 'watch-stop')], [])

    def test_a_watcher_that_cannot_start_does_not_stop_the_switch(self):
        events, state = [], {}
        with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
            self.run_rolling(state, events, watch=self.watching(events, start=OSError('no spawn')))
        self.assertTrue(state['switchWatchFailed'])
        self.assertTrue(any(e[:2] == ('env', 'bridge') for e in events))
        self.assertTrue(state['digestSwitched'] and state['apiSwitched'] and state['oldWorkersStopped'])
        self.assertFalse(('watch-stop',) in events)

    def test_a_watcher_that_died_without_a_report_fails_the_watch(self):
        events, state = [], {}
        with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
            self.run_rolling(state, events, watch=self.watching(events, None))
        self.assertTrue(state['switchWatchFailed'])

    def test_resume_after_the_switch_without_a_watch_report_is_interrupted(self):
        live = self.live_lambdas('qa')
        live['bridge'].update(JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        state = dict(firstHost=self.first, previousDigest=self.old, runtimeDigest=self.new, packages='c' * 64,
                     alarm_actions={'alarm': False}, previousLane='b', previousQueue='qb', activeLane='a', activeQueue='qa',
                     digestSwitched=True, apiSwitched=False, switchWatcher=dict(pid=1))
        events = []
        state, events = self.run_rolling(state, events, live=live, watch=self.watching(events))
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertEqual(state['switchWatch'], 'interrupted')
        self.assertFalse(state.get('switchWatchFailed'))
        self.assertFalse(('watch-start',) in events or ('watch-stop',) in events)

    def test_resume_uses_a_watch_report_that_finished_before_the_run_died(self):
        live = self.live_lambdas('qa')
        live['bridge'].update(JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        state = dict(firstHost=self.first, previousDigest=self.old, runtimeDigest=self.new, packages='c' * 64,
                     alarm_actions={'alarm': False}, previousLane='b', previousQueue='qb', activeLane='a', activeQueue='qa',
                     digestSwitched=True, apiSwitched=True, firstApiReport='x')
        with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
            self.run_rolling(state, live=live, watch=dict(collect_stale_watch=lambda c, d, s: dict(status='failed', maxWaitMs=99999)))
        self.assertEqual(state['switchWatch']['status'], 'failed')

    def test_the_watcher_before_a_resumed_switch_is_replaced_not_duplicated(self):
        # Resumed before the switch: start_watch stops the recorded watcher first, then starts exactly one new process.
        stale = subprocess.Popen([sys.executable, '-c', 'pass'])
        stale.wait()
        state = dict(switchWatcher=dict(pid=stale.pid, stopFile='old-stop', report='old-report'))
        new = unittest.mock.Mock(pid=4242)
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            (directory / 'switch-watch.json').write_text('{"status": "failed"}')
            (directory / 'switch-watch.stop').write_text('')
            config = dict(api='api', api_url='https://api.invalid', region='test', smoke_runtime='python314')
            with patch.object(rollout.subprocess, 'Popen', return_value=new) as popen:
                self.assertIs(rollout.start_watch(config, directory, state), new)
            self.assertEqual(popen.call_count, 1)
            self.assertFalse((directory / 'switch-watch.json').exists() or (directory / 'switch-watch.stop').exists())
            self.assertEqual(state['switchWatcher']['pid'], 4242)
            args = popen.call_args.args[0]
            self.assertEqual(args, rollout.watch_command(config, directory))
            self.assertIn('--watch', args)
            # The cadence is the watcher's own default, the constant its user-count assertion is written against.
            self.assertNotIn('--interval', args)

    def test_a_failure_after_the_watcher_started_stops_it_and_keeps_the_error(self):
        events = []
        stops = []
        watch = self.watching(events)
        watch['abort_watch'] = lambda c, d, s, h: stops.append(h)
        # The run stops right after the bridge update, between start_watch and settle_watch.
        with self.assertRaises(Interrupted):
            self.run_rolling(events=Interrupt(('env', 'bridge')), watch=dict(watch, start_watch=lambda c, d, s: events.append(('watch-start',)) or 'handle'))
        self.assertEqual(stops, ['handle'])

    def test_abort_watch_terminates_and_cleans_up_without_raising(self):
        process = unittest.mock.Mock()
        process.poll.return_value = None
        state = dict(switchWatcher=dict(pid=1))
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'clean_leftovers') as clean:
            rollout.abort_watch({}, Path(name), state, process)
            process.terminate.assert_called_once()
            clean.assert_called_once()
            self.assertNotIn('switchWatcher', state)
            clean.side_effect = RuntimeError('boom')
            rollout.abort_watch({}, Path(name), state, process)

    def test_resuming_a_switch_watch_failed_run_does_not_touch_the_pool(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            artifact = root / 'artifact'
            artifact.write_bytes(b'x')
            config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact))
            config_path = root / 'config.json'
            config_path.write_text(json.dumps(config))
            directory = root / 'run'
            directory.mkdir()
            (directory / 'state.json').write_text(json.dumps(dict(step='switch-watch-failed', status='failed', switchWatchFailed=True,
                                                                  switchWatch=dict(status='failed', maxWaitMs=30000))))
            argv = ['rollout.py', 'rolling', '--config', str(config_path), '--run-dir', str(directory)]
            with patch.object(sys, 'argv', argv), patch.object(rollout, 'ROOT', root), patch.object(rollout.os, 'chdir'), \
                    patch.object(rollout, 'LOG_DIRECTORY', None), patch.object(rollout, 'aws', return_value=dict(Account='123')), \
                    patch.object(rollout, 'ensure_pool') as pool, patch.object(rollout, 'rolling') as rolling:
                with self.assertRaisesRegex(ValueError, r'switch latency check failed; see switch-watch\.json .*30000'):
                    rollout.main()
            pool.assert_not_called()
            rolling.assert_not_called()
            self.assertEqual(json.loads((directory / 'state.json').read_text())['status'], 'failed')

    def test_only_a_report_that_saw_the_stop_file_is_trusted(self):
        with tempfile.TemporaryDirectory() as name:
            path = Path(name, 'r.json')
            good = dict(status='passed', stopped=True, terminated=False, capped=False)
            for change, trusted in (({}, True), (dict(terminated=True), False), (dict(capped=True), False),
                                    (dict(stopped=False), False), (dict(status='running'), False)):
                with self.subTest(change):
                    path.write_text(json.dumps(dict(good, **change)))
                    self.assertEqual(rollout.read_watch_report(path) is not None, trusted)
            path.write_text(json.dumps(dict(status='failed')))
            self.assertIsNone(rollout.read_watch_report(path))

    def test_leftover_test_users_block_a_new_watcher_and_are_cleaned_in_settle(self):
        config = dict(api='api', api_url='https://api.invalid', region='test', smoke_runtime='python314')
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            leftovers = directory / 'switch-watch.cleanup.json'
            leftovers.write_text(json.dumps(dict(users=[dict(username='u')])))
            with patch.object(rollout, 'run', side_effect=RuntimeError('cleanup failed')) as command, \
                    patch.object(rollout.subprocess, 'Popen') as popen:
                with self.assertRaisesRegex(RuntimeError, 'left test users'):
                    rollout.start_watch(config, directory, {})
            popen.assert_not_called()
            self.assertIn('--cleanup', command.call_args.args)
            self.assertTrue(leftovers.exists())
            # settle runs --cleanup too; users that remain fail the watch and are named in the error.
            state = {}
            with patch.object(rollout, 'run', side_effect=RuntimeError('cleanup failed')) as command, patch.object(rollout.time, 'sleep'):
                rollout.settle_watch(config, directory, state, None)
            self.assertIn('--cleanup', command.call_args.args)
            self.assertTrue(state['switchWatchFailed'] and state['switchWatchLeftovers'])
            self.assertIn('switchWatchLeftovers', rollout.watch_failed_message(state))
            # Once cleanup succeeds the leftovers file lists nobody, and a watcher may start.
            leftovers.write_text(json.dumps(dict(users=[])))
            with patch.object(rollout.subprocess, 'Popen', return_value=unittest.mock.Mock(pid=1)) as popen:
                rollout.start_watch(config, directory, {})
            self.assertFalse(leftovers.exists())
            self.assertEqual(popen.call_args.kwargs['start_new_session'], True)

    def test_settle_watch_never_raises_into_the_switch(self):
        config = dict(api='api', api_url='https://api.invalid', region='test')
        for error in (ProcessLookupError(), PermissionError(), OSError('x')):
            with self.subTest(error=error), tempfile.TemporaryDirectory() as name:
                state = {}
                with patch.object(rollout, 'collect_stale_watch', side_effect=error):
                    rollout.settle_watch(config, Path(name), state, None)
                self.assertEqual(state['switchWatch'], 'interrupted')
                self.assertFalse(state.get('switchWatchFailed'))
        # A kill that races with the watcher's own exit is swallowed.
        with patch.object(rollout, 'watcher_alive', return_value=True), patch.object(rollout.os, 'kill', side_effect=ProcessLookupError):
            rollout.signal_watcher(1, Path('r.json'), rollout.signal.SIGTERM)

    def test_a_recorded_pid_is_signalled_only_when_it_is_this_runs_watcher(self):
        with patch.object(rollout, 'watcher_alive', return_value=False), patch.object(rollout.os, 'kill') as kill:
            rollout.signal_watcher(1, Path('r.json'), rollout.signal.SIGTERM)
        kill.assert_not_called()
        self.assertFalse(rollout.watcher_alive(os.getpid(), Path('r.json')))

    @staticmethod
    def eventually_alive(pid, report, script=True):
        """Wait for the child's own argv: a python launcher may exec the real interpreter shortly after Popen returns."""
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            if script and rollout.watcher_alive(pid, report):
                return True
            if not script and str(report).encode() in Path('/proc/%d/cmdline' % pid).read_bytes().split(b'\0'):
                return True
            time.sleep(0.02)
        return False

    def test_a_really_running_watcher_is_recognised_and_ended(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            script = directory / 'smoke-api.py'
            script.write_text('import time\ntime.sleep(60)\n')
            report = directory / 'switch-watch.json'
            process = subprocess.Popen([sys.executable, str(script), '--watch', '--report', str(report)])
            self.addCleanup(lambda: (process.kill(), process.wait()))
            self.assertTrue(self.eventually_alive(process.pid, report))
            self.assertFalse(rollout.watcher_alive(process.pid, directory / 'other.json'))
            # The same shape start_watch uses: the script as a relative path.
            relative = subprocess.Popen([sys.executable, 'smoke-api.py', '--watch', '--report', str(report)], cwd=directory)
            self.addCleanup(lambda: (relative.kill(), relative.wait()))
            self.assertTrue(self.eventually_alive(relative.pid, report))
            plain = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)', '--report', str(report)])
            self.addCleanup(lambda: (plain.kill(), plain.wait()))
            self.assertTrue(self.eventually_alive(plain.pid, report, script=False))
            self.assertFalse(rollout.watcher_alive(plain.pid, report))
            state = dict(switchWatcher=dict(pid=process.pid))
            with patch.object(rollout, 'clean_leftovers', return_value=True):
                self.assertIsNone(rollout.collect_stale_watch(dict(), directory, state))
            self.assertEqual(process.wait(10), -rollout.signal.SIGTERM)
            self.assertNotIn('switchWatcher', state)

    def test_not_started_because_of_leftovers_is_retried_and_named(self):
        config = dict(api='api', api_url='https://api.invalid', region='test')
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            (directory / 'switch-watch.cleanup.json').write_text(json.dumps(dict(users=[dict(username='u')])))
            state = dict(switchWatch='not-started', switchWatchFailed=True)
            with patch.object(rollout, 'run', side_effect=RuntimeError('still failing')) as command:
                rollout.settle_watch(config, directory, state, None)
            self.assertIn('--cleanup', command.call_args.args)
            self.assertEqual(command.call_args.kwargs['timeout'], rollout.WATCH_CLEANUP_TIMEOUT)
            self.assertTrue(state['switchWatchLeftovers'])
            self.assertIn('switchWatchLeftovers', rollout.watch_failed_message(state))

    def test_abort_records_leftovers_and_cleanup_times_out(self):
        config = dict(api='api', api_url='https://api.invalid', region='test')
        process = unittest.mock.Mock()
        process.poll.return_value = 0
        state = {}
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            rollout.abort_watch(config, directory, state, process)
            self.assertNotIn('switchWatchLeftovers', state)
            (directory / 'switch-watch.cleanup.json').write_text(json.dumps(dict(users=[dict(username='u')])))
            timeout = subprocess.TimeoutExpired('cleanup', rollout.WATCH_CLEANUP_TIMEOUT)
            with patch.object(rollout, 'run', side_effect=timeout) as command:
                rollout.abort_watch(config, directory, state, process)
            self.assertEqual(command.call_args.kwargs['timeout'], rollout.WATCH_CLEANUP_TIMEOUT)
            self.assertTrue(state['switchWatchLeftovers'])

    def test_the_baseline_wait_ends_on_enough_samples_exit_or_timeout(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            progress = directory / 'switch-watch.progress.json'
            clock = [0.0]

            def sleep(seconds):
                clock[0] += seconds
                progress.write_text(json.dumps(dict(started=int(clock[0] // 2))))
            alive = unittest.mock.Mock(poll=lambda: None)
            with patch.object(rollout.time, 'sleep', side_effect=sleep), patch.object(rollout.time, 'monotonic', side_effect=lambda: clock[0]):
                rollout.wait_for_baseline(alive, directory)
                self.assertEqual(clock[0], 2 * rollout.WATCH_BASELINE_SAMPLES)
                clock[0] = 0.0
                progress.unlink()
                rollout.wait_for_baseline(unittest.mock.Mock(poll=lambda: 1), directory)
                self.assertEqual(clock[0], 0.0)
            clock[0] = 0.0
            with patch.object(rollout.time, 'sleep', side_effect=lambda s: clock.__setitem__(0, clock[0] + s)), \
                    patch.object(rollout.time, 'monotonic', side_effect=lambda: clock[0]):
                rollout.wait_for_baseline(alive, directory)
                self.assertGreaterEqual(clock[0], rollout.WATCH_BASELINE_TIMEOUT)

    def test_rolling_refuses_a_busy_standby_lane(self):
        # A fresh run refuses before preparing; a resumed run checks again right before the standby worker starts.
        for state in ({}, dict(previousLane='a', previousQueue='qa', activeLane='b', activeQueue='qb')):
            resumed = bool(state)
            with self.subTest(resumed=resumed):
                events = []
                with self.assertRaisesRegex(ValueError, 'the standby lane is not empty'):
                    self.run_rolling(state, events, queues={'qb': 1})
                self.assertFalse(any(e[0] == 'env' for e in events))
                self.assertFalse(any(e[0] == 'start' for e in events))
                self.assertEqual(any(e[0] == 'prepare' for e in events), resumed)

    def test_rolling_requires_the_second_lane(self):
        events = []
        with self.assertRaisesRegex(ValueError, 'a rolling update needs request_queue_b'):
            self.run_rolling(events=events, request_queue_b=None)
        self.assertFalse(any(e[0] == 'env' for e in events))

    def test_drain_requeues_stranded_submissions(self):
        # The previous lane is empty but the bridge still counts two dispatched previous-digest submissions.
        state, events = self.run_rolling(in_flight=(2, 2, 2, 0), requeued=2)
        self.assertEqual(state['requeued'], 2)
        self.assertEqual(state['step'], 'complete')
        stop = events.index(('ssm', 'switch-stop', (self.primary, self.other)))
        drain = [e for e in events[:stop] if e in (('count', 'qa'), ('requeue', self.old))]
        self.assertEqual(drain, [('count', 'qa')] * 3 + [('requeue', self.old)] + [('count', 'qa')] * 3)

    def test_drain_timeout_keeps_old_workers(self):
        state, live = {}, self.live_lambdas()
        with tempfile.TemporaryDirectory() as name:
            events = []
            with self.assertRaisesRegex(TimeoutError, 'the previous lane did not drain; old workers keep running'):
                self.run_rolling(state, events, live=live, directory=Path(name), in_flight=(2,))
            self.assertFalse(any(e[:2] == ('ssm', 'switch-stop') for e in events))
            self.assertEqual([e for e in events if e[0] == 'requeue'], [('requeue', self.old)])
            self.assertEqual(state['step'], 'drain-previous')
            state, events = self.run_rolling(state, live=live, directory=Path(name))
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertFalse(any(e[0] in ('env', 'standby') for e in events))
        # The resumed run goes straight from the first host's collected report to the drain.
        resumed = events.index(('prepare', 'first', (self.first,), None)) + 1
        self.assertEqual(events[resumed], ('count', 'qa'))
        self.assertIn(('ssm', 'switch-stop', (self.primary, self.other)), events)

    def test_resume_after_switch_skips_the_switch(self):
        # This run started on lane b, so the live bridge already sends to lane a; resume must use the saved lanes.
        live = self.live_lambdas('qa')
        live['bridge'].update(JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        state = dict(firstHost=self.first, previousDigest=self.old, runtimeDigest=self.new, packages='c' * 64,
                     alarm_actions={'alarm': False}, previousLane='b', previousQueue='qb', activeLane='a', activeQueue='qa',
                     digestSwitched=True, apiSwitched=False)
        state, events = self.run_rolling(state, live=live)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertFalse(any(e[:2] == ('env', 'bridge') or e[0] == 'standby' for e in events))
        self.assertFalse(any(e[:2] == ('start', 'verify-first') for e in events))
        resumed = events.index(('prepare', 'first', (self.first,), None)) + 1
        self.assertEqual(events[resumed:resumed + 2], [('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.new))])
        self.assertInOrder(events[resumed:], ('sync', self.new, self.old, 'a'), ('api', (self.first,)), ('count', 'qb'),
                           ('ssm', 'switch-stop', (self.primary, self.other)), ('start', 'verify-rest', 'qa'))

    def test_resume_after_an_unrecorded_switch_does_not_switch_again(self):
        # The bridge took the update but the run stopped before saving digestSwitched; the new lane now has work.
        live = self.live_lambdas()
        live['bridge'].update(JUDGE_REQUEST_QUEUE_URL='qb', JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        state = dict(firstHost=self.first, previousDigest=self.old, runtimeDigest=self.new, packages='c' * 64,
                     alarm_actions={'alarm': False}, previousLane='a', previousQueue='qa', activeLane='b', activeQueue='qb')
        state, events = self.run_rolling(state, live=live, queues={'qb': 1})
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertTrue(state['digestSwitched'])
        self.assertFalse(any(e[:2] == ('env', 'bridge') or e[0] == 'standby' or e == ('count', 'qb') for e in events))
        self.assertIn(('env', 'api', dict(JUDGE_CPP_IMAGE=self.new)), events)

    def switched_state(self, **extra):
        """A run stopped after its bridge update, with the old workers still on lane a and the new one on lane b."""
        live = self.live_lambdas('qb')
        live['bridge'].update(JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        return dict(firstHost=self.first, previousDigest=self.old, runtimeDigest=self.new, packages='c' * 64,
                    alarm_actions={'alarm': True}, previousLane='a', previousQueue='qa', activeLane='b', activeQueue='qb',
                    laneSwitchAttempted=True, **extra), live

    def test_a_switched_resume_is_not_refused_near_a_contest(self):
        # Refusing here would leave the run in its worst state: bursts held, alarm actions off, old workers on the old lane.
        soon = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=1)).isoformat()
        for recorded in (True, False):
            with self.subTest(recorded=recorded):
                state, live = self.switched_state(**(dict(digestSwitched=True) if recorded else {}))
                state, events = self.run_rolling(state, live=live, contest_at=soon, extra=dict(contest_guard=self.contest_guard))
                self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
                self.assertIn(('ssm', 'switch-stop', (self.primary, self.other)), events)
                self.assertFalse(any(e[:2] == ('env', 'bridge') for e in events))
        # A run that sent no bridge update, or one the bridge did not take, is still refused before it switches.
        for attempted in (True, False):
            with self.subTest(attempted=attempted):
                state, _ = self.switched_state()
                if not attempted:
                    state.pop('laneSwitchAttempted')
                events = []
                with self.assertRaisesRegex(ValueError, 'contest window'):
                    self.run_rolling(state, events, contest_at=soon, extra=dict(contest_guard=self.contest_guard))
                self.assertFalse(any(e[:2] == ('env', 'bridge') for e in events))

    def test_a_fresh_rolling_refuses_while_a_primary_is_off_the_live_lane(self):
        # An earlier run stopped between its switch and its old-worker stop: the bridge sends to lane b, the primary reads lane a.
        events = []

        def off_lane(config, directory, nodes, url, digest=None, **k):
            events.append(('ready', tuple(nodes), url, digest))
            raise RuntimeError('worker reads another request queue')
        state = {}
        with self.assertRaisesRegex(ValueError, 'earlier rolling'):
            self.run_rolling(state, events, live=self.live_lambdas('qb'), extra=dict(lane_worker_ready=off_lane))
        self.assertEqual([e for e in events if e[0] == 'ready'], [('ready', (self.primary,), 'qb', self.old)])
        # Refused before anything changes: no alarm action, burst or bridge is touched, and the lanes are decided again next time.
        self.assertFalse(any(e[0] in ('disable-alarm-actions', 'ssm', 'prepare', 'env') for e in events))
        self.assertNotIn('activeQueue', state)
        # A primary on the live lane passes the same check, before the alarms and bursts change.
        _, events = self.run_rolling()
        self.assertInOrder(events, ('ready', (self.primary,), 'qa', self.old), ('disable-alarm-actions', '--alarm-names', 'alarm'),
                           ('ssm', 'hold-bursts', (self.first, self.other)))

    def test_rolling_checks_every_worker_on_the_new_lane_at_the_end(self):
        seen = []
        state, _ = self.run_rolling(extra=dict(healthy_workers=lambda c, d, digest, queue=None: seen.append((digest, queue))))
        self.assertEqual(state['step'], 'complete')
        self.assertEqual(seen, [(self.new, 'qb')])

    def test_an_unchanged_digest_puts_the_pool_back_and_ends_unchanged(self):
        # No package or release change reproduces the published digest; the bridge would get previous == current.
        # The first burst then runs the published environment, so it goes back to judging like the other bursts.
        events = []
        state, events = self.run_rolling(events=events, prepared=self.old)
        self.assertEqual((state['status'], state['step']), ('unchanged', 'unchanged'))
        self.assertFalse(any(e[0] in ('env', 'standby', 'requeue') for e in events))
        # The alarm actions return before the burst starts, which wait minutes for each worker and can fail.
        self.assertInOrder(events, ('ssm', 'hold-bursts', (self.first, self.other)), ('prepare', 'first', (self.first,), None),
                           ('enable-alarm-actions', '--alarm-names', 'alarm'), ('start', 'verify-first', 'qa'),
                           ('ssm', 'release-bursts', (self.other,)), ('ready', (self.first, self.other), 'qa', self.old))
        self.assertIn(('create-tags', '--resources', self.first, '--tags', 'Key=JudgeInstalledDigest,Value=' + self.old), events)
        holds = [e for e in events if e[0] == 'create-tags' and 'JudgeMaintenanceHoldUntil' in e[-1]]
        self.assertEqual(holds[-1][2:-2], (self.primary, self.first, self.other))
        until = datetime.datetime.fromisoformat(holds[-1][-1].split('Value=')[1].replace('Z', '+00:00'))
        self.assertLessEqual(until.timestamp(), datetime.datetime.now(datetime.timezone.utc).timestamp() + 900)
        self.assertTrue(state['maintenanceHoldReleased'])

    def test_an_interrupted_unchanged_run_finishes_putting_the_pool_back(self):
        for at in (('start', 'verify-first'), ('ssm', 'release-bursts'), ('enable-alarm-actions',), ('ready', (self.first, self.other))):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory, state = Path(name), {}
                with self.assertRaises(Interrupted):
                    self.run_rolling(state, Interrupt(at), directory=directory, prepared=self.old)
                state, events = self.run_rolling(state, directory=directory, prepared=self.old)
                self.assertEqual((state['status'], state['step']), ('unchanged', 'unchanged'))
                # The resumed run neither holds the bursts nor turns the alarm actions off again.
                self.assertFalse(any(e[0] in ('disable-alarm-actions', 'prepare', 'env') or e[:2] == ('ssm', 'hold-bursts') for e in events))
                self.assertInOrder(events, ('enable-alarm-actions', '--alarm-names', 'alarm'), ('ready', (self.first, self.other), 'qa', self.old))

    def test_main_keeps_an_unchanged_run_finished(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            artifact = root / 'artifact'
            artifact.write_bytes(b'x')
            config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact), pool='judge-dev',
                          request_queue_b='qb')
            saved = dict(status='unchanged', step='unchanged', previousDigest=self.old, runtimeDigest=self.old)
            calls = []
            fakes = dict(aws=lambda *a: calls.append(a[2]) or dict(Account='123'), ensure_pool=lambda c, hold: calls.append('pool'),
                         rolling=lambda c, d, s: calls.append('rolling'))
            output = RolloutTests.run_main(self, root, 'rolling', config, saved, fakes)
            self.assertIn('nothing to roll out', output)
            # Only main's account check reaches AWS; the pool is not touched.
            self.assertEqual(calls, ['get-caller-identity'])
            for action, message in (('run', 'nothing to roll out'), ('finish', 'nothing to roll out'), ('rolling-revert', self.window)):
                with self.subTest(action), self.assertRaisesRegex(ValueError, message):
                    RolloutTests.run_main(self, root, action, config, None, fakes)
            self.assertEqual(json.loads((root / 'run/state.json').read_text()), saved)

    def test_unchanged_digest_does_not_block_a_switched_resume(self):
        # A run that already switched (recorded, or found on the live bridge) carries on; only a new switch is refused.
        lanes = dict(previousLane='a', previousQueue='qa', activeLane='b', activeQueue='qb')
        base = dict(firstHost=self.first, previousDigest=self.old, runtimeDigest=self.old, packages='c' * 64,
                    alarm_actions={'alarm': False}, **lanes)
        for recorded in (True, False):
            with self.subTest(recorded=recorded):
                live = self.live_lambdas()
                live['bridge'].update(JUDGE_REQUEST_QUEUE_URL='qb', JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
                state = dict(base, digestSwitched=True) if recorded else dict(base)
                state, events = self.run_rolling(state, live=live, prepared=self.old)
                self.assertEqual((state['status'], state['step'], state['digestSwitched']), ('passed', 'complete', True))
                self.assertFalse(any(e[:2] == ('env', 'bridge') or e[0] == 'standby' for e in events))

    def test_revert_restores_the_previous_lane_and_digest(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            # The drain timed out: users are judged on lane b, the old workers still run on lane a.
            state, live = self.stopped_rolling(directory)
            self.assertTrue(state['digestSwitched'] and state['apiSwitched'])
            # The new lane still holds work the new worker had not taken.
            state, events = self.run_revert(state, live, directory, queues={'qb': 2}, requeued=3)
        tag = ('delete-tags', '--resources', self.first, '--tags', 'Key=JudgeInstalledDigest')
        hold = ('create-tags', '--resources', self.primary, self.first, self.other, '--tags', 'Key=JudgeMaintenanceHoldUntil')
        events = [e[:-1] + ('Key=JudgeMaintenanceHoldUntil',) if e[0] == 'create-tags' else e for e in events]
        # The old workers are confirmed alive first. The requeue does not wait for the purged lane to read empty.
        # The settings and alarm actions are back before the slow burst restart, which can fail and be resumed.
        # Only a passed API smoke on the old environment ends the revert.
        self.assertEqual(events, [('ready', (self.primary,), 'qa', self.old),
                                  ('env', 'bridge', self.reverted()), ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.old)),
                                  # Stopped before the alarm actions return: a running host without a worker trips its alarm.
                                  ('ssm', 'revert-stop', (self.first,)), tag, ('stop-instances', '--instance-ids', self.first),
                                  ('purge-queue', '--queue-url', 'qb'), ('requeue', self.new), ('sync', self.old, self.new, 'a'),
                                  ('enable-alarm-actions', '--alarm-names', 'alarm'), ('count', 'qb'),
                                  ('ssm', 'revert-bursts', (self.other,)), ('ready', (self.other,), 'qa', self.old),
                                  hold, ('api', (self.primary,))])
        self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))
        self.assertEqual((state['requeued'], state['revertRequeued']), (3, 3))
        self.assertTrue(state['maintenanceHoldReleased'])
        self.assertEqual(state['revertApiReport'], str(directory / 'api.json'))
        self.assertEqual({key: live['bridge'][key] for key in self.reverted()}, self.reverted())
        self.assertEqual(live['api']['JUDGE_CPP_IMAGE'], self.old)

    def test_revert_refuses_when_no_old_worker_judges(self):
        # The primary's worker died (for example a runtime_mismatch exit, which is never restarted): nobody reads the old lane.
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory)
            unchanged, events = json.dumps(state, sort_keys=True), []

            def dead(config, directory, nodes, url, digest=None, **k):
                events.append(('ready', tuple(nodes), url, digest))
                raise RuntimeError('worker is not active')
            with self.assertRaisesRegex(ValueError, 'no primary worker judges on the previous lane'):
                self.run_revert(state, live, directory, events, extra=dict(lane_worker_ready=dead))
        self.assertEqual(events, [('ready', (self.primary,), 'qa', self.old)])
        self.assertEqual(json.dumps(state, sort_keys=True), unchanged)

    def test_revert_requeues_even_when_the_purged_lane_does_not_read_empty(self):
        # The requeue returns the stranded submissions to the old workers; it must not wait on the purge.
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory)
            world = dict(queues={'qb': 2}, clock=[0.0], purges={}, requeued=3)
            first = []
            busy = dict(queue_counts=lambda c, url: first.append(('count', url)) or 1)
            with self.assertRaisesRegex(RuntimeError, 'did not empty after the purge'):
                self.run_revert(state, live, directory, first, extra=busy, **world)
            self.assertInOrder(first, ('purge-queue', '--queue-url', 'qb'), ('requeue', self.new), ('count', 'qb'))
            self.assertEqual((state['revertRequeued'], state.get('newLanePurged')), (3, None))
            # Resumed, the purge is sent again after the SQS interval; the requeue is not repeated.
            world['queues']['qb'] = 1
            state, again = self.run_revert(state, live, directory, **world)
        self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))
        self.assertInOrder(again, ('sleep', rollout.PURGE_INTERVAL), ('count', 'qb'), ('purge-queue', '--queue-url', 'qb'), ('count', 'qb'))
        self.assertFalse(any(e[0] in ('requeue', 'env') for e in again))

    def test_a_failed_smoke_after_the_revert_is_resumed_not_reported_reverted(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory)

            def failing(config, directory, nodes):
                raise ValueError('API smoke did not pass')
            with self.assertRaisesRegex(ValueError, 'API smoke did not pass'):
                self.run_revert(state, live, directory, extra=dict(api_smoke=failing))
            self.assertNotEqual(state['status'], 'reverted')
            self.assertEqual(state['step'], 'revert-smoke')
            # The run never goes back to rolling; the same revert command repeats only what is left.
            with self.assertRaisesRegex(ValueError, 'this run is being reverted'):
                self.run_rolling(state, live=live, directory=directory)
            state, again = self.run_revert(state, live, directory)
        self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))
        self.assertIn(('api', (self.primary,)), again)
        self.assertFalse(any(e[0] in ('env', 'ssm', 'purge-queue', 'requeue', 'stop-instances', 'ready') for e in again))

    def test_revert_ends_a_watcher_left_by_a_killed_rolling(self):
        # rolling was killed mid-switch, so nothing stopped its watcher, and the watcher's own cleanup left a user.
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory)
            state['switchWatcher'] = dict(pid=1)
            (directory / 'state.json').write_text(json.dumps(state))
            (directory / 'switch-watch.cleanup.json').write_text(json.dumps(dict(users=[dict(username='u')])))
            events = []

            def collect(config, directory, state):
                events.append(('watch-collect', state.pop('switchWatcher', None)))
            state, events = self.run_revert(state, live, directory, events, extra=dict(collect_stale_watch=collect))
        self.assertEqual((state['status'], state['switchWatchLeftovers']), ('reverted', True))
        # The revert waits on the watcher only once the broken worker is stopped and the settings are back.
        self.assertInOrder(events, ('ssm', 'revert-stop', (self.first,)), ('requeue', self.new),
                           ('enable-alarm-actions', '--alarm-names', 'alarm'), ('watch-collect', dict(pid=1)),
                           ('ssm', 'revert-bursts', (self.other,)))

    def test_revert_refused_outside_its_window(self):
        config = dict(region='test', api='api', bridge='bridge', runtimes=['python314'], worker_alarms=['alarm'])
        saved = dict(previousLane='a', previousQueue='qa', activeLane='b', activeQueue='qb', previousDigest=self.old,
                     runtimeDigest=self.new, firstHost=self.first, alarm_actions={'alarm': True})
        with tempfile.TemporaryDirectory() as name:
            before, _ = self.stopped_rolling(Path(name), at=('standby',))
        cases = [('a fresh run', {}, False),
                 ('stopped before the switch', before, False),
                 ('refused right before the bridge update', dict(saved, step='switch-lane'), False),
                 ('old workers stopped', dict(digestSwitched=True, oldWorkersStopped=True), False),
                 # switch-stop exists from the moment the old workers are told to stop, before oldWorkersStopped is saved.
                 ('old workers told to stop', dict(saved, digestSwitched=True, apiSwitched=True), True)]
        for case, state, stopping in cases:
            with self.subTest(case), tempfile.TemporaryDirectory() as name, patch.object(subprocess, 'run') as process, \
                    patch.object(rollout.time, 'sleep') as sleep:
                directory, unchanged = Path(name), json.dumps(state, sort_keys=True)
                if stopping:
                    (directory / 'switch-stop').mkdir()
                with self.assertRaisesRegex(ValueError, self.window):
                    rollout.revert(config, directory, state)
                # Not one AWS, gh or Terraform call, and no state change.
                process.assert_not_called()
                sleep.assert_not_called()
                self.assertEqual(json.dumps(state, sort_keys=True), unchanged)
                self.assertFalse((directory / 'state.json').exists())

    def test_rolling_refuses_a_reverted_run(self):
        for state, message in [(dict(status='reverted'), 'this run was reverted; start a new run'),
                               (dict(status='failed', step='revert-purge', digestSwitched=True, revertStarted=True),
                                'this run is being reverted; finish it with rolling-revert')]:
            with self.subTest(state['status']):
                events = []
                with self.assertRaisesRegex(ValueError, message):
                    self.run_rolling(state, events)
                self.assertEqual(events, [])

    def test_revert_after_an_unrecorded_switch(self):
        # The bridge took the update, but the run stopped before saving digestSwitched or switching the API.
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory, at=('env', 'bridge'))
            self.assertNotIn('digestSwitched', state)
            self.assertEqual(live['bridge']['JUDGE_REQUEST_QUEUE_URL'], 'qb')
            state, events = self.run_revert(state, live, directory)
        self.assertEqual((state['status'], state['digestSwitched']), ('reverted', True))
        self.assertEqual([e for e in events if e[0] == 'env'],
                         [('env', 'bridge', self.reverted()), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.old))])
        self.assertInOrder(events, ('env', 'bridge', self.reverted()), ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.old)),
                           ('ssm', 'revert-stop', (self.first,)), ('purge-queue', '--queue-url', 'qb'), ('requeue', self.new),
                           ('sync', self.old, self.new, 'a'))
        self.assertEqual({key: live['bridge'][key] for key in self.reverted()}, self.reverted())

    def test_revert_refuses_a_switch_the_bridge_did_not_take(self):
        # The run sent the bridge update, which did not take effect; the bridge still sends the old digest to lane a.
        state = dict(previousLane='a', previousQueue='qa', activeLane='b', activeQueue='qb', previousDigest=self.old,
                     runtimeDigest=self.new, firstHost=self.first, alarm_actions={'alarm': True}, laneSwitchAttempted=True,
                     step='switch-lane', status='failed')
        unchanged, events = json.dumps(state, sort_keys=True), []
        with tempfile.TemporaryDirectory() as name:
            with self.assertRaisesRegex(ValueError, self.window):
                self.run_revert(state, self.live_lambdas(), Path(name), events)
            self.assertFalse((Path(name) / 'state.json').exists())
        self.assertEqual(events, [])
        self.assertEqual(json.dumps(state, sort_keys=True), unchanged)

    def test_revert_sets_the_api_back_whether_or_not_it_was_switched(self):
        tag = ('delete-tags', '--resources', self.first, '--tags', 'Key=JudgeInstalledDigest')
        # Stopped in the bridge wait (API not switched), after the API update but before saving it, and after the switch.
        for at in (('sleep', 125), ('env', 'api'), None):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.stopped_rolling(directory, at=at)
                self.assertEqual(live['api']['JUDGE_CPP_IMAGE'], self.old if at == ('sleep', 125) else self.new)
                state, events = self.run_revert(state, live, directory)
                self.assertEqual(state['status'], 'reverted')
                self.assertEqual(live['api']['JUDGE_CPP_IMAGE'], self.old)
                self.assertEqual([e for e in events if e[:2] == ('env', 'api')], [('env', 'api', dict(JUDGE_CPP_IMAGE=self.old))])
                self.assertInOrder(events, ('env', 'bridge', self.reverted()), ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.old)),
                                   ('ssm', 'revert-stop', (self.first,)), tag)

    def test_interrupted_revert_resumes_without_repeating_its_changes(self):
        points = [('env', 'bridge'), ('sleep', 125), ('env', 'api'), ('ssm', 'revert-stop'), ('delete-tags',), ('purge-queue',),
                  ('count', 'qb'), ('requeue',), ('sync',), ('enable-alarm-actions',)]
        for at in points:
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.stopped_rolling(directory)
                world = dict(queues={'qb': 2}, clock=[0.0], purges={}, requeued=3)
                first = Interrupt(at)
                with self.assertRaises(Interrupted):
                    self.run_revert(state, live, directory, first, **world)
                self.assertTrue(state['revertStarted'])
                state, second = self.run_revert(state, live, directory, **world)
                events = first + second
                self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))
                # The bridge update and the purge happen once; a requeue whose answer was lost is sent again (a no-op then).
                self.assertEqual([e for e in events if e[:2] == ('env', 'bridge')], [('env', 'bridge', self.reverted())])
                self.assertEqual(sum(e[0] == 'purge-queue' for e in events), 1)
                self.assertEqual(sum(e[0] == 'requeue' for e in events), 2 if at == ('requeue',) else 1)
                self.assertEqual((state['requeued'], state['revertRequeued']), (3, 3))
                self.assertInOrder(events, ('env', 'bridge', self.reverted()), ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.old)),
                                   ('ssm', 'revert-stop', (self.first,)), ('purge-queue', '--queue-url', 'qb'), ('requeue', self.new),
                                   ('sync', self.old, self.new, 'a'), ('enable-alarm-actions', '--alarm-names', 'alarm'))
                # Whichever run sets the API back has waited out the bridge timeout itself.
                for run in (first, second):
                    for index, event in enumerate(run):
                        if event[:2] == ('env', 'api'):
                            self.assertIn(('sleep', 125), run[:index])
                self.assertEqual({key: live['bridge'][key] for key in self.reverted()}, self.reverted())
                self.assertEqual(live['api']['JUDGE_CPP_IMAGE'], self.old)

    def test_resumed_revert_purges_again_only_after_the_sqs_interval(self):
        # SQS deletes a purge's messages within 60 seconds and rejects another purge of the queue within 60 seconds.
        for left in (0, 1):
            with self.subTest(left=left), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.stopped_rolling(directory)
                world = dict(queues={'qb': 2}, clock=[0.0], purges={})
                with self.assertRaises(Interrupted):
                    self.run_revert(state, live, directory, Interrupt(('purge-queue',)), **world)
                purged = world['purges']['qb']
                world['queues']['qb'] = left  # what the lane still holds when the revert resumes at once
                state, events = self.run_revert(state, live, directory, **world)
                self.assertEqual(events[:2], [('sleep', rollout.PURGE_INTERVAL), ('count', 'qb')])
                self.assertGreaterEqual(rollout.PURGE_INTERVAL, 60)
                self.assertEqual(sum(e[0] == 'purge-queue' for e in events), left)
                if left:
                    self.assertGreaterEqual(world['purges']['qb'] - purged, 60)
                self.assertEqual(state['status'], 'reverted')
                self.assertFalse(any(e[0] == 'env' for e in events))

    def test_main_reverts_without_rollout_checks_and_keeps_reverted_runs_closed(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            # The artifacts are gone: a revert uses neither, and a refused run never reads them.
            config = dict(account='123', region='test', api='api', release=str(root / 'gone'), bridge_package=str(root / 'gone'))
            config_path = root / 'config.json'
            config_path.write_text(json.dumps(config))
            directory = root / 'run'
            directory.mkdir()
            state_path = directory / 'state.json'

            def main(action, revert=None):
                argv = ['rollout.py', action, '--config', str(config_path), '--run-dir', str(directory)]
                with contextlib.ExitStack() as stack:
                    for patcher in (patch.object(sys, 'argv', argv), patch.object(rollout, 'ROOT', root), patch.object(rollout.os, 'chdir'),
                                    patch.object(rollout, 'LOG_DIRECTORY', None)):
                        stack.enter_context(patcher)
                    aws = stack.enter_context(patch.object(rollout, 'aws', return_value=dict(Account='123')))
                    pool = stack.enter_context(patch.object(rollout, 'ensure_pool'))
                    output = stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
                    if revert:
                        stack.enter_context(patch.object(rollout, 'revert', side_effect=revert))
                    try:
                        rollout.main()
                    finally:
                        # Only the account check reaches AWS, and no host is started or held.
                        self.assertEqual(aws.call_count, 1)
                        pool.assert_not_called()
                return output.getvalue()

            with self.assertRaisesRegex(ValueError, self.window):
                main('rolling-revert')
            self.assertFalse(state_path.exists())

            def stopped(config, directory, state):
                state['revertStarted'] = True
                raise RuntimeError('purge failed')
            with self.assertRaisesRegex(RuntimeError, 'purge failed'):
                main('rolling-revert', stopped)
            saved = json.loads(state_path.read_text())
            self.assertEqual((saved['status'], saved['error'], saved['revertStarted']), ('failed', 'purge failed', True))
            with self.assertRaisesRegex(ValueError, 'this run is being reverted; finish it with rolling-revert'):
                main('rolling')
            self.assertEqual(json.loads(state_path.read_text()), saved)

            state_path.write_text(json.dumps(dict(saved, status='reverted', step='reverted')))
            for action in ('rolling', 'run'):
                with self.subTest(action), self.assertRaisesRegex(ValueError, 'this run was reverted; start a new run'):
                    main(action)
            self.assertIn('already reverted', main('rolling-revert'))
            self.assertEqual(json.loads(state_path.read_text())['status'], 'reverted')

    def test_requeue_returns_the_count_and_rejects_function_errors(self):
        payloads = []
        def invoke(response, error=None):
            def aws(*args):
                payloads.append(json.loads(args[args.index('--payload') + 1]))
                Path(args[-1]).write_text(json.dumps(response))
                return dict(FunctionError=error) if error else {}
            return aws
        config = dict(region='test', bridge='bridge')
        with patch.object(rollout, 'aws', side_effect=invoke(dict(kind='judge-requeue', requeued=3))):
            self.assertEqual(rollout.requeue(config, self.old), 3)
        self.assertEqual(payloads, [dict(operation='requeue-digest', digest=self.old)])
        for response, error in [(dict(errorMessage='invalid operation'), 'Unhandled'), (dict(kind='other', requeued=1), None)]:
            with patch.object(rollout, 'aws', side_effect=invoke(response, error)), self.assertRaises(RuntimeError):
                rollout.requeue(config, self.old)

    def test_start_workers_passes_the_lane_only_when_given(self):
        with tempfile.TemporaryDirectory() as name:
            (Path(name) / 'receipt.json').write_text('{"phase":"smoke"}')
            calls = []
            with patch.object(rollout, 'run', side_effect=lambda *a: calls.append(a[1:])):
                rollout.start_workers(Path(name), request_queue='qb')
                rollout.start_workers(Path(name))
        self.assertEqual([c for c in calls if c[1] == 'start'],
                         [('judge/verify.py', 'start', '--run-dir', name, '--request-queue', 'qb'),
                          ('judge/verify.py', 'start', '--run-dir', name)])

    def test_standby_check_requires_the_lane_and_no_receive_failure(self):
        url = 'https://sqs.ap-northeast-1.amazonaws.com/123456789012/judge-dev-judge-requests-b'
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), \
                patch.object(rollout, 'submit') as submit, patch.object(rollout, 'collect', return_value=0):
            rollout.standby_ready(dict(region='test'), Path(name), self.first, url)
        self.assertEqual(submit.call_args.args[2], self.first)
        script = submit.call_args.args[-1]
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        self.assertIn(url + ' ' + str(rollout.STANDBY_WINDOW) + " <<'PY'", script)
        self.assertGreater(rollout.STANDBY_WINDOW, rollout.STANDBY_WAIT)
        code = compile(script.split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<standby check>', 'exec')
        now = 1_800_000_000.0

        def failure(age):
            # The record shape telemetry.emit writes: an aware UTC ISO timestamp.
            stamp = datetime.datetime.fromtimestamp(now - age, datetime.timezone.utc).isoformat()
            return dict(timestamp=stamp, event='failure', category='platform', reason='queue_receive_failed')

        def check(queue, *failures):
            started = dict(timestamp=datetime.datetime.fromtimestamp(now - 600, datetime.timezone.utc).isoformat(), event='worker_started')
            journal = '\n'.join(json.dumps(event) for event in [started, *failures])
            outputs = {'MainPID': '42\n', 'InvocationID': 'abc\n'}
            def check_output(args, text=False):
                return journal if args[0] == 'journalctl' else outputs[args[4]]
            with patch.object(sys, 'argv', ['-', url, str(rollout.STANDBY_WINDOW)]), patch('time.time', return_value=now), \
                    patch('subprocess.check_output', side_effect=check_output), patch('subprocess.run'), patch('builtins.print'), \
                    patch.object(Path, 'read_bytes', return_value=b'JUDGE_REQUEST_QUEUE_URL=' + queue.encode() + b'\0'):
                exec(code, {'__name__': '__main__'})

        check(url)
        with self.assertRaisesRegex(SystemExit, 'another request queue'):
            check(url.removesuffix('-b'))
        # Failures from before a fix stay in the same invocation's journal; they must not block the resumed run.
        check(url, failure(300), failure(295), failure(rollout.STANDBY_WINDOW + 1))
        for recent in (failure(rollout.STANDBY_WAIT), failure(5),
                       dict(event='failure', category='platform', reason='queue_receive_failed')):
            with self.subTest(recent=recent), self.assertRaisesRegex(SystemExit, 'cannot receive'):
                check(url, failure(300), recent)
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), \
                patch.object(rollout, 'submit'), patch.object(rollout, 'collect', return_value=1), self.assertRaises(RuntimeError):
            rollout.standby_ready(dict(region='test'), Path(name), self.first, url)

    def test_enabling_a_worker_waits_for_its_new_invocation_to_start(self):
        # systemctl returns once the unit forks; the worker logs worker_started only after hashing the runtime tree.
        script = rollout.ENABLE_WORKER
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        self.assertLess(script.index('systemctl enable --now judge-worker.service'), script.index("<<'PY'"))
        code = compile(script.split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<enable worker>', 'exec')
        # The host's command must finish inside SSM's execution timeout, as verify.py start does.
        tries, interval = (int(v) for v in script.split("python3 - ", 1)[1].split(" <<'PY'", 1)[0].split())
        self.assertLess(tries * interval, 7200)

        def run(journals, invocations=('abc',), tries=3):
            """Run the host script against journals returned poll by poll; returns the journalctl and sleep calls."""
            reads, sleeps, invocations = [], [], list(invocations)

            def check_output(args, text=False):
                if args[0] == 'journalctl':
                    reads.append(args[1])
                    return '\n'.join(json.dumps(e) for e in journals[min(len(reads), len(journals)) - 1])
                return (invocations.pop(0) if len(invocations) > 1 else invocations[0]) + '\n'
            with patch.object(sys, 'argv', ['-', str(tries), '0']), patch('subprocess.check_output', side_effect=check_output), \
                    patch('subprocess.run'), patch('time.sleep', side_effect=sleeps.append), patch('builtins.print'):
                exec(code, {'__name__': '__main__'})
            return reads, sleeps

        # Ready only once this invocation logs worker_started, which takes a few polls.
        reads, sleeps = run([[], [dict(event='worker_started')]])
        self.assertEqual((reads, len(sleeps)), (['_SYSTEMD_INVOCATION_ID=abc'] * 2, 1))
        with self.assertRaisesRegex(SystemExit, 'readiness timed out'):
            run([[]])
        with self.assertRaisesRegex(SystemExit, 'worker reported a failure'):
            run([[dict(event='failure', category='platform', reason='runtime_verification_failed')]])
        # A failing checker is the problem author's fault, as in the final health check.
        run([[dict(event='worker_started'), dict(event='failure', category='judge_code')]])
        with self.assertRaisesRegex(SystemExit, 'restarted'):
            run([[], [dict(event='worker_started')]], invocations=('abc', 'abc', 'def'))

    def test_revert_and_unchanged_runs_enable_bursts_with_the_waiting_script(self):
        scripts = {}

        def ssm_step(directory, step, config, nodes, script):
            scripts[step] = script
        self.run_rolling(prepared=self.old, extra=dict(ssm_step=ssm_step))
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory)
            self.run_revert(state, live, directory, extra=dict(ssm_step=ssm_step))
        self.assertIs(scripts['release-bursts'], rollout.ENABLE_WORKER)
        self.assertIs(scripts['revert-bursts'], rollout.ENABLE_WORKER)

    def test_lane_check_can_require_the_digest_on_several_hosts(self):
        url = 'https://sqs.ap-northeast-1.amazonaws.com/123456789012/judge-dev-judge-requests'
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), \
                patch.object(rollout, 'submit') as submit, patch.object(rollout, 'collect', return_value=0):
            rollout.lane_worker_ready(dict(region='test'), Path(name), [self.primary, self.other], url, self.old)
        self.assertEqual([c.args[2] for c in submit.call_args_list], [self.primary, self.other])
        script = submit.call_args.args[-1]
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        self.assertIn(url + ' ' + str(rollout.STANDBY_WINDOW) + ' ' + self.old + " <<'PY'", script)
        code = compile(script.split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<lane check>', 'exec')

        def check(digest):
            journal = json.dumps(dict(event='worker_started'))
            outputs = {'MainPID': '42\n', 'InvocationID': 'abc\n'}
            environ = b'JUDGE_REQUEST_QUEUE_URL=' + url.encode() + b'\0JUDGE_RUNTIME_DIGEST=' + digest.encode() + b'\0'
            with patch.object(sys, 'argv', ['-', url, str(rollout.STANDBY_WINDOW), self.old]), \
                    patch('subprocess.check_output', side_effect=lambda args, text=False: journal if args[0] == 'journalctl' else outputs[args[4]]), \
                    patch('subprocess.run'), patch('builtins.print'), patch.object(Path, 'read_bytes', return_value=environ):
                exec(code, {'__name__': '__main__'})

        check(self.old)
        with self.assertRaisesRegex(SystemExit, 'another runtime digest'):
            check(self.new)
        # A failed SSM command is reported with the receipt to inspect, never as an unexplained error.
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'new_run', return_value={}), patch.object(rollout, 'submit'), \
                patch.object(rollout, 'collect', side_effect=RuntimeError('SSM verification failed')), \
                self.assertRaisesRegex(RuntimeError, 'a worker is not ready on ' + url + '; inspect .*receipt.json'):
            rollout.lane_worker_ready(dict(region='test'), Path(name), [self.primary], url, self.old)
        with self.assertRaises(ValueError):
            rollout.lane_worker_ready(dict(region='test'), Path('.'), [self.primary], url, 'sha256:$(id)')

    def test_contest_guard_requires_the_lane_fields(self):
        base = dict(pending=0, undispatched=0, dispatchPaused=False, nextContestWindowAt=None)
        for missing in ('requestQueueUrl', 'previousInFlight'):
            status = dict(base, requestQueueUrl='queue', previousInFlight=0)
            del status[missing]
            with patch.object(rollout, 'database_status', return_value=status), self.assertRaises(ValueError):
                rollout.contest_guard({})

    def test_contest_window_and_old_bridge_block_rolling(self):
        soon = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=1)).isoformat()
        later = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=6)).isoformat().replace('+00:00', 'Z')
        base = dict(pending=0, undispatched=0, dispatchPaused=False, requestQueueUrl='queue', previousInFlight=0)
        for status, allowed in [({**base, 'nextContestWindowAt': None}, True), ({**base, 'nextContestWindowAt': later}, True),
                                ({**base, 'nextContestWindowAt': soon}, False), (dict(pending=0, undispatched=0), False),
                                (dict(pending=0, undispatched=0, dispatchPaused=False, nextContestWindowAt=None), False)]:
            with patch.object(rollout, 'database_status', return_value=status):
                if allowed:
                    rollout.contest_guard({})
                else:
                    with self.assertRaises(ValueError):
                        rollout.contest_guard({})

    def test_host_scripts_parse_and_fail_on_stale_indexes(self):
        script = rollout.os_update_command('a' * 32, 'c' * 64)
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        # A failed index fetch is only a warning by default and would upgrade nothing.
        self.assertIn('apt-get update --error-on=any &&', script)
        self.assertIn('Never-Include-Phased-Updates=true', script)
        self.assertIn('rm -f /etc/apt/apt.conf.d/99judge-snapshot', script)
        self.assertNotIn('APT::Snapshot', script)
        self.assertIn('exit 194', script)
        self.assertIn('c' * 64, script)
        first = rollout.os_update_command('a' * 32)
        subprocess.run(['bash', '-n'], input=first, text=True, check=True)
        self.assertNotIn('packages differ', first)
        with self.assertRaises(ValueError):
            rollout.os_update_command('a' * 32, '$(reboot)')
        seal = rollout.seal_command(self.new)
        subprocess.run(['bash', '-n'], input=seal, text=True, check=True)
        compile(seal.split("<<'PY'\n", 1)[1].rsplit('\nPY\n', 1)[0], '<seal>', 'exec')
        with self.assertRaises(ValueError):
            rollout.seal_command('sha256:$(id)')

    def test_os_update_removes_unused_packages_and_the_apt_cache(self):
        script = rollout.os_update_command('a' * 32)
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        order = [script.index(text) for text in ('full-upgrade', 'apt-get -y autoremove --purge', 'apt-get clean', '> "$state/packages.txt"')]
        self.assertEqual(order, sorted(order))

    # @ADR-0012 @ADR-0014
    def test_rest_of_pool_must_match_the_first_package_list_and_digest(self):
        scripts, commands = {}, []
        host = dict(runtimeDigest=self.new, passedRuntimes=['python314-isolate'], failedRuntimes=[])

        def ssm_step(directory, step, config, nodes, script):
            scripts[step] = script('a' * 32) if callable(script) else script
            return dict(region='test', commands={node: 'command' for node in nodes})

        def command(*args):
            commands.append(args)
            if 'submit' in args:
                directory = Path(args[args.index('--run-dir') + 1])
                directory.mkdir()
                nodes = [args[i + 1] for i, arg in enumerate(args) if arg == '--instance']
                (directory / 'report.json').write_text(json.dumps(dict(runtimeDigest=report_digest, hosts=dict.fromkeys(nodes, host))))
            return ''
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'ssm_step', side_effect=ssm_step), \
                patch.object(rollout, 'run', side_effect=command), \
                patch.object(rollout, 'command_output', return_value='apt output\npackages=' + 'c' * 64 + ' kernel=7.0.0-1014-aws\n'):
            directory, state = Path(name), dict(releaseSHA256='d' * 64)
            config = dict(region='test', bucket='bucket', release='worker.tar.gz', runtimes=['python314'])
            report_digest = self.new
            rollout.prepare_hosts(config, directory, state, [self.first], 'first')
            self.assertEqual(state['packages'], 'c' * 64)
            self.assertNotIn('c' * 64, scripts['os-first'])
            rollout.prepare_hosts(config, directory, state, [self.primary, self.other], 'rest', expected_digest=self.new)
            self.assertIn('if [ "$packages" != ' + 'c' * 64, scripts['os-rest'])
            self.assertIn(self.new, scripts['seal-rest'])
            installs = [args for args in commands if 'judge/deploy-ssm.py' in args]
            self.assertEqual([a[a.index('--instance') + 1] for a in installs], [self.first, self.primary, self.other])
            self.assertTrue(all(a[a.index('--expected-sha256') + 1] == 'd' * 64 for a in installs))
            report_digest = 'sha256:' + 'e' * 64
            host['runtimeDigest'] = report_digest
            with self.assertRaises(ValueError):
                rollout.prepare_hosts(config, directory, state, [self.primary, self.other], 'again', expected_digest=self.new)

    def test_prepare_hosts_passes_the_runtime_archive_only_when_configured(self):
        for extra in (dict(runtime_archive='runtime.tar.gz'), {}):
            commands = []
            with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'ssm_step', return_value={}), \
                    patch.object(rollout, 'run', side_effect=lambda *args: commands.append(args) or ''), \
                    patch.object(rollout, 'command_output', return_value='packages=' + 'c' * 64 + ' kernel=7.0.0-1014-aws\n'), \
                    patch.object(rollout, 'publication'):
                (Path(name) / 'verify-first').mkdir()
                (Path(name) / 'verify-first' / 'report.json').write_text(json.dumps(dict(hosts={self.first: {}})))
                config = dict(region='test', bucket='bucket', release='worker.tar.gz', runtimes=['python314'], **extra)
                rollout.prepare_hosts(config, Path(name), dict(releaseSHA256='d' * 64), [self.first], 'first')
            install = [args for args in commands if 'judge/deploy-ssm.py' in args][0]
            if extra:
                self.assertEqual(install[install.index('--runtime-archive') + 1], 'runtime.tar.gz')
            else:
                self.assertNotIn('--runtime-archive', install)

    def test_a_runtime_missing_from_s3_is_refused_when_no_archive_is_configured(self):
        config = dict(region='test', bucket='bucket', release='worker.tar.gz')
        missing = rollout.AWSOperationError('s3api head-object', 'An error occurred (404) when calling HeadObject')
        with patch.object(rollout, 'aws', side_effect=missing) as head:
            with self.assertRaisesRegex(ValueError, 'runtime_archive'):
                REQUIRE_RUNTIME_OBJECT(config, dict(runtimeArchiveSHA256='f' * 64))
            self.assertIn('runtimes/' + 'f' * 64 + '/runtime.tar.gz', head.call_args[0])
        with patch.object(rollout, 'aws', return_value={}):
            REQUIRE_RUNTIME_OBJECT(config, dict(runtimeArchiveSHA256='f' * 64))
        with patch.object(rollout, 'aws', side_effect=missing) as head:
            REQUIRE_RUNTIME_OBJECT(dict(config, runtime_archive='runtime.tar.gz'), dict(runtimeArchiveSHA256='f' * 64))
            REQUIRE_RUNTIME_OBJECT(dict(region='test'), {})
            head.assert_not_called()

    def test_main_refuses_a_missing_runtime_object_before_the_pool_is_touched(self):
        for exists in (False, True):
            with self.subTest(exists=exists), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', bucket='bucket', release=str(artifact),
                              bridge_package=str(artifact), pool='judge-dev', request_queue_b='qb')
                calls = []

                def aws(*args):
                    calls.append(args[2])
                    if args[1] == 's3api' and not exists:
                        raise rollout.AWSOperationError('s3api head-object', 'An error occurred (404) when calling HeadObject')
                    return dict(Account='123')

                def stop(c, hold):
                    calls.append('pool')
                    raise RuntimeError('pool reached')
                fakes = dict(aws=aws, ensure_pool=stop, require_runtime_object=REQUIRE_RUNTIME_OBJECT)
                expected = RuntimeError if exists else ValueError
                with self.assertRaisesRegex(expected, 'pool reached' if exists else 'runtime_archive'):
                    RolloutTests.run_main(self, root, 'rolling', config, None, fakes)
                self.assertEqual(calls, ['get-caller-identity', 'head-object'] + (['pool'] if exists else []))

    def test_the_runtime_reference_is_recorded_and_a_different_archive_refused(self):
        with tempfile.TemporaryDirectory() as name:
            archive = Path(name) / 'runtime.tar.gz'
            archive.write_bytes(b'runtime')
            sha = hashlib.sha256(b'runtime').hexdigest()
            for configured, reference, expected in ((True, sha, sha), (False, 'f' * 64, 'f' * 64), (True, 'f' * 64, None)):
                config = dict(release='worker.tar.gz')
                if configured:
                    config['runtime_archive'] = str(archive)
                state = {}
                with patch.object(rollout, 'runtime_reference', return_value=reference):
                    if expected is None:
                        with self.assertRaises(ValueError):
                            rollout.pin_runtime_reference(config, state)
                        self.assertEqual(state, {})
                    else:
                        rollout.pin_runtime_reference(config, state)
                        self.assertEqual(state, dict(runtimeArchiveSHA256=expected))
            state = {}
            rollout.pin_runtime_reference(dict(), state)
            self.assertEqual(state, {})

    # @ADR-0055
    def test_api_smoke_requires_both_kizu_compilers_with_only_new_version_selectable(self):
        config = dict(region='test', api='api', api_url='https://test.invalid', smoke_runtime='python314',
                      runtimes=['python314', 'kizu025', 'kizu035'])
        items = [dict(id='python314'), dict(id='kizu035')]
        old = [dict(id='kizu025')]
        catalog = dict(maintenance=False, items=items, compatibility=old, replacements=dict(kizu025='kizu035'))

        def command(*args):
            Path(args[args.index('--report') + 1]).write_text('{"status":"passed"}')

        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'run', side_effect=command) as run:
            for changes in [dict(compatibility=[]), dict(replacements={}), dict(items=items + old),
                            dict(items=items[:1]), dict(compatibility=old + [dict(id='python314')]), {}]:
                response = io.BytesIO(json.dumps(catalog | changes).encode())
                with patch.object(rollout.urllib.request, 'urlopen', return_value=response):
                    if changes:
                        with self.assertRaises(ValueError):
                            rollout.api_smoke(config, Path(name), [self.first])
                    else:
                        rollout.api_smoke(config, Path(name), [self.first])
            run.assert_called_once()

    def test_api_smoke_requires_concurrency_only_with_several_hosts(self):
        calls = []
        def command(*args):
            calls.append(args)
            Path(args[args.index('--report') + 1]).write_text('{"status":"passed"}')
            return ''
        config = dict(region='test', api='api', api_url='https://test.invalid', smoke_runtime='python314', runtimes=['python314'])
        for nodes in ([self.first], [self.first, self.primary]):
            catalog = io.BytesIO(b'{"maintenance":false,"items":[{"id":"python314"}]}')
            with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'run', side_effect=command), \
                    patch.object(rollout.urllib.request, 'urlopen', return_value=catalog):
                rollout.api_smoke(config, Path(name), nodes)
        self.assertEqual([[a[i + 1] for i, arg in enumerate(a) if arg == '--instance'] for a in calls], [[], [self.first, self.primary]])

    def test_reimage_runs_where_the_workers_are_stopped(self):
        state, events = self.run_rolling(reimage=self.reimage)
        rest = (self.primary, self.other)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertInOrder(events, ('ssm', 'hold-bursts', (self.first, self.other)), ('reimage', 'first', (self.first,), True),
                           ('plan-gate',), ('prepare', 'first', (self.first,), None), ('ssm', 'switch-stop', rest),
                           ('reimage', 'rest', rest, False), ('prepare', 'rest', rest, self.new),
                           ('api', (self.primary, self.first, self.other)), ('delete-old',))
        self.assertTrue(state['firstReimaged'] and state['restReimaged'])
        self.assertEqual([e for e in events if e[0] in ('reimage', 'plan-gate', 'delete-old')],
                         [('reimage', 'first', (self.first,), True), ('plan-gate',), ('reimage', 'rest', rest, False), ('delete-old',)])

    def test_rolling_without_reimage_does_not_touch_volumes(self):
        state, events = self.run_rolling()
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertFalse(any(e[0] in ('reimage', 'plan-gate', 'delete-old', 'reimage-preflight') for e in events))
        self.assertFalse({'reimage', 'firstReimaged', 'restReimaged', 'oldVolumesDeleted', 'oldVolumesKept'} & set(state))

    def test_a_failed_plan_gate_stops_before_the_switch(self):
        events, again, state, live = [], [], {}, self.live_lambdas()

        def refuse(directory):
            events.append(('plan-gate',))
            raise ValueError('Terraform would change aws_instance.pool')
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            with self.assertRaisesRegex(ValueError, 'would change aws_instance.pool'):
                self.run_rolling(state, events, live=live, directory=directory, reimage=self.reimage, extra=dict(plan_gate=refuse))
            self.assertFalse(any(e[:2] == ('env', 'bridge') or e[0] in ('prepare', 'start', 'standby') for e in events))
            # A resumed run checks the plan again before it switches, and does not swap the first burst again.
            state, again = self.run_rolling(state, again, live=live, directory=directory, reimage=self.reimage)
        switch = dict(JUDGE_REQUEST_QUEUE_URL='qb', JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertInOrder(again, ('plan-gate',), ('prepare', 'first', (self.first,), None), ('env', 'bridge', switch))
        self.assertFalse(any(e[:2] == ('reimage', 'first') for e in again))

    def test_resume_after_the_switch_does_not_reimage_the_first_host_again(self):
        rest = (self.primary, self.other)
        with tempfile.TemporaryDirectory() as name:
            directory, live, events = Path(name), self.live_lambdas(), Interrupt(('count', 'qa'))
            # Stopped in the drain: users are judged by the new environment on the first burst.
            with self.assertRaises(Interrupted):
                self.run_rolling({}, events, live=live, directory=directory, reimage=self.reimage)
            stopped = len(events)
            state, _ = self.run_rolling({}, events, live=live, directory=directory, reimage=self.reimage)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertEqual([e for e in events if e[:2] == ('reimage', 'first')], [('reimage', 'first', (self.first,), True)])
        # The plan was checked before the switch; the resumed run neither checks it again nor switches again.
        self.assertEqual(events.count(('plan-gate',)), 1)
        self.assertFalse(any(e[:2] == ('env', 'bridge') for e in events[stopped:]))
        self.assertInOrder(events[stopped:], ('ssm', 'switch-stop', rest), ('reimage', 'rest', rest, False), ('delete-old',))

    def test_old_volumes_are_deleted_even_when_the_watch_failed(self):
        events, state = [], {}
        with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
            self.run_rolling(state, events, reimage=self.reimage, watch=self.watching(events, dict(status='failed', maxWaitMs=30000)))
        self.assertEqual(state['step'], 'switch-watch-failed')
        self.assertInOrder(events, ('api', (self.primary, self.first, self.other)), ('delete-old',),
                           ('cmd', 'terraform', '-chdir=infra/api', 'plan'))

    def test_reimage_with_an_unchanged_digest_asks_for_restore(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            for attempt in ('first', 'resumed'):
                with self.subTest(attempt):
                    events, state = [], {}
                    with self.assertRaisesRegex(ValueError, 'reimage-restore'):
                        self.run_rolling(state, events, directory=directory, prepared=self.old, reimage=self.reimage)
                    # Nothing starts on the swapped burst, and the pool is not put back as an unchanged run would.
                    self.assertFalse(any(e[0] in ('start', 'env', 'standby', 'enable-alarm-actions') or e[:2] == ('ssm', 'release-bursts')
                                         for e in events))
                    self.assertNotIn('nothingToSwitch', state)
                    self.assertEqual(sum(e[:2] == ('reimage', 'first') for e in events), 1 if attempt == 'first' else 0)

    def test_run_refuses_reimage(self):
        for action in ('run', 'prepare', 'finish'):
            with self.subTest(action), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                              pool='judge-dev', request_queue_b='qb', reimage=self.reimage)
                calls = []
                fakes = dict(aws=lambda *a: calls.append(a[2]) or dict(Account='123'), ensure_pool=lambda c, hold: calls.append('pool'),
                             prepare=lambda c, d, s: calls.append('prepare'), finish=lambda c, d, s, report: calls.append('finish'))
                with self.assertRaisesRegex(ValueError, 'reimage is only for rolling'):
                    RolloutTests.run_main(self, root, action, config, dict(prepared=True), fakes)
                self.assertEqual(calls, [])
                self.assertFalse((root / 'run/config.json').exists())
                self.assertEqual(json.loads((root / 'run/state.json').read_text()), dict(prepared=True))

    def test_rolling_checks_reimage_before_starting_the_pool(self):
        for second, refused in ((None, 'request_queue_b'), ('qb', 'user data differs'), ('qb', None)):
            with self.subTest(refused=refused), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                              pool='judge-dev', request_queue_b=second, reimage=self.reimage)
                calls = []

                def preflight(c):
                    calls.append('reimage-preflight')
                    if refused:
                        raise ValueError(refused)
                fakes = dict(aws=lambda *a: dict(Account='123'), reimage_preflight=preflight,
                             ensure_pool=lambda c, hold: calls.append('pool'), rolling=lambda c, d, s: calls.append('rolling'))
                if refused:
                    with self.assertRaisesRegex(ValueError, refused):
                        RolloutTests.run_main(self, root, 'rolling', config, None, fakes)
                else:
                    RolloutTests.run_main(self, root, 'rolling', config, None, fakes)
                # The rolling configuration first, then the reimage checks, and only then is a stopped burst started.
                self.assertEqual(calls, {'request_queue_b': [], 'user data differs': ['reimage-preflight']}.get(
                    refused, ['reimage-preflight', 'pool', 'rolling']))

    def test_plan_gate_refuses_a_change_to_a_pool_host(self):
        def change(kind, name, actions):
            return dict(address=kind + '.' + name + '["judge-dev-judge-primary"]', mode='managed', type=kind, name=name,
                        change=dict(actions=actions))
        for resource, refused in ((change('aws_instance', 'pool', ['update']), True), (change('aws_instance', 'pool', ['delete', 'create']), True),
                                  (change('aws_instance', 'pool', ['no-op']), False), (change('aws_lambda_function', 'bridge', ['update']), False)):
            with self.subTest(type=resource['type'], actions=resource['change']['actions']), tempfile.TemporaryDirectory() as name:
                directory, commands = Path(name), []

                def run(*args):
                    commands.append(args)
                    return json.dumps(dict(resource_changes=[change('aws_vpc', 'pool', ['no-op']), resource])) if 'show' in args else ''
                with patch.object(rollout, 'run', side_effect=run):
                    if refused:
                        with self.assertRaises(ValueError) as caught:
                            rollout.plan_gate(directory)
                        self.assertIn(resource['address'], str(caught.exception))
                    else:
                        rollout.plan_gate(directory)
                plan = str(directory / 'reimage.tfplan')
                self.assertEqual(commands, [('terraform', '-chdir=infra/judge', 'plan', '-input=false', '-out=' + plan),
                                            ('terraform', '-chdir=infra/judge', 'show', '-json', plan)])

    def pool_outputs(self, environment=None):
        """Terraform outputs for the three hosts, keyed by output name; `environment(name)` gives a host's worker.env."""
        names = {self.primary: 'judge-dev-judge-primary', self.first: 'judge-dev-judge-burst-1', self.other: 'judge-dev-judge-burst-2'}
        environment = environment or (lambda name: 'JUDGE_POOL_ROLE=' + ('primary' if name.endswith('primary') else 'burst'))
        return names, dict(pool_hosts={name: dict(id=node, role='primary' if node == self.primary else 'burst') for node, name in names.items()},
                           pool_worker_environments={name: environment(name) for name in names.values()},
                           cloudwatch_agent_configs={name: json.dumps(dict(agent=dict(region='test'), host=name)) for name in names.values()})

    def test_preflight_refuses_changed_user_data(self):
        template = (rollout.ROOT / 'infra/judge/user-data-ec2.sh.tftpl').read_text()

        def environment(name, lane='qa', digest=None):
            role = 'primary' if name.endswith('primary') else 'burst'
            return '\n'.join(['AWS_DEFAULT_REGION=test', 'JUDGE_POOL_ROLE=' + role, 'JUDGE_REQUEST_QUEUE_URL=' + lane,
                              'JUDGE_RUNTIME_DIGEST=' + (digest or self.old)])
        names, outputs = self.pool_outputs(environment)
        config = dict(region='test', bucket='bucket', pool='judge-dev', release='worker.tar.gz', runtime_archive='runtime.tar.gz',
                      nodes=[self.primary, self.first, self.other], reimage=self.reimage)
        for changed in (False, True):
            with self.subTest(changed=changed):
                # The hosts were created on the other lane with an older digest; only those two lines may differ.
                stored = {node: rollout.reimage.render_user_data(template, 'test', environment(name, 'qb', self.new)) for node, name in names.items()}
                if changed:
                    stored[self.first] = stored[self.first].replace('JUDGE_POOL_ROLE=burst', 'JUDGE_POOL_ROLE=primary')
                calls = []

                def aws(region, service, operation, *args):
                    calls.append((operation,) + args)
                    if operation == 'describe-instance-attribute':
                        node = args[args.index('--instance-id') + 1]
                        return dict(InstanceId=node, UserData=dict(Value=base64.b64encode(stored[node].encode()).decode()))
                    return {}
                with patch.object(rollout, 'aws', side_effect=aws), patch.object(rollout, 'run', side_effect=lambda *a: json.dumps(outputs[a[-1]])):
                    if changed:
                        with self.assertRaises(ValueError) as caught:
                            rollout.reimage_preflight(config)
                        self.assertIn(self.first, str(caught.exception))
                        self.assertIn('JUDGE_POOL_ROLE=primary', str(caught.exception))
                    else:
                        rollout.reimage_preflight(config)
                # EC2 and S3 are only read: the agent package and each host's stored user data.
                self.assertEqual({c[0] for c in calls}, {'head-object', 'describe-instance-attribute'})
                self.assertIn(('head-object', '--bucket', 'bucket', '--key', self.reimage['cloudwatch_agent']['key']), calls)
                self.assertEqual(sum(c[0] == 'describe-instance-attribute' for c in calls), 2 if changed else 3)

    def test_preflight_refuses_a_missing_agent_package_and_a_bad_setting(self):
        config = dict(region='test', bucket='bucket', pool='judge-dev', release='worker.tar.gz', runtime_archive='runtime.tar.gz',
                      nodes=[self.primary], reimage=self.reimage)
        missing = rollout.AWSOperationError('s3api head-object', 'An error occurred (404) when calling HeadObject')
        with patch.object(rollout, 'aws', side_effect=missing) as aws, patch.object(rollout, 'run') as run:
            with self.assertRaisesRegex(ValueError, 'agent package is not in S3'):
                rollout.reimage_preflight(config)
            self.assertEqual(aws.call_count, 1)
            run.assert_not_called()
            with self.assertRaisesRegex(ValueError, 'volume_size'):
                rollout.reimage_preflight(dict(config, reimage=dict(self.reimage, volume_size=20)))
            self.assertEqual(aws.call_count, 1)

    def test_reimage_hosts_swaps_waits_checks_and_installs_the_agent_per_host(self):
        names, outputs = self.pool_outputs()
        config = dict(region='test', bucket='bucket', nodes=[self.primary, self.first, self.other], reimage=self.reimage)
        key, url = self.reimage['cloudwatch_agent']['key'], 'https://bucket.s3.dualstack.test.amazonaws.com/agent.deb?X-Amz-Signature=x'
        installer = (rollout.ROOT / 'judge/deploy/install-observability.sh').read_text()
        for nodes, label, untag in (((self.primary, self.other), 'rest', False), ((self.first,), 'first', True)):
            with self.subTest(label), tempfile.TemporaryDirectory() as name:
                directory, events, scripts, state = Path(name), [], {}, {}

                def run(*args):
                    return json.dumps(outputs[args[-1]])

                def presign(argv, **kwargs):
                    self.assertEqual(argv[:3], ['aws', 's3', 'presign'])
                    events.append(('presign',) + tuple(argv[3:]))
                    return url + '\n'

                def ssm_step(directory, step, config, targets, script):
                    events.append(('ssm', step, tuple(targets)))
                    scripts[step] = script('run') if callable(script) else script

                def swap_in(config, state, node, persist, untag=False):
                    events.append(('swap', node, untag))
                    state['swapped'] = node
                    persist()
                with patch.object(rollout.reimage, 'swap_in', side_effect=swap_in), patch.object(rollout, 'ssm_step', side_effect=ssm_step), \
                        patch.object(rollout, 'wait_ssm_online', side_effect=lambda region, targets: events.append(('online', region, tuple(targets)))), \
                        patch.object(rollout, 'run', side_effect=run), patch.object(rollout.subprocess, 'check_output', side_effect=presign):
                    rollout.reimage_hosts(config, directory, state, list(nodes), label, untag=untag)
                self.assertEqual(json.loads((directory / 'state.json').read_text()), dict(swapped=nodes[-1]))
                presign = ('presign', 's3://bucket/' + key, '--region', 'test', '--endpoint-url', 'https://s3.dualstack.test.amazonaws.com',
                           '--expires-in', '3600')
                # The download URL lasts an hour, so it is made as each host's command is sent.
                self.assertEqual(events, [('swap', node, untag) for node in nodes] + [('online', 'test', nodes), ('ssm', 'reimage-check-' + label, nodes)]
                                 + [item for node in nodes for item in (('ssm', 'reimage-agent-' + node, (node,)), presign)])
                self.assertEqual(scripts['reimage-check-' + label], rollout.reimage.bootstrap_check_command(34))
                for node in nodes:
                    self.assertEqual(scripts['reimage-agent-' + node], rollout.reimage.observability_command(
                        url, 'd' * 64, outputs['cloudwatch_agent_configs'][names[node]], installer))

    def test_a_stuck_bootstrap_check_ends_as_a_failed_step(self):
        # cloud-init status --wait has no timeout of its own; SSM's execution timeout or collect's deadline ends the step.
        config = dict(region='test', bucket='bucket', nodes=[self.first], reimage=self.reimage)
        for status in ('TimedOut', 'InProgress'):
            with self.subTest(status), tempfile.TemporaryDirectory() as name:
                sent, clock = [], [0.0]

                def aws(region, service, operation, *args):
                    if operation == 'get-caller-identity':
                        return dict(Account='123456789012')
                    if operation == 'send-command':
                        sent.append(json.loads(args[args.index('--parameters') + 1]))
                        return dict(Command=dict(CommandId='00000000-0000-4000-8000-000000000000'))
                    return dict(CommandInvocations=[dict(Status=status)])

                def sleep(seconds):
                    clock[0] += seconds
                with patch.object(verify, 'aws', side_effect=aws), patch.object(rollout.reimage, 'swap_in'), \
                        patch.object(rollout, 'wait_ssm_online'), patch.object(rollout, 'run') as run, \
                        patch.object(verify.time, 'sleep', side_effect=sleep), patch.object(verify.time, 'monotonic', side_effect=lambda: clock[0]), \
                        contextlib.redirect_stdout(io.StringIO()):
                    with self.assertRaisesRegex(RuntimeError, 'SSM verification failed' if status == 'TimedOut' else 'reimage-check-first did not finish'):
                        rollout.reimage_hosts(config, Path(name), {}, [self.first], 'first', untag=True)
                # Only the check was sent, with SSM's own execution timeout; the agent step never started.
                self.assertEqual([p['executionTimeout'] for p in sent], [['7200']])
                run.assert_not_called()

    def test_the_agent_url_stays_out_of_the_command_log(self):
        names, outputs = self.pool_outputs()
        config = dict(region='test', bucket='bucket', nodes=[self.primary, self.first, self.other], reimage=self.reimage)
        # A presigned URL made with temporary credentials carries the session token.
        url = 'https://bucket.s3.dualstack.test.amazonaws.com/agent.deb?X-Amz-Security-Token=session-token'
        scripts = {}

        def child(args, **kwargs):
            # What run() starts: the Terraform outputs, and the presign too if it went through run().
            return subprocess.CompletedProcess(args, 0, url + '\n' if args[:3] == ('aws', 's3', 'presign') else json.dumps(outputs[args[-1]]), '')

        def ssm_step(directory, step, config, targets, script):
            scripts[step] = script('run') if callable(script) else script
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'LOG_DIRECTORY', Path(name)), \
                patch.object(rollout.subprocess, 'run', side_effect=child), \
                patch.object(rollout.subprocess, 'check_output', return_value=url + '\n'), \
                patch.object(rollout.reimage, 'swap_in'), patch.object(rollout, 'wait_ssm_online'), patch.object(rollout, 'ssm_step', side_effect=ssm_step):
            rollout.reimage_hosts(config, Path(name), {}, [self.first], 'first', untag=True)
            log = (Path(name) / 'commands.log').read_text()
        self.assertIn(url, scripts['reimage-agent-' + self.first])
        self.assertIn('command: terraform -chdir=infra/judge', log)
        self.assertNotIn('session-token', log)

    def test_kept_old_volumes_are_named_and_recorded(self):
        deleted, kept = 'vol-0123456789abcdef0', 'vol-0123456789abcdef2'

        def delete(config, state, persist):
            state['reimage'].update(deleted=[deleted], kept={kept: 'volume is in-use'})
            return [deleted]
        for report, step in ((dict(status='passed', maxWaitMs=1200), 'complete'), (dict(status='failed', maxWaitMs=30000), 'switch-watch-failed')):
            with self.subTest(step):
                events, state, printed = [], {}, []
                with patch.object(rollout, 'print', create=True, side_effect=lambda *a, **k: printed.append(' '.join(map(str, a)))), \
                        contextlib.suppress(ValueError):
                    self.run_rolling(state, events, reimage=self.reimage, watch=self.watching(events, report),
                                     extra={'reimage.delete_old_volumes': delete})
                # A finished run says that a volume was left behind, and why.
                self.assertEqual(state['step'], step)
                self.assertEqual((state['oldVolumesDeleted'], state['oldVolumesKept']), ([deleted], {kept: 'volume is in-use'}))
                self.assertIn('old root volume kept: ' + kept + ' (volume is in-use)', printed)

    def test_an_empty_or_null_reimage_block_is_refused(self):
        # A malformed block must not turn into a plain rolling, or into a run that ignores it.
        for block in ({}, None):
            for action, message in (('rolling', r'reimage\.volume_size'), ('run', 'reimage is only for rolling')):
                with self.subTest(block=block, action=action), tempfile.TemporaryDirectory() as name:
                    root = Path(name)
                    artifact = root / 'artifact'
                    artifact.write_bytes(b'x')
                    config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                                  pool='judge-dev', request_queue_b='qb', reimage=block)
                    calls = []
                    fakes = dict(aws=lambda *a: calls.append(a[2]) or dict(Account='123'), ensure_pool=lambda c, hold: calls.append('pool'),
                                 rolling=lambda c, d, s: calls.append('rolling'), prepare=lambda c, d, s: calls.append('prepare'))
                    with self.assertRaisesRegex(ValueError, message):
                        RolloutTests.run_main(self, root, action, config, None, fakes)
                    self.assertFalse({'pool', 'rolling', 'prepare'} & set(calls))

    def test_main_finishes_an_interrupted_swap_before_starting_the_pool(self):
        hosts = {self.first: dict(started=False), self.primary: dict(started=False), self.other: dict(started=True)}
        saved = dict(firstHost=self.first, reimage=dict(run='r', hosts=hosts), step='reimage-rest', status='failed')
        for action in ('rolling', 'rolling-revert', 'prune', 'run', 'prepare', 'finish'):
            with self.subTest(action), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                              pool='judge-dev', request_queue_b='qb', reimage=self.reimage)
                calls = []
                fakes = dict(aws=lambda *a: dict(Account='123'), reimage_preflight=lambda c: calls.append('preflight'),
                             ensure_pool=lambda c, hold: calls.append('pool'), rolling=lambda c, d, s: calls.append('rolling'),
                             revert=lambda c, d, s: calls.append('revert'),
                             cleanup_after_success=lambda c, d, s, strict=False: calls.append('prune'))

                def swap(config, state, node, persist, untag=False):
                    calls.append(('swap', node, untag))
                with patch.object(rollout.reimage, 'swap_in', side_effect=swap), contextlib.suppress(ValueError):
                    RolloutTests.run_main(self, root, action, config, json.loads(json.dumps(saved)), fakes)
                # Only rolling finishes the swaps, and before any host is started; the first burst keeps its digest tag off.
                expected = dict(rolling=['preflight', ('swap', self.first, True), ('swap', self.primary, False), 'pool', 'rolling'],
                                **{'rolling-revert': ['revert'], 'prune': ['prune']})
                self.assertEqual(calls, expected.get(action, []))

    def test_finishing_interrupted_swaps_leaves_started_hosts_and_runs_without_records_alone(self):
        with tempfile.TemporaryDirectory() as name, patch.object(rollout.reimage, 'swap_in') as swap:
            hosts = {self.first: dict(started=True), self.primary: dict(started=True)}
            for state in (dict(firstHost=self.first, reimage=dict(run='r', hosts=hosts)), dict(firstHost=self.first), {}):
                rollout.finish_interrupted_swaps(dict(region='test', reimage=self.reimage), Path(name), state)
            swap.assert_not_called()

    def test_an_attach_cut_short_is_finished_with_the_real_swap(self):
        node, config = test_reimage.NODE, test_reimage.CONFIG

        def ec2():
            fake = test_reimage.FakeEC2()
            fake.add_instance(node, tags={'Name': 'judge-dev-burst-1', 'JudgeInstalledDigest': test_reimage.DIGEST})
            fake.add_volume(test_reimage.OLD, tags=test_reimage.OLD_TAGS, node=node)
            return fake

        def begun():
            return dict(firstHost=node, reimage=dict(run=test_reimage.RUN, ami=test_reimage.AMI, snapshot=test_reimage.SNAPSHOT, hosts={}))
        whole = ec2()
        with patch.object(rollout.reimage, 'aws', whole):
            rollout.reimage.swap_in(config, begun(), node, lambda: None, untag=True)
        with tempfile.TemporaryDirectory() as name:
            directory, fake, state = Path(name), ec2(), begun()
            # The run stops at the attach: the old root is off, the new volume is not on.
            fake.fail_at = [call[0] for call in whole.calls].index('attach-volume')
            with patch.object(rollout.reimage, 'aws', fake):
                with self.assertRaises(test_reimage.Crash):
                    rollout.reimage.swap_in(config, state, node, lambda: rollout.save(directory / 'state.json', state), untag=True)
                self.assertEqual((fake.instances[node]['State'], fake.instances[node]['Devices']), ('stopped', {}))
                # What ensure_pool would do next, and EC2 refuses.
                with self.assertRaises(rollout.AWSOperationError):
                    fake(test_reimage.REGION, 'ec2', 'start-instances', '--instance-ids', node)
                state = json.loads((directory / 'state.json').read_text())
                rollout.finish_interrupted_swaps(config, directory, state)
            host = state['reimage']['hosts'][node]
            self.assertTrue(host['swapped'] and host['started'])
            self.assertEqual(json.loads((directory / 'state.json').read_text())['reimage']['hosts'][node], host)
        self.assertEqual(fake.instances[node]['State'], 'running')
        self.assertEqual(fake.instances[node]['Devices'], {test_reimage.DEVICE: dict(VolumeId=host['new'], Status='attached', DeleteOnTermination=True)})
        self.assertNotIn('JudgeInstalledDigest', fake.instances[node]['Tags'])

    def run_restore(self, state, live, directory, events=None, **kwargs):
        return self.run_rolling(state, events, live=live, directory=directory, action=rollout.restore, reimage=self.reimage, **kwargs)

    def before_the_switch(self, directory, at=('prepare', 'first')):
        """A reimage rolling stopped at `at`, before the lane switch: the first burst is on its new root volume."""
        state, live = {}, self.live_lambdas()
        with self.assertRaises(Interrupted):
            self.run_rolling(state, Interrupt(at), live=live, directory=directory, reimage=self.reimage)
        self.assertIn(self.first, state['reimage']['hosts'])
        return state, live

    def digest_tag(self, digest):
        return ('create-tags', '--resources', self.first, '--tags', 'Key=JudgeInstalledDigest,Value=' + digest)

    def without_hold_time(self, events):
        return [e[:-1] + ('Key=JudgeMaintenanceHoldUntil',) if e[0] == 'create-tags' and 'JudgeMaintenanceHoldUntil' in e[-1] else e
                for e in events]

    def test_restore_puts_the_first_burst_back_before_the_switch(self):
        hold = ('create-tags', '--resources', self.primary, self.first, self.other, '--tags', 'Key=JudgeMaintenanceHoldUntil')
        # Stopped while the first burst was prepared, once its standby worker ran on lane b, and after a bridge update
        # that did not take effect: users are judged on the old environment in each.
        for at, mark in ((('prepare', 'first'), {}), (('standby',), {}), (('standby',), dict(laneSwitchAttempted=True, step='switch-lane'))):
            with self.subTest(at=at, mark=mark), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.before_the_switch(directory, at)
                if mark:
                    rollout.save(directory / 'state.json', dict(json.loads((directory / 'state.json').read_text()), **mark))
                state, events = self.run_restore(state, live, directory)
                # Only a run that may have sent the bridge update waits for it to be applied before asking the bridge.
                self.assertEqual(self.without_hold_time(events), ([self.bridge_wait] if mark else []) + [
                    ('swap-back', self.first), self.digest_tag(self.old), ('online', (self.first,)),
                    ('enable-alarm-actions', '--alarm-names', 'alarm'), ('ssm', 'restore-bursts', (self.first, self.other)),
                    ('ready', (self.first, self.other), 'qa', self.old), hold])
                self.assertEqual((state['status'], state['step']), ('restored', 'restored'))
                self.assertTrue(state['restoreStarted'] and state['volumeRestored'] and state['maintenanceHoldReleased'])
                self.assertNotIn(self.first, state['reimage']['hosts'])
                self.assertEqual(json.loads((directory / 'state.json').read_text()), state)
                # Neither the bridge nor the API was touched.
                self.assertEqual(live, self.live_lambdas())

    def test_restore_refuses_after_the_switch(self):
        # Recorded as switched, and switched on the bridge without the record: users are judged on the new environment.
        for at in (None, ('env', 'bridge')):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.stopped_rolling(directory, at=at, reimage=self.reimage)
                self.assertEqual(bool(state.get('digestSwitched')), at is None)
                saved, events = (directory / 'state.json').read_text(), []
                with self.assertRaisesRegex(ValueError, 'resume the rolling.*rolling-revert'):
                    self.run_restore(state, live, directory, events)
                # A recorded switch needs no question; an unrecorded one is asked about once the update has settled.
                self.assertEqual(events, [] if at is None else [self.bridge_wait])
                self.assertEqual((directory / 'state.json').read_text(), saved)

    bridge_wait = ('cmd', 'aws', 'lambda', 'wait')

    def test_restore_waits_for_a_bridge_update_that_is_still_being_applied(self):
        # rolling was killed inside the bridge update's wait: the bridge answers with the old configuration until the
        # update lands, and would then send everything to a lane whose only worker the restore had stopped.
        switched = dict(JUDGE_REQUEST_QUEUE_URL='qb', JUDGE_RUNTIME_DIGEST=self.new, JUDGE_PREVIOUS_RUNTIME_DIGEST=self.old)
        with tempfile.TemporaryDirectory() as name:
            directory, events, waits = Path(name), [], []
            state, live = self.before_the_switch(directory, ('standby',))
            rollout.save(directory / 'state.json', dict(json.loads((directory / 'state.json').read_text()),
                                                        laneSwitchAttempted=True, step='switch-lane'))
            saved = (directory / 'state.json').read_text()

            def run(*args):
                events.append(('cmd',) + args[:3])
                if args[:4] == ('aws', 'lambda', 'wait', 'function-updated-v2'):
                    waits.append(args[4:])
                    # The update lands while the restore waits.
                    live['bridge'].update(switched)
            with self.assertRaisesRegex(ValueError, 'resume the rolling.*rolling-revert'):
                self.run_restore(state, live, directory, events, extra=dict(run=run))
            # The wait came first, so the bridge was asked only after the update; nothing was changed.
            self.assertEqual(waits, [('--region', 'test', '--function-name', 'bridge')])
            self.assertEqual(events, [self.bridge_wait])
            self.assertEqual((directory / 'state.json').read_text(), saved)

    def test_restore_refuses_a_run_without_reimage(self):
        # A rolling without reimage, and one with it stopped before the first burst was swapped: no volume to put back.
        for at, overrides in ((('prepare', 'first'), {}), (('ssm', 'hold-bursts'), dict(reimage=self.reimage))):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory, state, live = Path(name), {}, self.live_lambdas()
                with self.assertRaises(Interrupted):
                    self.run_rolling(state, Interrupt(at), live=live, directory=directory, **overrides)
                self.assertNotIn('reimage', state)
                saved, events = (directory / 'state.json').read_text(), []
                with self.assertRaisesRegex(ValueError, 'no root volume swap'):
                    self.run_restore(state, live, directory, events)
                self.assertEqual(events, [])
                self.assertEqual((directory / 'state.json').read_text(), saved)

    def test_rolling_and_restore_refuse_a_restored_run(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.before_the_switch(directory)
            state, _ = self.run_restore(state, live, directory)
            self.assertEqual(state['status'], 'restored')
            saved = (directory / 'state.json').read_text()
            for action, message in ((rollout.rolling, 'this run was restored; start a new run'), (rollout.restore, 'ended as restored')):
                with self.subTest(action.__name__):
                    events = []
                    with self.assertRaisesRegex(ValueError, message):
                        self.run_rolling(state, events, live=live, directory=directory, action=action, reimage=self.reimage)
                    self.assertEqual(events, [])
                    self.assertEqual((directory / 'state.json').read_text(), saved)

    def test_an_interrupted_restore_does_not_swap_back_twice(self):
        for at in (('enable-alarm-actions',), ('ssm', 'restore-bursts'), ('ready',)):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.before_the_switch(directory)
                first = Interrupt(at)
                with self.assertRaises(Interrupted):
                    self.run_restore(state, live, directory, first)
                state, second = self.run_restore(state, live, directory)
                events = first + second
                self.assertEqual((state['status'], state['step']), ('restored', 'restored'))
                self.assertEqual(events.count(('swap-back', self.first)), 1)
                self.assertEqual(events.count(self.digest_tag(self.old)), 1)
                # The rest of the pool is put back again on resume; each of those calls is safe to repeat.
                self.assertInOrder(second, ('enable-alarm-actions', '--alarm-names', 'alarm'), ('ssm', 'restore-bursts', (self.first, self.other)),
                                   ('ready', (self.first, self.other), 'qa', self.old))

    def test_a_restore_stopped_right_after_the_swap_back_finishes(self):
        # swap_back removes the host record as its last act; the resumed restore carries on instead of refusing the run.
        for at in (('swap-back',), self.digest_tag(self.old), ('online',)):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.before_the_switch(directory)
                with self.assertRaises(Interrupted):
                    self.run_restore(state, live, directory, Interrupt(at))
                saved = json.loads((directory / 'state.json').read_text())
                self.assertTrue(saved['restoreStarted'])
                self.assertNotIn(self.first, saved['reimage']['hosts'])
                self.assertNotIn('volumeRestored', saved)
                state, events = self.run_restore(state, live, directory)
                self.assertEqual((state['status'], state['step']), ('restored', 'restored'))
                # The repeated swap_back finds no record and leaves the host alone; the tag and the wait are repeated.
                self.assertInOrder(events, ('swap-back', self.first), self.digest_tag(self.old), ('online', (self.first,)),
                                   ('ssm', 'restore-bursts', (self.first, self.other)), ('ready', (self.first, self.other), 'qa', self.old))

    def test_revert_with_reimage_restores_the_first_volume_and_tag(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory, reimage=self.reimage)
            self.assertIn(self.first, state['reimage']['hosts'])
            state, events = self.run_revert(state, live, directory, reimage=self.reimage)
        untag = ('delete-tags', '--resources', self.first, '--tags', 'Key=JudgeInstalledDigest')
        hold = ('create-tags', '--resources', self.primary, self.first, self.other, '--tags', 'Key=JudgeMaintenanceHoldUntil')
        # Today's revert up to the purge wait, then the first burst goes back on its original volume, which holds the
        # old environment, and judges again with the other burst.
        self.assertEqual(self.without_hold_time(events), [
            ('ready', (self.primary,), 'qa', self.old),
            ('env', 'bridge', self.reverted()), ('sleep', 125), ('env', 'api', dict(JUDGE_CPP_IMAGE=self.old)),
            ('ssm', 'revert-stop', (self.first,)), untag, ('stop-instances', '--instance-ids', self.first),
            ('purge-queue', '--queue-url', 'qb'), ('requeue', self.new), ('sync', self.old, self.new, 'a'),
            ('enable-alarm-actions', '--alarm-names', 'alarm'), ('count', 'qb'),
            ('swap-back', self.first), self.digest_tag(self.old), ('online', (self.first,)),
            ('ssm', 'revert-bursts', (self.first, self.other)), ('ready', (self.first, self.other), 'qa', self.old),
            hold, ('api', (self.primary,))])
        self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))
        self.assertTrue(state['revertVolume'] and state['revertVolumeRestored'])
        self.assertNotIn(self.first, state['reimage']['hosts'])

    refreshing = dict(reimage, refresh=True)

    def joining(self, *nodes):
        """Fakes for a pool in which `nodes` are hosts Terraform has just made: no rollout installed a worker on them."""
        return dict(new_hosts=lambda c, d, hosts: [node for node in hosts if node in nodes])

    def test_rolling_takes_hosts_without_a_worker_only_when_it_reimages_every_host(self):
        for settings in (None, self.reimage, dict(self.reimage, refresh=False)):
            with self.subTest(reimage=settings):
                state, events = {}, []
                with self.assertRaisesRegex(ValueError, 'reimage.refresh'):
                    self.run_rolling(state, events, extra=self.joining(self.other), reimage=settings)
                # Refused before the alarms, the bursts or any volume changed.
                self.assertFalse([e for e in events if e[0] in ('disable-alarm-actions', 'ssm', 'reimage', 'prepare', 'env')])
        state, events = self.run_rolling(extra=self.joining(self.other), reimage=self.refreshing)
        self.assertEqual((state['status'], state['step'], state['newHosts']), ('passed', 'complete', [self.other]))
        # The new host is held, swapped and prepared like the others, and judges at the end.
        self.assertInOrder(events, ('ssm', 'hold-bursts', (self.first, self.other)), ('reimage', 'first', (self.first,), True),
                           ('ssm', 'switch-stop', (self.primary, self.other)), ('reimage', 'rest', (self.primary, self.other), False),
                           ('prepare', 'rest', (self.primary, self.other), self.new), ('healthy', self.new))

    def test_the_hosts_without_a_worker_are_decided_once(self):
        probes = []

        def new_hosts(config, directory, nodes):
            probes.append(tuple(nodes))
            return [self.other]
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory, reimage=self.refreshing, extra=dict(new_hosts=new_hosts))
            self.assertEqual((probes, state['newHosts']), ([(self.first, self.other)], [self.other]))
            # A resumed run does not ask again: by then the host may hold a worker this run installed.
            with self.assertRaises(TimeoutError):
                self.run_rolling(state, live=live, directory=directory, in_flight=(2,), reimage=self.refreshing,
                                 extra=dict(new_hosts=new_hosts))
        self.assertEqual(len(probes), 1)

    def test_revert_leaves_a_host_without_a_worker_alone(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory, reimage=self.refreshing, extra=self.joining(self.other))
            state, events = self.run_revert(state, live, directory, reimage=self.refreshing)
        # Only the first burst holds the old environment again; enabling a worker that was never installed would fail.
        self.assertIn(('ssm', 'revert-bursts', (self.first,)), events)
        self.assertIn(('ready', (self.first,), 'qa', self.old), events)
        self.assertFalse([e for e in events if e[:2] in (('ssm', 'revert-bursts'), ('ready',)) and self.other in e[2 if e[0] == 'ssm' else 1]])
        self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))

    def test_restore_leaves_a_host_without_a_worker_alone(self):
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            state, live = self.stopped_rolling(directory, at=('prepare', 'first', (self.first,), None), reimage=self.refreshing,
                                               extra=self.joining(self.other))
            state, events = self.run_rolling(state, live=live, directory=directory, action=rollout.restore, reimage=self.refreshing)
        self.assertIn(('ssm', 'restore-bursts', (self.first,)), events)
        self.assertIn(('ready', (self.first,), 'qa', self.old), events)
        self.assertEqual((state['status'], state['step']), ('restored', 'restored'))

    def test_stop_command_passes_a_host_without_a_worker(self):
        script = rollout.stop_command('run-1')
        subprocess.run(['bash', '-n'], input=script, text=True, check=True)
        # The check comes before anything that needs the worker's files, and ends the script without an error.
        guard = script.index("echo 'no worker installed'")
        self.assertLess(script.index('[ ! -e /etc/systemd/system/judge-worker.service ]; then'), guard)
        self.assertLess(guard, script.index('exit 0'))
        self.assertLess(script.index('exit 0'), script.index('systemctl disable --now judge-worker.service'))
        subprocess.run(['bash', '-n'], input=rollout.PROBE_WORKER, text=True, check=True)
        # Run against paths that do not exist: it ends before systemctl or tar.
        with tempfile.TemporaryDirectory() as name:
            absent = script.replace('/etc/systemd/system/judge-worker.service', name + '/unit').replace('/opt/judge', name + '/judge')
            self.assertNotIn(' /var/lib/judge-backups', absent.split('exit 0')[0])
            done = subprocess.run(['bash', '-c', absent], capture_output=True, text=True)
            self.assertEqual((done.returncode, done.stdout), (0, 'no worker installed\n'))
            probe = rollout.PROBE_WORKER.replace('/etc/systemd/system/judge-worker.service', name + '/unit').replace('/opt/judge', name + '/judge')
            self.assertEqual(subprocess.run(['bash', '-c', probe], capture_output=True, text=True).stdout, 'new\n')
            # User data makes /opt/judge (worker.env) on a host no rollout has reached: that alone is still a new host.
            Path(name, 'judge').mkdir()
            self.assertEqual(subprocess.run(['bash', '-c', probe], capture_output=True, text=True).stdout, 'new\n')
            self.assertEqual(subprocess.run(['bash', '-c', absent], capture_output=True, text=True).stdout, 'no worker installed\n')
            Path(name, 'unit').write_text('')
            self.assertEqual(subprocess.run(['bash', '-c', probe], capture_output=True, text=True).stdout, 'installed\n')

    def test_new_hosts_reads_each_probe(self):
        answers = {self.first: 'installed\n', self.other: 'new\n'}
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'ssm_step', return_value=dict(region='test')) as step, \
                patch.object(rollout, 'command_output', side_effect=lambda receipt, node: answers[node]):
            self.assertEqual(rollout.new_hosts(dict(region='test'), Path(name), [self.first, self.other]), [self.other])
            self.assertEqual(step.call_args.args[1:], ('probe-workers', dict(region='test'), [self.first, self.other], rollout.PROBE_WORKER))
            answers[self.other] = ''
            # No answer is not "installed": a host the probe could not read must not be enabled later by mistake.
            with self.assertRaisesRegex(ValueError, self.other):
                rollout.new_hosts(dict(region='test'), Path(name), [self.first, self.other])

    def test_revert_without_reimage_leaves_the_first_host_stopped(self):
        # Without a record for the first burst (no reimage, or a host that was not swapped) it keeps the new
        # environment, so it stays stopped as before.
        unswapped = dict(reimage_hosts=lambda c, d, s, nodes, label, untag=False: None)
        for overrides in ({}, dict(reimage=self.reimage, extra=unswapped)):
            with self.subTest(reimage='reimage' in overrides), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.stopped_rolling(directory, **overrides)
                state, events = self.run_revert(state, live, directory, **overrides)
                self.assertEqual(state['status'], 'reverted')
                self.assertFalse(any(e[0] in ('swap-back', 'online') for e in events))
                self.assertNotIn(self.digest_tag(self.old), events)
                self.assertEqual([e for e in events if e[:2] == ('ssm', 'revert-bursts')], [('ssm', 'revert-bursts', (self.other,))])
                self.assertIn(('ready', (self.other,), 'qa', self.old), events)
                self.assertIs(state['revertVolume'], False)

    def test_a_revert_stopped_right_after_the_swap_back_restores_the_tag_and_the_burst(self):
        # swap_back removes the host record as its last act; the resumed revert decides by its saved flag, not the record.
        for at in (('swap-back',), self.digest_tag(self.old), ('online',), ('ssm', 'revert-bursts')):
            with self.subTest(at=at), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.stopped_rolling(directory, reimage=self.reimage)
                first = Interrupt(at)
                with self.assertRaises(Interrupted):
                    self.run_revert(state, live, directory, first, reimage=self.reimage)
                self.assertNotIn(self.first, json.loads((directory / 'state.json').read_text())['reimage']['hosts'])
                state, second = self.run_revert(state, live, directory, reimage=self.reimage)
                events = first + second
                self.assertEqual((state['status'], state['step']), ('reverted', 'reverted'))
                self.assertEqual([e for e in events if e[:2] == ('env', 'bridge')], [('env', 'bridge', self.reverted())])
                if at == ('ssm', 'revert-bursts'):
                    self.assertEqual(events.count(('swap-back', self.first)), 1)
                else:
                    self.assertInOrder(second, self.digest_tag(self.old), ('online', (self.first,)))
                self.assertInOrder(second, ('ssm', 'revert-bursts', (self.first, self.other)), ('ready', (self.first, self.other), 'qa', self.old))

    def test_main_restores_without_rollout_checks(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            # The artifacts are gone: a restore uses neither, like a revert.
            config = dict(account='123', region='test', api='api', release=str(root / 'gone'), bridge_package=str(root / 'gone'),
                          pool='judge-dev', request_queue_b='qb', reimage=self.reimage)
            # An unfinished swap is put back by the restore itself, never finished first.
            saved = dict(firstHost=self.first, reimage=dict(run='r', hosts={self.first: dict(swapped=False, started=False)}),
                         step='reimage-first', status='failed')
            state_path, calls = root / 'run/state.json', []
            fakes = dict(aws=lambda *a: calls.append(a[2]) or dict(Account='123'), ensure_pool=lambda c, hold: calls.append('pool'),
                         preflight=lambda c: calls.append('preflight'), reimage_preflight=lambda c: calls.append('reimage-preflight'),
                         restore=lambda c, d, s: calls.append('restore'))
            with patch.object(rollout.reimage, 'swap_in', side_effect=lambda *a, **k: calls.append('swap')):
                RolloutTests.run_main(self, root, 'reimage-restore', config, saved, fakes)
                self.assertEqual(calls, ['get-caller-identity', 'restore'])

                def stopped(config, directory, state):
                    state['restoreStarted'] = True
                    raise RuntimeError('swap back failed')
                with self.assertRaisesRegex(RuntimeError, 'swap back failed'):
                    RolloutTests.run_main(self, root, 'reimage-restore', config, None, dict(fakes, restore=stopped))
                stopped_state = json.loads(state_path.read_text())
                self.assertEqual((stopped_state['status'], stopped_state['error'], stopped_state['restoreStarted']),
                                 ('failed', 'swap back failed', True))
                # A refusal changes nothing; a restored run, which has restoreStarted, keeps its status too.
                def refuse(config, directory, state):
                    raise ValueError('refused')
                with self.assertRaisesRegex(ValueError, 'refused'):
                    RolloutTests.run_main(self, root, 'reimage-restore', config, saved, dict(fakes, restore=refuse))
                self.assertEqual(json.loads(state_path.read_text()), saved)
                restored = dict(stopped_state, status='restored', step='restored')
                real = {name: fake for name, fake in fakes.items() if name != 'restore'}
                with self.assertRaisesRegex(ValueError, 'ended as restored'):
                    RolloutTests.run_main(self, root, 'reimage-restore', config, restored, real)
                self.assertEqual(json.loads(state_path.read_text()), restored)
            self.assertNotIn('swap', calls)

    def test_rolling_refuses_a_run_being_restored_before_any_swap(self):
        # A restore stopped inside swap_back keeps the host record; finishing that swap would put the new volume back on.
        saved = dict(firstHost=self.first, reimage=dict(run='r', hosts={self.first: dict(swapped=False, started=False)}),
                     restoreStarted=True, step='restore-volume', status='failed')
        message = 'this run is being restored; finish it with reimage-restore'
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            artifact = root / 'artifact'
            artifact.write_bytes(b'x')
            config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                          pool='judge-dev', request_queue_b='qb', reimage=self.reimage)
            calls = []
            fakes = dict(aws=lambda *a: dict(Account='123'), reimage_preflight=lambda c: calls.append('reimage-preflight'),
                         ensure_pool=lambda c, hold: calls.append('pool'), rolling=lambda c, d, s: calls.append('rolling'))
            with patch.object(rollout.reimage, 'swap_in', side_effect=lambda *a, **k: calls.append('swap')), \
                    self.assertRaisesRegex(ValueError, message):
                RolloutTests.run_main(self, root, 'rolling', config, saved, fakes)
            self.assertEqual(calls, [])
            self.assertEqual(json.loads((root / 'run/state.json').read_text()), saved)
        events = []
        with self.assertRaisesRegex(ValueError, message):
            self.run_rolling(dict(saved), events, reimage=self.reimage)
        self.assertEqual(events, [])

    def released(self, release='b', runtime='2'):
        """What main saves for a run with a release, before rolling starts."""
        return dict(releaseSHA256=release * 64, runtimeArchiveSHA256=runtime * 64)

    def test_rolling_records_the_live_pair_once_after_the_all_host_smoke(self):
        everyone = ('api', (self.primary, self.first, self.other))
        with tempfile.TemporaryDirectory() as name:
            directory, live, events = Path(name), self.live_lambdas(), Interrupt(('cmd', 'terraform'))
            record = dict(record_published=lambda c, s: events.append(('record', s['step'], s['liveAt'], s.get('status'))))
            with self.assertRaises(Interrupted):
                self.run_rolling(self.released(), events, live=live, directory=directory, extra=record)
            stamped = json.loads((directory / 'state.json').read_text())['liveAt']
            # Recorded as soon as every host judged through the public API, before the run is passed.
            self.assertInOrder(events, everyone, ('record', 'record-published', stamped, 'running'), ('cmd', 'terraform', '-chdir=infra/api', 'plan'))
            # A resumed run repeats the smoke, but neither stamps another time nor records again.
            state, events = self.run_rolling({}, events, live=live, directory=directory, extra=record)
        self.assertEqual((state['status'], state['step'], state['liveAt']), ('passed', 'complete', stamped))
        self.assertEqual(sum(e[0] == 'record' for e in events), 1)
        self.assertEqual(events.count(everyone), 2)
        self.assertTrue(state['publishedRecorded'])
        self.assertNotIn('completedAt', state)
        # A rolling without a release (an OS update) has no pair to record.
        with patch.object(rollout, 'record_published') as untouched:
            state, _ = self.run_rolling()
        untouched.assert_not_called()
        self.assertIn('liveAt', state)
        self.assertNotIn('publishedRecorded', state)

    def test_a_failed_watch_still_records_the_live_pair(self):
        objects = {**self.release_versions('e', '9', '2026-09-10'), **self.release_versions('a', '1', '2026-09-20'),
                   **self.release_versions('b', '2', '2026-09-21')}
        config, s3, deleted, written = self.fake_s3(objects, self.published_body(('a', '1'), None))
        events, state = [], self.released('b', '2')
        with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
            self.run_rolling(state, events, s3=s3, account='123', bucket='bucket',
                             watch=self.watching(events, dict(status='failed', maxWaitMs=30000)))
        self.assertEqual(state['step'], 'switch-watch-failed')
        self.assertNotEqual(state.get('status'), 'passed')
        self.assertTrue(state['publishedRecorded'])
        live = self.entry('b', '2', state['liveAt'])
        self.assertEqual(written, [('releases/published.json', dict(current=live, previous=self.entry('a', '1', 1000)))])
        self.assertEqual(deleted, [])
        # The next rollout that passes keeps that pair as previous, so its archives outlive the cleanup.
        objects.update(self.release_versions('c', '3', '2026-09-22'))
        later = self.passed('c', '3', live_at=state['liveAt'] + 60)
        with tempfile.TemporaryDirectory() as name, patch.object(rollout, 'aws', side_effect=s3), contextlib.redirect_stdout(io.StringIO()):
            rollout.cleanup_after_success(config, Path(name), later, strict=True)
        self.assertEqual(written[-1][1], dict(current=self.entry('c', '3', later['liveAt']), previous=live))
        self.assertEqual(sorted(item['Key'] for item in deleted), sorted(
            [f'releases/{r * 64}/worker.tar.gz' for r in 'ae'] + [f'runtimes/{r * 64}/runtime.tar.gz' for r in '19']))
        self.assertIn(f'releases/{"b" * 64}/worker.tar.gz', objects)
        self.assertIn(f'runtimes/{"2" * 64}/runtime.tar.gz', objects)

    def test_a_record_failure_inside_the_run_leaves_it_passed(self):
        def down(config, state):
            raise RuntimeError('S3 is down')
        state, events = self.run_rolling(self.released(), extra=dict(record_published=down))
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertEqual(state['publishRecordError'], 'S3 is down')
        self.assertNotIn('publishedRecorded', state)
        self.assertIn(('cmd', 'terraform', '-chdir=infra/judge', 'apply'), events)

    def test_runs_that_never_passed_the_all_host_smoke_record_nothing(self):
        objects = {**self.release_versions('a', '1', '2026-09-20'), **self.release_versions('b', '2', '2026-09-21')}

        def broken(config, directory, nodes):
            if len(nodes) > 1:
                raise ValueError('API smoke did not pass')
            return directory / 'api.json'

        def at_the_smoke(directory, s3):
            state = self.released()
            with self.assertRaisesRegex(ValueError, 'API smoke did not pass'):
                self.run_rolling(state, directory=directory, s3=s3, account='123', bucket='bucket', extra=dict(api_smoke=broken))
            return state

        def reverted(directory, s3):
            state, live = self.stopped_rolling(directory)
            state, _ = self.run_revert(state, live, directory)
            self.assertEqual(state['status'], 'reverted')
            return dict(state, **self.released())
        for stopped in (at_the_smoke, reverted):
            with self.subTest(stopped.__name__), tempfile.TemporaryDirectory() as name:
                config, s3, deleted, written = self.fake_s3(dict(objects), self.published_body(('a', '1'), None))
                state = stopped(Path(name), s3)
                self.assertNotIn('liveAt', state)
                self.assertNotIn('publishedRecorded', state)
                # prune on it writes nothing either.
                with patch.object(rollout, 'aws', side_effect=s3), self.assertRaisesRegex(ValueError, 'liveAt'):
                    rollout.cleanup_after_success(config, Path(name), state, strict=True)
                self.assertEqual((deleted, written), ([], []))

    def run_redo(self, directory, node, events=None, **kwargs):
        return self.run_rolling({}, events, directory=directory, reimage=self.reimage,
                                action=lambda config, directory, state: rollout.redo(config, directory, state, node), **kwargs)

    def failed_swap(self, directory, label):
        """A reimage rolling stopped inside the swap of the `label` hosts: their checks ran and did not pass."""
        def reimage_hosts(config, directory, state, nodes, phase, untag=False):
            for node in nodes:
                state['reimage']['hosts'][node] = dict(old='vol-old', new='vol-new', device='/dev/sda1', swapped=True, started=True)
            rollout.save(directory / 'state.json', state)
            if phase == label:
                for name in ['reimage-check-' + phase] + ['reimage-agent-' + node for node in nodes[:1]]:
                    (directory / name).mkdir()
                    (directory / name / 'receipt.json').write_text('{}')
                raise RuntimeError('reimage-check-' + phase + ' did not finish')
        state, live = {}, self.live_lambdas()
        with self.assertRaisesRegex(RuntimeError, 'did not finish'):
            self.run_rolling(state, live=live, directory=directory, reimage=self.reimage, extra=dict(reimage_hosts=reimage_hosts))
        self.assertEqual(state['step'], 'reimage-' + label)
        return state, live

    def set_aside(self, directory, name):
        return sorted(path.name.split('.redo-')[0] for path in directory.iterdir() if path.name.startswith(name + '.redo-'))

    def test_redo_discards_the_new_volume_of_a_host_that_failed_its_swap(self):
        rest = (self.primary, self.other)
        for label, node in (('first', self.first), ('rest', self.primary), ('rest', self.other)):
            with self.subTest(label=label, node=node), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.failed_swap(directory, label)
                agent = 'reimage-agent-' + (self.first if label == 'first' else self.primary)
                lambdas = json.loads(json.dumps(live))
                state, events = self.run_redo(directory, node, live=live)
                # Only the named host loses its new volume; neither the bridge nor any worker is touched.
                self.assertEqual(events, [('discard', node)])
                self.assertEqual(live, lambdas)
                self.assertEqual(state['reimage']['hosts'][node], dict(old='vol-old', new=None, device='/dev/sda1', swapped=False, started=False))
                self.assertEqual(json.loads((directory / 'state.json').read_text()), state)
                self.assertEqual(state['step'], 'reimage-' + label)
                # The phase's check, and this host's agent installation, are sent again by the resumed run.
                self.assertFalse((directory / ('reimage-check-' + label)).exists())
                self.assertEqual(self.set_aside(directory, 'reimage-check-' + label), ['reimage-check-' + label])
                self.assertEqual((directory / agent).exists(), not agent.endswith(node))
                self.assertEqual(self.set_aside(directory, agent), [agent] if agent.endswith(node) else [])
                # Repeating it is harmless, and the resumed rolling goes through the phase again and passes.
                self.run_redo(directory, node, live=live)
                state, events = self.run_rolling({}, live=live, directory=directory, reimage=self.reimage)
                self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
                self.assertIn(('reimage', label, (self.first,) if label == 'first' else rest, label == 'first'), events)
                self.assertTrue(state['firstReimaged'] and state['restReimaged'])

    def test_redo_clears_the_mark_of_a_finished_phase(self):
        # Stopped between the save of the mark and the next step: the phase must run again for the fresh volume.
        for label, node, mark in (('first', self.first, 'firstReimaged'), ('rest', self.other, 'restReimaged')):
            with self.subTest(label), tempfile.TemporaryDirectory() as name:
                directory = Path(name)
                state, live = self.failed_swap(directory, label)
                rollout.save(directory / 'state.json', dict(json.loads((directory / 'state.json').read_text()), **{mark: True}))
                state, _ = self.run_redo(directory, node, live=live)
                self.assertNotIn(mark, state)
                self.assertNotIn(mark, json.loads((directory / 'state.json').read_text()))

    def test_redo_refuses_every_run_that_does_not_stand_at_the_swap_of_the_named_host(self):
        record = dict(old='vol-old', new='vol-new', device='/dev/sda1', swapped=True, started=True)
        hosts = {self.first: record, self.primary: record, self.other: record}
        at_rest = dict(firstHost=self.first, step='reimage-rest', status='failed', switched=True, digestSwitched=True,
                       laneSwitchAttempted=True, reimage=dict(run='r', hosts=hosts))
        at_first = dict(firstHost=self.first, step='reimage-first', status='failed', reimage=dict(run='r', hosts={self.first: record}))
        refused = [
            # Runs that are over, or are being put back.
            *[(dict(at_rest, status=status), self.primary, 'ended as ' + status) for status in ('passed', 'reverted', 'restored', 'unchanged')],
            (dict(at_first, restoreStarted=True), self.first, 'restored or reverted'),
            (dict(at_rest, revertStarted=True), self.primary, 'restored or reverted'),
            # No record for the host: a run without reimage, a host that was not swapped, an unknown host.
            ({key: value for key, value in at_rest.items() if key != 'reimage'}, self.primary, 'no root volume swap'),
            (at_first, self.primary, 'no root volume swap'),
            (at_rest, 'i-0123456789abcdef9', 'no root volume swap'),
            # The first burst only at reimage-first and before any switch attempt; it judges for everyone afterwards.
            (at_rest, self.first, 'stands at'),
            (dict(at_first, laneSwitchAttempted=True), self.first, 'stands at'),
            (dict(at_first, digestSwitched=True), self.first, 'stands at'),
            # The other hosts only at reimage-rest.
            (dict(at_first, reimage=dict(run='r', hosts=hosts)), self.primary, 'stands at'),
            *[(dict(at_rest, step=step), self.primary, 'stands at') for step in (
                'prepare-first', 'reimage-plan', 'switch-lane', 'drain-previous', 'prepare-rest', 'start-rest', 'api-smoke',
                'delete-old-volumes', 'switch-watch-failed', 'complete')],
        ]
        for saved, node, message in refused:
            with self.subTest(step=saved['step'], status=saved['status'], node=node, message=message), tempfile.TemporaryDirectory() as name:
                directory, events = Path(name), []
                rollout.save(directory / 'state.json', saved)
                (directory / 'reimage-check-rest').mkdir()
                before = (directory / 'state.json').read_text()
                with self.assertRaisesRegex(ValueError, message):
                    self.run_redo(directory, node, events)
                self.assertEqual(events, [])
                self.assertEqual((directory / 'state.json').read_text(), before)
                self.assertEqual(sorted(path.name for path in directory.iterdir()), ['reimage-check-rest', 'state.json'])

    def test_redo_refuses_a_phase_whose_os_update_was_sent(self):
        # Every host of the phase passed its swap by then; a fresh volume would be left without the update and the worker.
        with tempfile.TemporaryDirectory() as name:
            directory, events = Path(name), []
            self.failed_swap(directory, 'rest')
            rollout.save(directory / 'state.json', dict(json.loads((directory / 'state.json').read_text()), restReimaged=True))
            (directory / 'os-rest').mkdir()
            before = (directory / 'state.json').read_text()
            with self.assertRaisesRegex(ValueError, 'os-rest'):
                self.run_redo(directory, self.primary, events)
            self.assertEqual(events, [])
            self.assertEqual((directory / 'state.json').read_text(), before)
            self.assertTrue((directory / 'reimage-check-rest').exists())

    def test_after_a_redo_the_resumed_run_swaps_the_host_afresh(self):
        node, config = test_reimage.NODE, test_reimage.CONFIG
        fake = test_reimage.FakeEC2()
        fake.add_instance(node, tags={'Name': 'judge-dev-judge-primary', 'JudgeInstalledDigest': test_reimage.DIGEST})
        fake.add_volume(test_reimage.OLD, tags=test_reimage.OLD_TAGS, node=node)
        with tempfile.TemporaryDirectory() as name, patch.object(rollout.reimage, 'aws', fake), contextlib.redirect_stdout(io.StringIO()) as printed:
            directory = Path(name)
            state = dict(firstHost='i-0123456789abcdef1', step='reimage-rest', status='failed', switched=True,
                         reimage=dict(run=test_reimage.RUN, ami=test_reimage.AMI, snapshot=test_reimage.SNAPSHOT, hosts={}))
            persist = lambda: rollout.save(directory / 'state.json', state)
            # The swap itself finished, but the host never came back: user data failed before it configured the SSM agent.
            rollout.reimage.swap_in(config, state, node, persist)
            first = state['reimage']['hosts'][node]['new']
            original = json.loads(json.dumps(fake.volumes[test_reimage.OLD]))
            rollout.redo(config, directory, state, node)
            self.assertEqual((fake.instances[node]['State'], fake.instances[node]['Devices']), ('stopped', {}))
            self.assertEqual(set(fake.volumes), {test_reimage.OLD})
            self.assertIn('rolling', printed.getvalue())
            # What main does next for the resumed rolling, before it starts the pool.
            state = json.loads((directory / 'state.json').read_text())
            rollout.finish_interrupted_swaps(config, directory, state)
            host = state['reimage']['hosts'][node]
            self.assertTrue(host['swapped'] and host['started'])
            self.assertNotEqual(host['new'], first)
            self.assertEqual(json.loads((directory / 'state.json').read_text())['reimage']['hosts'][node], host)
        self.assertEqual(fake.instances[node]['State'], 'running')
        self.assertEqual(fake.instances[node]['Devices'], {test_reimage.DEVICE: dict(VolumeId=host['new'], Status='attached', DeleteOnTermination=True)})
        # The original volume was never touched: it waits for delete-old-volumes with this run's tags.
        self.assertEqual(fake.volumes[test_reimage.OLD], original)
        # A rest host keeps its digest tag: the bridge does not start it while it publishes another digest.
        self.assertEqual(fake.instances[node]['Tags']['JudgeInstalledDigest'], test_reimage.DIGEST)

    def test_main_redoes_without_rollout_checks_and_needs_the_node(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            # The artifacts are gone: a redo uses neither, like a restore.
            config = dict(account='123', region='test', api='api', release=str(root / 'gone'), bridge_package=str(root / 'gone'),
                          pool='judge-dev', request_queue_b='qb', reimage=self.reimage)
            saved = dict(firstHost=self.first, reimage=dict(run='r', hosts={self.primary: dict(swapped=True, started=True)}),
                         step='reimage-rest', status='failed', error='EC2 pool hosts did not come online in SSM')
            state_path, calls = root / 'run/state.json', []
            fakes = dict(aws=lambda *a: calls.append(a[2]) or dict(Account='123'), ensure_pool=lambda c, hold: calls.append('pool'),
                         preflight=lambda c: calls.append('preflight'), reimage_preflight=lambda c: calls.append('reimage-preflight'),
                         finish_interrupted_swaps=lambda c, d, s: calls.append('finish-swaps'),
                         redo=lambda c, d, s, node: calls.append(('redo', node)))
            RolloutTests.run_main(self, root, 'reimage-redo', config, saved, fakes, ['--node', self.primary])
            self.assertEqual(calls, ['get-caller-identity', ('redo', self.primary)])
            # The run keeps its state for the rolling that resumes it, also when the redo is refused or stops.
            self.assertEqual(json.loads(state_path.read_text()), saved)

            def refuse(config, directory, state, node):
                raise ValueError('refused')
            with self.assertRaisesRegex(ValueError, 'refused'):
                RolloutTests.run_main(self, root, 'reimage-redo', config, saved, dict(fakes, redo=refuse), ['--node', self.primary])
            self.assertEqual(json.loads(state_path.read_text()), saved)
            calls.clear()
            with self.assertRaisesRegex(ValueError, '--node'):
                RolloutTests.run_main(self, root, 'reimage-redo', config, saved, fakes)
            self.assertEqual(calls, ['get-caller-identity'])

    def test_an_unchanged_digest_without_a_swap_ends_unchanged_although_reimage_is_configured(self):
        # The block was left in after the migration: the first burst has the size already, so it was not swapped and
        # there is no volume for reimage-restore to put back.
        events = []
        unswapped = dict(reimage_hosts=lambda c, d, s, nodes, label, untag=False: events.append(('reimage', label)))
        state, events = self.run_rolling({}, events, prepared=self.old, reimage=self.reimage, extra=unswapped)
        self.assertEqual((state['status'], state['step']), ('unchanged', 'unchanged'))
        self.assertEqual(state['reimage']['hosts'], {})
        # The pool is put back as after any unchanged run: the alarms, and every burst judging on the lane in use.
        self.assertInOrder(events, ('reimage', 'first'), ('enable-alarm-actions', '--alarm-names', 'alarm'), ('start', 'verify-first', 'qa'),
                           ('ssm', 'release-bursts', (self.other,)), ('ready', (self.first, self.other), 'qa', self.old))
        self.assertFalse(any(e[:2] == ('env', 'bridge') for e in events))

    def test_reimage_refuses_a_first_burst_that_is_not_a_host_of_the_published_digest(self):
        # After an earlier rolling-revert the burst holds the reverted environment and has no tag; a restore or a
        # revert of this run would put it back, on that volume, as a host of the published digest.
        for tag in (None, self.new):
            with self.subTest(tag=tag):
                events, state = [], {}
                with self.assertRaisesRegex(ValueError, 'ordinary rollout'):
                    self.run_rolling(state, events, reimage=self.reimage, instance_tags={self.first: tag})
                # Refused before the alarms, the bursts or any volume change.
                self.assertFalse(any(e[0] in ('reimage', 'disable-alarm-actions', 'ssm', 'prepare') for e in events))
                self.assertNotIn('reimage', state)
        # The tag is looked at again right before the swap: here it went away while the bursts were being held.
        tags, events, state = {}, [], {}

        def hold(directory, step, config, nodes, script):
            events.append(('ssm', step, tuple(nodes)))
            tags[self.first] = None
        with self.assertRaisesRegex(ValueError, 'ordinary rollout'):
            self.run_rolling(state, events, reimage=self.reimage, instance_tags=tags, extra=dict(ssm_step=hold))
        self.assertEqual(state['step'], 'reimage-first')
        self.assertIn(('ssm', 'hold-bursts', (self.first, self.other)), events)
        self.assertFalse(any(e[0] in ('reimage', 'prepare') for e in events))
        self.assertEqual(state['reimage']['hosts'], {})

    def test_the_first_burst_tag_is_not_asked_for_once_its_swap_is_recorded_or_without_reimage(self):
        # The swap itself takes the tag off, so a resumed run finds none.
        with tempfile.TemporaryDirectory() as name:
            directory, live, tags = Path(name), self.live_lambdas(), {}
            with self.assertRaises(Interrupted):
                self.run_rolling({}, Interrupt(('prepare', 'first')), live=live, directory=directory, reimage=self.reimage, instance_tags=tags)
            tags[self.first] = None
            state, _ = self.run_rolling({}, live=live, directory=directory, reimage=self.reimage, instance_tags=tags)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        # A burst that has the size already is never swapped and has no record. Once its phase is over the tag is not
        # asked for either: after the switch it names the new digest, and the run must still be able to resume.
        unswapped = dict(reimage_hosts=lambda c, d, s, nodes, label, untag=False: None)
        with tempfile.TemporaryDirectory() as name:
            directory, live, tags = Path(name), self.live_lambdas(), {}
            with self.assertRaises(Interrupted):
                self.run_rolling({}, Interrupt(('count', 'qa')), live=live, directory=directory, reimage=self.reimage,
                                 instance_tags=tags, extra=unswapped)
            tags[self.first] = self.new
            state, _ = self.run_rolling({}, live=live, directory=directory, reimage=self.reimage, instance_tags=tags, extra=unswapped)
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
        self.assertEqual(state['reimage']['hosts'], {})
        # A rolling without reimage swaps nothing and does not look at the tag.
        state, _ = self.run_rolling(instance_tags={self.first: None})
        self.assertEqual((state['status'], state['step']), ('passed', 'complete'))

    def test_swaps_are_not_finished_for_a_run_that_is_over(self):
        hosts = {self.first: dict(started=False), self.primary: dict(started=False)}
        over = (dict(status='reverted', step='reverted'), dict(status='passed', step='complete'), dict(status='unchanged', step='unchanged'),
                dict(status='failed', step='switch-watch-failed', switchWatchFailed=True, switchWatch=dict(status='failed', maxWaitMs=30000)))
        for ended in over:
            with self.subTest(step=ended['step']), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                              pool='judge-dev', request_queue_b='qb', reimage=self.reimage)
                saved = dict(firstHost=self.first, reimage=dict(run='r', hosts=hosts), **ended)
                calls = []
                fakes = dict(aws=lambda *a: dict(Account='123'), reimage_preflight=lambda c: calls.append('reimage-preflight'),
                             finish_interrupted_swaps=lambda c, d, s: calls.append('finish-swaps'),
                             ensure_pool=lambda c, hold: calls.append('pool'), rolling=lambda c, d, s: calls.append('rolling'),
                             cleanup_after_success=lambda c, d, s, strict=False: calls.append('cleanup'))
                with patch.object(rollout.reimage, 'swap_in', side_effect=lambda *a, **k: calls.append('swap')), \
                        contextlib.suppress(ValueError):
                    RolloutTests.run_main(self, root, 'rolling', config, json.loads(json.dumps(saved)), fakes)
                # No host of a finished run is stopped or started again.
                self.assertEqual(calls, ['cleanup'] if ended['status'] == 'passed' else [])

    def test_reinvoking_a_finished_run_of_an_old_format_release_keeps_its_result(self):
        # A run completed before the release was split: its release still embeds the runtime archive.
        watch = dict(status='failed', step='switch-watch-failed', switchWatchFailed=True, switchWatch=dict(status='failed', maxWaitMs=30000))
        for ended, action in ((dict(status='passed', step='complete', releasePruned=True), 'rolling'),
                              (dict(status='passed', step='complete', releasePruned=True), 'run'), (watch, 'rolling')):
            with self.subTest(step=ended['step'], action=action), tempfile.TemporaryDirectory() as name:
                root = Path(name)
                artifact = root / 'artifact'
                artifact.write_bytes(b'x')
                config = dict(account='123', region='test', api='api', release=str(artifact), bridge_package=str(artifact),
                              pool='judge-dev', request_queue_b='qb')
                calls = []
                fakes = dict(aws=lambda *a: dict(Account='123'), ensure_pool=lambda c, hold: calls.append('pool'),
                             rolling=lambda c, d, s: calls.append('rolling'), prepare=lambda c, d, s: calls.append('prepare'))
                with patch.object(rollout, 'runtime_reference', side_effect=ValueError('old-format release')):
                    if ended['status'] == 'passed':
                        output = RolloutTests.run_main(self, root, action, config, dict(ended), fakes)
                        self.assertIn('already complete', output)
                    else:
                        with self.assertRaisesRegex(ValueError, 'switch latency check failed'):
                            RolloutTests.run_main(self, root, action, config, dict(ended), fakes)
                saved = json.loads((root / 'run/state.json').read_text())
                self.assertEqual((saved['status'], saved['step']), (ended['status'], ended['step']))
                self.assertNotEqual(saved.get('error'), 'old-format release')
                self.assertEqual(calls, [])
