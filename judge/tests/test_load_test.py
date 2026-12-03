import importlib.util
import json
import random
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest
import unittest.mock
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
spec = importlib.util.spec_from_file_location('load_test', ROOT / 'load-test.py')
load_test = importlib.util.module_from_spec(spec)
spec.loader.exec_module(load_test)

PROFILE = json.loads((ROOT / 'load-profile.json').read_text())
SUSTAINED = json.loads((ROOT / 'load-profile-sustained.json').read_text())


def passing():
    """A stage report that meets every condition."""
    return dict(people=150, aborted=None, errors=0,
                judge=dict(maxWaitSeconds=41.5, codeRunP90Seconds=30.0, unfinished=0, je=0, deadLetters=0, skipped=0, rejected=0,
                           planned=1000, accepted=1000, logJudgeMeanSeconds=3.6, recordedJudgeMeanSeconds=3.7),
                api=dict(lambdaThrottles=0, gateway5xx=0, refused=0, bridgeErrors=0, unexpected=0, reads=30000, readsPlanned=30000),
                database=dict(cpuMax=45.0, connectionsMax=88, byteBalanceMin=99.0))


class ScheduleTests(unittest.TestCase):
    def test_the_profile_is_the_first_twenty_minutes_of_a_contest(self):
        self.assertEqual((PROFILE['people'], PROFILE['stepSeconds'], len(PROFILE['sent'])), (53, 10, 120))
        self.assertEqual((SUSTAINED['people'], SUSTAINED['stepSeconds'], len(SUSTAINED['sent'])), (79, 10, 120))
        for profile in (PROFILE, SUSTAINED):
            self.assertTrue(all(type(count) is int and count >= 0 for count in profile['sent']))
            self.assertEqual(len(profile['judgeSeconds']), 20)
            self.assertTrue(all(0.1 < seconds < 60 for seconds in profile['judgeSeconds']))
        # The start of a contest is light; the sustained profile is the heavy stretch of a long one.
        self.assertAlmostEqual(load_test.recorded_mean(PROFILE), 3.7, delta=0.1)
        self.assertAlmostEqual(load_test.recorded_mean(SUSTAINED), 6.4, delta=0.1)
        self.assertAlmostEqual(load_test.recorded_mean(PROFILE, minutes=1), PROFILE['judgeSeconds'][0])

    def test_the_work_of_a_judgement_follows_the_recorded_judging_time(self):
        self.assertEqual(load_test.work_for(load_test.JUDGE_BASE_SECONDS + load_test.JUDGE_WORK_SECONDS), 1.0)
        self.assertAlmostEqual(load_test.work_for(6.3), 1.0, delta=0.01)
        # Lighter than the tool can make a judgement, or absurdly heavy: clamped, never zero or negative.
        self.assertEqual((load_test.work_for(1.0), load_test.work_for(100)), (0.02, 3.0))
        flat = dict(PROFILE, judgeSeconds=[load_test.JUDGE_BASE_SECONDS + load_test.JUDGE_WORK_SECONDS] * 10 + [2.9 + 3.4 * 2] * 10)
        jobs = load_test.schedule(flat, 53, random.Random(1))
        self.assertEqual({work for t, _, _, work in jobs if t < 600}, {1.0})
        self.assertEqual({work for t, _, _, work in jobs if t >= 600}, {2.0})
        self.assertEqual({work for _, _, _, work in load_test.schedule(flat, 53, random.Random(1), work=0.5) if _ is not None} - {0.5, 1.0}, set())

    def test_the_recorded_number_of_people_reproduces_the_recorded_counts(self):
        jobs = load_test.schedule(PROFILE, 53, random.Random(1))
        self.assertEqual(len(jobs), sum(PROFILE['sent']))
        for step, count in enumerate(PROFILE['sent']):
            self.assertEqual(len([t for t, _, _, _ in jobs if step * 10 <= t < step * 10 + 10]), count)
        self.assertEqual(jobs, sorted(jobs))

    def test_more_people_send_in_proportion(self):
        total = sum(PROFILE['sent'])
        for people in (100, 150):
            sizes = [len(load_test.schedule(PROFILE, people, random.Random(seed))) for seed in range(20)]
            expected = total * people / 53
            self.assertLess(abs(sum(sizes) / len(sizes) - expected), expected * 0.02)
        # The busiest minute grows with the crowd too.
        jobs = load_test.schedule(PROFILE, 150, random.Random(3))
        busiest = max(len([t for t, _, _, _ in jobs if minute * 60 <= t < minute * 60 + 60]) for minute in range(20))
        self.assertGreater(busiest, 39 * 150 / 53 * 0.9)

    def test_minutes_cut_the_schedule(self):
        jobs = load_test.schedule(PROFILE, 53, random.Random(1), minutes=3)
        self.assertEqual(len(jobs), sum(PROFILE['sent'][:18]))
        self.assertLess(max(t for t, _, _, _ in jobs), 180)

    def test_kinds_and_languages_follow_their_shares(self):
        jobs = load_test.schedule(PROFILE, 530, random.Random(2))
        for table, position in ((load_test.KINDS, 1), (load_test.LANGUAGES, 2)):
            self.assertAlmostEqual(sum(share for _, share in table), 1.0)
            for name, share in table:
                got = len([job for job in jobs if job[position] == name]) / len(jobs)
                self.assertLess(abs(got - share), 0.04, name)
        self.assertEqual(set(load_test.sources()), {name for name, _ in load_test.LANGUAGES})

    def test_reads_follow_the_measured_rates(self):
        events = load_test.read_events(150, 1200, random.Random(4))
        self.assertEqual(events, sorted(events))
        busy = sum(n for t, n in events if t < 300)
        calm = sum(n for t, n in events if t >= 300)
        self.assertLess(abs(busy - 150 * 29 * 5), 150 * 29 * 5 * 0.08)
        self.assertLess(abs(calm - 150 * 10 * 15), 150 * 10 * 15 * 0.08)
        self.assertEqual({n for _, n in events}, {1, load_test.PAGE_REQUESTS})
        self.assertEqual(load_test.read_events(10, 120, random.Random(4))[-1][0] < 120, True)

    def test_cases_have_right_answers(self):
        cases = load_test.cases(4)
        self.assertEqual([case['isSample'] for case in cases], [True, True, False, False])
        for case in cases:
            n = int(case['input'])
            self.assertEqual(int(case['output']), sum(i * i for i in range(1, n + 1)) % 1_000_000_007)


