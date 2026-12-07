#!/usr/bin/python3
"""Trusted isolate controller on the dedicated Lightsail host."""
import base64
import contextlib
import hashlib
import json
import telemetry
import math
import os
from pathlib import Path
import shutil
import stat
import subprocess
import io
import zipfile

from runtimes import RUNTIMES, ROOT, ENVIRONMENT


ISOLATE = '/usr/local/bin/isolate'
META = Path('/run/judge/meta')
ARTIFACT = Path('/run/judge/main')
OUTPUT_LIMIT = 16 * 1024 * 1024
# Source validation (host.validate_job, compile phase) and reading an interpreted source back share this limit.
SOURCE_LIMIT = 128 * 1024
# What run 1 hands to run 2 (Run-twice problems).
HANDOFF_LIMIT = OUTPUT_LIMIT
SCORE_FILE_LIMIT = 4096
# testlib caps a message at 32,000 bytes before XML escaping, which can grow it sixfold.
RESULT_FILE_LIMIT = 256 * 1024
# Compiled judge code kept between jobs; the oldest entries leave first.
CACHE_LIMIT = 512 * 1024 * 1024


def invoke(args, timeout=10, *, box_id=0):
    with telemetry.operation('isolate_invocation_failed'):
        return subprocess.run([ISOLATE, '--cg', f'--box-id={box_id}', *args],
                          stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL, timeout=timeout, check=False,
                          env={'PATH': '/usr/bin:/bin', 'LANG': 'C', 'LC_ALL': 'C'})


def metadata(text):
    data = {}
    for line in text.splitlines():
        key, sep, value = line.partition(':')
        if not sep or key in data:
            raise ValueError('invalid isolate metadata')
        data[key] = value
    if data.get('status') == 'XX':
        raise telemetry.PlatformError('isolate_metadata_failed')
    values = {}
    for src, dst, scale in [('time', 'cpuTimeMs', 1000), ('time-wall', 'wallTimeMs', 1000),
                            ('cg-mem', 'memoryBytes', 1024)]:
        value = float(data[src])
        if not math.isfinite(value) or value < 0:
            raise ValueError('invalid measurement')
        values[dst] = math.ceil(value * scale)
    values.update(status=data.get('status', ''), oom='cg-oom-killed' in data,
                  exitCode=int(data.get('exitcode', '0')), signal=int(data.get('exitsig', '0')))
    return values


def regular_read(path, limit):
    # Never follow links created by a submission, or open FIFOs/devices.
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, 'rb') as file:
        if not stat.S_ISREG(os.fstat(file.fileno()).st_mode):
            raise ValueError('not a regular file')
        return file.read(limit + 1)


def read_judge_file(box, protocol):
    """The legacy score file or the testlib result file, or None unless it is a bounded regular file."""
    limit = RESULT_FILE_LIMIT if protocol == 'testlib' else SCORE_FILE_LIMIT
    try:
        # The judge program may have replaced its file with a link, FIFO or directory.
        data = regular_read(box / ('result' if protocol == 'testlib' else 'score'), limit)
    except (OSError, ValueError):
        return None
    return data if len(data) <= limit else None


