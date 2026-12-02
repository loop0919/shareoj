"""Replace a judge host's root volume with one made from the current Ubuntu AMI, smaller or of the same size, for rollout.py rolling."""
import base64
import difflib
import json
import re
import shlex
import uuid

from verify import aws

# The AMI Terraform launches the pool hosts from (infra/judge/ec2.tf).
UBUNTU_AMI_PARAMETER = '/aws/service/canonical/ubuntu/server/24.04/stable/current/amd64/hvm/ebs-gp3/ami-id'
TAG_KEYS = ('JudgeReimageRun', 'JudgeReimageHost', 'JudgeReimageRole')
AGENT_KEY = re.compile(r'agents/([0-9a-f]{64})/amazon-cloudwatch-agent\.deb')
# The worker start rewrites the lane and the digest in worker.env.
VOLATILE_LINES = ('JUDGE_REQUEST_QUEUE_URL=', 'JUDGE_RUNTIME_DIGEST=')


def check_config(config):
    """Refuse a reimage setting rolling cannot use, before any host is touched."""
    settings = config.get('reimage')
    settings = settings if isinstance(settings, dict) else {}
    size = settings.get('volume_size')
    if type(size) is not int or not 30 <= size <= 200:
        raise ValueError('reimage.volume_size must be an integer from 30 to 200 (GiB)')
    agent = settings.get('cloudwatch_agent')
    agent = agent if isinstance(agent, dict) else {}
    match = AGENT_KEY.fullmatch(agent['key']) if isinstance(agent.get('key'), str) else None
    if not match:
        raise ValueError('reimage.cloudwatch_agent.key must be agents/<SHA-256>/amazon-cloudwatch-agent.deb')
    if agent.get('sha256') != match[1]:
        raise ValueError('reimage.cloudwatch_agent.sha256 differs from the SHA-256 in its key')
    # Left out, a host already at volume_size keeps its disk. True swaps it too, so that every host starts from the same
    # image: hosts that join the pool have a new disk, and the others must end with the same package list.
    if 'refresh' in settings and type(settings['refresh']) is not bool:
        raise ValueError('reimage.refresh must be true or false')
    # Reimaged hosts are EC2 pool hosts and come back without a runtime tree.
    missing = [name for name in ('pool', 'release', 'runtime_archive') if not config.get(name)]
    if missing:
        raise ValueError('reimage needs ' + ', '.join(missing))


def start_run(config, state, persist):
    """Fix the run ID, the AMI and its root snapshot once, so every host of the run gets the same disk."""
    if 'reimage' in state:
        return
    region = config['region']
    ami = aws(region, 'ssm', 'get-parameter', '--name', UBUNTU_AMI_PARAMETER)['Parameter']['Value']
    image, = aws(region, 'ec2', 'describe-images', '--image-ids', ami)['Images']
    snapshot, = [m['Ebs']['SnapshotId'] for m in image['BlockDeviceMappings'] if m['DeviceName'] == image['RootDeviceName']]
    state['reimage'] = dict(run=uuid.uuid4().hex, ami=ami, snapshot=snapshot, hosts={})
    persist()


def run_tags(run, node, role):
    return dict(zip(TAG_KEYS, (run['run'], node, role)))


def tag_map(resource):
    # EC2 leaves Tags out of an untagged resource.
    return {tag['Key']: tag['Value'] for tag in resource.get('Tags', [])}


def describe_instance(region, node):
    return aws(region, 'ec2', 'describe-instances', '--instance-ids', node)['Reservations'][0]['Instances'][0]


def mapped(instance, device):
    """The EBS attachment at a device of a described instance, or None."""
    return next((m['Ebs'] for m in instance.get('BlockDeviceMappings', []) if m['DeviceName'] == device), None)


