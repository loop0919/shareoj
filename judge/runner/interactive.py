"""Isolated programs connected by bounded, byte-preserving pipes."""
from contextlib import ExitStack
import os
import sys
import telemetry
from pathlib import Path
import select
import signal
import subprocess
import time

import sandbox
from runtimes import RUNTIMES

BUFFER_LIMIT = 65536
# execute_twice alone starts a diagnostic message with this heading; the host splits a sample log there.
SECOND_RUN = '2回目:'


def relay(processes, observe, wall, diagnostic, protocol='legacy', points=False, second=None):
    """observe returns completed metrics or an early output-limit observation."""
    # Channels are adjacent pairs (submission, judge). Both judge channels belong to box 1.
    outputs = [p.stdout for p in processes]
    inputs = [p.stdin for p in processes]
    owners = list(range(len(processes)))
    labels = ['提出 → ジャッジ', 'ジャッジ → 提出']
    if second:
        outputs.append(second[0])
        inputs.append(second[1])
        owners.append(1)
        labels = ['提出1 → ジャッジ', 'ジャッジ → 提出1', '提出2 → ジャッジ', 'ジャッジ → 提出2']
    channels = range(len(outputs))
    buffers = [bytearray() for _ in channels]
    totals = [0] * len(processes)
    for stream in outputs + inputs:
        os.set_blocking(stream.fileno(), False)
    deadline = time.monotonic() + wall
    while True:
        metrics = [observe(i) for i in range(len(processes))]
        errors = ['OLE' if totals[i] > sandbox.OUTPUT_LIMIT else sandbox.failure_verdict(m) for i, m in enumerate(metrics)]
        # In aggregate mode quitp ends like _ok: the submission must still exit normally (ADR 0025).
        if points and errors[1] == 'RE' and sandbox.judge_verdict(metrics[1], protocol, points=True) == 'AC':
            errors[1] = None
        # An isolate wall timeout belongs to the conversation, including input waits.
        wall_expired = any(m and m.get('wallTimeout') for m in metrics)
        if errors[1] in ('MLE', 'OLE') or (errors[1] == 'TLE' and not metrics[1].get('wallTimeout')):
            return 'JE'
        if errors[0]:
            return errors[0]
        if second and errors[2]:
            return errors[2]
        if errors[1] == 'RE':
            return sandbox.judge_verdict(metrics[1], protocol)
        if wall_expired or time.monotonic() >= deadline:
            diagnostic('対話全体の経過時間超過（応答待ちを含む）\n')
            return 'TLE'
        # Accept only exits whose metrics were checked above, not a later poll racing with them.
        if all(m is not None for m in metrics) and all(s.closed for s in outputs):
            return 'AC'
        reads = [outputs[i] for i in channels if not outputs[i].closed and
                 (inputs[i ^ 1].closed or len(buffers[i]) < BUFFER_LIMIT)]
        writes = [inputs[i ^ 1] for i in channels if buffers[i] and not inputs[i ^ 1].closed]
        ready_read, ready_write, _ = select.select(reads, writes, [], .02)
        for i in channels:
            source, target = outputs[i], inputs[i ^ 1]
            if source in ready_read:
                try:
                    data = os.read(source.fileno(), BUFFER_LIMIT - len(buffers[i]) if not target.closed else BUFFER_LIMIT)
                except BlockingIOError:
                    data = None
                if data == b'':
                    source.close()
                elif data:
                    totals[owners[i]] += len(data)
                    diagnostic(labels[i] + ': ' + data.decode(errors='replace') + '\n')
                    if not target.closed:
                        buffers[i].extend(data)
            if target in ready_write:
                try:
                    written = os.write(target.fileno(), buffers[i])
                    del buffers[i][:written]
                except BlockingIOError:
                    pass
                except BrokenPipeError:
                    target.close()
                    buffers[i].clear()
            if source.closed and not buffers[i] and not target.closed:
                target.close()


def points_note(job):
    # Jobs without scoring keep the diagnostic they had before ADR 0025.
    if job.get('scoring') is None:
        return 'testlibの部分点（_points）は未対応です。\n'
    return 'testlibの部分点（_points）は、「集計コードで採点する」をオンにした問題でだけ使えます。\n'


