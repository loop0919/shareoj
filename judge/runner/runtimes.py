"""Operator-owned runtime commands. Never accept executable paths from a job."""
ROOT = '/opt/judge-runtimes'
GCC = ROOT + '/gcc/bin/'
CLANG = ROOT + '/llvm/bin/'
INCLUDES = ['-I' + ROOT + '/include']
LIBS = ['-Wl,-rpath,' + ROOT + '/gcc/lib64']
JAVA_CP = ROOT + '/java-libs/ac_library.jar'


def native(compiler, standard, source, extra=()):
    # ONLINE_JUDGE lets a program drop its local debugging code, as other judges do.
    return dict(source=source, compile=[compiler, '-std=' + standard, '-O2', '-pipe', '-DONLINE_JUDGE',
                '/box/' + source, *extra, '-o', '/box/main'], run=['/box/main'], artifact='native')


def python(executable):
    return dict(source='main.py', compile=[executable, '-I', '-B', '-c',
                "import ast; ast.parse(open('/box/main.py').read())"],
                run=[executable, '-I', '-B', '/box/main'], artifact='source')


RUNTIMES = {
    'c23-gcc-isolate': native(GCC + 'gcc', 'c23', 'main.c', ['-lm', *LIBS]),
    'c23-clang-isolate': native(CLANG + 'clang', 'c23', 'main.c', ['--gcc-toolchain=' + ROOT + '/gcc', '-lm', *LIBS]),
    'cpp23-gcc-isolate': native(GCC + 'g++', 'c++23', 'main.cpp', [*INCLUDES, *LIBS]),
    'cpp23-clang-isolate': native(CLANG + 'clang++', 'c++23', 'main.cpp', ['--gcc-toolchain=' + ROOT + '/gcc', '-stdlib=libstdc++', *INCLUDES, *LIBS]),
    'python314-isolate': python(ROOT + '/python/bin/python3.14'),
    'pypy311-isolate': python(ROOT + '/pypy/bin/pypy3'),
    'codon020-isolate': dict(source='main.py', compile=[ROOT + '/codon/bin/codon', 'build', '-release', '/box/main.py', '-o', '/box/main'], run=['/box/main'], artifact='native'),
    'rust2024-isolate': dict(source='main.rs', compile=[ROOT + '/rust/bin/rustc', '--edition=2024', '-C', 'opt-level=2', '-C', 'linker=/usr/bin/gcc', '@/opt/judge-runtimes/rust/extern.args', '/box/main.rs', '-o', '/box/main'], run=['/box/main'], artifact='native'),
    'java25-isolate': dict(source='Main.java', compile=[ROOT + '/java25/bin/javac', '-J-Xmx512m', '-J-XX:ActiveProcessorCount=1', '-J-XX:-UsePerfData', '--release', '25', '-encoding', 'UTF-8', '-cp', JAVA_CP, '-d', '/box/classes', '/box/Main.java'],
        run=[ROOT + '/java25/bin/java', '-Xms16m', '-Xmx256m', '-Xss1m', '-XX:MaxMetaspaceSize=96m', '-XX:ReservedCodeCacheSize=32m', '-XX:MaxDirectMemorySize=32m', '-XX:+UseSerialGC', '-XX:ActiveProcessorCount=1', '-XX:+ExitOnOutOfMemoryError', '-XX:-UsePerfData', '-cp', '/box/main:' + JAVA_CP, 'Main'], artifact='java'),
}

# W^X caps .NET's JIT code at the file size limit (32 MiB while compiling, 16 while running); csc used 17-20 MiB for Hello World.
RUNTIMES['csharp14-isolate'] = dict(source='main.cs',
    compile=[ROOT + '/dotnet/dotnet', ROOT + '/csharp-tools/csc.dll', '@' + ROOT + '/csharp-tools/compile.args'],
    run=[ROOT + '/dotnet/dotnet', '/box/main.dll'], artifact='dotnet',
    files=['main.runtimeconfig.json', 'main.deps.json', 'MathNet.Numerics.dll', 'ac-library-csharp.dll'],
    env=['DOTNET_CLI_TELEMETRY_OPTOUT=1', 'DOTNET_EnableDiagnostics=0', 'DOTNET_gcServer=0', 'DOTNET_PROCESSOR_COUNT=1',
         'DOTNET_EnableWriteXorExecute=0'])
