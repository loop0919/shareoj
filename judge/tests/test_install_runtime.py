import gzip
import hashlib
import io
import os
from pathlib import Path
import signal
import subprocess
import tarfile
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / 'deploy/install-runtime.sh'
FAKE_CURL = '''#!/bin/sh
printf '%s\\n' "$@" > "$FAKE_CURL_ARGS"
case "$FAKE_CURL_MODE" in
  forbidden) echo 'curl must not be called' >&2; exit 99 ;;
  truncated) head -c "$(( $(wc -c < "$FAKE_CURL_FILE") / 2 ))" "$FAKE_CURL_FILE"; exit 18 ;;
  *) cat "$FAKE_CURL_FILE" ;;
esac
'''


def make_archive(marker):
    buffer = io.BytesIO()
    with tarfile.open(fileobj=buffer, mode='w') as tar:
        data = marker.encode()
        info = tarfile.TarInfo(f'judge-runtimes/{marker}')
        info.size = len(data)
        tar.addfile(info, io.BytesIO(data))
    # Incompressible padding keeps a truncated stream from being a valid gzip.
    return gzip.compress(buffer.getvalue() + os.urandom(4096), mtime=0)


class InstallRuntimeTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.parent = self.root / 'opt'
        self.assets = self.root / 'assets'
        self.parent.mkdir()
        self.assets.mkdir()
        bin_dir = self.root / 'bin'
        bin_dir.mkdir()
        curl = bin_dir / 'curl'
        curl.write_text(FAKE_CURL)
        curl.chmod(0o755)
        self.bin = bin_dir
        self.archive_file = self.root / 'archive.tar.gz'
        self.tree = self.parent / 'judge-runtimes'
        self.record = self.assets / 'runtime-archive.sha256'

    def archive(self, marker):
        data = make_archive(marker)
        self.archive_file.write_bytes(data)
        return hashlib.sha256(data).hexdigest(), len(gzip.decompress(data))

    def install_old(self, sha='a' * 64):
        self.tree.mkdir()
        (self.tree / 'old').write_text('old')
        self.record.write_text(sha + '\n')

    def run_script(self, sha, size, url='https://example.invalid/runtime.tar.gz', mode='ok'):
        env = dict(os.environ, PATH=str(self.bin) + os.pathsep + os.environ['PATH'],
                   JUDGE_RUNTIME_PARENT=str(self.parent), JUDGE_ASSETS=str(self.assets),
                   FAKE_CURL_MODE=mode, FAKE_CURL_FILE=str(self.archive_file), FAKE_CURL_ARGS=str(self.root / 'curl-args'))
        # Its own session and a time limit: a background job the script left behind keeps the pipes open, and is
        # ended with the script instead of hanging the test.
        process = subprocess.Popen(['bash', str(SCRIPT), sha, str(size), url], env=env, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, text=True, start_new_session=True)
        try:
            out, err = process.communicate(timeout=20)
        except subprocess.TimeoutExpired:
            os.killpg(process.pid, signal.SIGKILL)
            process.communicate()
            self.fail('install-runtime.sh did not end: a background job outlived it')
        return subprocess.CompletedProcess(process.args, process.returncode, out, err)

    # @ADR-0050
    def test_same_archive_touches_nothing(self):
        sha, size = self.archive('new')
        self.install_old(sha)
        result = self.run_script(sha, size, mode='forbidden')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.tree / 'old').read_text(), 'old')
        self.assertEqual(self.record.read_text(), sha + '\n')

    # @ADR-0050
    def test_new_archive_replaces_the_tree_and_records_the_sha(self):
        sha, size = self.archive('new')
        self.install_old()
        result = self.run_script(sha, size)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse((self.tree / 'old').exists())
        self.assertTrue((self.tree / 'new').exists())
        self.assertEqual(self.record.read_text(), sha + '\n')
        self.assertFalse((self.parent / 'judge-runtime.staging').exists())
        self.assertEqual(list(self.parent.glob('judge-runtimes.previous-*')), [])

    def test_first_install_on_an_empty_host(self):
        sha, size = self.archive('new')
        result = self.run_script(sha, size)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue((self.tree / 'new').exists())
        self.assertEqual(self.record.read_text(), sha + '\n')

    # @ADR-0050
    def test_insufficient_space_deletes_nothing(self):
        sha, _ = self.archive('new')
        self.install_old()
        result = self.run_script(sha, 10**15)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual((self.tree / 'old').read_text(), 'old')
        self.assertEqual(self.record.read_text(), 'a' * 64 + '\n')

    def test_sha_mismatch_leaves_no_tree_and_no_sha(self):
        _, size = self.archive('new')
        self.install_old()
        result = self.run_script('b' * 64, size)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(self.tree.exists())
        self.assertFalse(self.record.exists())
        self.assertFalse((self.parent / 'judge-runtime.staging').exists())

    def test_truncated_download_then_retry_installs(self):
        sha, size = self.archive('new')
        first = self.run_script(sha, size, mode='truncated')
        self.assertNotEqual(first.returncode, 0)
        self.assertFalse(self.tree.exists())
        self.assertFalse(self.record.exists())
        second = self.run_script(sha, size)
        self.assertEqual(second.returncode, 0, second.stderr)
        self.assertTrue((self.tree / 'new').exists())
        self.assertEqual(self.record.read_text(), sha + '\n')

    def test_previous_trees_and_stale_staging_are_removed(self):
        sha, size = self.archive('new')
        self.install_old()
        previous = self.parent / ('judge-runtimes.previous-' + 'c' * 64)
        previous.mkdir()
        (previous / 'file').write_text('previous')
        staging = self.parent / 'judge-runtime.staging'
        staging.mkdir()
        (staging / 'file').write_text('stale')
        result = self.run_script(sha, size)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(previous.exists())
        self.assertFalse(staging.exists())

    def test_a_changed_archive_without_a_url_fails_before_deleting(self):
        sha, size = self.archive('new')
        self.install_old()
        result = self.run_script(sha, size, url='')
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual((self.tree / 'old').read_text(), 'old')

    def test_the_download_is_quiet_reports_its_error_and_gives_up_on_a_stalled_stream(self):
        sha, size = self.archive('new')
        result = self.run_script(sha, size)
        self.assertEqual(result.returncode, 0, result.stderr)
        args = (self.root / 'curl-args').read_text().splitlines()
        # No progress meter in SSM's 24,000 characters, but the error itself; a stream slower than 1 KiB/s for two
        # minutes fails instead of waiting for the SSM timeout.
        for flag in ('--fail', '--silent', '--show-error', '--location'):
            self.assertIn(flag, args)
        self.assertEqual(args[args.index('--speed-limit') + 1], '1024')
        self.assertEqual(args[args.index('--speed-time') + 1], '120')
        self.assertEqual(args[args.index('--proto') + 1], '=https')
        self.assertEqual(args[-1], 'https://example.invalid/runtime.tar.gz')

    def test_a_bad_argument_is_named(self):
        sha, size = self.archive('new')
        self.install_old()
        for arguments, named in ((('not-a-sha', size), 'archive SHA-256'), ((sha, '12 GiB'), 'tree bytes'), ((sha, ''), 'tree bytes')):
            with self.subTest(named=named):
                result = self.run_script(*arguments, mode='forbidden')
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(named, result.stderr)
                self.assertEqual((self.tree / 'old').read_text(), 'old')

    def test_a_staging_directory_that_cannot_be_made_ends_the_script(self):
        sha, size = self.archive('new')
        mkdir = self.bin / 'mkdir'
        # Only the staging directory fails; mktemp and the rest use the real commands.
        mkdir.write_text('#!/bin/sh\ncase "$*" in *judge-runtime.staging) echo "mkdir: cannot create" >&2; exit 1 ;; esac\n'
                         'exec /bin/mkdir "$@"\n')
        mkdir.chmod(0o755)
        result = self.run_script(sha, size, mode='forbidden')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('cannot create', result.stderr)
        self.assertFalse(self.tree.exists())
        self.assertFalse(self.record.exists())


if __name__ == '__main__':
    unittest.main()
