"""Package Nitro's Lambda output with either a native bootstrap or the Bun interpreter."""
import argparse
import platform
import subprocess
import tempfile
from pathlib import Path
from zipfile import ZipFile, ZipInfo, ZIP_DEFLATED

import bun_release

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--aot', action='store_true', help='compile for this Linux host')
args = parser.parse_args()
root = Path(__file__).resolve().parents[1]
output = root / '.output-lambda'
if not (output / 'server/index.mjs').is_file():
    raise SystemExit('Run bun run build:lambda first')
build = root / '.build'
build.mkdir(exist_ok=True)
bun_release.check_pins()
if args.aot and platform.system() != 'Linux':
    raise SystemExit('Bun AOT needs a Linux build host for Lambda')
# Only ARM64 packages may occupy the deployment path. Use the official binary even
# inside Nix so the executable does not depend on the host's dynamic loader.
asset = bun_release.host_asset() if args.aot else 'bun-linux-aarch64.zip'
bun = bun_release.binary(asset, build)
archive = build / ('web.zip' if asset == 'bun-linux-aarch64.zip' else 'web-aot-x64.zip')
with ZipFile(archive, 'w', ZIP_DEFLATED) as bundle:
    def add_directory(directory, ancestors=frozenset()):
        resolved = directory.resolve()
        if not resolved.is_relative_to(output.resolve()) or resolved in ancestors:
            raise RuntimeError(f'Unsafe or circular bundle link: {directory}')
        for path in sorted(directory.iterdir()):
            if path.is_dir():
                add_directory(path, ancestors | {resolved})
            elif path.is_file():
                bundle.write(path, path.relative_to(output))
    # Nitro uses directory symlinks for dependencies; dereference them in the zip.
    add_directory(output)
    # The Lambda handler wraps Nitro's to expose API Gateway's source IP. The Node.js
    # runtime calls it directly; on provided.al2023, runtime.mjs calls it.
    bundle.write(root / 'lambda/index.mjs', 'lambda/index.mjs')
    bundle.write(root / 'lambda/runtime.mjs', 'lambda/runtime.mjs')

    def executable(name, data):
        info = ZipInfo(name)
        info.create_system = 3  # Unix, so that Lambda reads the mode below.
        info.external_attr = 0o100755 << 16
        bundle.writestr(info, data, compress_type=ZIP_DEFLATED, compresslevel=1)

    if args.aot:
        # Build from the exact tree Node.js uses for rollback, outside the checkout.
        # Nitro resolves public files relative to its virtual module URL in the executable.
        with tempfile.TemporaryDirectory() as directory:
            task = Path(directory)
            bundle.extractall(task)
            compiler = task / 'bun'
            compiler.write_bytes(bun)
            compiler.chmod(0o755)
            subprocess.run([compiler, 'compile', './lambda/runtime.mjs', '--asset', './public',
                            '--outfile', './bootstrap'], cwd=task, check=True)
            executable('bootstrap', (task / 'bootstrap').read_bytes())
    else:
        executable('bootstrap', (root / 'lambda/bootstrap').read_bytes())
        executable('bin/bun', bun)
    unpacked = sum(entry.file_size for entry in bundle.infolist())
# Lambda refuses a package over 250 MB unzipped.
if unpacked >= 250 * 1024 * 1024:
    raise SystemExit(f'{archive.name} unpacks to {unpacked:,} bytes, over Lambda\'s limit')
print(f'Packaged {archive.name}: {archive.stat().st_size:,} bytes, {unpacked:,} unpacked')