RUNTIMES['go127-isolate'] = dict(source='main.go',
    compile=[ROOT + '/go/bin/go', '-C', '/box', 'build', '-buildmode=exe', '-mod=vendor', '-p=1', '-trimpath', '-buildvcs=false', '-o', '/box/main', '/box/main.go'],
    run=['/box/main'], artifact='native',
    env=['GOTOOLCHAIN=local', 'GOPROXY=off', 'GOSUMDB=off', 'GOWORK=off', 'CGO_ENABLED=0', 'GOMAXPROCS=1', 'GOCACHE=/box/go-cache', 'GOTMPDIR=/box'])
RUNTIMES['nim22-isolate'] = dict(source='main.nim',
    compile=[ROOT + '/nim/bin/nim', 'cpp', '-d:release', '--opt:speed', '--mm:refc', '--parallelBuild:1', '--hints:off',
             '--skipUserCfg:on', '--skipParentCfg:on', '--skipProjCfg:on', '--noNimblePath', '--nimcache:/box/nimcache', '-o:/box/main', '/box/main.nim'],
    run=['/box/main'], artifact='native',
    env=['LD_LIBRARY_PATH=' + ROOT + '/nim-deps/lib:' + ROOT + '/gcc/lib64'])
# The runtime is compiled into each program, so no shared object cache outlives the box.
RUNTIMES['goose20263-isolate'] = dict(source='main.goose', artifact='native',
    compile=[ROOT + '/goose/goose', 'build', '--standalone', '--cc', GCC + 'gcc', '-O2', '/box/main.goose', '-o', '/box/main'],
    run=['/box/main'], env=['GOOSE_HOME=/box/goose-home'])
# kizu links with the host's /usr/bin/ld and build-essential's crt files (as Rust uses /usr/bin/gcc); its cache and objects stay in the box.
for version, tree in [('kizu025', 'kizu'), ('kizu035', 'kizu035')]:
    RUNTIMES[version + '-isolate'] = dict(source='main.kizu', artifact='native',
        compile=[ROOT + '/' + tree + '/bin/kizu', 'build', '--target', 'native', '--opt', '/box/main.kizu', '-o', '/box/main'],
        run=['/box/main'], env=['KIZU_CACHE_DIR=/box/kizu-cache', 'TMPDIR=/box'])
# The image has the libraries loaded; the artifact is a fasl. --script skips init files and the debugger.
SBCL = ROOT + '/sbcl/bin/sbcl-judge'
RUNTIMES['commonlisp-sbcl26-isolate'] = dict(source='main.lisp', artifact='native',
    compile=[SBCL, '--script', ROOT + '/sbcl/compile.lisp', '/box/main.lisp', '/box/main'],
    run=[SBCL, '--script', '/box/main'], env=['LD_LIBRARY_PATH=' + ROOT + '/addition-native/lib'])
# F# runs on C#'s runtime and calls fsc without MSBuild. The box gets FSharp.Core and the libraries from fsharp-libs.
# isolate leaves the main thread's stack unlimited, so deep recursion needs nothing from the program.
# Without C#'s W^X switch fsc would not fit: it used 21 MiB of JIT code for Hello World, 28 for 100 lines.
RUNTIMES['fsharp10-isolate'] = dict(source='main.fs', artifact='dotnet',
    compile=[ROOT + '/dotnet/dotnet', ROOT + '/fsharp-tools/fsc.dll', '@' + ROOT + '/fsharp-tools/compile.args'],
    run=list(RUNTIMES['csharp14-isolate']['run']), files_root='fsharp-libs',
    files=['main.runtimeconfig.json', 'FSharp.Core.dll', 'FSharpPlus.dll', 'FSharpx.Collections.dll', 'FSharpx.Extras.dll',
           'FsToolkit.ErrorHandling.dll', 'MathNet.Numerics.dll', 'MathNet.Numerics.FSharp.dll', 'ac-library-csharp.dll'],
    env=list(RUNTIMES['csharp14-isolate']['env']))