def describe_volume(region, volume_id):
    """The volume, or None when EC2 does not list it: deleted, or created a moment ago."""
    # A filter answers an empty list where --volume-ids fails on an ID EC2 does not know.
    volumes = aws(region, 'ec2', 'describe-volumes', '--filters', 'Name=volume-id,Values=' + volume_id)['Volumes']
    return volumes[0] if volumes else None


def wait_available(region, volume_id):
    aws(region, 'ec2', 'wait', 'volume-available', '--filters', 'Name=volume-id,Values=' + volume_id)


def wait_attached(region, volume_id):
    # A volume reads in-use while it is still attaching; a start needs the attachment done.
    aws(region, 'ec2', 'wait', 'volume-in-use', '--filters', 'Name=volume-id,Values=' + volume_id,
        'Name=attachment.status,Values=attached')


def find_new(region, run, node):
    """The usable new volume this run made for the host, found by its tags when its ID was never saved.

    A volume EC2 failed to make (error) is deleted and one on its way out (deleting) is passed over, so that neither
    is ever attached; the caller then makes another.
    """
    filters = ['Name=tag:' + key + ',Values=' + value for key, value in run_tags(run, node, 'new').items()]
    found = aws(region, 'ec2', 'describe-volumes', '--filters', *filters)['Volumes']
    for volume in found:
        if volume['State'] == 'error':
            aws(region, 'ec2', 'delete-volume', '--volume-id', volume['VolumeId'])
    usable = [volume for volume in found if volume['State'] not in ('error', 'deleting')]
    if len(usable) > 1:
        raise ValueError(node + ' has several new volumes of this run')
    return usable[0]['VolumeId'] if usable else None


def create_volume(region, size, run, node, old):
    # Terraform compares the root volume's tags; EC2 refuses aws: keys from callers.
    tags = {key: value for key, value in tag_map(old).items() if not key.startswith('aws:')}
    tags.update(run_tags(run, node, 'new'))
    return aws(region, 'ec2', 'create-volume', '--snapshot-id', run['snapshot'], '--availability-zone', old['AvailabilityZone'],
               '--volume-type', 'gp3', '--size', str(size), '--encrypted', '--kms-key-id', old['KmsKeyId'],
               '--tag-specifications', json.dumps([dict(ResourceType='volume', Tags=[dict(Key=k, Value=v) for k, v in tags.items()])]))['VolumeId']


def check_root(node, root, host, new):
    # Never detach a volume this run did not put there or take off.
    if root and root['VolumeId'] not in (host['old'], new):
        raise ValueError(node + ' has a root volume this run did not record')


def ready_new(region, size, run, node, host, old, persist):
    """Leave host['new'] naming an available volume of this run, made anew when the recorded one cannot be used.

    Called while the host still has its original root: whatever fails here, the host was not stopped for it.
    """
    volume = host['new'] and describe_volume(region, host['new'])
    if volume and volume['State'] in ('error', 'deleting'):
        # Forgotten first, then deleted by its tags in find_new, so a crash in between does not keep its ID.
        host['new'] = None
        persist()
    if not host['new']:
        # A crash between create-volume and this save leaves a volume only its tags lead back to.
        host['new'] = find_new(region, run, node) or create_volume(region, size, run, node, old)
        persist()
        volume = describe_volume(region, host['new'])
    # Not listed yet means created a moment ago.
    if not volume or volume['State'] == 'creating':
        wait_available(region, host['new'])
    elif volume['State'] != 'available':
        raise ValueError('the new root volume ' + host['new'] + ' of ' + node + ' is ' + volume['State'] +
                         '; the host was not stopped')


def untag_volume(region, volume_id):
    if set(TAG_KEYS) & set(tag_map(describe_volume(region, volume_id))):
        aws(region, 'ec2', 'delete-tags', '--resources', volume_id, '--tags', *('Key=' + key for key in TAG_KEYS))


def stop(region, node, instance):
    name = instance['State']['Name']
    if name in ('pending', 'running'):
        aws(region, 'ec2', 'stop-instances', '--instance-ids', node)
    if name != 'stopped':
        aws(region, 'ec2', 'wait', 'instance-stopped', '--instance-ids', node)