def execute(request, compile_phase=False, *, artifact=None, checker_files=None, score_file=False, stderr_log=False):
    artifact = ARTIFACT if artifact is None else artifact
    runtime = RUNTIMES[request.get('runtime', 'cpp23-gcc-isolate')]
    if compile_phase:
        source = request.get('source')
        if not isinstance(source, str) or not 0 < len(source.encode()) <= SOURCE_LIMIT or '\0' in source:
            raise ValueError('invalid source')
        memory, cpu, wall = 1024, 30, 40
    else:
        memory = request.get('memoryLimitMb')
        ms = request.get('timeLimitMs')
        if type(memory) is not int or not 1 <= memory <= 512 or type(ms) is not int or not 5 <= ms <= 5000 or ms % 5:
            raise ValueError('invalid limits')
        cpu, wall = ms / 1000, 3 * ms / 1000 + 1
    init = invoke(['--init'])
    if init.returncode:
        raise telemetry.PlatformError('isolate_init_failed')
    # --init prints the box root; /box maps its box/ subdirectory.
    box = Path(init.stdout.decode().strip()) / 'box'
    try:
        META.unlink(missing_ok=True)
        if compile_phase:
            (box / runtime['source']).write_text(source)
            prepare_dependencies(box, runtime)
            if runtime['source'] == 'main.go':
                for name in ('go.mod', 'go.sum'):
                    shutil.copyfile(ROOT + '/go-deps/' + name, box / name)
                (box / 'vendor').mkdir()
            command = runtime['compile']
        else:
            data = base64.b64decode(request.get('input', ''), validate=True)
            if len(data) > 16 * 1024 * 1024:
                raise ValueError('input limit')
            protocol = request.get('protocol', 'legacy')
            if checker_files is not None and protocol == 'testlib':
                checker_files = dict(checker_files, **{'submission-output': data})
                data = b''
            command = prepare_program(box, runtime, artifact, checker_files, protocol=protocol, result_file=score_file)
            if runtime['artifact'] == 'java':
                command = java_heap(command, memory)
            (box / 'input').write_bytes(data)
        args = run_args(request.get('runtime', 'cpp23-gcc-isolate'), cpu, wall, memory,
                        compile_phase=compile_phase)
        if not compile_phase:
            args.insert(-1, '--stdin=input')
        result = invoke([*args, '--', *command], timeout=wall + 10)
        if result.returncode not in (0, 1):
            raise telemetry.PlatformError('isolate_execution_failed')
        metrics = metadata(META.read_text())
        stdout = regular_read(box / 'stdout', OUTPUT_LIMIT)
        stderr = regular_read(box / 'stderr', 65536)
        overflow = len(stdout) > OUTPUT_LIMIT or len(stderr) > 65536 or metrics['signal'] == 25
        if compile_phase:
            success = not (result.returncode or overflow or metrics['oom'] or metrics['status'])
            if success:
                binary = collect_artifact(box, runtime)
                if not binary or len(binary) > 32 * 1024 * 1024:
                    success = False
                else:
                    artifact.write_bytes(binary)
                    artifact.chmod(0o500)
            # Roslyn writes compiler diagnostics to stdout; other compilers use stderr.
            return {'compiled': success, 'compileLog': (stderr + stdout)[:65536].decode(errors='replace')}
        metrics.update(output=base64.b64encode(stdout[:OUTPUT_LIMIT]).decode(), overflow=overflow)
        if checker_files is not None or stderr_log:
            metrics['checkerLog'] = stderr[:65536].decode(errors='replace')
        if score_file:
            metrics['scoreFile'] = read_judge_file(box, protocol)
        return metrics
    finally:
        # isolate cleanup destroys the box and its cgroup, including descendants.
        try:
            if invoke(['--cleanup']).returncode:
                raise telemetry.FatalPlatformError('isolate_cleanup_failed')
        except Exception:
            raise telemetry.FatalPlatformError('isolate_cleanup_failed') from None


def execute_cached(request, digest, artifact):
    """Compile judge code, reusing what the same source built under the same runtime digest.

    The digest covers the compilers, their flags and this controller, so a hit is what a compile would produce.
    Submissions are never cached. A broken or full cache only costs the compile it would have saved.
    """
    # systemd sets this from CacheDirectory=; without it (tests, smoke runs) every compile runs.
    root = os.environ.get('CACHE_DIRECTORY')
    if not root:
        return execute(request, True, artifact=artifact)
    directory = Path(root) / 'artifacts'
    entry = directory / hashlib.sha256(json.dumps([digest, request['runtime'], request['source']]).encode()).hexdigest()
    try:
        shutil.copyfile(entry, artifact)
        artifact.chmod(0o500)
        os.utime(entry)
        return dict(compiled=True, compileLog='', cached=True)
    except OSError:
        artifact.unlink(missing_ok=True)
    compiled = execute(request, True, artifact=artifact)
    if compiled['compiled']:
        partial = entry.with_name(entry.name + '.tmp')
        try:
            directory.mkdir(mode=0o700, parents=True, exist_ok=True)
            with open(artifact, 'rb') as source, open(partial, 'wb') as target:
                shutil.copyfileobj(source, target)
                # A crash must not leave a truncated entry that later judges as a broken checker.
                target.flush()
                os.fsync(target.fileno())
            os.replace(partial, entry)
            entries = sorted(((path.stat().st_mtime, path.stat().st_size, path) for path in directory.iterdir()),
                             key=lambda item: item[0])
            total = sum(size for _, size, _ in entries)
            for _, size, path in entries:
                if total <= CACHE_LIMIT:
                    break
                path.unlink()
                total -= size
        except OSError:
            with contextlib.suppress(OSError):
                partial.unlink(missing_ok=True)
    return compiled