# Gleam runs on erl directly (gleam run would check the build again). The artifact is one BEAM file, collected like
# generated JavaScript. The template's judge@@main sets stdin to binary (stdin.read_lines needs it) and exits 1 on a
# panic. Judge files come after -extra, so init:get_plain_arguments() has exactly them.
RUNTIMES['gleam119-isolate'] = dict(source='main.gleam', artifact='generated-source', compile_output='main.beam',
    program='main.beam', compile=['/usr/bin/sh', ROOT + '/gleam/compile.sh'],
    run=[ROOT + '/erlang/bin/erl',
         # One thread of each kind, none busy waiting, and erlc's -mode minimal (no distribution) halve the startup.
         '+S', '1:1', '+SDcpu', '1:1', '+SDio', '1', '+A', '1', '+sbwt', 'none', '+sbwtdcpu', 'none', '+sbwtdio', 'none',
         '-mode', 'minimal', '-boot', 'no_dot_erlang',
         # The JIT's default double mapping is a memfd larger than the file size limit (SIGXFSZ at start).
         '+JMsingle', 'true',
         # The default table for 2^20 processes takes 16 MiB; 2^18 live processes would need over 512 MiB anyway.
         '+P', '262144',
         # The default cache of 10 freed segments keeps old heaps resident; with one, a growing heap peaks at about half.
         '+MMmcs', '1',
         '-noshell', '-pa', '/box', '-pa', ROOT + '/gleam-project/ebin', '-eval', 'judge@@main:run(main)', '-extra'],
    # A crash dump would be written into /box and could reach the file size limit.
    env=['LD_LIBRARY_PATH=' + ROOT + '/addition-native/lib', 'ERL_CRASH_DUMP_SECONDS=0'])
# Fix builds main.fix in a copy of fix-project, whose libraries are fetched and type-checked at build time. fix compiles
# its runtime and links with the gcc on PATH, and the libraries' make finds their lib.o built. The executable needs
# libgmp (gmp-fix) at run time, from addition-native as for SBCL.
RUNTIMES['fix16-isolate'] = dict(source='main.fix', artifact='native',
    compile=['/usr/bin/sh', ROOT + '/fix/compile.sh'], run=['/box/main'],
    env=['PATH=' + ROOT + '/gcc/bin:/usr/bin:/bin', 'LD_LIBRARY_PATH=' + ROOT + '/addition-native/lib'])

# Module resolution requires the original suffix; dependencies are operator-owned mounts.
NODE = ROOT + '/node/bin/node'
NATIVE_ENV = ['LD_LIBRARY_PATH=' + ROOT + '/addition-native/lib:' + ROOT + '/ruby/lib',
              'GEOS_LIBRARY_PATH=' + ROOT + '/addition-native/lib/libgeos_c.so']
RUNTIMES['haskell-ghc910-isolate'] = dict(source='Main.hs',
    compile=[ROOT + '/ghc/bin/ghc', '-O2', '-threaded', '-rtsopts', '-j1',
             '-L' + ROOT + '/addition-native/lib',
             '@' + ROOT + '/haskell-deps/compile.args', '/box/Main.hs', '-o', '/box/main'],
    run=['/box/main', '+RTS', '-N1', '-RTS'], artifact='native',
    env=[*NATIVE_ENV, 'PATH=' + ROOT + '/haskell-deps/bin:/usr/bin:/bin'])
RUNTIMES['ruby40-isolate'] = dict(source='main.rb', program='main.rb', artifact='source',
    compile=[ROOT + '/ruby/bin/ruby', '-c', '/box/main.rb'],
    run=[ROOT + '/ruby/bin/ruby', '--yjit', '/box/main.rb'],
    # Every installed gem version is locked at build time; avoid loading Bundler on each run.
    env=[*NATIVE_ENV, 'GEM_HOME=' + ROOT + '/ruby-deps/bundle/ruby/4.0.0',
         'GEM_PATH=' + ROOT + '/ruby-deps/bundle/ruby/4.0.0'])
RUNTIMES['ruby-truffle40-isolate'] = dict(source='main.rb', program='main.rb', artifact='source',
    compile=[ROOT + '/truffleruby/bin/ruby', '-c', '/box/main.rb'],
    run=[ROOT + '/truffleruby/bin/ruby', '--engine.Mode=latency', '/box/main.rb'],
    # Every installed gem version is locked at build time; avoid loading Bundler on each run.
    env=[*NATIVE_ENV, 'GEM_HOME=' + ROOT + '/truffleruby-deps/bundle/truffleruby/40.0.0.1',
         'GEM_PATH=' + ROOT + '/truffleruby-deps/bundle/truffleruby/40.0.0.1'])