def start(region, node):
    name = describe_instance(region, node)['State']['Name']
    if name == 'stopping':
        aws(region, 'ec2', 'wait', 'instance-stopped', '--instance-ids', node)
    if name in ('stopping', 'stopped'):
        aws(region, 'ec2', 'start-instances', '--instance-ids', node)
    aws(region, 'ec2', 'wait', 'instance-running', '--instance-ids', node)


def attach_root(region, node, device, wanted, root):
    """Leave `wanted` attached at the root device with DeleteOnTermination; `root` is what the stopped host has there."""
    # A crash can leave an attachment in flight; let it settle before changing it.
    if root and root['Status'] == 'attaching':
        wait_attached(region, root['VolumeId'])
    elif root and root['Status'] != 'attached':
        wait_available(region, root['VolumeId'])
        root = None
    if root and root['VolumeId'] != wanted:
        aws(region, 'ec2', 'detach-volume', '--volume-id', root['VolumeId'])
        wait_available(region, root['VolumeId'])
        root = None
    if not root:
        aws(region, 'ec2', 'attach-volume', '--volume-id', wanted, '--instance-id', node, '--device', device)
        wait_attached(region, wanted)
    # attach-volume leaves it off; a terminated or replaced host would leave its disk behind.
    if not (root and root['DeleteOnTermination']):
        aws(region, 'ec2', 'modify-instance-attribute', '--instance-id', node, '--block-device-mappings',
            json.dumps([dict(DeviceName=device, Ebs=dict(DeleteOnTermination=True))]))


def swap_in(config, state, node, persist, untag=False):
    """Move a host whose worker is stopped onto a new root volume from the run's snapshot. Safe to repeat."""
    region, size = config['region'], config['reimage']['volume_size']
    run = state['reimage']
    host = run['hosts'].get(node)
    # A started host may already be judging for the new environment.
    if host and host['started']:
        return
    if not host:
        instance = describe_instance(region, node)
        device = instance['RootDeviceName']
        root = mapped(instance, device)
        current = describe_volume(region, root['VolumeId'])['Size']
        if current == size and not config['reimage'].get('refresh'):
            return
        if current < size:
            raise ValueError('the root volume of ' + node + ' is smaller than reimage.volume_size')
        host = run['hosts'][node] = dict(old=root['VolumeId'], new=None, device=device, swapped=False, started=False)
        persist()
    if not host['swapped']:
        instance = describe_instance(region, node)
        root = mapped(instance, host['device'])
        # Before anything changes, on every pass.
        check_root(node, root, host, host['new'])
        old = describe_volume(region, host['old'])
        # The new volume is ready before the host loses its tag or stops: a host is never taken down for a volume EC2
        # could not make. Only a pass resumed after the attach finds the new volume on the host already.
        if not (root and root['VolumeId'] == host['new']):
            ready_new(region, size, run, node, host, old, persist)
        tags = run_tags(run, node, 'old')
        if any(tag_map(old).get(key) != value for key, value in tags.items()):
            aws(region, 'ec2', 'create-tags', '--resources', host['old'], '--tags',
                *('Key=' + key + ',Value=' + value for key, value in tags.items()))
        # Described again: the volume can take minutes, and the stop goes by the state of the host now.
        instance = describe_instance(region, node)
        # The bridge starts a stopped burst whose tag is the published digest; it must not start this one mid-swap.
        if untag and 'JudgeInstalledDigest' in tag_map(instance):
            aws(region, 'ec2', 'delete-tags', '--resources', node, '--tags', 'Key=JudgeInstalledDigest')
        stop(region, node, instance)
        root = mapped(instance, host['device'])
        check_root(node, root, host, host['new'])
        attach_root(region, node, host['device'], host['new'], root)
        # Leave the root volume's tags as Terraform planned them.
        untag_volume(region, host['new'])
        host['swapped'] = True
        persist()
    start(region, node)
    host['started'] = True
    persist()


