#!/usr/bin/env python3
"""Fails when an accepted ADR has no executable specification and is not on the list of ADRs still without one.

    scripts/adr-specs.py [<base>]

A test names the decision it checks with a tag such as @ADR-0023:

- a scenario or feature in api/features, as a Gherkin tag,
- a Go test, on a `//` comment line in the comments directly above `func Test…` or `func Fuzz…`,
- a Python test, on a `#` comment line directly above `def test…` or a test class, decorators between them allowed,
- a Terraform test, on a `#` comment line directly above `run "…" {`,
- a Playwright test, in the tag option of `test(` or `test.describe(` on the same line, such as `{ tag: '@ADR-0028' }`.

A tag on any other comment line of a test file, or anywhere else on a Playwright test's line, fails the run, so that a
misplaced tag does not go unnoticed; a tag in code, such as a string, marks nothing. Every ADR in docs/adr
whose status is Accepted is either named by such a tag or listed in EXEMPT, one `NNNN slug` per line. The run fails
when:

- a tag in a test file is not attached to a test,
- an accepted ADR is neither tagged nor listed,
- a tag names an ADR that does not exist or is not Accepted,
- a listed ADR is tagged, is not Accepted or does not exist, so that the list only holds what is still missing,
- with <base>, the list gains an ADR that already existed at <base>. The list only shrinks: an ADR added in the
  same change may join it, an older one gets a specification instead.
"""

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ADRS = ROOT / 'docs' / 'adr'
FEATURES = ROOT / 'api' / 'features'
EXEMPT = ROOT / 'scripts' / 'adr-specs-exempt.txt'
NAME = re.compile(r'^(\d{4})-[^/]*\.md$')
STATUS = re.compile(r'^- 状態[：:]\s*(\w+)', re.MULTILINE)
TAG = re.compile(r'@ADR-(\d{4})\b')
GO_TEST = re.compile(r'^func (Test|Fuzz)\w*\(')
PY_TEST = re.compile(r'^\s*(async\s+)?def test\w*\(|^\s*class \w*Test\w*\b')
HCL_TEST = re.compile(r'^run\s+"[^"]+"\s*\{')
PW_TEST = re.compile(r'^\s*test(\.describe)?(\.(only|skip|fixme|fail|slow|serial|parallel))*\(')
PW_TAG = re.compile(r"""\btag:\s*(\[[^\]]*\]|'[^']*'|"[^"]*")""")


def statuses(files: dict[str, str]) -> dict[str, str]:
    """Maps each ADR's number to the first word of its status, from file name → text."""
    out = {}
    for name, text in files.items():
        if m := NAME.match(name):
            status = STATUS.search(text)
            out[m.group(1)] = status.group(1) if status else ''
    return out


def tags(texts: list[str]) -> set[str]:
    return {n for text in texts for n in TAG.findall(text)}


def kind(path: str) -> str | None:
    """Which kind of test file path is, or None where tags in it are not read."""
    name = path.rsplit('/', 1)[-1]
    if name.endswith('_test.go'):
        return 'go'
    if name.startswith('test_') and name.endswith('.py'):
        return 'python'
    if name.endswith('.tftest.hcl'):
        return 'terraform'
    if path.startswith('web/tests/') and name.endswith('.spec.ts'):
        return 'playwright'
    return None


def attached(lines: list[str], i: int, comment: str, test: re.Pattern, between: str | None = None) -> bool:
    """Whether line i is a comment that belongs to a test: comments, and lines starting with between, lead to it."""
    if not lines[i].lstrip().startswith(comment):
        return False
    for line in lines[i + 1:]:
        stripped = line.lstrip()
        if stripped.startswith(comment) or (between and stripped.startswith(between)):
            continue
        return bool(test.match(line))
    return False


