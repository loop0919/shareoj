#!/usr/bin/env python3
"""Fails when an accepted ADR has no executable specification and is not on the list of ADRs still without one.

    scripts/adr-specs.py [<base>]

A scenario in api/features names the decision it checks with a tag such as @ADR-0023. Every ADR in docs/adr whose
status is Accepted is either named by such a tag or listed in EXEMPT, one `NNNN slug` per line. The run fails when:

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
        out.append(f'ADR {n} is Accepted but no scenario has @ADR-{n}: write one in api/features, '
                   f'or, for an ADR added in this change, list it in {EXEMPT.name}')
    for n in sorted(tagged - accepted):
        out.append(f'@ADR-{n} names an ADR that ' + ('does not exist' if n not in adrs else f'is {adrs[n] or "without a status"}'))
    for n in sorted({n for n in listed if listed.count(n) > 1}):
        out.append(f'ADR {n} is listed twice in {EXEMPT.name}')
    for n in sorted(set(listed)):
        if n in tagged:
            out.append(f'ADR {n} has a scenario now: remove it from {EXEMPT.name}')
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


def main() -> int:
    adrs = statuses({p.name: p.read_text(encoding='utf-8') for p in ADRS.glob('*.md')})
    tagged = tags([p.read_text(encoding='utf-8') for p in FEATURES.rglob('*.feature')])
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
    found = problems(adrs, tagged, listed, before, listed_before)
    for problem in found:
        print(f'error: {problem}', file=sys.stderr)
    if found:
        return 1
    accepted = sum(1 for s in adrs.values() if s == 'Accepted')
    print(f'{accepted - len(listed)} of {accepted} accepted ADRs have a specification; {len(listed)} are listed in {EXEMPT.name}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
