import importlib.util
import unittest
from pathlib import Path
from unittest.mock import Mock

spec = importlib.util.spec_from_file_location('compile_check', Path(__file__).resolve().parents[1] / 'compile-check.py')
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)


# @ADR-0055
class CompileCheckTests(unittest.TestCase):
    def test_compilers(self):
        filename, argv = checker.compile_command('cpp23-gcc')
        self.assertEqual(filename, 'main.cpp')
        self.assertEqual(argv[0], '/opt/judge-runtimes/gcc/bin/g++')
        self.assertIn('-std=c++23', argv)
        self.assertEqual(checker.required_trees(argv), {'gcc', 'include'})
        self.assertEqual(checker.compile_command('python314')[0], 'main.py')
        self.assertEqual(checker.required_trees(checker.compile_command('kizu035')[1]), {'kizu035'})
        self.assertEqual(checker.required_trees(checker.compile_command('kizu025')[1]), {'kizu'})
        with self.assertRaises(ValueError):
            checker.compile_command('nope')

    def test_collect_failures(self):
        items = [dict(runtime='old', sha256='a', source='bad', uses=[dict(problemId=i) for i in 'aba']),
                 dict(runtime='old', sha256='b', source='good', uses=[dict(problemId='c')])]
        run = Mock(side_effect=[(False, 'x' * 5000), (True, '')])
        mapping = {'old': 'cpp23-gcc'}
        with self.assertRaises(ValueError):
            checker.check([*items, dict(runtime='unknown')], mapping, run)
        run.assert_not_called()
        report = checker.check(items, mapping, run)
        self.assertEqual([r['compiled'] for r in report['results']], [False, True])
        self.assertEqual(report['failedProblems'], ['a', 'b'])
        self.assertEqual(len(report['results'][0]['log']), 4096)