def test_tags(path: str, text: str) -> tuple[set[str], list[str]]:
    """The ADRs that the tests in one file are tagged with, and the tags in it that belong to no test."""
    lines = text.splitlines()
    found, stray = set(), []
    for i, line in enumerate(lines):
        numbers = TAG.findall(line)
        if not numbers:
            continue
        comment = {'go': '//', 'python': '#', 'terraform': '#'}.get(kind(path))
        if comment and not line.lstrip().startswith(comment):
            continue  # In code, such as a string in a test of this script, it marks nothing.
        match kind(path):
            case 'go':
                ok = attached(lines, i, '//', GO_TEST)
            case 'python':
                ok = attached(lines, i, '#', PY_TEST, between='@')
            case 'terraform':
                ok = attached(lines, i, '#', HCL_TEST)
            case 'playwright':
                tagged = {n for value in PW_TAG.findall(line) for n in TAG.findall(value)}
                ok = bool(PW_TEST.match(line)) and tagged == set(numbers)
            case _:
                ok = False
        if ok:
            found.update(numbers)
        else:
            stray.append(f'{path}:{i + 1}: @ADR-{numbers[0]} is not attached to a test')
    return found, stray


def exempt(text: str) -> list[str]:
    """The ADR numbers on the list, from lines `NNNN slug`; blank lines and # comments are skipped."""
    out = []
    for line in text.splitlines():
        line = line.split('#', 1)[0].strip()
        if line:
            out.append(line.split()[0])
    return out


def problems(adrs: dict[str, str], tagged: set[str], listed: list[str], before: set[str] | None = None,
             listed_before: set[str] | None = None) -> list[str]:
    """What is wrong. before is the set of ADRs that existed at the base, listed_before the list there."""
    out = []
    accepted = {n for n, s in adrs.items() if s == 'Accepted'}
    for n in sorted(accepted - tagged - set(listed)):
        out.append(f'ADR {n} is Accepted but no test has @ADR-{n}: tag a test that checks it, '
                   f'or, for an ADR added in this change, list it in {EXEMPT.name}')
    for n in sorted(tagged - accepted):
        out.append(f'@ADR-{n} names an ADR that ' + ('does not exist' if n not in adrs else f'is {adrs[n] or "without a status"}'))
    for n in sorted({n for n in listed if listed.count(n) > 1}):
        out.append(f'ADR {n} is listed twice in {EXEMPT.name}')
    for n in sorted(set(listed)):
        if n in tagged:
            out.append(f'ADR {n} has a test now: remove it from {EXEMPT.name}')
        elif n not in accepted:
            out.append(f'ADR {n} is listed in {EXEMPT.name} but ' + ('does not exist' if n not in adrs else f'is {adrs[n] or "without a status"}'))
    if before is not None and listed_before is not None:
        for n in sorted(set(listed) - listed_before):
            if n in before:
                out.append(f'ADR {n} existed before this change and may not join {EXEMPT.name}: the list only shrinks')
    return out


def show(base: str, path: Path) -> str | None:
    """The file at base, or None where it did not exist."""
    rel = path.relative_to(ROOT).as_posix()
    result = subprocess.run(['git', 'show', f'{base}:{rel}'], cwd=ROOT, capture_output=True, text=True)
    return result.stdout if result.returncode == 0 else None


def tracked() -> list[str]:
    return subprocess.run(['git', 'ls-files', '-z'], cwd=ROOT, capture_output=True, text=True,
                          check=True).stdout.split('\0')


def main() -> int:
    adrs = statuses({p.name: p.read_text(encoding='utf-8') for p in ADRS.glob('*.md')})
    tagged = tags([p.read_text(encoding='utf-8') for p in FEATURES.rglob('*.feature')])
    stray = []
    for path in tracked():
        if kind(path) and (ROOT / path).is_file():
            found, bad = test_tags(path, (ROOT / path).read_text(encoding='utf-8'))
            tagged |= found
            stray += bad
    listed = exempt(EXEMPT.read_text(encoding='utf-8'))
    before = listed_before = None
    if len(sys.argv) > 1:
        base = sys.argv[1]
        names = subprocess.run(['git', 'ls-tree', '--name-only', f'{base}:docs/adr'], cwd=ROOT, capture_output=True,
                               text=True, check=True).stdout.split()
        before = {m.group(1) for name in names if (m := NAME.match(name))}
        old = show(base, EXEMPT)
        # Where the list arrives with this change, it starts out as it is.
        listed_before = set(listed) if old is None else set(exempt(old))
    found = stray + problems(adrs, tagged, listed, before, listed_before)
    for problem in found:
        print(f'error: {problem}', file=sys.stderr)
    if found:
        return 1
    accepted = sum(1 for s in adrs.values() if s == 'Accepted')
    print(f'{accepted - len(listed)} of {accepted} accepted ADRs have a tagged test; {len(listed)} are listed in {EXEMPT.name}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
