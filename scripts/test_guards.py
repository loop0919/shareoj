"""Tests for test-guard.py and check-commits.py: python3 -m unittest discover -s scripts -p 'test_*.py'"""

import importlib.util
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load(name: str):
    spec = importlib.util.spec_from_file_location(name.replace('-', '_'), HERE / f'{name}.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


guard = load('test-guard')
commits = load('check-commits')


class FakeTree:
    def __init__(self, files: dict[str, str]):
        self.paths = list(files)
        self.files = files

    def read(self, path):
        return self.files[path]


GO = 'func TestA(t *testing.T) {}\nfunc TestB(t *testing.T) {\n\tt.Skip("later")\n}\nfunc helper() {}\n'
SPEC = "test('a', async () => {})\ntest.describe('group', () => {\n  test('b', async () => {})\n})\n"
# The skip is put together, so that this file does not count as one more skip of its own.
PY = 'class T(unittest.TestCase):\n    def test_a(self):\n        self.skip' + 'Test("no g++")\n    def helper(self): pass\n'


class CountTest(unittest.TestCase):
    def test_counts_each_kind(self):
        counts = guard.count(FakeTree({
            'api/internal/x/x_test.go': GO,
            'web/tests/a.spec.ts': SPEC,
            'web/scripts/shard.test.mjs': "test('c', () => {})\nit('d', () => {})\n",
            'judge/tests/test_x.py': PY,
            'web/node_modules/pkg/x.test.js': "test('ignored', () => {})\n",
            'api/internal/x/x.go': GO,
        }))
        self.assertEqual((counts['Go'].tests, counts['Go'].skips), (2, 1))
        self.assertEqual((counts['Playwright'].tests, counts['Playwright'].skips), (2, 0))
        self.assertEqual(counts['Bun'].tests, 2)
        self.assertEqual((counts['Python'].tests, counts['Python'].skips), (1, 1))

    def test_finds_focused_tests_with_their_line(self):
        counts = guard.count(FakeTree({'web/tests/a.spec.ts': "test('a', () => {})\ntest.only('b', () => {})\n"}))
        self.assertEqual(counts['Playwright'].focused, ('web/tests/a.spec.ts:2',))

    def test_counts_js_skips(self):
        text = "test.skip(!process.env.X, 'needs X')\ntest.fixme('later', () => {})\ntest.describe.skip('g', () => {})\n"
        self.assertEqual(guard.count(FakeTree({'web/tests/a.spec.ts': text}))['Playwright'].skips, 3)


class CheckTest(unittest.TestCase):
    def counts(self, tests=10, skips=1, focused=()):
        return {k.name: guard.Count(tests, skips, focused) for k in guard.KINDS}

    def test_same_counts_pass(self):
        self.assertEqual(guard.check(self.counts(), self.counts(), False), [])

    def test_more_tests_and_fewer_skips_pass(self):
        self.assertEqual(guard.check(self.counts(), self.counts(tests=12, skips=0), False), [])

    def test_fewer_tests_fail(self):
        problems = guard.check(self.counts(), self.counts(tests=9), False)
        self.assertIn('Go: 1 fewer tests (10 -> 9)', problems)

    def test_more_skips_fail(self):
        problems = guard.check(self.counts(), self.counts(skips=2), False)
        self.assertIn('Python: 1 more skips (1 -> 2)', problems)

    def test_override_allows_losses_but_not_focus(self):
        self.assertEqual(guard.check(self.counts(), self.counts(tests=0, skips=5), True), [])
        problems = guard.check(self.counts(), self.counts(focused=('a.spec.ts:1',)), True)
        self.assertEqual(len(problems), len(guard.KINDS))


class SubjectTest(unittest.TestCase):
    def test_accepts_the_form(self):
        for subject in ('feat: 問題を検索できるようにする', 'fix(api): 404を返す', 'merge: 変更を取り込む', 'refactor!: 名前を変える'):
            self.assertEqual(commits.bad_subjects(f'abc\t{subject}'), [], subject)

    def test_rejects_other_subjects(self):
        for subject in ('Update README.md', 'feat:説明', 'feature: 追加', 'Merge branch main', 'fix : 直す', 'docs(): 書く'):
            self.assertEqual(commits.bad_subjects(f'abc\t{subject}'), [('abc', subject)], subject)


class GitTest(unittest.TestCase):
    """Runs both scripts against a small repository."""

    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.env = {**os.environ, 'GIT_AUTHOR_NAME': 't', 'GIT_AUTHOR_EMAIL': 't@example.com',
                    'GIT_COMMITTER_NAME': 't', 'GIT_COMMITTER_EMAIL': 't@example.com'}
        self.git('init', '-q', '-b', 'main')
        self.write('judge/tests/test_x.py', 'def test_a():\n    pass\ndef test_b():\n    pass\n')
        self.commit('test: 最初のテスト')
        self.git('tag', 'base')

    def git(self, *args):
        return subprocess.run(['git', *args], cwd=self.dir.name, env=self.env, check=True,
                              capture_output=True, text=True).stdout

    def write(self, path, text):
        p = Path(self.dir.name, path)
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)

    def commit(self, message):
        self.git('add', '-A')
        self.git('commit', '-q', '-m', message)

    def run_script(self, name, *args):
        return subprocess.run(['python3', str(HERE / name), *args], cwd=self.dir.name, env=self.env,
                              capture_output=True, text=True)

    def test_a_deleted_test_fails_until_a_commit_says_why(self):
        self.write('judge/tests/test_x.py', 'def test_a():\n    pass\n')
        self.commit('refactor: テストをまとめる')
        result = self.run_script('test-guard.py', '--base', 'base', '--head', 'HEAD')
        self.assertEqual(result.returncode, 1, result.stdout)
        self.assertIn('Python: 1 fewer tests (2 -> 1)', result.stderr)

        self.write('judge/tests/README', 'x')
        self.commit('docs: 理由を書く\n\nTest-Guard-Override: test_bはtest_aと同じことを確かめていた')
        result = self.run_script('test-guard.py', '--base', 'base', '--head', 'HEAD')
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_the_working_tree_is_checked_by_default(self):
        self.write('judge/tests/test_x.py', '')
        result = self.run_script('test-guard.py', '--base', 'base')
        self.assertEqual(result.returncode, 1)

    def test_commit_subjects(self):
        self.write('a', '1')
        self.commit('feat: 追加する')
        self.assertEqual(self.run_script('check-commits.py', 'base', 'HEAD').returncode, 0)
        self.write('a', '2')
        self.commit('Update a')
        result = self.run_script('check-commits.py', 'base', 'HEAD')
        self.assertEqual(result.returncode, 1)
        self.assertIn('"Update a"', result.stderr)


if __name__ == '__main__':
    unittest.main()
