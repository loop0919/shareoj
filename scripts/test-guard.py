#!/usr/bin/env python3
"""Fails when a change loses tests, adds skips or leaves a focused test.

    scripts/test-guard.py [--base <ref>] [--head <ref>]

Counts the tests and the skips of each kind in two trees: --base (default origin/main) and --head
(default the working tree, or a commit). The check fails when

- a kind has fewer tests than in the base,
- a kind has more skips than in the base, or
- the head has a focused test (test.only and the like), which runs one test and drops the rest.

The counts are read from the source, without running anything: a test is a top-level Go test
function, a Playwright or Bun test call, or a Python test method. Subtests and table rows are not
counted, so the check catches a deleted or skipped test, not a weakened assertion.

A change that has to lose tests or add a skip says so in a commit between the base and the head,
with a trailer line `Test-Guard-Override: <reason>`. The reason stays in the history. A focused
test has no override.
"""

import argparse
import fnmatch
import re
import subprocess
import sys
from dataclasses import dataclass

TRAILER = 'Test-Guard-Override:'


@dataclass(frozen=True)
class Kind:
    name: str
    globs: tuple[str, ...]
    test: re.Pattern
    skip: re.Pattern
    focus: re.Pattern | None = None


JS_FOCUS = re.compile(r'\b(?:test|describe|it)(?:\.describe)?\.only\(')
JS_SKIP = re.compile(r'\b(?:test|describe|it)(?:\.describe)?\.(?:skip|fixme)\(')

KINDS = (
    Kind('Go', ('api/*_test.go', 'cli/*_test.go'),
         re.compile(r'^func (?:Test|Fuzz|Example|Benchmark)\w*\(', re.M),
         re.compile(r'\.Skip(?:f|Now)?\(')),
    Kind('Playwright', ('web/tests/*.spec.ts',),
         re.compile(r'\btest(?:\.(?:fail|slow))?\(\s*[\'"`]'), JS_SKIP, JS_FOCUS),
    Kind('Bun', ('*.test.ts', '*.test.mjs', '*.test.js'),
         re.compile(r'\b(?:test|it)\(\s*[\'"`]'), JS_SKIP, JS_FOCUS),
    Kind('Python', ('*/test_*.py', 'test_*.py'),
         re.compile(r'^\s*def test_\w*\(', re.M),
         re.compile(r'\bskipTest\(|@unittest\.skip|@pytest\.mark\.skip')),
)

IGNORED = ('*/node_modules/*', 'node_modules/*')


def git(*args: str) -> str:
    return subprocess.run(['git', *args], check=True, capture_output=True, text=True).stdout


def matches(path: str, globs: tuple[str, ...]) -> bool:
    # fnmatch's * also crosses slashes, which is what the globs above want.
    if any(fnmatch.fnmatch(path, g) for g in IGNORED):
        return False
    return any(fnmatch.fnmatch(path, g) for g in globs)


class Tree:
    """The files of a commit, or of the working tree when ref is None."""

    def __init__(self, ref: str | None):
        self.ref = ref
        if ref is None:
            self.paths = git('ls-files', '-z', '--cached', '--others', '--exclude-standard').split('\0')
        else:
            self.paths = git('ls-tree', '-r', '-z', '--name-only', ref).split('\0')
        self.paths = [p for p in self.paths if p]

    def read(self, path: str) -> str:
        if self.ref is None:
            try:
                with open(path, encoding='utf-8', errors='replace') as f:
                    return f.read()
            except FileNotFoundError:  # deleted but still in the index
                return ''
        return git('show', f'{self.ref}:{path}')


@dataclass
class Count:
    tests: int = 0
    skips: int = 0
    focused: tuple[str, ...] = ()


def count(tree: Tree) -> dict[str, Count]:
    counts = {}
    for kind in KINDS:
        c = Count()
        focused = []
        for path in tree.paths:
            if not matches(path, kind.globs):
                continue
            text = tree.read(path)
            c.tests += len(kind.test.findall(text))
            c.skips += len(kind.skip.findall(text))
            if kind.focus:
                for m in kind.focus.finditer(text):
                    focused.append(f'{path}:{text.count(chr(10), 0, m.start()) + 1}')
        c.focused = tuple(focused)
        counts[kind.name] = c
    return counts


def overrides(base: str, head: str | None) -> list[str]:
    log = git('log', '--format=%B%x00', f'{base}..{head or "HEAD"}')
    return [line.strip() for message in log.split('\0') for line in message.splitlines()
            if line.strip().startswith(TRAILER)]


def check(base: dict[str, Count], head: dict[str, Count], overridden: bool) -> list[str]:
    problems = []
    for name, h in head.items():
        b = base[name]
        if h.tests < b.tests and not overridden:
            problems.append(f'{name}: {b.tests - h.tests} fewer tests ({b.tests} -> {h.tests})')
        if h.skips > b.skips and not overridden:
            problems.append(f'{name}: {h.skips - b.skips} more skips ({b.skips} -> {h.skips})')
        for where in h.focused:
            problems.append(f'{name}: focused test at {where}')
    return problems


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--base', default='origin/main')
    parser.add_argument('--head', default=None, help='a commit; the working tree when left out')
    args = parser.parse_args(argv)

    base, head = count(Tree(args.base)), count(Tree(args.head))
    print(f'{"kind":<11} {"tests":>15} {"skips":>11}')
    for name, h in head.items():
        b = base[name]
        print(f'{name:<11} {b.tests:>6} -> {h.tests:<6} {b.skips:>4} -> {h.skips:<4}')
    found = overrides(args.base, args.head)
    for line in found:
        print(line)
    problems = check(base, head, bool(found))
    for p in problems:
        print(f'error: {p}', file=sys.stderr)
    if problems and not found and any('focused' not in p for p in problems):
        print(f'A change that has to lose tests or add a skip says why in a commit trailer "{TRAILER} <reason>".',
              file=sys.stderr)
    return 1 if problems else 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