def start_program(command, *, judge_pipes=None):
    # Popen closes all non-standard descriptors except these two before starting the helper.
    # Remap in a fresh interpreter, never in the threaded worker or a preexec_fn.
    passed = ()
    if judge_pipes:
        passed = tuple(stream.fileno() for stream in judge_pipes)
        command = [sys.executable, '-I', '-S', '-c', """
import os, signal, sys
reader, writer = map(int, sys.argv[1:3])
os.dup2(reader, 3)
os.dup2(writer, 4)
for fd in (reader, writer):
    if fd > 4:
        os.close(fd)
signal.signal(signal.SIGPIPE, signal.SIG_DFL)
os.execv(sys.argv[3], sys.argv[3:])
""", *map(str, passed), *command]
    return subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, pass_fds=passed,
                            stderr=subprocess.DEVNULL, start_new_session=True,
                            env={'PATH': '/usr/bin:/bin', 'LANG': 'C', 'LC_ALL': 'C'}, bufsize=0)


def second_channel(stack):
    # Allocate the read end first, so mapping it to 3 cannot overwrite the write end.
    def pipe():
        reader, writer = os.pipe()
        return stack.enter_context(os.fdopen(reader, 'rb', 0)), stack.enter_context(os.fdopen(writer, 'wb', 0))

    fd3, to_judge = pipe()
    from_judge, fd4 = pipe()
    return (fd3, fd4), (from_judge, to_judge)


