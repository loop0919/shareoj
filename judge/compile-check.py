"""Compile private judge sources locally with a trusted release archive. Never run the output."""
import argparse
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import uuid
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from runner.runtimes import ROOT, RUNTIMES  # noqa: E402

IMAGE = 'judge-compile-check:local'


def compile_command(target):
    runtime = RUNTIMES.get(target + '-isolate')
    if not runtime or not runtime.get('compile'):
        raise ValueError(f'no compiler for {target}')
    return runtime['source'], runtime['compile']


def required_trees(argv):
    return {name for arg in argv for name in re.findall(re.escape(ROOT) + r'/([\w.-]+)', arg)}


def check(sources, mapping, run):
    commands = {old: compile_command(target) for old, target in mapping.items()}
    missing = {item['runtime'] for item in sources} - commands.keys()
    if missing:
        raise ValueError(f'missing mapping for {sorted(missing)}')
    results, failed = [], set()
    for item in sources:
        runtime = item['runtime']
        filename, argv = commands[runtime]
        compiled, log = run(argv, filename, item['source'])
        results.append(dict(runtime=runtime, target=mapping[runtime], sha256=item['sha256'],
                            compiled=compiled, log=log[:4096], uses=item['uses']))
        if not compiled:
            failed.update(use['problemId'] for use in item['uses'])
    return dict(map=mapping, results=results, failedProblems=sorted(failed))


def prepare(archive, root, trees):
    if subprocess.run(['docker', 'image', 'inspect', IMAGE], stdout=subprocess.DEVNULL).returncode:
        subprocess.run(['docker', 'build', '-t', IMAGE, '-'], check=True,
                       input=b'FROM ubuntu:24.04\nRUN apt-get update && apt-get install -y build-essential\n')
    with tarfile.open(archive, 'r|gz') as tar:
        for member in tar:
            parts = Path(member.name).parts
            if len(parts) >= 2 and parts[0] == 'judge-runtimes' and parts[1] in trees:
                tar.extract(member, root, filter='data')
    # tarfile's data filter leaves directory modes to the process umask. The parent stays private.
    for directory, _, _ in os.walk(root / 'judge-runtimes'):
        Path(directory).chmod(0o755)
    for name in trees:
        if not (root / 'judge-runtimes' / name).is_dir():
            raise ValueError(f'missing runtime tree: {name}')


def compile_in_box(root, argv, filename, source, env=()):
    name = 'judge-check-' + uuid.uuid4().hex
    # Only the selected compiler and a single source file are visible to this compilation.
    with tempfile.TemporaryDirectory() as tmp, tempfile.TemporaryFile() as log:
        path = Path(tmp) / filename
        path.write_text(source)
        path.chmod(0o444)
        cmd = ['docker', 'run', '--rm', '--name', name, '--network=none', '--cpus=1',
               '--memory=1g', '--pids-limit=64', '--ulimit', 'fsize=33554432',
               '--user=65534:65534', '--cap-drop=ALL', '--security-opt=no-new-privileges',
               '--read-only', '--tmpfs=/tmp:rw,size=256m', '--tmpfs=/box:rw,size=256m,mode=1777',
               '-v', f'{root}/judge-runtimes:{ROOT}:ro', '-v', f'{path}:/box/{filename}:ro',
               '-w', '/box', *[arg for value in env for arg in ('-e', value)], IMAGE, *argv]
        try:
            result = subprocess.run(cmd, stdout=log, stderr=subprocess.STDOUT, timeout=40)
        except subprocess.TimeoutExpired:
            subprocess.run(['docker', 'rm', '-f', name], check=False, timeout=15)
            raise
        if result.returncode < 0 or result.returncode >= 125:
            log.seek(0)
            raise RuntimeError(f'container failed ({result.returncode}): {log.read(512)!r}')
        log.seek(0)
        return result.returncode == 0, log.read(16384).decode(errors='replace')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for field in ('archive', 'sources', 'out'):
        parser.add_argument('--' + field, type=Path, required=True)
    parser.add_argument('--map', action='append', required=True)
    args = parser.parse_args()
    os.umask(0o077)
    mapping = dict(pair.split('=', 1) for pair in args.map)
    if len(mapping) != len(args.map):
        parser.error('duplicate runtime')
    sources = json.loads(args.sources.read_text())['judgeCodeSources']
    trees, environments = set(), {}
    for target in mapping.values():
        _, argv = compile_command(target)
        trees.update(required_trees(argv))
        environments[tuple(argv)] = RUNTIMES[target + '-isolate'].get('env', ())
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        if sources:
            prepare(args.archive, root, trees)

        def run(argv, filename, source):
            return compile_in_box(root, argv, filename, source, environments[tuple(argv)])

        report = check(sources, mapping, run)
        args.out.write_text(json.dumps(report, indent=2) + '\n')


if __name__ == '__main__':
    main()
