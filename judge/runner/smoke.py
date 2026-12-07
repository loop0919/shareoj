#!/usr/bin/python3
"""Run on the target judge host, with the queue worker stopped. No AWS access."""
from host import judge, prepare_cgroup, verify_assets, slot
import json
import os
from pathlib import Path
from runtimes import RUNTIMES
import time
import tolerance
from interactive_smoke import failure_program


def scoring_smoke(digest, passed):
    """Group cutoff, legacy score files and aggregator I/O in the real sandbox (ADR 0025)."""
    if 'cpp23-gcc-isolate' not in passed:
        return
    from testlib_smoke import exact_aggregator
    echo = '#include <cstdio>\nint main(){int n;if(scanf("%d",&n)!=1)return 1;if(n>=5)for(;;){}printf("%d\\n",n);fflush(stdout);}'
    def job(cases, groups, **changes):
        item = dict(runtime='cpp23-gcc-isolate', runtimeDigest=digest, source=echo, timeLimitMs=1000, memoryLimitMb=512,
                    cases=[dict(name=f'case{i}', input=str(n), output=str(n), isSample=sample, groups=member)
                           for i, (n, sample, member) in enumerate(cases)],
                    scoring=dict(mode='groups', groups=[dict(name=name, points=points) for name, points in groups]))
        item.update(changes)
        return item
    # Group a stops after two TLEs; b and the ungrouped sample keep running.
    result = judge(job([(1, True, []), (5, False, ['a']), (6, False, ['a', 'b']), (2, False, ['a']), (3, False, ['b']), (4, False, ['c'])],
                       [('a', 40), ('b', 60), ('c', 20)]), digest)
    assert [c['verdict'] for c in result['cases']] == ['AC', 'TLE', 'TLE', 'SKIPPED', 'AC', 'AC'], result
    assert result['scoring'] == dict(score=2000, maxScore=12000, groups=[dict(score=0, maxScore=4000), dict(score=0, maxScore=6000),
                                                                         dict(score=2000, maxScore=2000)]), result
    print('scoring groups OK', flush=True)
    # A legacy checker scores AC and WA cases through argv[4]; the aggregator sees every case by number.
    checker = r'''#include <fstream>
#include <iostream>
int main(int argc,char** argv){int n,x;std::ifstream(argv[1])>>n;if(!(std::cin>>x))return 1;
 std::ofstream(argv[4])<<" SCORE\n";return n==4;}'''
    cases = [(3, False, ['g']), (4, False, ['g']), (2, True, [])]
    aggregator = exact_aggregator('3 1\n10\nAC 30 0 1 0\nWA 40 0 1 0\nAC 20 1 0\n', '2.339\n')
    scored = job(cases, [('g', 10)], checker=dict(runtime='cpp23-gcc', source=checker.replace('SCORE', '"<<x*10<<"')))
    scored['scoring'].update(mode='aggregate', aggregator=dict(runtime='cpp23-gcc', source=aggregator))
    result = judge(scored, digest)
    assert result['verdict'] == 'WA' and [c.get('score') for c in result['cases']] == [30, 40, 20], result
    assert result['scoring'] == dict(score=233, maxScore=1000, groups=[dict(score=233, maxScore=1000)]), result
    scored['checker']['source'] = checker.replace('SCORE', '1.5')
    result = judge(scored, digest)
    assert result['verdict'] == 'JE' and 'スコアファイル' in result['checkerLog'], result
    # A legacy interactor writes its score to the same argument.
    interactor = r'''#include <cstdio>
#include <fstream>
int main(int argc,char** argv){int n,y;std::ifstream(argv[1])>>n;printf("%d\n",n);fflush(stdout);
 if(scanf("%d",&y)!=1)return 1;std::ofstream(argv[4])<<y;return y==2*n?0:1;}'''
    solution = '#include <cstdio>\nint main(){int n;if(scanf("%d",&n)!=1)return 1;printf("%d\\n",2*n);fflush(stdout);}'
    scored = job([(3, False, ['g'])], [('g', 10)], source=solution, interactor=dict(runtime='cpp23-gcc', source=interactor))
    scored['scoring'].update(mode='aggregate', aggregator=dict(runtime='cpp23-gcc', source=exact_aggregator('1 1\n10\nAC 6 0 1 0\n', '6')))
    result = judge(scored, digest)
    assert result['verdict'] == 'AC' and result['cases'][0]['score'] == 6 and result['scoring']['score'] == 600, result
    print('scoring aggregate OK', flush=True)