def execute(job, case, artifact, diagnostic, score_file=False, *, code=None, run=None, handoff=b''):
    code = job['interactor'] if code is None else code
    protocol = code.get('protocol', 'legacy')
    programs = [(job['runtime'], sandbox.ARTIFACT), (code['runtime'] + '-isolate', artifact)]
    submissions = [0]
    if protocol == 'communication':
        programs.append(programs[0])
        submissions.append(2)
    wall = 3 * (len(submissions) * job['timeLimitMs'] / 1000 + 5) + 1
    boxes, metas, processes = [], [], []
    replies = [None] * len(programs)
    stderr = [b''] * len(programs)
    stack = ExitStack()
    try:
        # Prepare every box before starting any clock.
        commands = []
        for i, (name, binary) in enumerate(programs):
            init = sandbox.invoke(['--init'], box_id=i)
            if init.returncode:
                raise telemetry.PlatformError('isolate_init_failed')
            box = Path(init.stdout.decode().strip()) / 'box'
            boxes.append(box)
            meta = sandbox.META.with_name(f'interactive-{i}.meta')
            meta.unlink(missing_ok=True)
            metas.append(meta)
            files = None if i != 1 else {'test-input': case['input'].encode(),
                                        'expected-output': case['output'].encode(),
                                        'submission-source': job['source'].encode()}
            command = sandbox.prepare_program(box, RUNTIMES[name], binary, files,
                                              protocol=protocol if i == 1 else 'legacy', interactive=True,
                                              result_file=score_file and i == 1,
                                              run=run if i == 1 else None, handoff=handoff)
            memory = job['memoryLimitMb'] if i != 1 else 512
            if RUNTIMES[name]['artifact'] == 'java':
                command = sandbox.java_heap(command, memory, interactor=i == 1)
            args = sandbox.run_args(name, job['timeLimitMs'] / 1000 if i != 1 else 5,
                                    wall, memory, meta=meta, interactive=True, interactor=i == 1)
            commands.append([sandbox.ISOLATE, '--cg', f'--box-id={i}', *args, '--', *command])
        second = None
        for i, command in enumerate(commands):
            if i == 1 and protocol == 'communication':
                judge_pipes, second = second_channel(stack)
                command.insert(2, '--inherit-fds')
                processes.append(start_program(command, judge_pipes=judge_pipes))
                for stream in judge_pipes:
                    stream.close()
            else:
                processes.append(start_program(command))

        def observe(i):
            if replies[i] is not None:
                return replies[i]
            try:
                stderr[i] = sandbox.regular_read(boxes[i] / 'stderr', 65536)
            except FileNotFoundError:
                pass  # isolate has not opened the child's stderr yet.
            if processes[i].poll() is not None:
                if processes[i].returncode not in (0, 1):
                    raise telemetry.PlatformError('isolate_execution_failed')
                raw = metas[i].read_text()
                replies[i] = sandbox.metadata(raw)
                replies[i].update(overflow=len(stderr[i]) > 65536 or replies[i]['signal'] == 25,
                                  wallTimeout='wall clock' in raw, output='')
                return replies[i]
            if len(stderr[i]) > 65536:
                return dict(status='', exitCode=0, signal=0, oom=False, overflow=True)
            return None

        verdict = relay(processes, observe, wall, diagnostic, protocol, points=score_file, second=second)
        # Capture natural exits before signalling the still-running peer.
        observed = [observe(i) for i in range(len(processes))]
        for i, process in enumerate(processes):
            if process.poll() is None:
                process.send_signal(signal.SIGTERM)
        for process in processes:
            process.wait(timeout=5)
        for i in submissions:
            if observed[i] is None or 'cpuTimeMs' not in observed[i]:
                observed[i] = sandbox.metadata(metas[i].read_text())
        diagnostic('対話判定: ' + verdict + '\nジャッジ標準エラー:\n' + stderr[1][:65536].decode(errors='replace') + '\n')
        if code.get('protocol') == 'testlib' and observed[1] and observed[1]['exitCode'] == 7 and not score_file:
            diagnostic(points_note(job))
        item = dict(verdict=verdict, **{key: max(observed[i][key] for i in submissions)
                                        for key in ('cpuTimeMs', 'wallTimeMs', 'memoryBytes')})
        if score_file:
            # Both programs have stopped, so the file can no longer change.
            item.update(scoreFile=sandbox.read_judge_file(boxes[1], protocol),
                        judgeExitCode=observed[1]['exitCode'] if observed[1] and 'exitCode' in observed[1] else None)
        if run == 1 and verdict == 'AC':
            # Both programs have stopped; run 1's output is the handoff, or None if unusable.
            try:
                data = sandbox.regular_read(boxes[1] / ('test-output' if protocol == 'testlib' else 'handoff'),
                                            sandbox.HANDOFF_LIMIT)
            except (OSError, ValueError):
                data = None
            item['handoff'] = data if data is not None and len(data) <= sandbox.HANDOFF_LIMIT else None
        return item
    finally:
        stack.close()
        for process in processes:
            if process.poll() is None:
                process.kill()
                process.wait(timeout=5)
            for stream in (process.stdin, process.stdout):
                stream.close()
        failed_cleanup = False
        for i in reversed(range(len(boxes))):
            try:
                failed_cleanup |= sandbox.invoke(['--cleanup'], box_id=i).returncode != 0
            except Exception:
                failed_cleanup = True
        for meta in metas:
            meta.unlink(missing_ok=True)
        if failed_cleanup:
            raise telemetry.FatalPlatformError('isolate_cleanup_failed')


def execute_twice(job, case, artifact, diagnostic, score_file=False):
    """Run the submission twice against job['runTwice']; run 1 hands a file to run 2, which alone decides points."""
    code = job['runTwice']
    diagnostic('1回目:\n')
    first = execute(job, case, artifact, diagnostic, score_file, code=code, run=1)
    if first['verdict'] != 'AC':
        diagnostic(f"{SECOND_RUN} 実行しません（1回目の判定: {first['verdict']}）\n")
        first.pop('handoff', None)
        if score_file and code.get('protocol', 'legacy') == 'legacy':
            # Points come from run 2 only; the testlib result file carries just the verdict and message.
            first['scoreFile'] = b''
        return first
    if first['handoff'] is None:
        return dict(verdict='JE', reason='引き継ぎファイルを読めません（16 MiB以下の通常のファイルにしてください）\n')
    diagnostic(SECOND_RUN + '\n')
    second = execute(job, case, artifact, diagnostic, score_file, code=code, run=2, handoff=first['handoff'])
    second.update(cpuTimeMs=max(first['cpuTimeMs'], second['cpuTimeMs']),
                  wallTimeMs=first['wallTimeMs'] + second['wallTimeMs'],
                  memoryBytes=max(first['memoryBytes'], second['memoryBytes']))
    return second