def discard_new(config, state, node, persist):
    """Take the new root volume off a host whose swap failed and delete it, so that the next swap_in starts over.

    The host is left stopped, without the new volume, and its record as before the swap. The original volume is
    never touched: it stays where the swap left it. A host without a record is left alone. Safe to repeat.
    """
    region, run = config['region'], state['reimage']
    host = run['hosts'].get(node)
    if not host:
        return
    new = host['new'] or find_new(region, run, node)
    if new == host['old']:
        raise ValueError('the record of ' + node + ' names its original volume as the new one; nothing was changed')
    instance = describe_instance(region, node)
    root = mapped(instance, host['device'])
    check_root(node, root, host, new)
    stop(region, node, instance)
    if root and root['VolumeId'] == new:
        # A crash can leave the attachment in flight either way; let it settle.
        if root['Status'] == 'attaching':
            wait_attached(region, new)
        if root['Status'] in ('attaching', 'attached'):
            aws(region, 'ec2', 'detach-volume', '--volume-id', new)
        wait_available(region, new)
    volume = new and describe_volume(region, new)
    if volume and volume['State'] == 'creating':
        wait_available(region, new)
        volume = describe_volume(region, new)
    if volume and volume['State'] in ('available', 'error'):
        aws(region, 'ec2', 'delete-volume', '--volume-id', new)
    elif volume and volume['State'] != 'deleting':
        raise ValueError('the new root volume ' + new + ' of ' + node + ' is ' + volume['State'] + '; it was not deleted')
    # The record goes last: until then a repeated call finds the volume and finishes.
    host.update(new=None, swapped=False, started=False)
    persist()


def swap_back(config, state, node, persist):
    """Put a host back on its original root volume and delete the new one. A host without a record is left alone."""
    region, run = config['region'], state['reimage']
    host = run['hosts'].get(node)
    if not host:
        return
    new = host['new'] or find_new(region, run, node)
    instance = describe_instance(region, node)
    root = mapped(instance, host['device'])
    check_root(node, root, host, new)
    # A host still on its original volume is not stopped: swap_in ended before its stop, or this call resumes after the start.
    if not root or root['VolumeId'] != host['old']:
        stop(region, node, instance)
    attach_root(region, node, host['device'], host['old'], root)
    volume = new and describe_volume(region, new)
    if volume and volume['State'] != 'deleting':
        if volume['State'] == 'creating':
            wait_available(region, new)
        aws(region, 'ec2', 'delete-volume', '--volume-id', new)
    untag_volume(region, host['old'])
    start(region, node)
    # The record goes last: until then a resumed call finds the host and finishes it.
    del run['hosts'][node]
    persist()


def keep_reason(run, volume):
    """Why a swapped host's original volume must stay, or None when it may be deleted."""
    if not volume:
        return 'volume not found'
    if volume['State'] != 'available':
        return 'volume is ' + volume['State']
    tags = tag_map(volume)
    if tags.get('JudgeReimageRun') != run['run']:
        return 'JudgeReimageRun is not this run'
    if tags.get('JudgeReimageRole') != 'old':
        return 'JudgeReimageRole is not old'
    return None


def delete_old_volumes(config, state, persist):
    """Delete the original volumes of swapped hosts that nothing uses and that carry this run's old tags; returns their IDs."""
    region, run = config['region'], state['reimage']
    deleted, kept = run.setdefault('deleted', []), run.setdefault('kept', {})
    # Volumes whose delete was sent; saved first, so a run that dies before saving the result knows it was its own.
    pending = run.setdefault('deleting', [])
    removed = []
    for host in run['hosts'].values():
        old = host['old']
        if old in deleted:
            continue
        # Until the swap is done the original may be the only disk the host can boot.
        volume = describe_volume(region, old) if host['swapped'] else None
        if not (old in pending and (not volume or volume['State'] == 'deleting')):
            reason = keep_reason(run, volume) if host['swapped'] else 'host not swapped'
            if reason:
                kept[old] = reason
                persist()
                continue
            if old not in pending:
                pending.append(old)
                persist()
            aws(region, 'ec2', 'delete-volume', '--volume-id', old)
        deleted.append(old)
        removed.append(old)
        kept.pop(old, None)
        pending.remove(old)
        persist()
    return removed


