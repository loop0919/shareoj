"""Tests for public-info.py: python3 -m unittest discover -s scripts -p 'test_*.py'

The values that should be found are put together at run time, so that this file itself passes the check.
"""

import importlib.util
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('public_info', HERE / 'public-info.py')
info = importlib.util.module_from_spec(spec)
spec.loader.exec_module(info)

ACCOUNT = '4' + '23456789012'
HEX17 = '0fa1' + '3b5c7d9e2f4a6'
SECRETS = {
    'private-key': '-----BEGIN RSA ' + 'PRIVATE KEY-----',
    'aws-access-key': 'AKIA' + 'Q7RZ3W5Y2X6V4T8N',
    'github-token': 'ghp_' + 'a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8',
    'slack-token': 'xoxb-' + '1234567890-abcdefghij',
    'webhook-url': 'https://discord.com/api/' + 'webhooks/123456789012345678/' + 'x' * 68,
    'aws-account-id': 'arn:aws:iam::' + ACCOUNT + ':role/deploy',
    'aws-resource-id': 'i-' + HEX17,
    'cognito-user-pool': 'ap-northeast-1' + '_AbCdEfGh1',
    'aws-endpoint': 'https://abcdefghij' + '.execute-api.ap-northeast-1.amazonaws.com',
    's3-bucket': 's3://' + 'judge-prod-jobs-7f3a',
}


class ScanTest(unittest.TestCase):
    def test_finds_each_rule(self):
        for rule, text in SECRETS.items():
            findings = info.scan('f', f'x = "{text}"\n')
            self.assertEqual([f.rule for f in findings], [rule], text)

    def test_reports_the_line(self):
        findings = info.scan('a.go', 'one\ntwo ' + SECRETS['aws-resource-id'] + '\n')
        self.assertEqual((findings[0].where, findings[0].line), ('a.go', 2))

    def test_account_id_contexts(self):
        for text in (ACCOUNT + '.dkr.ecr.ap-northeast-1.amazonaws.com', 'account_id = "' + ACCOUNT + '"'):
            self.assertEqual([f.rule for f in info.scan('f', text)], ['aws-account-id'], text)
        self.assertEqual(info.scan('f', 'count = ' + ACCOUNT), [])

    def test_dummies_pass(self):
        for text in ('arn:aws:iam::123456789012:role/x', 'i-0123456789abcdef0', 'vol-0123456789abcde01',
                     'sg-0123abcd', 'AKIAIOSFODNN7EXAMPLE', 's3://bucket', 'arn:aws:s3:::judge-test-data',
                     's3://example-bucket', 'https://discord.com/api/webhooks/1/abc'):
            self.assertEqual(info.scan('f', text), [], text)

    def test_short_ids_need_a_letter(self):
        self.assertEqual(info.scan('f', 'version i-20230214'), [])
        self.assertEqual([f.rule for f in info.scan('f', 'sg-' + '9f3e1a2b')], ['aws-resource-id'])

    def test_allow_marker(self):
        text = SECRETS['aws-resource-id'] + '  # public-' + 'info: allow\n'
        self.assertEqual(info.scan('f', text), [])

    def test_output_shortens_the_match(self):
        finding = info.scan('f', SECRETS['github-token'])[0]
        self.assertNotIn(SECRETS['github-token'], str(finding))


class CommandTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.env = {**os.environ, 'GIT_AUTHOR_NAME': 't', 'GIT_AUTHOR_EMAIL': 't@example.com',
                    'GIT_COMMITTER_NAME': 't', 'GIT_COMMITTER_EMAIL': 't@example.com'}
        self.git('init', '-q', '-b', 'main')
        Path(self.dir.name, 'a.txt').write_text('clean\n')
        self.git('add', '-A')
        self.git('commit', '-q', '-m', 'docs: 最初')

    def git(self, *args):
        subprocess.run(['git', *args], cwd=self.dir.name, env=self.env, check=True, capture_output=True)

    def run_script(self, *args):
        return subprocess.run(['python3', str(HERE / 'public-info.py'), *args], cwd=self.dir.name,
                              capture_output=True, text=True)

    def test_clean_tree_passes(self):
        self.assertEqual(self.run_script().returncode, 0)

    def test_tracked_file_fails(self):
        Path(self.dir.name, 'b.txt').write_text(SECRETS['aws-access-key'])
        self.git('add', 'b.txt')
        result = self.run_script()
        self.assertEqual(result.returncode, 1)
        self.assertIn('b.txt:1: aws-access-key', result.stderr)

    def test_commit_message_fails(self):
        self.git('commit', '-q', '--allow-empty', '-m', 'fix: ' + SECRETS['aws-resource-id'] + 'を直す')
        self.assertEqual(self.run_script().returncode, 0)
        result = self.run_script('--commits', 'HEAD~1..HEAD')
        self.assertEqual(result.returncode, 1)
        self.assertIn('commit ', result.stderr)


if __name__ == '__main__':
    unittest.main()
