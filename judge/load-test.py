#!/usr/bin/env python3
"""Load the production API and judge like a contest of N people, and report whether it held.

Throwaway accounts (suppressed-email Cognito users) submit to their own private problems, run code and read the pages an
open contest tab polls. Requests go straight to the API with each account's token. Nothing public is created.
See docs/judge/deployment-checks.md (負荷試験) for the procedure and what the report means.
"""
import argparse
import http.client
import importlib.util
import json
import math
import random
import signal
import ssl
import statistics
import sys
import threading
import time
import urllib.parse
import uuid
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path

from verify import aws, save

ROOT = Path(__file__).resolve().parent


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace('-', '_'), ROOT / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# Share of each kind among the judgements sent. On 2026-11-23, 368 of the 842 judgements of the contest hours were
# contest submissions; the logs do not tell the rest apart, so the split of the rest is an estimate.
KINDS = (('submission', 0.45), ('sample', 0.30), ('code-run', 0.25))
# The API's limits per account and 60 seconds (api/internal/submissions/rate_limit.go), and the window used here.
LIMITS = {'submission': 2, 'sample': 3, 'code-run': 3}
LIMIT_WINDOW = 62
LANGUAGES = (('cpp23-gcc', 0.65), ('pypy311', 0.25), ('python314', 0.10))
# Requests one open tab sends per minute: 2026-11-23 had 53 people and at most 1,522 API calls a minute (about 29 each)
# in the first minutes, 505 a minute (about 10 each) on average.
READS_BUSY, READS_CALM, BUSY_SECONDS = 29, 10, 300
# One read in five is a page being opened: this many requests at once.
PAGE_SHARE, PAGE_REQUESTS = 0.2, 6
NOT_STARTED = ('QUEUED', 'PENDING')
MODULUS = 1_000_000_007
# How many times each language repeats the sum of a case, so that a case costs about the same CPU in each: C++ runs the
# loop some hundred times faster than CPython. --work scales all three.
REPEATS = {'cpp23-gcc': 150, 'pypy311': 15, 'python314': 2}


def sources(work=1.0):
    """The solutions, by runtime. Every repetition starts from a value the compiler cannot know, so none is folded away."""
    repeat = {name: max(1, round(count * work)) for name, count in REPEATS.items()}
    script = 'n = int(input())\ns = 0\nfor _ in range(%d):\n    s = 0\n    for i in range(1, n + 1):\n        s = (s + i * i) %% 1000000007\nprint(s)\n'
    return {
        'cpp23-gcc': '#include <bits/stdc++.h>\nusing namespace std;\nvolatile long long zero = 0;\nint main() {\n  long long n, s = 0;\n  cin >> n;\n'
                     '  for (int repeat = 0; repeat < %d; repeat++) {\n    s = zero;\n'
                     '    for (long long i = 1; i <= n; i++) s = (s + i * i) %% 1000000007;\n  }\n  cout << s << "\\n";\n}\n' % repeat['cpp23-gcc'],
        'pypy311': script % repeat['pypy311'], 'python314': script % repeat['python314']}


# The pass conditions of the design (docs/superpowers/specs/2026-12-03-contest-scale-150-design.md).
MAX_WAIT_SECONDS = 60
CODE_RUN_P90_SECONDS = 60
ABORT_WAIT_SECONDS = 120
ABORT_ERROR_SECONDS = 10
DB_CPU_LIMIT, DB_CPU_ABORT = 70, 80
DB_CONNECTION_LIMIT = 150
BYTE_BALANCE_LIMIT, BYTE_BALANCE_ABORT = 90, 80
# A stage must send at least this share of what it planned.
APPLIED_SHARE = 0.95
# The mean judging time measured from the logs must be at least this share of the profile's.
JUDGE_TIME_SHARE = 0.9
# How often a waiting judgement is read. The site's own pages read theirs every few seconds; faster would add load
# no contest has.
POLL_SECONDS, POLL_SECONDS_STOPPED = 2.5, 10


def cases(count):
    """Test cases of the private problem: the sum of squares up to n, modulo a prime. The first two are samples."""
    result = []
    for index in range(count):
        n = 100_000 + 20_000 * index
        answer = n * (n + 1) * (2 * n + 1) // 6 % MODULUS
        result.append(dict(name='case' + str(index + 1), input=str(n), output=str(answer), isSample=index < 2))
    return result


def pick(table, rng):
    value, total = rng.random(), 0.0
    for name, share in table:
        total += share
        if value < total:
            return name
    return table[-1][0]


# The mean judging time of this tool's mix of judgements is about JUDGE_BASE_SECONDS + JUDGE_WORK_SECONDS x work on a
# t3.small (2026-12-03: 2.9 s with next to no work in the cases, 6.3 s at work 1 over 854 judgements).
JUDGE_BASE_SECONDS, JUDGE_WORK_SECONDS = 2.9, 3.4


