import hashlib
import importlib.util
import io
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
import verify

spec = importlib.util.spec_from_file_location('deploy_ssm', ROOT / 'deploy-ssm.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


def release(directory, files):
    path = Path(directory) / 'worker.tar.gz'
    with tarfile.open(path, 'w:gz') as archive:
        for name, data in files.items():
            member = tarfile.TarInfo(name)
            member.size = len(data)
            archive.addfile(member, io.BytesIO(data))
    return path


class RuntimeReferenceTests(unittest.TestCase):
    def test_an_old_format_release_is_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            for files in ({'./runtime.tar.gz': b'x', './install.sh': b'y'}, {'./install.sh': b'y'},
                          {'./runtime.tar.gz': b'x', './runtime-archive.sha256': b'a' * 64 + b'\n'}):
                with self.assertRaisesRegex(ValueError, 'old-format release'):
                    verify.runtime_reference(release(tmp, files))

    def test_the_reference_is_the_bundled_sha(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = release(tmp, {'./runtime-archive.sha256': b'a' * 64 + b'\n', './install.sh': b'y'})
            self.assertEqual(verify.runtime_reference(path), 'a' * 64)
            self.assertEqual(module.runtime_reference(path), 'a' * 64)


class InstallCommandTests(unittest.TestCase):
    def test_the_host_command_passes_the_runtime_url_to_the_installer(self):
        command = module.install_command('https://example.com/w?a=1&b=2', 'a' * 64, 'https://example.com/r?c=3&d=4')
        subprocess.run(['bash', '-n'], input=command, text=True, check=True)
        self.assertIn("JUDGE_RUNTIME_URL='https://example.com/r?c=3&d=4' bash /opt/judge-release/install.sh", command)
        self.assertLess(command.index('sha256sum -c'), command.index('install.sh'))
        # Without the progress meter, which could push the real error out of SSM's 24,000 characters.
        self.assertIn("curl --fail --silent --show-error --location --proto \"=https\" 'https://example.com/w?a=1&b=2' -o", command)


class RuntimeObjectTests(unittest.TestCase):
    def setUp(self):
        self.data = b'runtime'
        self.sha = hashlib.sha256(self.data).hexdigest()

    def check(self, archive, exists):
        calls = []

        def aws(args, **kwargs):
            calls.append(args)
            return subprocess.CompletedProcess(args, 0 if exists else 1)
        with patch.object(module.subprocess, 'run', side_effect=aws):
            upload = module.check_runtime('bucket', 'ap-northeast-1', self.sha, archive)
        return upload, calls

    def test_an_existing_object_needs_no_upload(self):
        upload, calls = self.check(None, True)
        self.assertFalse(upload)
        self.assertEqual(len(calls), 1)
        self.assertIn('head-object', calls[0])
        self.assertIn('runtimes/' + self.sha + '/runtime.tar.gz', calls[0])

    def test_a_missing_object_needs_the_matching_archive(self):
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / 'runtime.tar.gz'
            archive.write_bytes(self.data)
            self.assertTrue(self.check(archive, False)[0])
            archive.write_bytes(b'other')
            with self.assertRaisesRegex(ValueError, 'SHA-256'):
                self.check(archive, False)
        with self.assertRaisesRegex(ValueError, '--runtime-archive'):
            self.check(None, False)

    def test_the_upload_copies_to_the_hash_key(self):
        with patch.object(module.subprocess, 'run') as run:
            module.upload_runtime('bucket', 'ap-northeast-1', self.sha, Path('runtime.tar.gz'))
        args = run.call_args[0][0]
        self.assertEqual(args[:3], ['aws', 's3', 'cp'])
        self.assertEqual(args[4], 's3://bucket/runtimes/' + self.sha + '/runtime.tar.gz')


class RefusalTests(unittest.TestCase):
    def run_script(self, release_path, archive, directory):
        calls = []
        argv = ['deploy-ssm.py', '--instance', 'i-0123456789abcdef0', '--bucket', 'bucket', '--release', str(release_path),
                '--run-dir', str(directory), '--no-wait']
        if archive:
            argv += ['--runtime-archive', str(archive)]

        def aws(args, **kwargs):
            calls.append(args)
            return subprocess.CompletedProcess(args, 1)  # Nothing is in S3.
        with patch.object(sys, 'argv', argv), patch.object(module.subprocess, 'run', side_effect=aws):
            with self.assertRaises(ValueError):
                module.main()
        return calls

    def test_a_refusal_leaves_no_run_directory_and_copies_nothing(self):
        with tempfile.TemporaryDirectory() as tmp:
            reference = hashlib.sha256(b'runtime').hexdigest()
            path = release(tmp, {'./runtime-archive.sha256': reference.encode() + b'\n'})
            wrong = Path(tmp) / 'wrong.tar.gz'
            wrong.write_bytes(b'other')
            for archive in (None, wrong):
                directory = Path(tmp) / 'run'
                calls = self.run_script(path, archive, directory)
                self.assertFalse(directory.exists())
                self.assertFalse([c for c in calls if c[:3] == ['aws', 's3', 'cp']])


if __name__ == '__main__':
    unittest.main()