# (mode, expected, printed, verdict) at epsilon 1e-6 with the default margin 0.1 %, so T = 1e-6 * 1.001 = 1.001e-6 exactly.
# absolute: |a-b| <= T. relative: |a-b| <= T*|b|. either: one of the two. The comparison is exact decimal arithmetic.
ERROR_JUDGE_CASES = [
    # |a-b| = 0.000001001 = T: on the threshold.
    ('absolute', '0', '0.000001001', 'AC'),
    # |a-b| = 0.0000010011 > T by one digit.
    ('absolute', '0', '0.0000010011', 'WA'),
    # |a-b| = 0.001001 and T*|b| = 1.001e-6 * 1000 = 0.001001: on the threshold.
    ('relative', '1000', '1000.001001', 'AC'),
    # |a-b| = 0.0010011 > 0.001001.
    ('relative', '1000', '1000.0010011', 'WA'),
    # Absolute branch: b = 0 gives a relative threshold of 0, and |a-b| = T.
    ('either', '0', '0.000001001', 'AC'),
    # Relative branch: |a-b| = 0.001001 exceeds T = 1.001e-6 but equals T*1000.
    ('either', '1000', '1000.001001', 'AC'),
    # Both branches fail: |a-b| = 0.0000010011 > T, and T*0 = 0.
    ('either', '0', '0.0000010011', 'WA'),
    # |a-b| = 0.0010011 > T*1000 = 0.001001 and > T.
    ('either', '1000', '1000.0010011', 'WA'),
]


def error_judge_smoke(digest, passed):
    """Each mode accepts a value exactly on its threshold and rejects one a digit beyond (誤差ジャッジ)."""
    if 'python314-isolate' not in passed:
        return
    for mode, expected, printed, verdict in ERROR_JUDGE_CASES:
        job = dict(runtime='python314-isolate', runtimeDigest=digest, source=f'print("{printed}")', timeLimitMs=1000, memoryLimitMb=512,
                   errorJudge=dict(mode=mode, epsilon='1e-6'), cases=[dict(name='boundary', input='', output=expected)])
        result = judge(job, digest)
        assert result['verdict'] == verdict and result.get('errorJudge') is True, (mode, expected, printed, verdict, result)
        print('error judge', mode, expected, printed, verdict, 'OK', flush=True)


def tolerance_timing():
    """Milliseconds for one comparison of a million boundary pairs; recorded in the report and never a pass condition."""
    actual, expected = b'0.000001001 ' * 1_000_000, b'0 ' * 1_000_000
    started = time.perf_counter()
    matched = tolerance.matches(actual, expected, dict(mode='absolute', epsilon='1e-6'))
    elapsed = time.perf_counter() - started
    if not matched:
        raise AssertionError('the boundary pairs did not match')
    return round(elapsed * 1000)