def render_user_data(template, region, worker_environment):
    """The user-data Terraform renders from user-data-ec2.sh.tftpl, which uses no other interpolation."""
    # The environment goes in last, so its text is never interpolated.
    return template.replace('${region}', region).replace('${worker_environment}', worker_environment)


def user_data_differences(stored, rendered):
    """Lines that differ, as '- stored' and '+ rendered', leaving out the lane and the digest."""
    lines = [[line for line in text.splitlines() if not line.startswith(VOLATILE_LINES)] for text in (stored, rendered)]
    return [line for line in difflib.ndiff(*lines) if line.startswith(('- ', '+ '))]


def bootstrap_check_command(volume_size):
    """Fail unless the re-imaged host finished cloud-init and shows what user-data sets up."""
    # The 1024 MiB is /boot and /boot/efi; the 5% absorbs the file system's own metadata.
    minimum = int((volume_size * 1024 - 1024) * 0.95)
    # Run by sh (dash) without pipefail: each check fails closed, so a command that fails or prints nothing cannot pass it.
    # worker.env comes last so that the other checks can be driven by stubs without root.
    return '''set -eu
# cloud-init exits non-zero for errors it recovered from too, so judge by the reported status.
status=$(cloud-init status --wait --long 2>&1) || true
printf '%s\\n' "$status" | grep -qx 'status: done' || { printf '%s\\n' "$status" >&2; echo 'cloud-init did not finish with status: done' >&2; exit 1; }
size=$(df -BM --output=size /) || { echo 'root file system: df failed' >&2; exit 1; }
size=$(printf '%s\\n' "$size" | tail -n 1 | tr -dc 0-9)
[ -n "$size" ] && [ "$size" -ge ''' + str(minimum) + ''' ] || { echo "root file system is '$size' MiB, not at least ''' + str(minimum) + '''" >&2; exit 1; }
swaps=$(swapon --noheadings) || { echo 'swap: swapon failed' >&2; exit 1; }
[ -z "$swaps" ] || { echo 'swap is on' >&2; exit 1; }
systemctl is-active --quiet nftables || { echo 'nftables is not active' >&2; exit 1; }
test -s /opt/judge/worker.env || { echo '/opt/judge/worker.env is missing or empty' >&2; exit 1; }
echo "cloud-init done, root $size MiB"
'''


def observability_command(deb_url, sha256, agent_config, installer):
    """Install the CloudWatch agent with the repository's installer, carrying its files as base64."""
    if not re.fullmatch('[a-f0-9]{64}', sha256):
        raise ValueError('invalid agent package digest')

    def encode(text):
        return base64.b64encode(text.encode()).decode()
    return '''set -eu
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
printf %s ''' + encode(installer) + ''' | base64 -d > install-observability.sh
printf %s ''' + encode(agent_config) + ''' | base64 -d > agent.json
# Quiet, so that the progress meter cannot push the real error out of the 24,000 characters SSM keeps.
curl --fail --silent --show-error --location --proto '=https' --output agent.deb ''' + shlex.quote(deb_url) + '''
bash install-observability.sh "$dir/agent.deb" ''' + sha256 + ''' "$dir/agent.json" ec2
systemctl is-active --quiet amazon-cloudwatch-agent || { echo 'amazon-cloudwatch-agent is not active' >&2; exit 1; }
echo 'amazon-cloudwatch-agent is active'
'''