def run_args(runtime, cpu, wall, memory, *, compile_phase=False, meta=None, interactive=False, interactor=False):
    # Metadata and saved artifacts remain outside the sandbox.
    environment = list(ENVIRONMENT) + RUNTIMES[runtime].get('env', [])

    def heap(compiling, interacting, at_512):
        # Compilation and the interactor keep fixed caps; a submission's cap scales with its memory limit.
        return compiling if compile_phase else interacting if interactor else scaled_heap(at_512, memory)

    if runtime in ('csharp14-isolate', 'fsharp10-isolate'):
        environment.append('DOTNET_GCHeapHardLimit=' + hex(heap(512, 128, 192) * 1024 * 1024))
    if runtime == 'go127-isolate':
        environment.append('GOMEMLIMIT=' + str(heap(384, 160, 384)) + 'MiB')
    if runtime == 'ruby-truffle40-isolate':
        environment.append('RUBYOPT=--vm.Xmx' + str(heap(640, 96, 256)) + 'm')
    if runtime.startswith(('javascript-node', 'typescript-node')) or (compile_phase and runtime.startswith('typescript-bun')):
        environment.append('NODE_OPTIONS=--max-old-space-size=' + str(heap(640, 128, 320)))
    if runtime.startswith(('javascript-deno', 'typescript-deno')):
        environment.append('DENO_V8_FLAGS=--max-old-space-size=' + str(heap(640, 128, 320)))
    if runtime == 'commonlisp-sbcl26-isolate':
        # SBCL's default (5% of its 1 GiB dynamic space) suits 512 MiB; the dynamic space itself stays above the limit.
        environment.append('SBCL_BYTES_CONSED_BETWEEN_GCS=' + str(heap(51, 25, 51) * 1024 * 1024))
    return [f'--meta={META if meta is None else meta}', f'--time={cpu}', f'--wall-time={wall}',
            f'--cg-mem={memory * 1024}', '--processes=32' if interactive else '--processes=64',
            # Pinned isolate 2.7: allow file locks only for the fixed Go build command.
            # Pure Go compilation does not execute submitted code; execution keeps all filters.
            *(['--syscalls=65531'] if compile_phase and runtime == 'go127-isolate' else []),
            '--open-files=256' if compile_phase and runtime in (
                'csharp14-isolate', 'fsharp10-isolate', 'typescript-node24-isolate', 'typescript-bun14-isolate') else '--open-files=64',
            # Leave one KiB beyond the output budget so catching SIGXFSZ/EFBIG still yields OLE.
            '--fsize=32768' if compile_phase else f'--fsize={OUTPUT_LIMIT // 1024 + 1}',
            *([] if interactive else ['--stdout=stdout']), '--stderr=stderr',
            '--env=PATH=/usr/bin:/bin', '--dir=/etc=/opt/judge/sandbox-etc',
            '--dir=' + ROOT,
            # isolate removes symlinks from /box before running the compiler.
            *(['--dir=/box/vendor=' + ROOT + '/go-deps/vendor']
              if compile_phase and runtime == 'go127-isolate' else []),
            *(['--dir=/box/node_modules=' + ROOT + '/' + RUNTIMES[runtime]['node_modules']]
              if 'node_modules' in RUNTIMES[runtime] else []),
            *['--env=' + value for value in environment], '--run']


