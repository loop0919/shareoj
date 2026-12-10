"""Tests for bff-routes.py and refactor-guard.py: python3 -m unittest discover -s scripts -p 'test_*.py'"""

import importlib.util
import os
import subprocess
import tempfile
import unittest
from pathlib import Path, PurePosixPath

HERE = Path(__file__).resolve().parent


def load(name: str, file: str):
    spec = importlib.util.spec_from_file_location(name, HERE / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


bff = load('bff_routes', 'bff-routes.py')
guard = load('refactor_guard', 'refactor-guard.py')


class RouteTest(unittest.TestCase):
    def test_paths_follow_nitro(self):
        cases = {
            'api/tags.get.ts': ('GET', '/api/tags'),
            'api/users/index.get.ts': ('GET', '/api/users'),
            'api/users/[handle].get.ts': ('GET', '/api/users/:handle'),
            'api/my/account.ts': ('*', '/api/my/account'),
            'api/contests/[...path].get.ts': ('GET', '/api/contests/**:path'),
            'api/my/contests/[id]/onsite.ts': ('*', '/api/my/contests/:id/onsite'),
            'routes/robots.txt.get.ts': ('GET', '/robots.txt'),
            'routes/og/[...path].get.ts': ('GET', '/og/**:path'),
            'api/folders/[id].delete.ts': ('DELETE', '/api/folders/:id'),
        }
        for file, want in cases.items():
            self.assertEqual(bff.route(PurePosixPath(file)), want, file)

    def test_list_reads_both_folders(self):
        with tempfile.TemporaryDirectory() as tmp:
            server = Path(tmp)
            for file in ('api/a.get.ts', 'routes/b.ts', 'api/notes.md', 'utils/c.ts'):
                (server / file).parent.mkdir(parents=True, exist_ok=True)
                (server / file).write_text('')
            self.assertEqual(bff.routes(server), '/api/a\tGET\tapi/a.get.ts\n/b\t*\troutes/b.ts\n')

    def test_repository_list_is_current(self):
        self.assertEqual(bff.routes(), bff.CONTRACT.read_text(),
                         'run python3 scripts/bff-routes.py --update if the change is meant')


class RefactorGuardTest(unittest.TestCase):
    def test_only_refactors(self):
        self.assertTrue(guard.only_refactors(['refactor: 分ける', 'refactor(api): 名前を直す']))
        self.assertTrue(guard.only_refactors(['refactor: 分ける', 'merge: 取り込む']))
        self.assertFalse(guard.only_refactors(['refactor: 分ける', 'fix: 直す']))
        self.assertFalse(guard.only_refactors([]))

    def test_guarded_paths(self):
        paths = ['api/go.mod', 'cli/go.sum', 'web/bun.lock', 'web/package.json', 'infra/api/main.tf',
                 'api/internal/httpapi/testdata/contract/routes.txt', 'api/internal/database/testdata/schema.txt',
                 'api/internal/database/056_new.sql', 'cli/testdata/contract/help.txt',
                 'web/server/contract-routes.txt', 'api/features/contest-freeze.feature',
                 'scripts/adr-specs-exempt.txt']
        self.assertEqual(guard.guarded(paths + ['api/internal/httpapi/routes.go', 'docs/infra/x.md', 'scripts/adr-specs.py']), paths)


class RefactorGuardCommandTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.env = {**os.environ, 'GIT_AUTHOR_NAME': 't', 'GIT_AUTHOR_EMAIL': 't@example.com',
                    'GIT_COMMITTER_NAME': 't', 'GIT_COMMITTER_EMAIL': 't@example.com'}
        self.commit('docs: 最初', 'README.md')
        self.git('tag', 'base')

    def git(self, *args):
        subprocess.run(['git', *args], cwd=self.dir.name, env=self.env, check=True, capture_output=True)

    def commit(self, subject, file):
        path = Path(self.dir.name, file)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(subject)
        if not Path(self.dir.name, '.git').exists():
            self.git('init', '-q', '-b', 'main')
        self.git('add', '-A')
        self.git('commit', '-q', '-m', subject)

    def run_guard(self):
        return subprocess.run(['python3', str(HERE / 'refactor-guard.py'), 'base', 'HEAD'], cwd=self.dir.name,
                              capture_output=True, text=True)

    def test_refactor_may_move_code(self):
        self.commit('refactor: 分ける', 'api/internal/httpapi/routes.go')
        self.assertEqual(self.run_guard().returncode, 0)

    def test_refactor_may_not_touch_a_contract(self):
        self.commit('refactor: 分ける', 'api/internal/httpapi/testdata/contract/routes.txt')
        result = self.run_guard()
        self.assertEqual(result.returncode, 1)
        self.assertIn('routes.txt', result.stderr)

    def test_other_prefix_may(self):
        self.commit('refactor: 分ける', 'api/internal/httpapi/routes.go')
        self.commit('feat: 追加する', 'api/go.mod')
        self.assertEqual(self.run_guard().returncode, 0)


if __name__ == '__main__':
    unittest.main()
