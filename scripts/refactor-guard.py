#!/usr/bin/env python3
"""Fails when a pull request of refactor commits changes a dependency, the infrastructure or a contract.

    scripts/refactor-guard.py <base> <head>

A refactor keeps what the code does. When every commit reachable from <head> and not from <base> is a `refactor:`
commit (merge commits aside), the pull request may not change any path in GUARDED: the dependency locks, infra/, the
contract files that record the API's routes and documentation, the database schema, the CLI's help and the web
server's routes, and the specifications in api/features with the list of ADRs still without one. A change there is
a change in behaviour or in what runs, so give it its own commit with another prefix, such as `feat:`, `fix:`,
`test:` or `build:`.
"""

import re
import subprocess
import sys

GUARDED = (
    re.compile(r'(^|/)go\.(mod|sum)$'),
    re.compile(r'(^|/)(bun\.lock|package\.json)$'),
    re.compile(r'^infra/'),
    re.compile(r'^api/internal/httpapi/testdata/contract/'),
    re.compile(r'^api/internal/database/testdata/schema\.txt$'),
    re.compile(r'^api/internal/database/\d{3}_[^/]*\.sql$'),
    re.compile(r'^cli/testdata/contract/'),
    re.compile(r'^web/server/contract-routes\.txt$'),
    re.compile(r'^api/features/'),
    re.compile(r'^scripts/adr-specs-exempt\.txt$'),
)
REFACTOR = re.compile(r'^refactor(\([^()\s]+\))?!?: ')


def only_refactors(subjects: list[str]) -> bool:
    """Whether the subjects, merge commits aside, are all refactors; an empty range is not."""
    own = [s for s in subjects if not s.startswith('merge')]
    return bool(own) and all(REFACTOR.match(s) for s in own)


def guarded(paths: list[str]) -> list[str]:
    return [p for p in paths if any(rule.search(p) for rule in GUARDED)]


def git(*args: str) -> list[str]:
    out = subprocess.run(['git', *args], check=True, capture_output=True, text=True).stdout
    return [line for line in out.splitlines() if line]


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    base, head = argv
    subjects = git('log', '--no-merges', '--format=%s', f'{base}..{head}')
    if not only_refactors(subjects):
        print('not a refactor-only range')
        return 0
    changed = guarded(git('diff', '--name-only', f'{base}...{head}'))
    for path in changed:
        print(f'error: {path} changed in a pull request of refactor commits only', file=sys.stderr)
    if changed:
        print('A refactor keeps behaviour, dependencies and infrastructure. Put this change in a commit of its own '
              'with another prefix, such as feat:, fix: or build:.', file=sys.stderr)
        return 1
    print(f'{len(subjects)} refactor commits, nothing guarded changed')
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