def scaled_heap(at_512, memory):
    """A submission heap cap in MiB, scaled from its value at a 512 MiB memory limit."""
    # A cap of 0 would mean no cap, or an invalid flag, under the smallest memory limits.
    return max(1, at_512 * memory // 512)


def java_heap(command, memory, *, interactor=False):
    """The Java command with its -Xmx256m and -Xms16m (the values at 512 MiB) replaced for this run."""
    # The interactor keeps a fixed cap; a submission's cap scales with its memory limit. The JVM refuses a maximum
    # heap below 2 MiB, or an initial heap above the maximum, so a low limit ends in the cgroup's MLE instead.
    maximum = 128 if interactor else max(2, scaled_heap(256, memory))
    replaced = {'-Xmx256m': f'-Xmx{maximum}m', '-Xms16m': f'-Xms{min(16, maximum)}m'}
    return [replaced.get(arg, arg) for arg in command]


def prepare_dependencies(box, runtime):
    if 'node_modules' in runtime:
        (box / 'node_modules').mkdir(exist_ok=True)
    if runtime.get('deno_cache'):
        # This source is operator-owned. Never share a writable cache across submissions.
        shutil.copytree(ROOT + '/deno-deps/cache', box / 'deno-cache')
        for path in [box / 'deno-cache', *(box / 'deno-cache').rglob('*')]:
            path.chmod(0o777 if path.is_dir() else 0o666)


def prepare_program(box, runtime, artifact, files=None, *, protocol='legacy', interactive=False, result_file=False,
                    run=None, handoff=b''):
    prepare_dependencies(box, runtime)
    program = runtime.get('program', 'main.dll' if runtime['artifact'] == 'dotnet' else 'main')
    shutil.copyfile(artifact, box / program)
    (box / program).chmod(0o555)
    for name in runtime.get('files', []):
        shutil.copyfile(ROOT + '/' + runtime.get('files_root', 'dotnet-libs') + '/' + name, box / name)
        (box / name).chmod(0o444)
    command = list(runtime['run'])
    if files is not None:
        names = ('test-input', 'expected-output') if protocol == 'testlib' else ('test-input', 'expected-output', 'submission-source')
        for name in names:
            # Run 2 of a testlib Run-twice problem reads run 1's output in place of the test input.
            (box / name).write_bytes(handoff if protocol == 'testlib' and run == 2 and name == 'test-input' else files[name])
            (box / name).chmod(0o444)
        if protocol == 'testlib':
            output = 'test-output' if interactive else 'submission-output'
            (box / output).write_bytes(b'' if interactive else files['submission-output'])
            (box / output).chmod(0o666 if interactive else 0o444)
            command += ['/box/test-input', '/box/' + output, '/box/expected-output']
            if result_file:
                # Aggregate mode only: testlib writes its outcome and points here (ADR 0025).
                (box / 'result').write_bytes(b'')
                (box / 'result').chmod(0o666)
                command += ['/box/result', '-appes']
        else:
            (box / 'score').write_bytes(b'')
            (box / 'score').chmod(0o666)
            command += ['/box/test-input', '/box/expected-output', '/box/submission-source', '/box/score']
            if run is not None:
                (box / 'handoff').write_bytes(handoff if run == 2 else b'')
                (box / 'handoff').chmod(0o444 if run == 2 else 0o666)
                command += [str(run), '/box/handoff']
        if runtime['artifact'] == 'java':
            command.insert(1, '-ea')
    return command


def failure_verdict(metrics):
    """Resource or exit failure of a run (OLE, MLE, TLE or RE), or None for a clean exit or a run still going; callers decide what it means for judge code."""
    if metrics is None:
        return None
    if metrics['overflow']:
        return 'OLE'
    if metrics['oom']:
        return 'MLE'
    if metrics['status'] == 'TO':
        return 'TLE'
    if metrics['status'] or metrics['exitCode'] or metrics['signal']:
        return 'RE'
    return None


def judge_verdict(metrics, protocol='legacy', points=False):
    if metrics['overflow'] or metrics['oom'] or metrics['status'] == 'TO':
        return 'JE'
    if protocol == 'testlib':
        if metrics['signal'] or metrics['status'] not in ('', 'RE'):
            return 'JE'
        # In aggregate mode _points (exit 7) is an accepted output; the result file holds its points.
        if points and metrics['exitCode'] == 7:
            return 'AC'
        return {0: 'AC', 1: 'WA', 2: 'WA', 4: 'WA', 8: 'WA'}.get(metrics['exitCode'], 'JE')
    return 'WA' if metrics['status'] or metrics['exitCode'] or metrics['signal'] else 'AC'


def collect_artifact(box, runtime):
    if runtime['artifact'] == 'source':
        return regular_read(box / runtime['source'], SOURCE_LIMIT)
    if runtime['artifact'] == 'generated-source':
        if not stat.S_ISDIR((box / runtime['compile_output']).parent.lstat().st_mode):
            raise ValueError('invalid compiler output directory')
        return regular_read(box / runtime['compile_output'], 32 * 1024 * 1024)
    if runtime['artifact'] != 'java':
        return regular_read(box / ('main.dll' if runtime['artifact'] == 'dotnet' else 'main'), 32 * 1024 * 1024)
    # Build a jar ourselves; never execute a submission-supplied packager or
    # traverse symlinked directories while reading javac output as root.
    output = io.BytesIO()
    count, size = 0, 0
    root = box / 'classes'
    if not stat.S_ISDIR(root.lstat().st_mode):
        raise ValueError('invalid class directory')
    with zipfile.ZipFile(output, 'w') as jar:
        for directory, dirs, files in os.walk(root, followlinks=False):
            for name in dirs:
                if not stat.S_ISDIR((Path(directory) / name).lstat().st_mode):
                    raise ValueError('invalid class directory')
            for name in files:
                if not name.endswith('.class'):
                    raise ValueError('unexpected compiler output')
                path = Path(directory) / name
                data = regular_read(path, 32 * 1024 * 1024)
                count += 1
                size += len(data)
                if count > 4096 or size > 32 * 1024 * 1024:
                    raise ValueError('artifact limit')
                jar.writestr(str(path.relative_to(root)), data)
    return output.getvalue()
