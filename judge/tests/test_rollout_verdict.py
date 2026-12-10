"""rollout.py verdict: which run directories may be reported as a finished rollout."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import rollout

ROLLOUT = Path(__file__).resolve().parents[1] / 'rollout.py'


class VerdictTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)

    def write(self, state, watch=None):
        (self.directory / 'state.json').write_text(json.dumps(state))
        if watch is not None:
            (self.directory / 'switch-watch.json').write_text(json.dumps(watch))

    def verdict(self, state, watch=None):
        self.write(state, watch)
        return rollout.verdict(self.directory)

    def test_only_a_completed_pass_passes(self):
        self.assertEqual(self.verdict(dict(status='passed', step='complete'))['verdict'], 'passed')
        for state in (dict(status='passed', step='refresh-state'), dict(status='running', step='complete')):
            self.assertNotEqual(self.verdict(state)['verdict'], 'passed', state)

    def test_measured_switch(self):
        result = self.verdict(dict(status='passed', step='complete', switchWatch=dict(status='passed', maxWaitMs=850)))
        self.assertEqual((result['verdict'], result['switchMeasured'], result['maxWaitMs']), ('passed', True, 850))

    def test_interrupted_watch_passes_without_a_measurement(self):
        result = self.verdict(dict(status='passed', step='complete', switchWatch='interrupted'))
        self.assertEqual(result['verdict'], 'passed')
        self.assertFalse(result['switchMeasured'])
        self.assertNotIn('maxWaitMs', result)
        self.assertIn('not measured', result['reason'])

    def test_run_without_a_switch_says_nothing_of_one(self):
        self.assertNotIn('switchMeasured', self.verdict(dict(status='passed', step='complete')))

    def test_switch_watch_failed_is_a_failure_with_its_figures(self):
        watch = dict(status='failed', maxWaitMs=14200, baselineWaitMs=900, rejected=0, je=2)
        result = self.verdict(dict(status='failed', step='switch-watch-failed', switchWatch=dict(status='failed')), watch)
        self.assertEqual(result['verdict'], 'failed')
        self.assertEqual([result[key] for key in ('maxWaitMs', 'baselineWaitMs', 'rejected', 'je')], [14200, 900, 0, 2])
        self.assertNotIn('cleanup', result)

    def test_switch_watch_failed_even_if_a_status_says_passed(self):
        self.assertEqual(self.verdict(dict(status='passed', step='switch-watch-failed'))['verdict'], 'failed')

    def test_leftover_test_users_are_named(self):
        result = self.verdict(dict(status='failed', step='switch-watch-failed', switchWatchLeftovers=True))
        self.assertIn('smoke-api.py --cleanup', result['cleanup'])
        self.assertIsNone(result['maxWaitMs'])

    def test_nothing_deployed(self):
        for status in ('unchanged', 'restored', 'reverted'):
            self.assertEqual(self.verdict(dict(status=status, step=status))['verdict'], 'not-deployed', status)

    def test_failed_keeps_the_error(self):
        result = self.verdict(dict(status='failed', step='verify', error='verification failed on 1 host'))
        self.assertEqual((result['verdict'], result['reason']), ('failed', 'verification failed on 1 host'))

    def test_unfinished(self):
        for status in ('running', 'prepared'):
            self.assertEqual(self.verdict(dict(status=status, step='install'))['verdict'], 'unfinished', status)
        self.assertEqual(rollout.verdict(self.directory / 'missing')['verdict'], 'unfinished')

    def test_command_exit_codes(self):
        # Needs neither --config nor AWS.
        for state, code in ((dict(status='passed', step='complete'), 0), (dict(status='failed', step='verify'), 1),
                            (dict(status='unchanged', step='unchanged'), 2), (dict(status='running', step='install'), 3)):
            self.write(state)
            result = subprocess.run([sys.executable, str(ROLLOUT), 'verdict', '--run-dir', str(self.directory)],
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, code, result.stderr)
            self.assertEqual(json.loads(result.stdout)['status'], state['status'])


if __name__ == '__main__':
    unittest.main()
