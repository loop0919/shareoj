import gzip
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]


class ReleaseTests(unittest.TestCase):
    def test_build_keeps_the_installer_layout_and_file_contents(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for directory in ('runner', 'deploy'):
                shutil.copytree(ROOT / directory, root / directory)
            shutil.copy2(ROOT / 'build-assets.sh', root)
            (root / '.build').mkdir()
            runtime = gzip.compress(b'runtime fixture')
            (root / '.build/runtime-additions.tar.gz').write_bytes(runtime)
            bin_dir = root / 'bin'
            bin_dir.mkdir()
            curl = bin_dir / 'curl'
            curl.write_text('#!/bin/sh\nwhile [ "$1" != "-o" ]; do shift; done\nprintf isolate > "$2"\n')
            curl.chmod(0o755)
            env = dict(os.environ, PATH=str(bin_dir) + os.pathsep + os.environ['PATH'])
            env.pop('RUNTIME_ARCHIVE', None)
            env.pop('ISOLATE_COMMIT', None)
            subprocess.run(['bash', str(root / 'build-assets.sh')], cwd='/', env=env,
                           check=True, capture_output=True)
            expected = {
                name: (ROOT / 'runner' / name).read_bytes()
                for name in ('host.py', 'tolerance.py', 'sandbox.py', 'interactive.py', 'interactive_smoke.py',
                             'testlib_smoke.py', 'worker.py', 'telemetry.py', 'pool.py', 'smoke.py',
                             'fingerprint.py', 'smoke.sh', 'runtimes.py', 'language-smoke.json')
            }
            expected.update({name: (ROOT / 'deploy' / name).read_bytes()
                             for name in ('install.sh', 'install-runtime.sh', 'judge-worker.service')})
            expected.update({'runtime-archive.sha256': hashlib.sha256(runtime).hexdigest().encode() + b'\n',
                             'runtime-tree-bytes': str(len(gzip.decompress(runtime))).encode(),
                             'isolate.tar.gz': b'isolate',
                             'isolate-commit': b'8f185bb37f3f23e29b33b0c7727c91c13429abe3\n'})
            with tarfile.open(root / '.build/worker.tar.gz') as archive:
                actual = {member.name.removeprefix('./'): archive.extractfile(member).read()
                          for member in archive.getmembers() if member.isfile()}
            self.assertEqual(actual, expected)

    def test_a_cached_byte_count_that_is_not_a_number_is_counted_again(self):
        runtime = gzip.compress(b'runtime fixture')
        sha, size = hashlib.sha256(runtime).hexdigest(), str(len(gzip.decompress(runtime))).encode()
        # An interrupted or hand-edited cache: empty lines, text, a negative number, two numbers.
        for cached in (b'\n', b'wc: error\n', b'-15\n', b'15 15\n', b'15\n16\n'):
            with self.subTest(cached=cached), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                for directory in ('runner', 'deploy'):
                    shutil.copytree(ROOT / directory, root / directory)
                shutil.copy2(ROOT / 'build-assets.sh', root)
                (root / '.build').mkdir()
                (root / '.build/runtime-additions.tar.gz').write_bytes(runtime)
                cache = root / '.build' / ('runtime-tree-bytes.' + sha)
                cache.write_bytes(cached)
                bin_dir = root / 'bin'
                bin_dir.mkdir()
                curl = bin_dir / 'curl'
                curl.write_text('#!/bin/sh\nwhile [ "$1" != "-o" ]; do shift; done\nprintf isolate > "$2"\n')
                curl.chmod(0o755)
                env = dict(os.environ, PATH=str(bin_dir) + os.pathsep + os.environ['PATH'])
                env.pop('RUNTIME_ARCHIVE', None)
                env.pop('ISOLATE_COMMIT', None)
                subprocess.run(['bash', str(root / 'build-assets.sh')], cwd='/', env=env, check=True, capture_output=True)
                with tarfile.open(root / '.build/worker.tar.gz') as archive:
                    built = archive.extractfile(next(m for m in archive.getmembers() if m.name.removeprefix('./') == 'runtime-tree-bytes')).read()
                self.assertEqual(built, size)
                self.assertEqual(cache.read_bytes().strip(), size)

    def test_the_built_installed_and_fingerprinted_runner_files_agree(self):
        """A runner file added to one list but not the others is either not installed, or installed outside the digest."""
        built = set(re.search(r'^cp runner/\{([^}]+)\} ', (ROOT / 'build-assets.sh').read_text(), re.M)[1].split(','))
        installed = set(re.search(r'^install -m 0644 (.+) /opt/judge/$', (ROOT / 'deploy/install.sh').read_text(), re.M)[1].split())
        listed = re.search(r"Path\('/opt/judge'\) / name\) for name in\s*\(([^)]+)\)", (ROOT / 'runner/fingerprint.py').read_text())[1]
        fingerprinted = {name for name in re.findall(r"'([^']+)'", listed) if '/' not in name}
        # smoke.sh is installed on its own line, as an executable. It and fingerprint.py, which computes the digest,
        # stay outside the digest.
        self.assertEqual(installed, built - {'smoke.sh'})
        self.assertEqual(fingerprinted, installed - {'fingerprint.py'})
        self.assertGreater(len(fingerprinted), 10)