for engine, executable in [('node24', NODE), ('bun14', ROOT + '/bun/bun'), ('deno29', ROOT + '/deno/deno')]:
    deno = engine == 'deno29'
    env = ['NO_COLOR=1', 'UV_THREADPOOL_SIZE=1']
    if deno:
        env += ['DENO_NO_UPDATE_CHECK=1', 'DENO_DIR=/box/deno-cache']
    if engine == 'bun14':
        env += ['BUN_INSTALL_CACHE_DIR=/box/bun-cache', 'BUN_RUNTIME_TRANSPILER_CACHE_PATH=0',
                'BUN_CONFIG_NO_CLEAR_TERMINAL=1']
    for language, extension in [('javascript', 'js'), ('typescript', 'ts')]:
        source = 'main.' + extension
        if deno:
            command = [executable, 'run', '--no-check', '--cached-only', '--no-prompt',
                       '--allow-read=/box,' + ROOT, '--allow-write=/box', '--allow-env',
                       '--config=' + ROOT + '/deno-deps/deno.json', '/box/' + source]
        elif engine == 'bun14':
            command = [executable, '--no-install', '/box/' + source]
        else:
            command = [executable, '/box/main.js']
        compile = [NODE, '--check', '/box/' + source]
        artifact, output, program = 'source', source, source
        if language == 'typescript':
            if deno:
                compile = [executable, 'check', '--cached-only',
                           '--config=' + ROOT + '/deno-deps/deno.json', '/box/main.ts']
            else:
                compile = [NODE, ROOT + '/js-deps/node_modules/typescript/bin/tsc',
                           '/box/main.ts', '--target', 'ES2022', '--module', 'NodeNext',
                           '--moduleResolution', 'NodeNext', '--skipLibCheck', '--noEmitOnError',
                           '--pretty', 'false', '--outDir', '/box/compiled',
                           '--types', 'node' if engine == 'node24' else 'bun']
                artifact, output, program = 'generated-source', 'compiled/main.js', 'main.js'
                command = [executable, *(['--no-install'] if engine == 'bun14' else []), '/box/main.js']
        RUNTIMES[language + '-' + engine + '-isolate'] = dict(source=source, program=program,
            compile=compile, run=command, artifact=artifact, compile_output=output,
            node_modules='js-deps/node_modules', deno_cache=deno, env=env)

RUNTIMES['clay20250308-isolate'] = dict(source='main.clay', artifact='native',
    compile=['/usr/bin/sh', ROOT + '/golf/compile-clay.sh'], run=['/box/main'])
# These runtimes must not interpret checker/generator file arguments as programs or input.
RUNTIMES['nibbles101-isolate'] = dict(source='main.nbl', artifact='native',
    compile=['/usr/bin/sh', ROOT + '/golf/compile-nibbles.sh'], run=['/usr/bin/sh', '-c', 'exec /box/main'],
    env=[*NATIVE_ENV, 'PATH=' + ROOT + '/ghc/bin:/usr/bin:/bin'])
RUNTIMES['dc152-isolate'] = dict(source='main.dc', program='main.dc', artifact='source',
    compile=['/usr/bin/true'], run=['/usr/bin/sh', '-c', 'exec ' + ROOT + '/golf/dc -f /box/main.dc'])
RUNTIMES['brainfuck-tritium-isolate'] = dict(source='main.bf', program='main.bf', artifact='source',
    compile=['/usr/bin/true'], run=['/usr/bin/sh', '-c', 'exec ' + ROOT + '/golf/tritium -b -B -e /box/main.bf'], env=NATIVE_ENV)
RUNTIMES['whitespace13-isolate'] = dict(source='main.ws', program='main.ws', artifact='source',
    compile=[ROOT + '/golf/wsc', '--dump', '/box/main.dump', '/box/main.ws'],
    run=['/usr/bin/sh', '-c', 'exec ' + ROOT + '/golf/wsc /box/main.ws'], env=NATIVE_ENV)
# Text prints its source as-is and never reads stdin (for output-only problems).
RUNTIMES['text-isolate'] = dict(source='main.txt', program='main.txt', artifact='source',
    compile=['/usr/bin/true'], run=['/usr/bin/sh', '-c', 'exec /usr/bin/cat /box/main.txt'])

ENVIRONMENT = ['LANG=C.UTF-8', 'LC_ALL=C.UTF-8', 'HOME=/box',
               'OPENBLAS_NUM_THREADS=1', 'OMP_NUM_THREADS=1', 'MKL_NUM_THREADS=1',
               'NUMEXPR_NUM_THREADS=1', 'PYTHONDONTWRITEBYTECODE=1',
               'CODON_PATH=' + ROOT + '/codon/lib/codon/stdlib']