class SourceTests(unittest.TestCase):
    def test_the_python_solution_gives_the_expected_output_whatever_the_work(self):
        case = dict(input='1234', output=str(sum(i * i for i in range(1, 1235)) % 1_000_000_007))
        for work in (0.01, 1, 3):
            source = load_test.sources(work)['python314']
            done = subprocess.run([sys.executable, '-I', '-c', source], input=case['input'], capture_output=True, text=True, check=True)
            self.assertEqual(done.stdout.strip(), case['output'])
        # More work repeats the loop more often, in every language.
        light, heavy = load_test.sources(1), load_test.sources(2)
        self.assertIn('repeat < 150;', light['cpp23-gcc'])
        self.assertIn('repeat < 300;', heavy['cpp23-gcc'])
        self.assertIn('range(15)', light['pypy311'])
        self.assertIn('range(30)', heavy['pypy311'])
        self.assertIn('range(1)', load_test.sources(0.01)['pypy311'])

    @unittest.skipUnless(shutil.which('g++'), 'needs g++')
    def test_the_cpp_solution_gives_the_expected_output(self):
        with tempfile.TemporaryDirectory() as name:
            Path(name, 'a.cpp').write_text(load_test.sources(0.03)['cpp23-gcc'])
            subprocess.run(['g++', '-O2', '-o', name + '/a', name + '/a.cpp'], check=True)
            done = subprocess.run([name + '/a'], input='1234', capture_output=True, text=True, check=True)
        self.assertEqual(done.stdout.strip(), str(sum(i * i for i in range(1, 1235)) % 1_000_000_007))


