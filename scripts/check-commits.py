#!/usr/bin/env python3
"""Fails when a commit's subject is not in the form `prefix: 対応内容`.

    scripts/check-commits.py <base> <head>

Checks every commit reachable from <head> and not from <base>. The prefix is one of PREFIXES, with
an optional scope in parentheses, then a colon, a space and the summary.
"""

import re
import subprocess
import sys

PREFIXES = ('feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'perf', 'ci', 'build', 'style', 'revert', 'merge')
SUBJECT = re.compile(rf'^(?:{"|".join(PREFIXES)})(?:\([^()\s]+\))?!?: \S')


def bad_subjects(log: str) -> list[tuple[str, str]]:
    """The (commit, subject) pairs of `git log --format=%H%x09%s` output that break the form."""
    bad = []
    for line in log.splitlines():
        commit, _, subject = line.partition('\t')
        if not SUBJECT.match(subject):
            bad.append((commit, subject))
    return bad


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    base, head = argv
    log = subprocess.run(['git', 'log', '--format=%H%x09%s', f'{base}..{head}'],
                         check=True, capture_output=True, text=True).stdout
    bad = bad_subjects(log)
    for commit, subject in bad:
        print(f'error: {commit[:12]} "{subject}" is not "prefix: 対応内容" ({", ".join(PREFIXES)})', file=sys.stderr)
    print(f'{len(log.splitlines())} commits checked, {len(bad)} with a bad subject')
    return 1 if bad else 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
