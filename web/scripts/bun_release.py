"""The Bun release that the dev shell, CI, and the Lambda package share.

Usage: python3 scripts/bun_release.py install <directory>
Installs bun and bunx built for this machine's CPU, such as into the Lambda image that
scripts/test-lambda-image.mjs boots on an x86-64 machine.
"""
import base64
import hashlib
import io
import json
import platform
import re
import sys
import tempfile
import urllib.request
import zipfile
from pathlib import Path

VERSION = '1.5.0'
# From the release's SHASUMS256.txt. Update with flake.nix and web/package.json.
SHA256 = {
    'bun-linux-aarch64.zip': '24f0230bcb70747cf48920197a22ba4e057d67636381a3a764b6a77f7062f159',
    'bun-linux-x64.zip': 'a88270d43012c3dd0bf41f1977af753851c383b179c889ae1dba822c43533b8e',
    'bun-linux-x64-baseline.zip': '95e57eecbe15d4570b0353bad0e9eee33656c8a4e533aee867781adbe2da701d',
}
WEB = Path(__file__).resolve().parents[1]


def check_pins(web=WEB):
    """Fail unless package.json and the dev shell name this release."""
    manager = json.loads((web / 'package.json').read_text()).get('packageManager')
    if manager != f'bun@{VERSION}':
        raise SystemExit(f'web/package.json has packageManager {manager}; expected bun@{VERSION}')
    flake = (web.parent / 'flake.nix').read_text()
    version = re.search(r'pkgs\.bun\.overrideAttrs.*?version = "([^"]+)"', flake, re.S)
    if not version or version[1] != VERSION:
        raise SystemExit(f'flake.nix pins Bun {version and version[1]}; expected {VERSION}')
    for asset in ('bun-linux-aarch64.zip', 'bun-linux-x64-baseline.zip'):
        pinned = re.search(rf'asset = "{re.escape(asset)}";\s*hash = "([^"]+)"', flake)
        expected = 'sha256-' + base64.b64encode(bytes.fromhex(SHA256[asset])).decode()
        if not pinned or pinned[1] != expected:
            raise SystemExit(f'flake.nix hash for {asset} differs from scripts/bun_release.py')


def binary(asset, cache):
    """The bun executable from the release ZIP, downloaded once into cache and verified."""
    name = asset.removesuffix('.zip')
    archive = cache / f'{name}-{VERSION}.zip'
    if not archive.exists():
        cache.mkdir(parents=True, exist_ok=True)
        url = f'https://github.com/oven-sh/bun/releases/download/bun-v{VERSION}/{asset}'
        with urllib.request.urlopen(url, timeout=120) as response:
            partial = archive.with_suffix('.partial')
            partial.write_bytes(response.read())
        partial.replace(archive)
    data = archive.read_bytes()
    if hashlib.sha256(data).hexdigest() != SHA256[asset]:
        raise SystemExit(f'{archive} does not match the pinned SHA-256; delete it and retry')
    return zipfile.ZipFile(io.BytesIO(data)).read(f'{name}/bun')


def host_asset(machine=None, cpuinfo=Path('/proc/cpuinfo')):
    """The Linux build for this machine's CPU, for Linux itself or a Linux container on it."""
    machine = machine or platform.machine()
    if machine in ('aarch64', 'arm64'):
        return 'bun-linux-aarch64.zip'
    if machine == 'x86_64':
        # The same check as Bun's installer: the default build needs AVX2. Without /proc, as on
        # macOS, take the baseline build, which runs on every x86-64 CPU.
        avx2 = cpuinfo.exists() and 'avx2' in cpuinfo.read_text()
        return 'bun-linux-x64.zip' if avx2 else 'bun-linux-x64-baseline.zip'
    raise SystemExit(f'Unsupported machine: {machine}')


def install(directory):
    target = Path(directory)
    target.mkdir(parents=True, exist_ok=True)
    bun = target / 'bun'
    bun.write_bytes(binary(host_asset(), Path(tempfile.gettempdir()) / 'bun-release'))
    bun.chmod(0o755)
    bunx = target / 'bunx'
    bunx.unlink(missing_ok=True)
    bunx.symlink_to('bun')
    print(f'Installed Bun {VERSION} to {bun}')


if __name__ == '__main__':
    check_pins()
    if len(sys.argv) != 3 or sys.argv[1] != 'install':
        raise SystemExit(__doc__)
    install(sys.argv[2])