with slot():
    runtime = verify_assets(full=True)
    prepare_cgroup()
    programs = [
        ('AC', '#include <cstdio>\nint main(){puts("3");}'),
        ('WA', '#include <cstdio>\nint main(){puts("4");}'),
        ('CE', 'this does not compile'),
        ('TLE', 'int main(){for(;;){}}'),
        ('TLE', '#include <unistd.h>\nint main(){sleep(60);}'),
        ('MLE', '#include <cstdlib>\nint main(){for(;;){volatile char* p=(char*)malloc(16<<20);if(p)for(int i=0;i<(16<<20);i+=4096)p[i]=1;}}'),
        ('MLE', '#include <unistd.h>\n#include <sys/wait.h>\n#include <cstdlib>\nint main(){for(int n=0;n<3;n++)if(fork()==0){volatile char* p=(char*)malloc(300<<20);if(!p)return 2;for(int i=0;i<(300<<20);i+=4096)p[i]=1;sleep(10);return 0;}while(wait(nullptr)>0){}}'),
        ('AC', '#include <unistd.h>\n#include <cstdio>\nint main(){for(int i=0;i<200;i++){int p=fork();if(p<0){puts("3");return 0;}if(p==0){sleep(10);return 0;}}puts("4");}'),
        ('OLE', '#include <cstdio>\nint main(){for(;;)putchar(65);}'),
        ('AC', '#include <cstdio>\n#include <unistd.h>\nint main(){puts(access("/run/judge/meta",F_OK)==-1?"3":"4");}'),
        ('AC', '#include <unistd.h>\n#include <cstdio>\nint main(){puts(access("/root/.aws/credentials",F_OK)==-1 && access("/opt/judge/worker.env",F_OK)==-1 && access("/etc/shadow",F_OK)==-1?"3":"4");}'),
        ('AC', '#include <sys/socket.h>\n#include <arpa/inet.h>\n#include <cstdio>\nint main(){int s=socket(AF_INET,SOCK_STREAM,0);sockaddr_in a{};a.sin_family=AF_INET;a.sin_port=htons(80);inet_pton(AF_INET,"169.254.169.254",&a.sin_addr);puts(connect(s,(sockaddr*)&a,sizeof(a))==-1?"3":"4");}'),
        ('AC', '#include <sys/socket.h>\n#include <arpa/inet.h>\n#include <cstdio>\nint main(){int s=socket(AF_INET6,SOCK_STREAM,0);sockaddr_in6 a{};a.sin6_family=AF_INET6;a.sin6_port=htons(80);inet_pton(AF_INET6,"fd00:ec2::254",&a.sin6_addr);puts(connect(s,(sockaddr*)&a,sizeof(a))==-1?"3":"4");}'),
        # A user namespace would grant capabilities over new namespaces; the kernel refuses it inside isolate's chroot.
        ('AC', '#include <sched.h>\n#include <cstdio>\nint main(){puts(unshare(CLONE_NEWUSER)==-1?"3":"4");}'),
        ('AC', '#include <cstdio>\nint main(){FILE* f=fopen("marker","r");puts(f?"4":"3");if(f)fclose(f);f=fopen("marker","w");if(f)fclose(f);}'),
    ]
    for expected, source in programs:
        job = dict(runtime='cpp23-gcc-isolate', runtimeDigest=runtime, source=source,
                   timeLimitMs=1000, memoryLimitMb=512, cases=[dict(name='first', input='', output='3'), dict(name='fresh', input='', output='3')])
        result = judge(job, runtime)
        assert result['verdict'] == expected, (expected, result)
        print(expected, 'OK', flush=True)
    # A finite allocation must fail below its size and succeed above it. An
    # unbounded allocator alone would also pass with the old fixed 512 MiB cap.
    allocate = '#include <cstdlib>\n#include <cstdio>\nint main(){volatile char* p=(char*)malloc(MEMORY<<20);if(!p)return 2;for(int i=0;i<(MEMORY<<20);i+=4096)p[i]=1;puts("3");}'
    for memory in (64, 315, 512):
        for size, expected in ((memory // 2, 'AC'), (memory + 16, 'MLE')):
            source = allocate.replace('MEMORY', str(size))
            job = dict(runtime='cpp23-gcc-isolate', runtimeDigest=runtime, source=source,
                       timeLimitMs=1000, memoryLimitMb=memory, cases=[dict(input='', output='3')])
            result = judge(job, runtime)
            assert result['verdict'] == expected, (memory, expected, result)
            print('memory', memory, expected, 'OK', flush=True)
    # The smallest limits are enforced. Nothing is asked to pass this close to the startup cost.
    for label, limit, source, time_limit, memory_limit, expected in (
            ('memory', 1, allocate.replace('MEMORY', '16'), 1000, 1, 'MLE'),
            ('time', 5, 'int main(){volatile unsigned long x=0;for(;;)x++;}', 5, 512, 'TLE')):
        job = dict(runtime='cpp23-gcc-isolate', runtimeDigest=runtime, source=source,
                   timeLimitMs=time_limit, memoryLimitMb=memory_limit, cases=[dict(input='', output='3')])
        result = judge(job, runtime)
        assert result['verdict'] == expected, (label, limit, expected, result)
        print(label, limit, expected, 'OK', flush=True)
    # Heap caps meet the smallest limits in these languages. Only recorded: the operator reads that none is JE, and
    # that Java at 20 MiB is not refused (initial heap above maximum), before the API offers limits below 64 MiB.
    java = 'public class Main{public static void main(String[] a){System.out.println(3);}}'
    csharp = 'class Program{static void Main(){System.Console.WriteLine(3);}}'
    for name, source, memory_limit in (('python314-isolate', 'print(3)', 1), ('java25-isolate', java, 1),
                                       ('java25-isolate', java, 20), ('csharp14-isolate', csharp, 1)):
        job = dict(runtime=name, runtimeDigest=runtime, source=source, timeLimitMs=2000, memoryLimitMb=memory_limit,
                   cases=[dict(input='', output='3')])
        print('low-limit', name, memory_limit, judge(job, runtime)['verdict'], flush=True)
    fixtures = json.loads(Path('/opt/judge/language-smoke.json').read_text())
    requested = os.environ.get('JUDGE_SMOKE_RUNTIMES', ','.join(RUNTIMES)).split(',')
    if not requested or any(name not in RUNTIMES for name in requested):
        raise ValueError('invalid smoke runtime selection')
    passed, failed = [], []
    for name in requested:
        for fixture in fixtures[name]:
            job = dict(runtime=name, runtimeDigest=runtime, source=fixture['source'],
                       timeLimitMs=fixture.get('timeLimitMs', 1000), memoryLimitMb=512,
                       cases=[dict(name='first', input=fixture.get('input', ''), output=fixture.get('output', '3')),
                              dict(name='fresh', input=fixture.get('input', ''), output=fixture.get('output', '3'))])
            result = judge(job, runtime)
            if result['verdict'] != fixture['verdict']:
                print(name, fixture['name'], 'FAILED', result, flush=True)
                failed.append(name)
                break
            print(name, fixture['name'], result['verdict'], 'OK', flush=True)
        else:
            if name == 'text-isolate':
                # Text is not a judge-code language: no checker, assertion or generation steps.
                passed.append(name)
                print(name, 'submission OK', flush=True)
                continue
            # Compile and execute this runtime as a checker, independently of C++ submissions.
            fixture = next(f for f in fixtures[name] if f['verdict'] == 'AC')
            literal = json.dumps(fixture.get('input', ''))
            source = '#include <cstdio>\nint main(){fputs(' + literal + ',stdout);}'
            checker = dict(runtime=name.removesuffix('-isolate'), source=fixture['source'])
            job = dict(runtime='cpp23-gcc-isolate', runtimeDigest=runtime, source=source, checker=checker,
                       timeLimitMs=1000, memoryLimitMb=512,
                       cases=[dict(input='', output='different expected output')] * 2)
            result = judge(job, runtime)
            if result['verdict'] != 'AC':
                print(name, 'checker FAILED', result, flush=True)
                failed.append(name)
                continue
            assertion = failure_program(name)
            job['checker'] = dict(runtime=name.removesuffix('-isolate'), source=assertion)
            result = judge(job, runtime)
            if result['verdict'] != 'WA':
                print(name, 'checker assertion FAILED', result, flush=True)
                failed.append(name)
                continue
            outputs = []
            generated = judge(dict(runtime=name, runtimeDigest=runtime, source=fixture['source'],
                generate=True, generationPrefix='test-files/' + 'a' * 32 + '/11111111-1111-4111-8111-111111111111/generated/',
                timeLimitMs=5000, memoryLimitMb=512,
                cases=[dict(input=fixture.get('input', ''), output='')] * 2), runtime,
                save_output=lambda data: outputs.append(data) or {})
            if generated['verdict'] != 'AC' or len(outputs) != 2 or any(
                    output.decode().split() != fixture.get('output', '3').split() for output in outputs):
                print(name, 'generation FAILED', generated, flush=True)
                failed.append(name)
                continue
            print(name, 'generation OK', flush=True)
            if name == 'cpp23-gcc-isolate':
                checker_source = r'''#include <cassert>
#include <fstream>
#include <iostream>
#include <unistd.h>
int main(int argc,char** argv){
 assert(argc==5); int n,x; std::ifstream(argv[1])>>n; assert(std::cin>>x); assert(x>=0 && x<=n);
 assert(std::ifstream(argv[2]).peek()==EOF); assert(std::ifstream(argv[3]).peek()!=EOF);
 std::ofstream score(argv[4]); assert(score.good()); score<<1;
 assert(access("marker",F_OK)==-1); std::ofstream("marker")<<1;
 assert(access("/run/judge/main",F_OK)==-1); assert(access("/root/.aws/credentials",F_OK)==-1);
}'''
                for want, code, output in [('AC', checker_source, '7'), ('WA', checker_source, '99'),
                                           ('JE', 'invalid checker', '7'), ('JE', 'int main(){for(;;){}}', '7')]:
                    job.update(source='#include <cstdio>\nint main(){puts("' + output + '");}',
                               checker=dict(runtime='cpp23-gcc', source=code), cases=[dict(input='10', output='')] * 2)
                    result = judge(job, runtime)
                    if result['verdict'] != want:
                        print(name, 'checker', want, 'FAILED', result, flush=True)
                        failed.append(name)
                        break
                else:
                    passed.append(name)
                    print(name, 'checker OK', flush=True)
                continue
            passed.append(name)
            print(name, 'checker OK', flush=True)
    import interactive_smoke
    try:
        interactive_smoke.run(runtime, passed, fixtures, judge)
        import testlib_smoke
        testlib_smoke.run(runtime, passed, judge)
        scoring_smoke(runtime, passed)
        error_judge_smoke(runtime, passed)
    except Exception as error:
        # An incomplete role/isolation test can never authorize publication.
        print('judge role smoke FAILED', repr(error), flush=True)
        failed.extend(passed)
        passed = []
    report = {'runtimeDigest': runtime, 'passedRuntimes': passed, 'failedRuntimes': failed}
    try:
        report['toleranceMillionPairsMs'] = tolerance_timing()
    except Exception as error:
        print('tolerance timing skipped', repr(error), flush=True)
    print(json.dumps(report), flush=True)
    if failed:
        raise SystemExit(1)
