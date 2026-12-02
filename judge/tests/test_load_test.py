import importlib.util
import json
import random
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
spec = importlib.util.spec_from_file_location('load_test', ROOT / 'load-test.py')
load_test = importlib.util.module_from_spec(spec)
spec.loader.exec_module(load_test)

PROFILE = json.loads((ROOT / 'load-profile.json').read_text())


def passing():
    """A stage report that meets every condition."""
    return dict(people=150, aborted=None,
                judge=dict(maxWaitSeconds=41.5, codeRunP90Seconds=30.0, unfinished=0, je=0, deadLetters=0, skipped=0),
                api=dict(lambdaThrottles=0, gateway5xx=0, refused=0, bridgeErrors=0),
                database=dict(cpuMax=45.0, connectionsMax=88, byteBalanceMin=99.0))


class ScheduleTests(unittest.TestCase):
    def test_the_profile_is_the_first_twenty_minutes_of_a_contest(self):
        self.assertEqual((PROFILE['people'], PROFILE['stepSeconds'], len(PROFILE['sent'])), (53, 10, 120))
        self.assertTrue(all(type(count) is int and count >= 0 for count in PROFILE['sent']))

    def test_the_recorded_number_of_people_reproduces_the_recorded_counts(self):
        jobs = load_test.schedule(PROFILE, 53, random.Random(1))
        self.assertEqual(len(jobs), sum(PROFILE['sent']))
        for step, count in enumerate(PROFILE['sent']):
            self.assertEqual(len([t for t, _, _ in jobs if step * 10 <= t < step * 10 + 10]), count)
        self.assertEqual(jobs, sorted(jobs))

    def test_more_people_send_in_proportion(self):
        total = sum(PROFILE['sent'])
        for people in (100, 150):
            sizes = [len(load_test.schedule(PROFILE, people, random.Random(seed))) for seed in range(20)]
            expected = total * people / 53
            self.assertLess(abs(sum(sizes) / len(sizes) - expected), expected * 0.02)
        # The busiest minute grows with the crowd too.
        jobs = load_test.schedule(PROFILE, 150, random.Random(3))
        busiest = max(len([t for t, _, _ in jobs if minute * 60 <= t < minute * 60 + 60]) for minute in range(20))
        self.assertGreater(busiest, 39 * 150 / 53 * 0.9)

    def test_minutes_cut_the_schedule(self):
        jobs = load_test.schedule(PROFILE, 53, random.Random(1), minutes=3)
        self.assertEqual(len(jobs), sum(PROFILE['sent'][:18]))
        self.assertLess(max(t for t, _, _ in jobs), 180)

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
                ('judge', 'deadLetters', 1), ('judge', 'skipped', 3), ('api', 'lambdaThrottles', 1), ('api', 'gateway5xx', 2),
                ('api', 'refused', 1), ('api', 'bridgeErrors', 1), ('database', 'cpuMax', 70.0), ('database', 'connectionsMax', 150),
                ('database', 'byteBalanceMin', 89.9)):
            with self.subTest(key=key):
                report = passing()
                report[section][key] = value
                self.assertEqual(len(load_test.verdict(report)), 1)
        report = passing()
        report['aborted'] = 'database CPU over 80%'
        self.assertIn('aborted: database CPU over 80%', load_test.verdict(report))

    def test_the_limits_themselves_pass(self):
        report = passing()
        report['judge'].update(maxWaitSeconds=60, codeRunP90Seconds=60)
        report['database'].update(cpuMax=69.9, connectionsMax=149, byteBalanceMin=90)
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