def work_for(seconds):
    """How much work the cases need for a mean judging time of `seconds`. A contest's first problems are light, its
    later ones heavy, so the profile gives the time minute by minute."""
    return min(3.0, max(0.02, (seconds - JUDGE_BASE_SECONDS) / JUDGE_WORK_SECONDS))


def schedule(profile, people, rng, minutes=None, work=1.0):
    """When to send each judgement: the recorded counts per step, scaled to `people`, at random moments in each step.

    Returns (seconds from the start, kind, language, work) in time order; the work follows the judging time recorded
    for the minute, times `work`.
    """
    step, factor = profile['stepSeconds'], people / profile['people']
    counts = profile['sent'] if minutes is None else profile['sent'][:math.ceil(minutes * 60 / step)]
    jobs = []
    for index, count in enumerate(counts):
        scaled = count * factor
        whole = int(scaled) + (1 if rng.random() < scaled - int(scaled) else 0)
        seconds = profile['judgeSeconds'][index * step // 60]
        for _ in range(whole):
            jobs.append((index * step + rng.random() * step, pick(KINDS, rng), pick(LANGUAGES, rng), round(work_for(seconds) * work, 2)))
    return sorted(jobs)


def recorded_mean(profile, minutes=None):
    """The mean judging time the profile recorded, weighted by its judgements."""
    step = profile['stepSeconds']
    counts = profile['sent'] if minutes is None else profile['sent'][:math.ceil(minutes * 60 / step)]
    total = sum(counts)
    return sum(count * profile['judgeSeconds'][index * step // 60] for index, count in enumerate(counts)) / total if total else None


class Accounts:
    """Hands out an account that may send a judgement of a kind now without meeting the API's rate limit."""

    def __init__(self, count, clock=time.monotonic):
        self.sent = [{kind: [] for kind in LIMITS} for _ in range(count)]
        self.running = [False] * count  # a code run in flight: the API shows an account only its newest one
        self.next, self.clock, self.lock = 0, clock, threading.Lock()

    def take(self, kind):
        """Return an account index, or None when every account is at its limit."""
        with self.lock:
            now = self.clock()
            for offset in range(len(self.sent)):
                index = (self.next + offset) % len(self.sent)
                recent = self.sent[index][kind] = [t for t in self.sent[index][kind] if now - t < LIMIT_WINDOW]
                if len(recent) < LIMITS[kind] and not (kind == 'code-run' and self.running[index]):
                    recent.append(now)
                    self.running[index] = self.running[index] or kind == 'code-run'
                    self.next = index + 1
                    return index
            return None

    def release(self, index):
        with self.lock:
            self.running[index] = False


def read_events(people, seconds, rng):
    """When tabs read: (seconds from the start, number of requests sent at once), in time order."""
    events, per_event = [], (1 - PAGE_SHARE) + PAGE_SHARE * PAGE_REQUESTS
    for start, end, rate in ((0, min(seconds, BUSY_SECONDS), READS_BUSY), (BUSY_SECONDS, seconds, READS_CALM)):
        if end <= start:
            continue
        # A Poisson stream of the whole crowd: independent tabs add up to one.
        t, mean = start, 60 / (people * rate / per_event)
        while True:
            t += rng.expovariate(1 / mean)
            if t >= end:
                break
            events.append((t, PAGE_REQUESTS if rng.random() < PAGE_SHARE else 1))
    return events


def percentile(values, share):
    ordered = sorted(values)
    return ordered[min(len(ordered) - 1, int(len(ordered) * share))] if ordered else None


def verdict(report):
    """The reasons a stage failed; empty when it passed (pure)."""
    reasons, judge, api, db = [], report['judge'], report['api'], report['database']
    def over(value, limit, text):
        if value is None:
            reasons.append(text + ': not measured')
        elif value > limit:
            reasons.append(text + ': ' + str(value) + ' > ' + str(limit))
    def nonzero(value, text):
        if value is None:
            reasons.append(text + ': not measured')
        elif value:
            reasons.append(text + ': ' + str(value))
    if report.get('aborted'):
        reasons.append('aborted: ' + report['aborted'])
    over(judge.get('maxWaitSeconds'), MAX_WAIT_SECONDS, 'longest wait before judging')
    over(judge.get('codeRunP90Seconds'), CODE_RUN_P90_SECONDS, 'code runs, 90th percentile from accepted to result')
    nonzero(judge.get('unfinished'), 'judgements without a result')
    nonzero(judge.get('je'), 'JE')
    nonzero(judge.get('deadLetters'), 'messages in dead letter queues')
    nonzero(judge.get('skipped'), 'judgements not sent because every account was at its limit')
    nonzero(judge.get('rejected'), 'judgements the API did not accept')
    # Judging lighter than the recorded contest would pass a pool that is too small.
    measured, recorded = judge.get('logJudgeMeanSeconds'), judge.get('recordedJudgeMeanSeconds')
    if measured is None or recorded is None:
        reasons.append('mean judging time: not measured')
    elif measured < recorded * JUDGE_TIME_SHARE:
        reasons.append('mean judging time ' + str(measured) + ' s is under the recorded ' + str(recorded) + ' s')
    nonzero(report.get('errors'), 'errors inside the load tool')
    nonzero(api.get('unexpected'), 'answers that are neither a success nor an expected 404 (such as 401, 403, 400)')
    # A stage that sent less than it planned measured a smaller crowd.
    for done, planned, text in ((judge.get('accepted'), judge.get('planned'), 'judgements accepted'), (api.get('reads'), api.get('readsPlanned'), 'reads sent')):
        if not report.get('aborted') and (done is None or planned is None or done < planned * APPLIED_SHARE):
            reasons.append(text + ': ' + str(done) + ' of ' + str(planned) + ' planned')
    nonzero(api.get('lambdaThrottles'), 'API Lambda throttles')
    nonzero(api.get('gateway5xx'), 'HTTP API 5xx')
    nonzero(api.get('refused'), 'requests the API refused (429 or 5xx, not a rate limit of the account)')
    nonzero(api.get('bridgeErrors'), 'bridge errors and throttles')
    over(db.get('cpuMax'), DB_CPU_LIMIT - 0.001, 'database CPU %')
    over(db.get('connectionsMax'), DB_CONNECTION_LIMIT - 1, 'database connections')
    if db.get('byteBalanceMin') is None:
        reasons.append('EBSByteBalance%: not measured')
    elif db['byteBalanceMin'] < BYTE_BALANCE_LIMIT:
        reasons.append('EBSByteBalance% fell to ' + str(db['byteBalanceMin']))
    return reasons


class Client:
    """HTTPS with one kept connection per thread; counts what the API answered."""

    def __init__(self, base):
        url = urllib.parse.urlsplit(base)
        self.host, self.local, self.context = url.netloc, threading.local(), ssl.create_default_context()
        self.lock, self.codes, self.refused_at, self.latency, self.unexpected = threading.Lock(), {}, [], [], {}

    def call(self, method, path, data=None, token='', missing_ok=False):
        """Return (status, parsed body or None). Never raises: a failed connection counts as status 0.

        `missing_ok` marks a read whose 404 is an ordinary answer (no code run yet).
        """
        body = None if data is None else json.dumps(data).encode()
        headers = {'Content-Type': 'application/json', **({'Authorization': 'Bearer ' + token} if token else {})}
        started, status, payload = time.monotonic(), 0, None
        for attempt in range(2):
            connection = getattr(self.local, 'connection', None)
            if connection is None:
                connection = self.local.connection = http.client.HTTPSConnection(self.host, timeout=30, context=self.context)
            try:
                connection.request(method, path, body=body, headers=headers)
                response = connection.getresponse()
                raw, status = response.read(), response.status
                if raw and 'json' in (response.getheader('Content-Type') or ''):
                    try:
                        payload = json.loads(raw)
                    except ValueError:
                        payload = None
                break
            except (OSError, http.client.HTTPException):
                connection.close()
                self.local.connection = None
                # A kept connection the server closed fails at once; one more try on a new connection. Never for a
                # POST: the first one may have arrived, and a second would be a judgement nobody follows.
                if attempt or method != 'GET' or time.monotonic() - started > 1:
                    break
        code = (payload or {}).get('error') if isinstance(payload, dict) else None
        limited = status == 429 and code in ('submission_rate_limited', 'code_run_rate_limited')
        with self.lock:
            self.codes[status] = self.codes.get(status, 0) + 1
            self.latency.append(time.monotonic() - started)
            if status == 0 or status >= 500 or (status == 429 and not limited):
                self.refused_at.append(time.monotonic())
            elif not (200 <= status < 300 or limited or (status == 404 and missing_ok)):
                self.unexpected[status] = self.unexpected.get(status, 0) + 1
        return status, payload


def metric(region, namespace, name, dimension, statistic, start, end):
    points = aws(region, 'cloudwatch', 'get-metric-statistics', '--namespace', namespace, '--metric-name', name,
                 '--dimensions', 'Name=' + dimension[0] + ',Value=' + dimension[1], '--statistics', statistic, '--period', '60',
                 '--start-time', start.strftime('%Y-%m-%dT%H:%M:%SZ'), '--end-time', end.strftime('%Y-%m-%dT%H:%M:%SZ'))['Datapoints']
    return [point[statistic] for point in points]


def cloud_metrics(config, names, start, end):
    """What CloudWatch recorded between start and end (datetimes, UTC)."""
    region = config['region']
    def read(namespace, name, dimension, statistic, reduce):
        values = metric(region, namespace, name, dimension, statistic, start, end)
        return reduce(values) if values else None
    api, bridge, db = ('FunctionName', config['api']), ('FunctionName', config['bridge']), ('DBInstanceIdentifier', names['database'])
    gateway = ('ApiId', names['gateway'])
    bridge_errors = [read('AWS/Lambda', name, bridge, 'Sum', sum) for name in ('Errors', 'Throttles')]
    return dict(
        api=dict(lambdaThrottles=read('AWS/Lambda', 'Throttles', api, 'Sum', sum),
                 lambdaConcurrencyMax=read('AWS/Lambda', 'ConcurrentExecutions', api, 'Maximum', max),
                 lambdaInvocationsPerMinuteMax=read('AWS/Lambda', 'Invocations', api, 'Sum', max),
                 gateway5xx=read('AWS/ApiGateway', '5xx', gateway, 'Sum', sum),
                 gateway4xx=read('AWS/ApiGateway', '4xx', gateway, 'Sum', sum),
                 bridgeErrors=None if None in bridge_errors else sum(bridge_errors)),
        database=dict(cpuMax=read('AWS/RDS', 'CPUUtilization', db, 'Maximum', max),
                      connectionsMax=read('AWS/RDS', 'DatabaseConnections', db, 'Maximum', max),
                      byteBalanceMin=read('AWS/RDS', 'EBSByteBalance%', db, 'Minimum', min),
                      freeableMemoryMinMiB=read('AWS/RDS', 'FreeableMemory', db, 'Minimum', lambda v: round(min(v) / 2 ** 20))))


def worker_waits(config, names, start, end):
    """The wait from the bridge's send to the worker's receipt, per judgement, from the logs; and the JE count."""
    region = config['region']
    query = aws(region, 'logs', 'start-query', '--log-group-names', names['workerLog'], names['bridgeLog'],
                '--start-time', str(int(start.timestamp())), '--end-time', str(int(end.timestamp()) + 1), '--limit', '10000',
                '--query-string', 'fields @timestamp, event, attemptId, verdict, durationMs | filter event in ["request_sent","job_received","judge_finished"] | sort @timestamp asc')['queryId']
    for _ in range(120):
        result = aws(region, 'logs', 'get-query-results', '--query-id', query)
        if result['status'] in ('Complete', 'Failed', 'Cancelled', 'Timeout'):
            break
        time.sleep(3)
    if result['status'] != 'Complete':
        raise RuntimeError('log query ' + result['status'])
    sent, received, je, durations = {}, {}, 0, []
    for row in result['results']:
        fields = {field['field']: field['value'] for field in row}
        moment = datetime.strptime(fields['@timestamp'], '%Y-%m-%d %H:%M:%S.%f').timestamp()
        attempt = fields.get('attemptId')
        if fields['event'] == 'request_sent':
            sent.setdefault(attempt, moment)
        elif fields['event'] == 'job_received':
            received.setdefault(attempt, moment)
        else:
            je += fields.get('verdict') == 'JE'
            if fields.get('durationMs'):
                durations.append(float(fields['durationMs']) / 1000)
    waits = [received[attempt] - moment for attempt, moment in sent.items() if attempt in received]
    return dict(logged=len(sent), neverReceived=len([a for a in sent if a not in received]),
                logMaxWaitSeconds=round(max(waits), 1) if waits else None,
                logP99WaitSeconds=round(percentile(waits, 0.99), 1) if waits else None, logJe=je,
                # From receipt to the end of judging; compare with the contests the profile comes from.
                logJudgeMeanSeconds=round(statistics.mean(durations), 1) if durations else None,
                logJudgeP90Seconds=round(percentile(durations, 0.9), 1) if durations else None)


def resource_names(config):
    """Names the checks need, read from AWS so that none is written in the configuration."""
    region = config['region']
    gateways = aws(region, 'apigatewayv2', 'get-apis')['Items']
    gateway = [item['ApiId'] for item in gateways if item['Name'] == config['api']]
    variables = aws(region, 'lambda', 'get-function-configuration', '--function-name', config['api'])['Environment']['Variables']
    if len(gateway) != 1:
        raise ValueError('cannot find the HTTP API named ' + config['api'])
    project = config['api'].rsplit('-api', 1)[0]
    return dict(gateway=gateway[0], pool=variables['COGNITO_USER_POOL_ID'], database=variables['DATABASE_HOST'].split('.')[0],
                workerLog='/judge/' + project + '/worker', bridgeLog='/aws/lambda/' + config['bridge'])


def dead_letters(config):
    total = 0
    for url in config['queues'][2:]:
        attributes = aws(config['region'], 'sqs', 'get-queue-attributes', '--queue-url', url, '--attribute-names',
                         'ApproximateNumberOfMessages')['Attributes']
        total += int(attributes['ApproximateNumberOfMessages'])
    return total


class Stage:
    """One run of the load at a number of people."""

    def __init__(self, args, config, names, users, tokens, history, rng):
        self.args, self.config, self.names, self.users, self.tokens = args, config, names, users, tokens
        self.history, self.rng, self.client = history, rng, Client(config['api_url'])
        self.accounts, self.jobs, self.lock = Accounts(len(users)), [], threading.Lock()
        self.stop, self.abort_reason, self.reads, self.skipped, self.errors = threading.Event(), None, 0, 0, 0
        self.quit = threading.Event()
        self.last_submission, self.sources = {}, {}

    def abort(self, reason):
        if not self.stop.is_set():
            self.abort_reason = reason
            self.stop.set()
            print('stopping the load: ' + reason, flush=True)

    def guarded(self, action, *parameters):
        """Run one scheduled action. Nothing reads a pool task's exception, so a bug in the tool must be counted here."""
        if self.stop.is_set():
            return
        try:
            action(*parameters)
        except Exception as error:
            with self.lock:
                self.errors += 1
                if self.errors <= 3:
                    print('load tool error: ' + repr(error), flush=True)

    def source(self, language, work):
        with self.lock:
            if work not in self.sources:
                self.sources[work] = sources(work)
            return self.sources[work][language]

    def judge(self, kind, language, work=1.0):
        account = self.accounts.take(kind)
        if account is None:
            with self.lock:
                self.skipped += 1
            return
        token, entry = self.tokens[account], dict(kind=kind, language=language, sentAt=time.monotonic())
        with self.lock:
            self.jobs.append(entry)
        try:
            if kind == 'code-run':
                status, item = self.client.call('POST', '/my/code-runs', dict(runtime=language, source=self.source(language, work), stdin='500000\n'), token)
                path = '/my/code-runs/latest'
            else:
                status, item = self.client.call('POST', '/my/submissions', dict(
                    problemId=self.users[account]['problem'], runtime=language, source=self.source(language, work), easyTest=kind == 'sample'), token)
                path = None if not isinstance(item, dict) or 'id' not in item else '/my/submissions/' + item['id']
            if status not in (200, 201, 202) or not isinstance(item, dict) or 'id' not in item:
                entry.update(rejected=status, finished=True)
                return
            entry['id'] = item['id']
            if kind != 'code-run':
                self.last_submission[account] = item['id']
            deadline = time.monotonic() + 600
            while time.monotonic() < deadline and not self.quit.is_set():
                status, current = self.client.call('GET', path, token=token, missing_ok=kind == 'code-run')
                if status == 200 and isinstance(current, dict) and current.get('id') == item['id']:
                    now = time.monotonic()
                    if 'waitSeconds' not in entry and current['status'] not in NOT_STARTED:
                        # By polling: the true start lies up to POLL_SECONDS before this.
                        entry['waitSeconds'] = round(now - entry['sentAt'], 2)
                    if current['status'] == 'DONE':
                        entry.update(totalSeconds=round(now - entry['sentAt'], 2), finished=True,
                                     verdict=(current.get('result') or {}).get('verdict'))
                        return
                # After a stop the judgements already sent are still followed to their end, but gently.
                time.sleep(POLL_SECONDS_STOPPED if self.stop.is_set() else POLL_SECONDS)
        finally:
            if kind == 'code-run':
                self.accounts.release(account)

    def read(self, requests):
        account = self.rng.randrange(len(self.tokens))
        token, contest = self.tokens[account], self.args.contest
        own = self.last_submission.get(account)
        pages = ['/my/contests/' + contest + '/standings', '/my/contests/' + contest, '/my/submissions', '/runtimes',
                 '/contests/running', '/my/code-runs/latest'] + (['/my/submissions/' + own] if own else [])
        if requests == 1:
            # A tab polling: mostly its submissions and the standings.
            choice = self.rng.random()
            path = pages[2] if choice < 0.4 else pages[0] if choice < 0.65 else (pages[6] if own else pages[2]) if choice < 0.85 else pages[4]
            self.client.call('GET', path, token=token, missing_ok=path == pages[5])
        else:
            threads = [threading.Thread(target=self.client.call, args=('GET', path), kwargs=dict(token=token, missing_ok=path == pages[5]))
                       for path in pages[:requests]]
            for thread in threads:
                thread.start()
            for thread in threads:
                thread.join()
        with self.lock:
            self.reads += requests

    def watch(self, started_at):
        """Stop the load when the site suffers (the abort conditions of the design)."""
        region, db = self.config['region'], ('DBInstanceIdentifier', self.names['database'])
        checked = 0.0
        while not self.stop.wait(2):
            now = time.monotonic()
            with self.lock:
                # Not code runs: they wait their turn in the database by design and are judged by their total time.
                waiting = [now - job['sentAt'] for job in self.jobs
                           if not job.get('finished') and 'waitSeconds' not in job and 'id' in job and job['kind'] != 'code-run']
            if waiting and max(waiting) > ABORT_WAIT_SECONDS:
                return self.abort('a judgement waited over ' + str(ABORT_WAIT_SECONDS) + ' seconds to start')
            with self.client.lock:
                recent = sorted(t for t in self.client.refused_at if now - t < 60)
            # Refusals in every 2-second slice of the last 10 seconds: sustained, not one burst.
            if len({int((now - t) // 2) for t in recent if now - t < ABORT_ERROR_SECONDS}) >= ABORT_ERROR_SECONDS // 2:
                return self.abort('the API refused requests for ' + str(ABORT_ERROR_SECONDS) + ' seconds')
            if now - checked >= 30:
                checked = now
                try:
                    end = datetime.now(timezone.utc)
                    cpu = metric(region, 'AWS/RDS', 'CPUUtilization', db, 'Maximum', started_at, end)
                    balance = metric(region, 'AWS/RDS', 'EBSByteBalance%', db, 'Minimum', started_at, end)
                except Exception as error:  # a failed reading must not end the stage
                    print('metric check failed: ' + str(error), flush=True)
                    continue
                if cpu and max(cpu) > DB_CPU_ABORT:
                    return self.abort('database CPU over ' + str(DB_CPU_ABORT) + '%')
                if balance and min(balance) < BYTE_BALANCE_ABORT:
                    return self.abort('EBSByteBalance% under ' + str(BYTE_BALANCE_ABORT))

    def run(self, people, minutes):
        profile = json.loads(Path(self.args.profile).read_text())
        jobs = schedule(profile, people, self.rng, minutes, self.args.work)
        seconds = min(minutes * 60, len(profile['sent']) * profile['stepSeconds'])
        reads = read_events(people, seconds, self.rng)
        timeline = sorted([(t, 'judge', (kind, language, work)) for t, kind, language, work in jobs] + [(t, 'read', (n,)) for t, n in reads])
        print(f'{people} people for {seconds} s: {len(jobs)} judgements, {sum(n for _, n in reads)} reads', flush=True)
        self.dead_before = dead_letters(self.config)
        started_at, start = datetime.now(timezone.utc), time.monotonic()
        watcher = threading.Thread(target=self.watch, args=(started_at,), daemon=True)
        watcher.start()
        late = 0.0
        with ThreadPoolExecutor(max_workers=self.args.threads) as pool:
            try:
                for offset, action, parameters in timeline:
                    delay = start + offset - time.monotonic()
                    if delay > 0 and self.stop.wait(delay):
                        break
                    if self.stop.is_set():
                        break
                    late = max(late, -delay)
                    pool.submit(self.guarded, self.judge if action == 'judge' else self.read, *parameters)
            except KeyboardInterrupt:
                self.abort('interrupted')
            load_ended = time.monotonic()
            # Judgements already sent are left to finish.
            deadline = load_ended + 600
            try:
                while time.monotonic() < deadline:
                    with self.lock:
                        if all(job.get('finished') for job in self.jobs):
                            break
                    time.sleep(2)
            except KeyboardInterrupt:
                # Interrupted while waiting: stop following the judgements too, so that the pool's threads end.
                self.quit.set()
                self.stop.set()
                raise
        self.stop.set()
        ended_at = datetime.now(timezone.utc)
        with self.lock:
            jobs_done = [dict(job) for job in self.jobs]
        accepted = [job for job in jobs_done if 'id' in job]
        # Submissions and sample checks go out at once, so their wait is the wait for a free host. A code run waits its
        # turn in the database and shows no start before its result; it is judged by its total below.
        waits = [job['waitSeconds'] for job in accepted if 'waitSeconds' in job and job['kind'] != 'code-run']
        code_runs = [job['totalSeconds'] for job in accepted if job['kind'] == 'code-run' and 'totalSeconds' in job]
        with self.client.lock:
            codes, refused, latency = dict(self.client.codes), len(self.client.refused_at), list(self.client.latency)
            unexpected = sum(self.client.unexpected.values())
        report = dict(
            people=people, seconds=round(load_ended - start), startedAt=started_at.isoformat(), endedAt=ended_at.isoformat(),
            accounts=len(self.users), aborted=self.abort_reason, schedulerLateSeconds=round(late, 1), errors=self.errors,
            profile=Path(self.args.profile).name,
            judge=dict(planned=len(jobs), sent=len(jobs_done), accepted=len(accepted), skipped=self.skipped,
                       recordedJudgeMeanSeconds=round(recorded_mean(profile, minutes) * self.args.work, 1),
                       rejected=len([job for job in jobs_done if job.get('rejected') is not None]),
                       unfinished=len([job for job in accepted if not job.get('finished')]),
                       maxWaitSeconds=max(waits) if waits else None, p99WaitSeconds=percentile(waits, 0.99), p50WaitSeconds=percentile(waits, 0.5),
                       codeRunP90Seconds=percentile(code_runs, 0.9), codeRuns=len(code_runs),
                       totalMeanSeconds=round(statistics.mean(job['totalSeconds'] for job in accepted if 'totalSeconds' in job), 1) if any('totalSeconds' in job for job in accepted) else None,
                       je=len([job for job in accepted if job.get('verdict') == 'JE']),
                       verdicts={v: len([job for job in accepted if job.get('verdict') == v]) for v in sorted({str(job.get('verdict')) for job in accepted}) if v != 'None'}),
            api=dict(reads=self.reads, readsPlanned=sum(n for _, n in reads), unexpected=unexpected,
                     statuses={str(code): count for code, count in sorted(codes.items())}, refused=refused,
                     latencyP50Ms=round(percentile(latency, 0.5) * 1000) if latency else None,
                     latencyP99Ms=round(percentile(latency, 0.99) * 1000) if latency else None),
            database={})
        return report, started_at, ended_at

    def measure(self, report, started_at, ended_at):
        """Add what AWS recorded. CloudWatch lags, so this waits before it reads."""
        print('waiting for CloudWatch (3 minutes)', flush=True)
        time.sleep(180)
        # Whole minutes, so that the first and the last datapoint are included.
        start = started_at.replace(second=0, microsecond=0)
        end = datetime.now(timezone.utc)
        cloud = cloud_metrics(self.config, self.names, start, end)
        report['api'].update(cloud['api'])
        report['database'].update(cloud['database'])
        try:
            report['judge'].update(worker_waits(self.config, self.names, started_at, ended_at + timedelta(seconds=30)))
        except Exception as error:
            report['judge']['logError'] = str(error)
        # Messages that were there before the stage are someone else's.
        report['judge']['deadLetters'] = max(0, dead_letters(self.config) - self.dead_before)
        report['failed'] = verdict(report)
        report['status'] = 'failed' if report['failed'] else 'passed'
        return report


def login(smoke, args, pool, user, tries=5):
    """smoke-api.py's login, tried again: several accounts are made at once, and the API answers 502 or 429 when Cognito
    refuses one of the calls for a moment."""
    for attempt in range(tries):
        try:
            return smoke.login(args, pool, user)
        except smoke.urllib.error.HTTPError as error:
            if error.code not in (429, 502, 503) or attempt == tries - 1:
                raise
        time.sleep(2 * (attempt + 1))


def create_account(smoke, args, pool, record, lock, cleanup_path, test_cases):
    """Like smoke-api.py's create_test_user, safe to call from several threads; the record is saved before each step."""
    username = 'judge-load-' + uuid.uuid4().hex + '@example.invalid'
    user = dict(username=username, problem=None, handle=None)
    with lock:
        record.append(user)
        save(cleanup_path, dict(pool=pool, api=args.api_url, users=record))
    smoke.cognito(args.region, 'admin-create-user', dict(UserPoolId=pool, Username=username, MessageAction='SUPPRESS',
        UserAttributes=[dict(Name='email', Value=username), dict(Name='email_verified', Value='true')]))
    token = login(smoke, args, pool, user)
    handle = 'load_' + uuid.uuid4().hex[:10]
    with lock:
        user['handle'] = handle
        save(cleanup_path, dict(pool=pool, api=args.api_url, users=record))
    smoke.request(args.api_url, 'PUT', '/my/profile', dict(handle=handle, avatar='', version=0), token)
    problem = str(uuid.uuid4())
    with lock:
        user['problem'] = problem
        save(cleanup_path, dict(pool=pool, api=args.api_url, users=record))
    draft = dict(title='負荷試験', markdown='非公開の一時テスト', timeLimitMs='2000', memoryLimitMb='256', testCases=test_cases)
    smoke.request(args.api_url, 'PUT', '/my/problems/' + problem, dict(version=0, draft=draft), token)
    return user, token


def remove_account(smoke, args, pool, user):
    """Delete the problem, then the account through the API, which also empties its profile; Cognito directly if that fails."""
    token = login(smoke, args, pool, user)
    if user.get('problem'):
        path = '/my/problems/' + user['problem']
        try:
            problem = smoke.request(args.api_url, 'GET', path, token=token)
            smoke.request(args.api_url, 'DELETE', path + '?version=' + str(problem['version']), token=token)
        except smoke.urllib.error.HTTPError as error:
            if error.code != 404:
                raise
    if user.get('handle'):
        try:
            smoke.request(args.api_url, 'DELETE', '/my/account', dict(handle=user['handle']), token)
            return
        except smoke.urllib.error.HTTPError as error:
            print('account deletion through the API failed (' + str(error.code) + '); deleting the Cognito user', flush=True)
    smoke.cognito(args.region, 'admin-delete-user', dict(UserPoolId=pool, Username=user['username']))


def cleanup(smoke, args, pool, record, cleanup_path):
    lock, remaining = threading.Lock(), []
    def one(user):
        try:
            remove_account(smoke, args, pool, user)
        except Exception as error:
            if getattr(error, 'code', None) == 'UserNotFoundException':
                return
            with lock:
                remaining.append(user)
    with ThreadPoolExecutor(max_workers=8) as pool_:
        list(pool_.map(one, record))
    save(cleanup_path, dict(pool=pool, api=args.api_url, users=remaining))
    if remaining:
        raise RuntimeError(str(len(remaining)) + ' accounts were not removed; rerun with --cleanup and the same --run-dir')


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--config', type=Path, required=True, help='rollout.json')
    parser.add_argument('--run-dir', type=Path, required=True)
    parser.add_argument('--people', type=int, action='append', help='A stage; repeat for stages in order')
    parser.add_argument('--minutes', type=float, default=20)
    parser.add_argument('--accounts', type=int, help='Accounts to create (default: half the largest stage, at least 10)')
    parser.add_argument('--contest', help='ID of an ended public contest whose standings the tabs read')
    # With 40 cases the work of a judgement can follow the judging time the profile recorded (work_for).
    parser.add_argument('--cases', type=int, default=40, help='Test cases of each private problem')
    parser.add_argument('--work', type=float, default=1.0, help='Scale the CPU work of the cases, 1 following the profile')
    parser.add_argument('--profile', type=Path, default=ROOT / 'load-profile.json')
    parser.add_argument('--threads', type=int, default=400)
    parser.add_argument('--seed', type=int, default=1)
    parser.add_argument('--pause', type=int, default=180, help='Seconds between stages')
    parser.add_argument('--keep-hosts', action='store_true', help='Leave the maintenance hold as it is at the end')
    parser.add_argument('--skip-hosts', action='store_true', help='Do not start the pool or wait for the workers')
    parser.add_argument('--cleanup', action='store_true', help='Only remove what an interrupted run left')
    args = parser.parse_args()
    config = json.loads(args.config.read_text())
    args.region, args.api_url = config['region'], config['api_url']
    if aws(args.region, 'sts', 'get-caller-identity')['Account'] != config['account']:
        raise ValueError('wrong AWS account')
    smoke, rollout = load('smoke-api'), load('rollout')
    names = resource_names(config)
    args.run_dir.mkdir(parents=True, exist_ok=True)
    # smoke-api.py --cleanup --report <run-dir>/load.json reads the same file.
    cleanup_path = args.run_dir / 'load.cleanup.json'
    if args.cleanup:
        saved = json.loads(cleanup_path.read_text())
        if saved['pool'] != names['pool'] or saved['api'] != args.api_url:
            raise ValueError('the cleanup record belongs to another environment')
        cleanup(smoke, args, names['pool'], saved['users'], cleanup_path)
        # A killed run leaves its 3-hour hold; without this the bursts would stay up that long.
        if not (args.keep_hosts or args.skip_hosts):
            rollout.release_hold(config)
        return
    if not args.people or any(people < 1 for people in args.people) or not args.contest:
        parser.error('--people and --contest are required')
    if cleanup_path.exists() and json.loads(cleanup_path.read_text())['users']:
        raise ValueError('this run directory holds accounts of an earlier run; remove them with --cleanup first')
    status = rollout.database_status(config)
    window = status.get('nextContestWindowAt')
    if window and datetime.fromisoformat(window.replace('Z', '+00:00')) < datetime.now(timezone.utc) + timedelta(hours=3):
        raise ValueError('a contest with participants is running or starts within 3 hours (' + window + ')')
    count = args.accounts or max(10, math.ceil(max(args.people) / 2))
    record, lock, tokens, users, reports = [], threading.Lock(), [], [], []
    save(cleanup_path, dict(pool=names['pool'], api=args.api_url, users=record))
    save(args.run_dir / 'report.json', dict(status='running', stages=[]))
    def interrupt(number, frame):
        raise KeyboardInterrupt
    # A closed terminal or a kill ends the run like Ctrl+C: the accounts are removed and the hold is released.
    for number in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, interrupt)
    try:
        if not args.skip_hosts:
            print('starting the pool', flush=True)
            rollout.ensure_pool(config, hold=3 * 3600)
        print('creating ' + str(count) + ' accounts', flush=True)
        with ThreadPoolExecutor(max_workers=8) as pool:
            for user, token in pool.map(lambda _: create_account(smoke, args, names['pool'], record, lock, cleanup_path, cases(args.cases)), range(count)):
                users.append(user)
                tokens.append(token)
        if not args.skip_hosts:
            # A started burst verifies its runtimes for minutes before it judges.
            for attempt in range(40):
                try:
                    rollout.healthy_workers(config, args.run_dir / ('workers-' + str(attempt)), status['runtimeDigest'], status['requestQueueUrl'])
                    break
                except RuntimeError:
                    time.sleep(30)
            else:
                raise RuntimeError('the workers did not become ready')
        rng = random.Random(args.seed)
        for index, people in enumerate(args.people):
            if index:
                time.sleep(args.pause)
                # An access token lasts 60 minutes, less than three stages.
                with ThreadPoolExecutor(max_workers=8) as pool:
                    tokens[:] = pool.map(lambda user: login(smoke, args, names['pool'], user), users)
            stage = Stage(args, config, names, users, tokens, reports, rng)
            report, started_at, ended_at = stage.run(people, args.minutes)
            reports.append(stage.measure(report, started_at, ended_at))
            save(args.run_dir / 'report.json', dict(status='running', stages=reports))
            print(json.dumps({key: report[key] for key in ('people', 'status', 'failed')}, ensure_ascii=False), flush=True)
            if report['failed']:
                break
    finally:
        # Written first, so that an interrupted run never stays "running".
        failed = any(report.get('failed') for report in reports) or len(reports) < len(args.people)
        save(args.run_dir / 'report.json', dict(status='failed' if failed else 'passed', stages=reports))
        try:
            cleanup(smoke, args, names['pool'], record, cleanup_path)
        finally:
            if not (args.keep_hosts or args.skip_hosts):
                rollout.release_hold(config)
    return 1 if failed else 0


if __name__ == '__main__':
    sys.exit(main())
