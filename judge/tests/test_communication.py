from contextlib import ExitStack
import sys
import unittest
from unittest.mock import patch

from test_checker import job
from test_runner import host
import interactive


class CommunicationTests(unittest.TestCase):
    def test_protocol_only_for_interactors_with_at_most_256_mib(self):
        request = job()
        code = request.pop('checker') | dict(protocol='communication')
        for role, memory in [('checker', 256), ('runTwice', 256), ('interactor', 257)]:
            with self.assertRaisesRegex(ValueError, 'communication'):
                host.validate_job(dict(request, memoryLimitMb=memory, **{role: code}), request['runtimeDigest'])
        host.validate_job(dict(request, interactor=code, memoryLimitMb=256), request['runtimeDigest'])

    def converse(self, participant, judge, wall=3, second_status=None):
        with ExitStack() as stack:
            ends, channel = interactive.second_channel(stack)
            processes = []
            for i, source in enumerate([participant, judge, participant]):
                p = interactive.start_program([sys.executable, '-c', source], judge_pipes=ends if i == 1 else None)
                processes.append(stack.enter_context(p))
                stack.callback(p.kill)
                if i == 1:
                    for stream in ends:
                        stream.close()

            def observe(i):
                status = processes[i].poll()
                if status is None:
                    return None
                return dict(status='RE' if status else '', exitCode=status, signal=0, overflow=False,
                            oom=False) | ((second_status or {}) if i == 2 else {})

            log = []
            result = interactive.relay(processes, observe, wall, log.append, 'communication', second=channel)
            return result, ''.join(log)

    # @ADR-0062
    def test_two_way_binary_and_independent_eof(self):
        participant = """import sys
role = input()
if role == 'A':
    print('hello', flush=True)
else:
    assert input() == 'hello'
    sys.stdout.buffer.write(b'\\0' * 200000)
"""
        judge = """import os, sys
reader, writer = os.fdopen(3, 'rb'), os.fdopen(4, 'w')
print('A', flush=True)
print('B', file=writer, flush=True)
print(input(), file=writer, flush=True)
assert sys.stdin.read() == ''
assert reader.read() == b'\\0' * 200000
"""
        verdict, log = self.converse(participant, judge)
        self.assertEqual(verdict, 'AC')
        for label in ('提出1 → ジャッジ', '提出2 → ジャッジ', 'ジャッジ → 提出1', 'ジャッジ → 提出2'):
            self.assertIn(label, log)

    def test_second_failure_judge_rejection_and_timeout(self):
        judge = "import os; print('1',flush=True); os.write(4,b'2\\n')"
        for program, status, want in [('assert input()=="1"', {}, 'RE'), ('input()', {'oom': True}, 'MLE')]:
            self.assertEqual(self.converse(program, judge, second_status=status)[0], want)
        self.assertEqual(self.converse('input()', 'exit(1)')[0], 'WA')
        self.assertEqual(self.converse('input()', 'input()', wall=.3)[0], 'TLE')

    def test_output_limit_on_second_channel_and_total_judge_output(self):
        with patch.object(interactive.sandbox, 'OUTPUT_LIMIT', 20):
            self.assertEqual(self.converse("if input()=='B': print('x'*30)",
                                           "import os; print('A'); os.write(4,b'B\\n')")[0], 'OLE')
            self.assertEqual(self.converse("input()", "import os; print('x'*12); os.write(4,b'y'*12+b'\\n')")[0], 'JE')