class AccountTests(unittest.TestCase):
    def test_an_account_is_never_asked_past_the_api_limits(self):
        now = [0.0]
        accounts = load_test.Accounts(3, clock=lambda: now[0])
        # Two submissions per account and window, then none.
        self.assertEqual([accounts.take('submission') for _ in range(7)], [0, 1, 2, 0, 1, 2, None])
        # The other kinds have their own limits.
        self.assertEqual(sorted(accounts.take('sample') for _ in range(9)), [0, 0, 0, 1, 1, 1, 2, 2, 2])
        self.assertIsNone(accounts.take('sample'))
        now[0] = load_test.LIMIT_WINDOW - 0.5
        self.assertIsNone(accounts.take('submission'))
        now[0] = load_test.LIMIT_WINDOW + 0.5
        self.assertIsNotNone(accounts.take('submission'))
        self.assertGreater(load_test.LIMIT_WINDOW, 60)

    def test_an_account_runs_one_code_at_a_time(self):
        accounts = load_test.Accounts(2, clock=lambda: 0.0)
        first, second = accounts.take('code-run'), accounts.take('code-run')
        self.assertEqual({first, second}, {0, 1})
        # The API shows an account only its newest code run, so a second one would hide the first.
        self.assertIsNone(accounts.take('code-run'))
        accounts.release(first)
        self.assertEqual(accounts.take('code-run'), first)

    def test_take_is_safe_from_many_threads(self):
        accounts, taken = load_test.Accounts(50, clock=lambda: 0.0), []
        def worker():
            for _ in range(10):
                taken.append(accounts.take('submission'))
        threads = [threading.Thread(target=worker) for _ in range(20)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        got = [index for index in taken if index is not None]
        self.assertEqual(len(got), 100)
        self.assertTrue(all(got.count(index) == 2 for index in range(50)))


class VerdictTests(unittest.TestCase):
    def test_a_stage_within_every_limit_passes(self):
        self.assertEqual(load_test.verdict(passing()), [])

    def test_each_condition_fails_the_stage(self):
        for section, key, value in (
                ('judge', 'maxWaitSeconds', 60.5), ('judge', 'codeRunP90Seconds', 61), ('judge', 'unfinished', 1), ('judge', 'je', 1),
                ('judge', 'deadLetters', 1), ('judge', 'skipped', 3), ('judge', 'rejected', 1), ('api', 'unexpected', 4),
                ('judge', 'accepted', 949), ('api', 'reads', 28499), ('api', 'lambdaThrottles', 1), ('api', 'gateway5xx', 2),
                ('judge', 'logJudgeMeanSeconds', 3.2), ('judge', 'logJudgeMeanSeconds', None),
                ('api', 'refused', 1), ('api', 'bridgeErrors', 1), ('database', 'cpuMax', 70.0), ('database', 'connectionsMax', 150),
                ('database', 'byteBalanceMin', 89.9)):
            with self.subTest(key=key):
                report = passing()
                report[section][key] = value
                self.assertEqual(len(load_test.verdict(report)), 1)
        report = passing()
        report['errors'] = 2
        self.assertEqual(len(load_test.verdict(report)), 1)
        # An aborted stage is reported once, as aborted, not also as a stage that sent too little.
        report = passing()
        report['aborted'] = 'database CPU over 80%'
        report['judge']['accepted'], report['api']['reads'] = 200, 5000
        self.assertEqual(load_test.verdict(report), ['aborted: database CPU over 80%'])

    def test_the_limits_themselves_pass(self):
        report = passing()
        report['judge'].update(maxWaitSeconds=60, codeRunP90Seconds=60)
        report['database'].update(cpuMax=69.9, connectionsMax=149, byteBalanceMin=90)
        report['judge']['accepted'], report['api']['reads'] = 950, 28500
        report['judge']['logJudgeMeanSeconds'] = 3.33
        self.assertEqual(load_test.verdict(report), [])

    def test_a_value_that_was_not_measured_is_not_a_pass(self):
        for section, key in (('judge', 'maxWaitSeconds'), ('judge', 'deadLetters'), ('api', 'lambdaThrottles'), ('api', 'gateway5xx'),
                             ('database', 'cpuMax'), ('database', 'connectionsMax'), ('database', 'byteBalanceMin')):
            with self.subTest(key=key):
                report = passing()
                report[section][key] = None
                reasons = load_test.verdict(report)
                self.assertEqual(len(reasons), 1)
                self.assertIn('not measured', reasons[0])


class ClientTests(unittest.TestCase):
    def answer(self, client, status, body=b'{}', error=None):
        """Make the client's next connection answer `status`, or fail with `error`; returns the fake connection."""
        connection = unittest.mock.Mock()
        if error:
            connection.request.side_effect = error
        else:
            response = connection.getresponse.return_value
            response.status, response.read.return_value = status, body
            response.getheader.return_value = 'application/json'
        client.local.connection = connection
        return connection

    def test_answers_are_sorted_into_refused_unexpected_and_ordinary(self):
        client = load_test.Client('https://api.test')
        for status, body, missing_ok in ((200, b'{}', False), (202, b'{}', False), (404, b'{}', True),
                                         (429, b'{"error":"submission_rate_limited"}', False)):
            self.answer(client, status, body)
            self.assertEqual(client.call('GET', '/x', missing_ok=missing_ok)[0], status)
        self.assertEqual((client.unexpected, client.refused_at), ({}, []))
        for status in (401, 403, 400, 404):
            self.answer(client, status)
            client.call('GET', '/x')
        self.assertEqual(client.unexpected, {401: 1, 403: 1, 400: 1, 404: 1})
        for status, body in ((503, b'{}'), (502, b'{}'), (429, b'{"message":"Too Many Requests"}')):
            self.answer(client, status, body)
            client.call('GET', '/x')
        self.assertEqual(len(client.refused_at), 3)

    def test_a_post_is_never_sent_twice(self):
        client = load_test.Client('https://api.test')
        with patch.object(load_test.http.client, 'HTTPSConnection') as fresh:
            fresh.return_value.getresponse.return_value.status = 200
            fresh.return_value.getresponse.return_value.read.return_value = b''
            broken = self.answer(client, 0, error=ConnectionResetError())
            # The first POST may have arrived, so a second would be a judgement nobody follows.
            self.assertEqual(client.call('POST', '/my/submissions', dict(a=1))[0], 0)
            self.assertEqual((broken.request.call_count, fresh.call_count), (1, 0))
            # A read on a kept connection the server closed is tried once more on a new one.
            self.answer(client, 0, error=ConnectionResetError())
            self.assertEqual(client.call('GET', '/runtimes')[0], 200)
            self.assertEqual(fresh.call_count, 1)


class StageTests(unittest.TestCase):
    def stage(self, accounts=2):
        class Args:
            contest, work = 'contest', 1.0
        users = [dict(username=str(i), problem='p' + str(i)) for i in range(accounts)]
        return load_test.Stage(Args, dict(api_url='https://api.test', region='test'), dict(database='db'), users,
                               ['token'] * accounts, [], random.Random(1))

    def test_the_watcher_does_not_take_a_code_run_for_a_stuck_submission(self):
        stage = stage_ = self.stage()
        old = load_test.time.monotonic() - load_test.ABORT_WAIT_SECONDS - 5
        stage.jobs.append(dict(kind='code-run', id='c', sentAt=old))
        with patch.object(load_test, 'metric', return_value=[]), patch.object(stage.stop, 'wait', side_effect=[False, True]):
            stage.watch(None)
        self.assertIsNone(stage.abort_reason)
        stage = self.stage()
        stage.jobs.append(dict(kind='submission', id='s', sentAt=old))
        with patch.object(load_test, 'metric', return_value=[]), patch.object(stage.stop, 'wait', side_effect=[False, True]):
            stage.watch(None)
        self.assertIn('waited over', stage.abort_reason)
        self.assertTrue(stage.stop.is_set() and not stage_.stop.is_set())

    def test_the_watcher_stops_the_load_when_the_database_suffers(self):
        for values, reason in (([85.0], 'database CPU'), ([70.0], None)):
            stage = self.stage()
            with patch.object(load_test, 'metric', side_effect=lambda region, ns, name, *rest: values if name == 'CPUUtilization' else [99.0]), \
                    patch.object(stage.stop, 'wait', side_effect=[False, True]):
                stage.watch(None)
            self.assertEqual(reason is None, stage.abort_reason is None)
            self.assertTrue(reason is None or reason in stage.abort_reason)

    def test_an_error_in_an_action_is_counted_and_a_stopped_stage_starts_nothing(self):
        stage, calls = self.stage(), []
        stage.guarded(lambda: 1 / 0)
        stage.guarded(calls.append, 'ran')
        self.assertEqual((stage.errors, calls), (1, ['ran']))
        stage.abort('test')
        stage.guarded(calls.append, 'late')
        self.assertEqual(calls, ['ran'])

    def test_a_judgement_is_followed_to_its_result(self):
        stage, answers = self.stage(), []

        def call(method, path, data=None, token='', missing_ok=False):
            answers.append((method, path, missing_ok))
            if method == 'POST':
                return 202, dict(id='s1', status='QUEUED')
            polls = len([a for a in answers if a[0] == 'GET'])
            return 200, dict(id='s1', status=('QUEUED', 'RUNNING', 'DONE')[min(polls - 1, 2)], result=dict(verdict='AC'))
        with patch.object(stage.client, 'call', side_effect=call), patch.object(load_test.time, 'sleep'):
            stage.judge('submission', 'cpp23-gcc')
        job, = stage.jobs
        self.assertEqual((job['id'], job['verdict'], job['finished'], 'waitSeconds' in job, 'totalSeconds' in job), ('s1', 'AC', True, True, True))
        self.assertEqual(answers[0][:2], ('POST', '/my/submissions'))
        self.assertEqual({a[1] for a in answers[1:]}, {'/my/submissions/s1'})
        # A refused judgement is recorded as rejected and not followed.
        stage = self.stage()
        with patch.object(stage.client, 'call', return_value=(429, dict(error='submission_rate_limited'))) as refused:
            stage.judge('sample', 'pypy311')
        self.assertEqual((stage.jobs[0]['rejected'], stage.jobs[0]['finished'], refused.call_count), (429, True, 1))


class CleanupRecordTests(unittest.TestCase):
    def test_the_record_is_saved_before_each_step_that_leaves_something(self):
        steps = []

        class Smoke:
            @staticmethod
            def cognito(region, operation, payload):
                steps.append((operation, json.loads(path.read_text())['users']))

            @staticmethod
            def login(args, pool, user):
                return 'token'

            @staticmethod
            def request(base, method, url, data=None, token=''):
                steps.append((method + ' ' + url.split('/')[2], json.loads(path.read_text())['users']))

        class Args:
            region, api_url = 'test', 'https://api.test'
        with tempfile.TemporaryDirectory() as name:
            path, record = Path(name) / 'cleanup.json', []
            user, token = load_test.create_account(Smoke, Args, 'pool', record, threading.Lock(), path, load_test.cases(2))
            saved = json.loads(path.read_text())
        self.assertEqual((saved['pool'], saved['api'], saved['users']), ('pool', 'https://api.test', [user]))
        self.assertRegex(user['username'], r'^judge-load-[0-9a-f]{32}@example\.invalid$')
        # The Cognito user is on record before it exists, the handle before the profile, the problem before the draft.
        self.assertEqual([step[0] for step in steps], ['admin-create-user', 'PUT profile', 'PUT problems'])
        self.assertEqual(steps[0][1][0]['username'], user['username'])
        self.assertEqual(steps[1][1][0]['handle'], user['handle'])
        self.assertEqual(steps[2][1][0]['problem'], user['problem'])
        # smoke-api.py --cleanup reads the same record: pool, api, and users with username and problem.
        self.assertLessEqual({'username', 'problem'}, set(saved['users'][0]))

    def test_login_is_tried_again_when_cognito_refuses_for_a_moment(self):
        import urllib.error

        class Smoke:
            urllib = __import__('urllib.error').error and __import__('urllib')
            calls = []

            @classmethod
            def login(cls, args, pool, user):
                cls.calls.append(user)
                if len(cls.calls) < 3:
                    raise urllib.error.HTTPError('https://api.test/auth/login', 502, 'Bad Gateway', {}, None)
                return 'token'
        with patch.object(load_test.time, 'sleep') as sleep:
            self.assertEqual(load_test.login(Smoke, None, 'pool', dict(username='a')), 'token')
            self.assertEqual((len(Smoke.calls), sleep.call_count), (3, 2))
            # A wrong password or a missing user is not waited for.
            Smoke.login = classmethod(lambda cls, args, pool, user: (_ for _ in ()).throw(
                urllib.error.HTTPError('https://api.test/auth/login', 401, 'Unauthorized', {}, None)))
            with self.assertRaises(urllib.error.HTTPError):
                load_test.login(Smoke, None, 'pool', dict(username='a'))
            self.assertEqual(sleep.call_count, 2)

    def test_cleanup_keeps_what_it_could_not_remove(self):
        class Args:
            region, api_url = 'test', 'https://api.test'
        users = [dict(username='a', problem=None, handle='x'), dict(username='b', problem=None, handle='y')]

        def remove(smoke, args, pool, user):
            if user['username'] == 'b':
                raise RuntimeError('temporary')
        with tempfile.TemporaryDirectory() as name, patch.object(load_test, 'remove_account', side_effect=remove):
            path = Path(name) / 'cleanup.json'
            with self.assertRaises(RuntimeError):
                load_test.cleanup(None, Args, 'pool', users, path)
            self.assertEqual(json.loads(path.read_text())['users'], [users[1]])


if __name__ == '__main__':
    unittest.main()
