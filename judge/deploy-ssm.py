#!/usr/bin/env python3
"""Upload a pinned worker release and install it via SSM Run Command."""
import argparse
import hashlib
from pathlib import Path
import shlex
import subprocess
import uuid
from verify import NODE_ID, collect, new_run, runtime_reference, submit


def object_exists(bucket, region, key):
    return subprocess.run(['aws', 's3api', 'head-object', '--bucket', bucket, '--key', key, '--region', region],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0


def presign(uri, region):
    return subprocess.check_output(['aws', 's3', 'presign', uri, '--region', region,
        '--endpoint-url', 'https://s3.dualstack.' + region + '.amazonaws.com', '--expires-in', '3600'], text=True).strip()


def check_runtime(bucket, region, sha, archive):
    """Return whether runtimes/<sha>/runtime.tar.gz must be uploaded; refuse when it is missing and the file is not that archive."""
    # The key is the content hash and hosts verify it after download, so an existing object is reused.
    if object_exists(bucket, region, 'runtimes/' + sha + '/runtime.tar.gz'):
        return False
    if archive is None:
        raise ValueError('the runtime archive is not in S3; pass --runtime-archive')
    with archive.open('rb') as file:
        if hashlib.file_digest(file, 'sha256').hexdigest() != sha:
            raise ValueError('--runtime-archive SHA-256 differs from the one the release points at')
    return True


def upload_runtime(bucket, region, sha, archive):
    subprocess.run(['aws', 's3', 'cp', str(archive), 's3://' + bucket + '/runtimes/' + sha + '/runtime.tar.gz', '--region', region, '--only-show-errors'], check=True)


def install_command(release_url, release_sha, runtime_url):
    return '\n'.join([
        'set -eu', 'umask 077', 'systemctl stop judge-worker.service || true',
        # Free the kept rollback tree first so the runtime streamed by install.sh has room.
        'rm -rf /opt/judge-runtimes.previous-*',
        'install -d -m 700 /opt/judge-release',
        # Quiet, so that the progress meter cannot push the real error out of the 24,000 characters SSM keeps.
        'curl --fail --silent --show-error --location --proto "=https" ' + shlex.quote(release_url) + ' -o /opt/judge-release/worker.tar.gz',
        "printf '%s\\n' '" + release_sha + "  /opt/judge-release/worker.tar.gz' | sha256sum -c -",
        'tar -xzf /opt/judge-release/worker.tar.gz -C /opt/judge-release',
        # The verified release remains in S3; free its duplicate before the runtime is installed.
        'rm /opt/judge-release/worker.tar.gz',
        'JUDGE_RUNTIME_URL=' + shlex.quote(runtime_url) + ' bash /opt/judge-release/install.sh',
    ])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--instance', required=True)
    parser.add_argument('--bucket', required=True)
    parser.add_argument('--region', default='ap-northeast-1')
    parser.add_argument('--release', type=Path, default=Path('judge/.build/worker.tar.gz'))
    parser.add_argument('--runtime-archive', type=Path, help='Runtime archive to upload when S3 does not hold it yet')
    parser.add_argument('--expected-sha256', help='Refuse a release changed since the rollout was started')
    parser.add_argument('--run-dir', type=Path, help='Save durable SSM command IDs for later collection')
    parser.add_argument('--no-wait', action='store_true', help='Return after submission; requires --run-dir')
    args = parser.parse_args()
    if not NODE_ID.fullmatch(args.instance):
        parser.error('expected an SSM managed-node ID')
    if args.no_wait and not args.run_dir:
        parser.error('--no-wait requires --run-dir')
    with args.release.open('rb') as file:
        digest = hashlib.file_digest(file, 'sha256').hexdigest()
    if args.expected_sha256 is not None and digest != args.expected_sha256:
        parser.error('release SHA-256 differs from the rollout receipt')
    # Refuse before the receipt exists: a run directory left behind could not be resumed, because rollout.py skips existing ones.
    runtime_sha = runtime_reference(args.release)
    upload = check_runtime(args.bucket, args.region, runtime_sha, args.runtime_archive)
    # Create the receipt before uploading or changing a host; never overwrite an earlier run.
    directory = args.run_dir or Path('judge/.build/install-' + uuid.uuid4().hex)
    receipt = new_run(directory, args.region, [args.instance], 'install')
    uri = 's3://' + args.bucket + '/releases/' + digest + '/worker.tar.gz'
    if not object_exists(args.bucket, args.region, 'releases/' + digest + '/worker.tar.gz'):
        subprocess.run(['aws', 's3', 'cp', str(args.release), uri, '--region', args.region, '--only-show-errors'], check=True)
    if upload:
        upload_runtime(args.bucket, args.region, runtime_sha, args.runtime_archive)
    runtime_url = presign('s3://' + args.bucket + '/runtimes/' + runtime_sha + '/runtime.tar.gz', args.region)
    command = install_command(presign(uri, args.region), digest, runtime_url)
    receipt['releaseSHA256'] = digest
    submit(directory, receipt, args.instance, command)
    print('Receipt:', directory / 'receipt.json', flush=True)
    if not args.no_wait:
        raise SystemExit(collect(directory, receipt, wait=True))


if __name__ == '__main__':
    main()
