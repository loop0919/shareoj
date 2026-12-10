#!/usr/bin/env python3
"""Fails when the web server's routes differ from web/server/contract-routes.txt.

    scripts/bff-routes.py [--update]

Nitro makes a route of each file under web/server/api and web/server/routes. A line of the list is the method the
file name gives (`*` when the handler checks the method itself), the path and the file. Removing, renaming or moving a
route changes the list, so the change shows up in the pull request. Rewrite the list on purpose with --update.
"""

import argparse
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SERVER = ROOT / 'web' / 'server'
CONTRACT = SERVER / 'contract-routes.txt'
METHODS = ('get', 'post', 'put', 'patch', 'delete', 'head', 'options')
SOURCES = ('.ts', '.js', '.mjs')


def route(relative: Path) -> tuple[str, str]:
    """Returns the method and path that Nitro serves for a file under web/server/api or web/server/routes."""
    parts = list(relative.parts)
    name = parts.pop()
    for suffix in SOURCES:
        if name.endswith(suffix):
            name = name[:-len(suffix)]
            break
    method = '*'
    stem, dot, last = name.rpartition('.')
    if dot and last in METHODS:
        name, method = stem, last.upper()
    if name != 'index':
        parts.append(name)
    top = parts.pop(0)
    segments = ['api'] if top == 'api' else []
    for part in parts:
        part = re.sub(r'^\[\.\.\.(\w*)\]$', lambda m: '**' + (':' + m[1] if m[1] else ''), part)
        part = re.sub(r'\[(\w+)\]', r':\1', part)
        segments.append(part)
    return method, '/' + '/'.join(segments)


def routes(server: Path = SERVER) -> str:
    lines = []
    for top in ('api', 'routes'):
        for path in sorted((server / top).rglob('*')):
            if path.is_file() and path.suffix in SOURCES:
                relative = path.relative_to(server)
                method, url = route(relative)
                lines.append(f'{url}\t{method}\t{relative.as_posix()}')
    return '\n'.join(sorted(lines)) + '\n'


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--update', action='store_true', help='rewrite web/server/contract-routes.txt')
    args = parser.parse_args()
    got = routes()
    if args.update:
        CONTRACT.write_text(got)
        print(f'{CONTRACT.relative_to(ROOT)}: {got.count(chr(10))} routes')
        return 0
    want = CONTRACT.read_text() if CONTRACT.exists() else ''
    if got == want:
        print(f'{got.count(chr(10))} routes as in {CONTRACT.relative_to(ROOT)}')
        return 0
    wanted, gotten = set(want.splitlines()), set(got.splitlines())
    for line in sorted(wanted - gotten):
        print('- ' + line, file=sys.stderr)
    for line in sorted(gotten - wanted):
        print('+ ' + line, file=sys.stderr)
    print(f'The routes differ from {CONTRACT.relative_to(ROOT)}. If the change is meant, run '
          'python3 scripts/bff-routes.py --update', file=sys.stderr)
    return 1


if __name__ == '__main__':
    sys.exit(main())
