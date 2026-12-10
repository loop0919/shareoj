#!/usr/bin/env python3
"""Fails when a tracked file or a commit message holds a secret or an AWS resource's real identifier.

    scripts/public-info.py [--commits <base>..<head>]

The repository is public, so it may hold none of these (AGENTS.md, 公開する情報):

- secrets: private keys, AWS access keys, GitHub and Slack tokens, Discord and Slack webhook URLs;
- AWS identifiers: account IDs, resource IDs (instances, volumes, security groups and the like),
  Cognito user pool IDs, API Gateway, CloudFront, RDS and Lambda function URL hosts, and S3 bucket
  names.

Examples use the dummies in DUMMIES: the account 123456789012, resource IDs whose hex digits start
with 0123456789abcde (i-0123456789abcdef0), and buckets named bucket, or with example or a test
segment in the name (judge-test-data).

Every tracked file of the working tree is read; with --commits, so is each commit message in the
range. A line that has to keep a match, such as a test of this script, says so with the marker
`public-info: allow` on the same line.

Matches are printed shortened, so that a secret does not end up in the CI log whole.
"""

import argparse
import re
import subprocess
import sys
from dataclasses import dataclass

ALLOW_MARKER = 'public-info: allow'

DUMMIES = {
    'aws-account-id': re.compile(r'^123456789012$'),
    'aws-resource-id': re.compile(r'^[a-z]+-(?:0123456789abcde[0-9a-f]{2}|0123abcd|0a1b2c3d)$'),
    'aws-access-key': re.compile(r'EXAMPLE$'),
    's3-bucket': re.compile(r'^bucket$|example|(?:^|[.-])test(?:[.-]|$)'),
}

RESOURCE_PREFIXES = 'i|vol|sg|subnet|vpc|ami|eni|snap|igw|nat|rtb|acl|lt|eipalloc|vpce|fs|elb'
REGION = r'[a-z]{2}(?:-[a-z]+)+-\d'

# Each rule's first group, when it has one, is the part compared with DUMMIES.
RULES = {
    'private-key': re.compile(r'-----BEGIN (?:[A-Z]+ )?PRIVATE KEY-----'),
    'aws-access-key': re.compile(r'\b((?:AKIA|ASIA)[0-9A-Z]{16})\b'),
    'github-token': re.compile(r'\bgh[pousr]_[A-Za-z0-9]{36,}'),
    'slack-token': re.compile(r'\bxox[abprs]-[0-9A-Za-z-]{10,}'),
    'webhook-url': re.compile(r'https://(?:[\w-]+\.)?discord(?:app)?\.com/api/webhooks/\d{17,20}/[\w-]{60,}'
                              r'|https://hooks\.slack\.com/services/T[A-Z0-9]{8,}/B[A-Z0-9]{8,}/[A-Za-z0-9]{20,}'),
    'aws-account-id': re.compile(r'arn:aws[\w-]*:[\w-]*:[\w-]*:(\d{12}):'
                                 r'|\b(\d{12})\.dkr\.ecr\.'
                                 r'|account[_ -]?id["\'`\s:=]+(\d{12})\b', re.I),
    # New IDs have 17 hex digits, older ones 8. An 8-digit one needs a letter, or dates would match.
    'aws-resource-id': re.compile(rf'\b((?:{RESOURCE_PREFIXES})-(?:[0-9a-f]{{17}}|(?=[0-9]*[a-f])[0-9a-f]{{8}}))\b'),
    'cognito-user-pool': re.compile(rf'\b{REGION}_[A-Za-z0-9]{{9}}\b'),
    'aws-endpoint': re.compile(r'\b[a-z0-9]{10}\.execute-api\.'
                               r'|\bd[a-z0-9]{13}\.cloudfront\.net'
                               rf'|\.[a-z0-9]{{12}}\.{REGION}\.rds\.amazonaws\.com'
                               r'|\b[a-z0-9]{32}\.lambda-url\.'),
    's3-bucket': re.compile(r'(?:s3://|arn:aws:s3:::)([a-z0-9][a-z0-9.-]{2,62})'),
}
# Word boundaries are ASCII only, so an ID followed by Japanese text such as 「を直す」 still matches.
RULES = {rule: re.compile(p.pattern, p.flags & ~re.UNICODE | re.ASCII) for rule, p in RULES.items()}


@dataclass(frozen=True)
class Finding:
    where: str
    line: int
    rule: str
    match: str

    def __str__(self):
        shown = self.match if len(self.match) <= 12 else self.match[:8] + '…'
        return f'{self.where}:{self.line}: {self.rule}: {shown}'


def scan(where: str, text: str) -> list[Finding]:
    findings = []
    lines = text.splitlines()
    for rule, pattern in RULES.items():
        for m in pattern.finditer(text):
            number = text.count('\n', 0, m.start()) + 1
            if ALLOW_MARKER in lines[number - 1]:
                continue
            part = next((g for g in m.groups() if g), m.group(0))
            dummy = DUMMIES.get(rule)
            if dummy and dummy.search(part):
                continue
            findings.append(Finding(where, number, rule, m.group(0)))
    return findings


def git(*args: str) -> str:
    return subprocess.run(['git', *args], check=True, capture_output=True, text=True).stdout


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--commits', help='a range such as origin/main..HEAD whose messages are read too')
    args = parser.parse_args(argv)

    findings = []
    files = [p for p in git('ls-files', '-z').split('\0') if p]
    for path in files:
        try:
            with open(path, encoding='utf-8') as f:
                text = f.read()
        except (UnicodeDecodeError, FileNotFoundError, IsADirectoryError):
            continue  # binary, deleted, or a submodule
        findings += scan(path, text)
    if args.commits:
        for entry in git('log', '--format=%H%x00%B%x01', args.commits).split('\x01'):
            commit, _, message = entry.strip('\n').partition('\0')
            if commit:
                findings += scan(f'commit {commit[:12]}', message)

    for finding in findings:
        print(f'error: {finding}', file=sys.stderr)
    print(f'{len(files)} files read, {len(findings)} findings')
    if findings:
        print(f'Use the dummies in scripts/public-info.py, or mark a line that must keep its match with "{ALLOW_MARKER}".',
              file=sys.stderr)
    return 1 if findings else 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
