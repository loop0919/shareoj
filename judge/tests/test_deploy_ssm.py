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


class UploadRuntimeTests(unittest.TestCase):
    def setUp(self):
        self.data = b'runtime'
        self.sha = hashlib.sha256(self.data).hexdigest()

    def upload(self, archive, exists):
        calls = []

        def aws(args, **kwargs):
            calls.append(args)
            return subprocess.CompletedProcess(args, 0 if exists else 1)
        with patch.object(module.subprocess, 'run', side_effect=aws):
            module.upload_runtime('bucket', 'ap-northeast-1', self.sha, archive)
        return calls

    def test_an_existing_object_is_not_uploaded_again(self):
        calls = self.upload(None, True)
        self.assertEqual(len(calls), 1)
        self.assertIn('head-object', calls[0])
        self.assertIn('runtimes/' + self.sha + '/runtime.tar.gz', calls[0])

    def test_a_missing_object_needs_the_matching_archive(self):
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / 'runtime.tar.gz'
            archive.write_bytes(self.data)
            calls = self.upload(archive, False)
            self.assertEqual(calls[-1][:3], ['aws', 's3', 'cp'])
            self.assertEqual(calls[-1][4], 's3://bucket/runtimes/' + self.sha + '/runtime.tar.gz')
            archive.write_bytes(b'other')
            with self.assertRaisesRegex(ValueError, 'SHA-256'):
                self.upload(archive, False)
        with self.assertRaisesRegex(ValueError, '--runtime-archive'):
            self.upload(None, False)


if __name__ == '__main__':
    unittest.main()
