# 追加ランタイムの構築

既存14ランタイムの実体を保持して9ランタイムを追加し、2026年9月19日に既存の公開12言語と合わせて21言語を公開した。
実機smokeに合格したIDだけを公開する。
配布とDB変更の完了状況は[適用記録](runtime-rollout.md)を参照する。

## 採用バージョン

| 公開ID | 実体 |
| --- | --- |
| `haskell-ghc910` | GHC 9.10.3、Stackage LTS 24.59対応コンパイラ |
| `javascript-node24` / `typescript-node24` | Node.js 24.21.0 LTS、TypeScript 7.0.2 |
| `javascript-deno29` / `typescript-deno29` | Deno 2.9.7、同梱TypeScript 6.0.3 |
| `javascript-bun14` / `typescript-bun14` | Bun 1.4.2、TypeScript 7.0.2 |
| `ruby40` | CRuby 4.0.7 |
| `ruby-truffle40` | TruffleRuby Community 40.0.0 |

Denoはユーザーが承認したGitHub公式安定版を使用する。
LTS専用配布物としては扱わない。
BunとRubyはLTSの指定がないため安定版を固定する。
HaskellはコンパイラをLTS対応版とし、ライブラリ全体をStackage snapshotそのものに固定する方式ではない。

## cLay、dc、Nibbles、Brainfuck、Whitespaceの追加

この5言語はCRubyのYJIT有効化と合わせてローリング配布し、公開済みである。
EC2の3台すべてで全28ランタイムの実機smokeと起動確認に合格してから公開し、本番APIの検証も通過した。
配布物と検証結果は[適用記録](runtime-rollout.md)に記録する。

| 公開ID | 固定した処理系 |
| --- | --- |
| `clay20250308` | [cLay](https://github.com/laycrs/cLay)、20250308-1、`5798ba2e652c5438269199bde5388769a49ee8db` |
| `dc152` | GNU bc 1.08.2同梱のdc 1.5.2 |
| `nibbles101` | [Nibbles](https://github.com/darrenks/nibbles)、1.01+、`5bbfddb9892baa5c6e3fd52e71a0db29ee994f06` |
| `brainfuck-tritium` | [Tritium](https://github.com/rdebath/Brainfuck)、`525d346c006ea30dfc847ae3b32ed44d44fa9925` |
| `whitespace13` | [whitespacers](https://github.com/CensoredUsername/whitespace-rs)、1.3.0、`5e496ec7c2a56569f9169471519b5071b4e6444b` |

cLayはC++へ変換し、既存のGCCでC++23としてコンパイルする。
Boost 1.92.0のヘッダーとACL 1.6を利用できる。
Nibblesはテキスト形式をHaskellへ変換してからGHCでコンパイルし、両方をコンパイル枠で処理する。
処理系の依存としてmemoize 1.1.2、murmur-hash 0.1.0.11、dlist 1.0と既存のsplitを固定する。
memoizeにはGHC 9.8以降のTemplate Haskell互換修正を適用し、Nibblesが生成するmainでは対話に備えて標準出力のバッファリングを無効にする。
WhitespaceのRust依存は`golf/Cargo.lock`で固定する。
ビルド用Cargoはベース配布物と同じRust配布物から導入し、各処理系のライセンスを成果物に同梱する。

Brainfuckは8ビットセル、バイト入出力とEOF=-1を指定し、入力前に標準出力をフラッシュする修正を適用する。
dcとBrainfuckは実行前の構文検査を行わず、Whitespaceは`wsc --dump`で検査する。
Nibbles、dc、Brainfuck、Whitespaceはcheckerなどの追加ファイル引数を処理系に渡さず、標準入力を使用する。
Whitespaceの空白だけのソースはAPI、worker、編集画面で保持し、エディターのTabとEnterにも空白を変換しない設定を適用する。

2026年10月21日のローカル検証では、固定した既存ランタイム上で5処理系のビルドと代表プログラムの実行を確認した。
cLayのBoostとACL、各言語の逐次対話、時間制限と出力制限に使うfixtureも確認した。
Python 155テスト、Goの関連テスト、Webの型検査、ビルドとブラウザ61テスト、Terraform 1.14のvalidateが成功した。
これらは実機のisolate内での判定検証や公開判定を代替しない。

## Textの追加

`text`は、ソースをそのまま標準出力に出す言語である。
output only問題の答えを提出するために加えた。

イメージにあるcoreutilsの`cat` 9.4を使い、新しいバイナリは加えない。
標準入力は読まず、`sh -c 'exec /usr/bin/cat /box/main.txt'`で実行する。
checker、interactor、集計コードと、入力・出力の生成と検証には使えない。
Textのcheckerはすべての出力を受理し、Textの生成コードは同じ文字列を繰り返すだけだからである。
API、worker、Webの選択肢のいずれでも除外する。

smokeのfixtureはACとWAだけを確かめる。
Textは時間超過も実行時エラーも起こさないためである。
checker、生成、対話のsmokeは行わない。

## Gooseの追加

`goose20263`は[Goose](https://github.com/aardappel/goose)のv2026.3である。
公式のLinux x64配布物をSHA-256で固定し、`/opt/judge-runtimes/goose`へ展開する。
配布物には標準ライブラリ、TinyCCの実行時ファイル、組み込みパッケージのgfxとphysicsが含まれる。
ドキュメント、サンプル、VS Code拡張は展開後に削除する。

コンパイルは`goose build --standalone --cc /opt/judge-runtimes/gcc/bin/gcc -O2`で行う。
GooseがCへ変換し、既存のGCC 16.2.0が`-O2 -lm -pthread`でネイティブコードにする。
`--standalone`で実行時ライブラリを各プログラムへ組み込むため、ボックスの外にキャッシュを残さない。
中間ファイルは`GOOSE_HOME=/box/goose-home`に置く。
gitから取得するパッケージは、ボックスにgitもネットワークもないためCEになる。

Gooseは値を置くデータスタックごとに2 GiBのアドレス空間を予約し、使った分だけをコミットする。
メモリ上限はcgroupの使用量で判定するため、予約だけでは上限に達しない。
整数の桁あふれは`--debug`なしでは検査せずに折り返し、ゼロ除算と範囲外アクセスは常に停止する。

2026年10月29日のローカル検証では、Ubuntu 24.04のコンテナに固定GCCとGooseを置き、提出と同じコマンドで確認した。
smokeのfixtureは時間・出力・メモリ超過を除いて合格し、ソースは1件0.2〜0.3秒でコンパイルできた。
時間超過、出力超過と、512 MiBのcgroupでのメモリ超過も別に確認した。
Hello Worldは64 MiBの上限でも実行できた。
これらは実機のisolate内での判定検証や公開判定を代替しない。

配布済みの`runtime-current.tar.gz`へGooseだけを加える手順は次のとおりである。
既存の処理系はビルドし直さない。

```sh
python3 judge/runtime/prepare-runtime-inputs.py --additions
runtime_stage=$(mktemp -d)
tar -xzf judge/.build/runtime-current.tar.gz -C "$runtime_stage"
test ! -e "$runtime_stage/judge-runtimes/goose"
docker run --rm -e DEBIAN_FRONTEND=noninteractive -e OWNER="$(id -u):$(id -g)" -v "$runtime_stage:/opt" \
  -v "$PWD/judge/.build/addition-inputs:/inputs/additions:ro" \
  -v "$PWD/judge/runtime/deps/additions:/build/deps:ro" \
  -v "$PWD/judge/runtime/build-runtime-additions.py:/build/build-runtime-additions.py:ro" \
  ubuntu:24.04@sha256:224a1869083a311ef3f13648a154ba79832fbef6364d31493642ca03082da254 sh -c \
  'apt-get update && apt-get install -y --no-install-recommends python3 libc6-dev libmpc3 binutils &&
   python3 /build/build-runtime-additions.py goose && chown -R "$OWNER" /opt/judge-runtimes/goose'
tar -C "$runtime_stage" -I 'gzip -1' -cf judge/.build/runtime-goose.tar.gz judge-runtimes
rm -rf "$runtime_stage"
sha256sum judge/.build/runtime-goose.tar.gz
RUNTIME_ARCHIVE=.build/runtime-goose.tar.gz bash judge/build-assets.sh
```

2026年10月29日にこの手順で作った`runtime-goose.tar.gz`のSHA-256は`3ba427f14ae6b6bcbe2c89ce4bb6c3497045e0e91190df59c85fcdfed4691d3f`である。
配布は[統合コマンドの手順](deployment-checks.md#通常は統合コマンドを使う)で行い、`rollout.json`の`runtimes`に`goose20263`を加える。
全言語の実機smokeに合格してから公開する。

2026年10月29日に`rolling`（`judge/.build/rolling-20261029T122648Z`）で全3台へ配布し、公開した。
先行台と残りの2台の両方で、Gooseを含む28言語の実機smokeに合格した。
runtime digestは`sha256:5910a1dfcf9f4ad2318da12612ba779a92844f35dd4c20251a0352d428c5edbe`、workerの配布物のSHA-256は`eef1163212f5906e7a1d8db391080735e008fef2c182f11567025188f179eba5`である。
同じ配布で、CRubyの実行をBundlerなしに変えた（issue #15）。
本番のHello Worldは、368 msから80 ms以下になった。

## 関数型言語4つの追加

Common Lisp、F#、Gleam、Fixの4言語である。
判断の経緯は[ADR 0041](../adr/0041-add-functional-languages.md)に記録している。
2026年11月18日に`rolling`（`judge/.build/rolling-20261118T030359Z`）で全3台へ配布し、公開した（[実機の配布](#実機の配布)）。

| 公開ID | 処理系 | 入手元 | `/opt/judge-runtimes`の下に置くもの |
| --- | --- | --- | --- |
| `commonlisp-sbcl26` | SBCL 2.6.10 | SourceForgeの公式バイナリ | `sbcl/`（162 MB） |
| `fsharp10` | .NET SDK 10.0.401のF# 10（fsc 15.2.401） | C#と同じ`dotnet.tar.gz` | `fsharp-tools/`（70 MB）、`fsharp-libs/`（20 MB） |
| `gleam119` | Gleam 1.19.2、Erlang/OTP 29.1.2 | GleamはGitHubの公式バイナリ（musl）、OTPはhex.pmのUbuntu 24.04向けビルド | `gleam/`（29 MB）、`erlang/`（176 MB）、`gleam-project/`（7.4 MB） |
| `fix16` | Fix 1.6.1 | GitHubの公式バイナリ | `fix/`（85 MB）、`fix-project/`（39 MB） |

- 処理系のURLとSHA-256は`runtime-addition-sources.lock.json`に固定する。
  F#の`dotnet.tar.gz`だけは`runtime-extension-sources.lock.json`の固定を使い、`prepare-runtime-inputs.py --additions`が`addition-inputs`へ置く。
- 各ステップは入力のSHA-256を自分で確かめるので、Gooseと同じく配布済みのツリーへ単独で足せる。
- 外したライブラリは、言語ごとの`judge/runtime/deps/additions/<言語>/excluded.json`に理由とともに書く。
- 大きさは、ローカルで構築したディレクトリの値である。

### Common Lisp

- コンパイルは`sbcl/bin/sbcl-judge --script sbcl/compile.lisp /box/main.lisp /box/main`で、faslを`/box/main`に作る。
- 実行は`sbcl/bin/sbcl-judge --script /box/main`である。
  `--script`は初期化ファイルを読まず、デバッガーにも入らない。
- `sbcl-judge`は、contribとライブラリを読み込んでから保存したイメージである（100 MB）。
  動的領域1 GiBと制御スタック512 MBを、イメージに保存してある。
- 動的領域は提出のメモリ上限（最大512 MiB）より大きいので、メモリを使い切るとヒープの枯渇ではなくcgroupのOOM（MLE）になる。
- `compile-file`がfaslを作らないか、`sb-c:compiler-error`が出たときは、コンパイルを失敗（CE）にする。
  マクロの展開のエラーもCEになり、警告はCEにしない。
  ビルドの確認で、この判定が働くことを確かめる。
- ビルドはQuicklispのクライアントを使わない。
  `quicklisp.lock.json`の32リリースをURLとSHA-256で取得し、ASDFで読み込む。
  取得した配布物は、ライセンスとソースとして`sbcl/sources/`に残す。
- 読み込んだシステムは変更不可として登録するので、提出の`require`は何もせず、ディスクを探さない。
  `ql:quickload`はなく、書くとCEになる。
- GCの間隔は、既定ではヒープが51 MiB増えるごとである。
  64 MiBの上限では、短命なデータを多く作るプログラムがMLEになる（2 GBを作っては捨てるプログラムで確認した）。
  そこで`sandbox.py`が`SBCL_BYTES_CONSED_BETWEEN_GCS`を渡し、イメージの初期化フックがそれを読む。
  値はコンパイルで51 MiB、対話用ジャッジで25 MiB、提出ではメモリ上限に比例する（512 MiBで51 MiB、64 MiBで6 MiB）。
  64 MiBで同じプログラムを動かすと、ピークは26 MiBだった。
- `LD_LIBRARY_PATH`に`addition-native/lib`を入れる。
  イメージは起動のたびに、libgmp、GSL、libffiを名前で開く。

入れたライブラリは次のとおりである。

- SBCL 2.6.10付属のcontrib: sb-gmp、sb-queue、sb-rotate-byte、sb-simd。
- Quicklisp 2026-01-01: cl-ppcre、gsll、iterate、pileup、queues（simple-queue、priority-queue、simple-cqueue、priority-cqueueを含む）、str、trees、trivia。
- gsllは、設計では条件1に当たる見込みだったが入れた。
  実行時に開くlibgsl、libgslcblas、libffiが、`addition-native/lib`に既にあるからである。
  ビルドには、gcc、libc6-dev、libgsl-dev、libffi-dev、pkg-configが要る。
- gsllの依存のuiop 3.3.7が、SBCL 2.6.10付属のUIOP 3.3.1をイメージの中で置き換える。
  Quicklispで読み込んだときと同じである。
- Quicklispの配布の日付を変えるときは、`libraries.json`の`quicklisp`と`quicklisp.lock.json`を一緒に変える。

外したライブラリは次の2つである。

| ライブラリ | 理由 |
| --- | --- |
| fast-generic-functions | SBCL 2.6.10で消えた`sb-pcl::check-applicable-keywords`を参照し、読み込みがSB-PCLのパッケージロックに違反する。Quicklisp 2026-01-01の版は上流の最新（2025-03-13）と同じである。原因はSBCLとの非互換で、`excluded.json`では最も近い条件4に分けた |
| sb-mpfr | libmpfrが`addition-native/lib`にない（条件1） |

### F#

- コンパイルは`dotnet fsharp-tools/fsc.dll @fsharp-tools/compile.args`で行い、MSBuildもrestoreも使わない。
- `compile.args`はビルドが作る。
  `--optimize+`、`--nocopyfsharpcore`などの指定と、参照するDLLを並べる。
  参照するのは、配布済みの.NET 10.0.12の参照アセンブリ167個と、`fsharp-libs`のDLLである。
- 実行はC#と同じ`dotnet /box/main.dll`である。
  `fsharp-libs`の`main.runtimeconfig.json`と8個のDLLを、ケースごとにボックスへ複製する。
  `main.deps.json`は置かない。ないと、ホストはアプリのディレクトリのDLLをすべて読み込む。
- 複製は1ケースあたり20.7 MB（FSharpPlus.dllだけで11 MB）で、ローカルでは約10 msかかる（C#は1.7 MBで約1 ms）。
  計測時間の外だが、ケースごとの経過時間とディスクへの書き込みが増える。
  実機では、複製だけの時間は測っていない。
- FSharp.CoreはSDKに入っているReadyToRun版（10.1.401）を使う。
  NuGetの版と同じ番号で、Hello Worldの起動が約8 ms速い。
- 環境変数はC#と同じで、`DOTNET_EnableWriteXorExecute=0`を含む（[C#の変更](#cの変更)）。
- GCのヒープの上限もC#と同じく、メモリ上限の3/8（512 MiBで192 MiB、64 MiBで24 MiB）である。
  マネージドヒープを使い切るとOutOfMemoryExceptionで止まり、MLEではなくREになる。
  Javaのヒープ上限と同じ扱いである。
  `memory`のfixtureはアンマネージドのメモリでMLEを確かめ、F#だけの`heap`のfixtureがREを確かめる。
- コンパイルでは、開けるファイル数をC#と同じ256にする。
  64ではfscが「Out of memory.」で止まる。
- メインスレッドのスタックには上限がない。
  isolateは`--stack`を渡さないとスタックを無制限にし、`run_args`は渡さない。
- ワーカーにlibicu74が要る。
  `judge/deploy/install.sh`で入る。
- `fsharp-tools`は、SDKの`FSharp/`をそのまま置いたものである（fsiやMSBuildのtargetsも含む70 MB）。
  削ることはできる。
- F# 11（FSharp.Core 11.0.101）は.NET 11を必要とするので使わない。

ライブラリは`main.fsproj`と`packages.lock.json`で固定し、nuget.orgから`--locked-mode`で取得する。
推移的な依存はない。

| ライブラリ | 版 |
| --- | --- |
| FSharp.Core | 10.1.401（SDKの版） |
| FSharpPlus | 1.9.1 |
| FSharpx.Collections | 3.1.0 |
| FSharpx.Extras | 3.3.0 |
| FsToolkit.ErrorHandling | 5.2.0（6.0.0はベータ） |
| MathNet.Numerics | 5.0.0（C#と同じ） |
| MathNet.Numerics.FSharp | 5.0.0 |
| ac-library-csharp | 4.1.4（C#と同じ） |

- MathNet.Numericsとac-library-csharpのDLLが、C#の`dotnet-libs`とバイト単位で同じことを、ビルドが確かめる。
- `runtimes.py`の`files`は、固定したパッケージ1つにつきDLLを1つ並べる。
  推移的な依存が増えるとビルドが止まるので、`files`にも足す。
  `files`とロックが合うことは、テストが確かめる。
- 外したライブラリはない（`excluded.json`は`{}`）。

### Gleam

コンパイルは`sh gleam/compile.sh`で、次の順に行う。

1. ひな形`gleam-project`の`gleam.toml`を`/box/project`へ複製し、`/box/main.gleam`を`src/main.gleam`に置く。
2. `gleam compile-package --target erlang`を実行する。
   依存は、ひな形の`build/dev/erlang`にあるコンパイル済みのものを`--lib`でその場で読む。
   コンパイルするのは提出のモジュールだけである。
3. `beam_lib`で`main/0`があるかを確かめ、なければ「main.gleam must define pub fn main()」でCEにする（約135 ms）。
4. `main.beam`を`/box/main.beam`へ置く。

- `gleam build`は使わない。
  `gleam build`はビルドのディレクトリを`flock`でロックするが、isolateはGoのコンパイル以外で`flock`を拒む（`ENOSYS`）。
  2026年11月18日の実機smokeでは、`gleam build`を使っていた版がこのロックでCEになった。
  `compile-package`はロックを取らず、ひな形の`build/`をボックスへ複製する必要もない。
- ローカルの検証は、isolateと同じ制限（`flock`、ロックの`fcntl`、`keyctl`、`io_uring_setup`を拒むseccomp）をコンテナに付けて行う。
  11月15日の検証はこの制限を付けておらず、ロックの失敗を見つけられなかった。
- `compile.sh`は`HOME`を設定せず、サンドボックスの`HOME=/box`に頼る。
- gleamは、生成したErlangをescriptでコンパイルする。
  そのため`ERL_FLAGS`で、実行と同じスケジューラーの指定と`+JMsingle true`を渡す。
- 成果物の`main.beam`は、生成したJavaScriptと同じ`generated-source`の仕組み（`compile_output`と`program`）で取り出す。
  シンボリックリンクとディレクトリは拒否し、`sandbox.py`は変えていない。

実行は`erl … -pa /box -pa gleam-project/ebin -eval 'judge@@main:run(main)' -extra`である。

- `judge@@main`は、gleamがパッケージに生成する入口のモジュールである。
  標準入力をバイナリにし、panicで終了コード1にする。
- 判定用コードのファイルは`-extra`の後に付くので、`init:get_plain_arguments()`にはそれだけが入る。
- `gleam-project/ebin`は、全依存のBEAMファイル（74個）を1つにまとめたディレクトリである。
  依存ごとに`-pa`を17個並べると、erlはモジュールを読み込むたびに全部を探すので、起動が約50 ms遅くなる。

実行の指定と理由は次のとおりである（ローカル、`--cpus=1`）。

| 指定 | 理由 |
| --- | --- |
| `+S 1:1 +SDcpu 1:1 +SDio 1 +A 1` | 既定ではCPUの数だけスレッドを作り、64プロセスの上限で起動に失敗する（「Failed to create aux thread」） |
| `+sbwt none +sbwtdcpu none +sbwtdio none` | busy waitをやめる。起動と`io:get_line`が速くなり、対話の待ちでCPU時間を使わない。1行ずつの出力は約20%遅くなる |
| `-mode minimal -boot no_dot_erlang` | 分散などを起動しない（`erlc`と同じ指定）。何もしないプログラムの起動が229〜235 msから196〜201 msになった |
| `+JMsingle true` | 必須である。JITの既定の二重写像はファイルサイズの上限より大きいmemfdを作り、起動時に`SIGXFSZ`（終了コード153）で止まる |
| `+P 262144` | 既定の$2^{20}$のプロセス表は常駐する。Hello Worldの使用量が48.4 MBから36.0 MBになる。同時に動かせるプロセスは262,144までで、超えると`system_limit`でREになる |
| `+MMmcs 1` | 既定では解放したセグメントを10個まで保持し、伸び続けるヒープのピークが2〜3倍になる。1にすると、`dict.insert`を$10^6$回するプログラムのピークが264 MiBから123 MiBになった。作っては捨てる処理は最大で約10%遅い |
| `ERL_CRASH_DUMP_SECONDS=0` | クラッシュダンプを`/box`に書かない。大きなダンプはファイルサイズの上限に届き得る |

- `-noinput`は使わない。
  `io:get_line`が`{error,terminated}`になる。
- 最終の指定で、何もしないプログラムの起動はCPU 147 msである。
- $10^6$段の非末尾再帰は約85 MiBを使う。
  スタックはプロセスのヒープの上に伸びるからである。
  64 MiBではMLEになり、$4 \times 10^5$段までは動く。
- `LD_LIBRARY_PATH`に`addition-native/lib`を入れる。
  `beam.smp`はlibtinfo、libz、libstdc++、libgcc_sを使い、新しく要るのはlibtinfo.so.6だけである。
  `finish`がこれを`addition-native/lib`へ複製する。
  ハッシュ（Ubuntuの`libtinfo6 6.4+20240113-1ubuntu2.2`）は`native-library-sha256.json`に先に書いてあり、`finish`を実行するまで照合されない。
- `finish`がlddで調べるのは`beam.smp`だけである。
  OTPのNIF（`crypto.so`など）が要るライブラリは調べていない。
- ビルドの確認は、ネットワークを使わないことを、届かないHTTPプロキシで確かめる。
  既定のコンテナでは`unshare -n`が使えないからである。

ライブラリは`gleam.toml`と`manifest.toml`で固定する。
ビルドは、Hexの各tarballのSHA-256も`manifest.toml`のouter checksumと照らし合わせる。

| ライブラリ | 版 |
| --- | --- |
| bidict | 1.0.0 |
| bigdecimal | 1.4.0（依存のbigi 4.1.1も入る） |
| bitsandbobs | 1.1.0 |
| dijkstra | 1.0.0 |
| gleam_community_maths | 2.0.1（最新の2.0.2は`gleam_stdlib` 1.0以上が要る） |
| gleam_deque | 1.0.0 |
| gleam_regexp | 1.1.1 |
| gleam_stdlib | 0.71.0（最新は1.0.5） |
| gleam_yielder | 1.1.0 |
| gleamy_structures | 1.3.0 |
| glearray | 2.1.2 |
| ieee_float | 1.6.0（2.0系は`gleam_stdlib` 1.0以上が要る） |
| iv | 1.4.4 |
| stdin | 2.0.2 |
| trie_again | 1.1.4 |

- `gleam_stdlib`が0.71.0なのは、最新の`stdin` 2.0.2が1.0未満にしか対応しないからである。
  `stdin`は必須なので、`gleam_stdlib`の側を下げた。
  1.x向けの例の一部（`list.range`、`io.debug`）は動かない。
- 外したライブラリはない（`excluded.json`は`{}`）。
  必須の`gleam_stdlib`、`stdin`、`gleam_yielder`が入っているので、公開できる。
- GleamとOTPの配布物にはライセンスのファイルがない。
  dijkstra、gleam_deque、gleam_regexp、gleam_yielder、stdinにもなく、それぞれの`gleam.toml`のライセンスの欄だけがある。

$2 \times 10^5$行の入出力は、ローカルで次のとおりだった（CPU時間、起動の約0.15秒を含む）。

| 処理 | CPU時間 |
| --- | --- |
| `stdin.read_lines()`と`gleam_yielder`で整数を読んで足す（AtCoderの方法） | 1.88〜1.92秒 |
| `io:get_chars`で64 KiBずつまとめて読み、`string.split_once`で分ける | 0.46秒 |
| `io.println`を1行ごとに呼ぶ | 10.0〜10.4秒 |
| `string.join`でつなぎ、`io.println`を1回呼ぶ | 0.22〜0.23秒 |

`io:get_line`と`io:put_chars`は、1回ごとに標準入出力の中継のプロセスを通る。
速い読み方と書き方は、「使える言語」のページに書いた。

### Fix

コンパイルは`sh fix/compile.sh`で、次の順に行う。

1. `/box/project`を作り、ひな形`fix-project`を`cp -R --preserve=timestamps`で複製する。
   `/box/project`が既にあれば失敗する。
2. `/box/main.fix`を`main.fix`として置く。
3. `fix build -O max -o /box/main`を実行する。

- 提出から入るのは`main.fix`だけで、`fixproj.toml`、ロック、依存は運用側のひな形のものである。
- 複製は36 MiB、1,720ファイルで、ローカルでは50〜130 msかかる。
  fixはキャッシュをプロジェクトの中に書き、シンボリックリンクの`.fixlang`を拒むので、複製が要る。
  `/opt`と`/box`は別のマウントなので、ハードリンクも使えない。
- 更新時刻を引き継ぐのは、4つのライブラリ（cp-library、minilib-common、minilib-text、time）の`preliminary_commands`のためである。
  fixはビルドのたびに`make -s lib.o`を実行し、これは`lib.o`が`lib.c`より新しい間だけ何もしない。
  1回のコンパイルで`make`を8回呼ぶ。
- サンドボックスの中で`/usr/bin/make`が要る。
  ワーカーには`judge/deploy/install.sh`の`build-essential`で入る。
  実機の3台で、Fixの全fixtureが通った。
- `PATH`の先頭に既存のGCC 16（`/opt/judge-runtimes/gcc/bin`）を置く。
  fixは、実行時ライブラリのコンパイルとリンクに`PATH`のgccを使う。
- gmp-fixは`-lgmp`でリンクする。
  ワーカーにはリンク用の名前の`libgmp.so`がないので、ひな形の`library_paths`に`addition-native/lib`を書き、実行時もそこから読む。
- ひな形には`preliminary_commands`を書かない。
  `fix build`はプロジェクトのコマンドを実行するからである。
  テストが、ひな形にないことと、`files`が`main.fix`だけであることを確かめる。
- ビルドは全ライブラリの全モジュール（131個）をimportするプログラムを1回ビルドし、型検査のキャッシュ（25 MB）を残す。
  キャッシュがないと、Hello Worldのコンパイルに6.8秒かかる。
- fixの既定どおり、ホストのCPUの機能に合わせたコードを作る。
  コンパイルと実行は同じワーカーで行い、判定用コードのキャッシュもワーカーごとなので、いまは問題ない。
  成果物を別のCPUのホストで使うようになったら見直す。
- コード生成は、128関数ごとの単位に1スレッドを同時に起動する。
  ローカルで最大のfixtureは約11単位で、2 CPUでは最大7タスクだった。
  約7,000関数の巨大なプログラムは`--processes=64`に届き、CEになり得る。
  ひな形の`cu_size = "inf"`で抑えられるが、既定のままにした。
- 実行時の検査（配列の範囲、`undefined`、`as_`）は有効のままで、失敗はREになる。
  `--no-runtime-check`にするかは、利用者が決める。
- 実行は`/box/main`である。
  `LD_LIBRARY_PATH`に`addition-native/lib`を入れ、libgmpをそこから読む。
- `fix`の実行ファイルはlibzstd.so.1を使う。
  `finish`がこれを`addition-native/lib`へ複製する（Ubuntuの`libzstd1 1.5.5+dfsg2-2build1.1`、ハッシュは先に書いてある）。
  そのため、`LD_LIBRARY_PATH`に`addition-native/lib`を入れる言語（Haskell、Nibbles、CRuby、TruffleRuby、Brainfuck、Whitespace、SBCL、Gleam、Fix）で、libzstd.so.1を使うものはホストではなくこの複製を読み込む。
  libtinfo.so.6も同じである。
  OSの更新でホストのパッケージが新しくなっても、この複製は変わらない。

ライブラリは24個で、版はすべて構築した日に使える最新である。

- binary-heap 0.2.1、bool-array 0.2.0、character 1.0.1、cp-library 0.16.0、gmp-fix 0.12.0、hash 1.1.3、hashmap 2.2.0、hashset 2.1.0、math 2.0.2、random 1.1.3、ring-buffer 0.1.2、time 2.0.1。
- minilib-app 0.9.0、minilib-binary 0.8.0、minilib-collection 0.10.0、minilib-common 0.15.2、minilib-comonad 0.8.0、minilib-crypto 0.8.0、minilib-json 0.8.0、minilib-math 0.10.0、minilib-monad 0.13.0、minilib-random 0.9.0、minilib-text 0.11.1、minilib-xml 0.8.0。
- `fixdeps.lock`でgitのコミットに固定し、`fixdeps.sha256.json`で`.git`を除いた木のSHA-256にも固定する。
  このSHA-256はパスと内容だけを見て、権限は見ない。
  ビルドは、各`.git/HEAD`がロックのコミットであることも確かめる。
- `.git`は残す。
  `fix build`が各HEADを確かめるからである。
- ビルドは、GitHubの24リポジトリを履歴ごとcloneする（`.git`は合わせて9 MB）。
  リポジトリが消えると、構築し直せない。
- 各ライブラリのLICENSEは`fix-project/.fixlang/deps/`の下にある。
  `fix`の配布物は実行ファイルだけでライセンスのファイルがなく、ロックにMITと書いてある。

使うとコンパイルが長くなるライブラリがある（ローカル、`-O max`、CPU時間）。

| 使うライブラリ | コンパイル |
| --- | --- |
| json、xml、app以外の1つ（20個で測った） | 1.17〜1.81秒 |
| json、xml、app以外の21個すべて | 4.1秒 |
| minilib-xml | 5.6秒 |
| minilib-app | 7.8秒 |
| minilib-json | 8.1秒 |
| regexp（外した） | 29.5秒、690 MiB |
| 24個すべて | 28.0秒 |

- regexpは、上限の30秒に届くので外した（`excluded.json`）。
  `-O basic`では12.4秒になるが、実行が約4倍遅くなる。
- 1つのfixtureで24個すべてを使うと間に合わないので、`libraries`を4つに分けた。
  `libraries`はjson、xml、app以外の21個を使い、`libraries-json`、`libraries-xml`、`libraries-app`はそれぞれ1つを使う。
  最も長い`libraries-app`は8.8秒である。
- 実機では、3つとも上限の30秒に収まった。
  コンパイルと2回の実行の合計は、`libraries-json`が13.3〜14.6秒、`libraries-xml`が9.1〜11.5秒、`libraries-app`が13.1〜13.3秒だった。

### C#の変更

2026年11月15日に、利用者の依頼でC#の環境変数に`DOTNET_EnableWriteXorExecute=0`を加えた（コミット`96dba09`）。
既存の言語の`compile`、`run`、`env`を変えたのは、これだけである。

- W^Xが有効だと、.NETはJITのコードを二重に写像するmemfdを使い、その大きさはファイルサイズの上限で決まる。
  isolateの`--fsize`（コンパイル時32 MiB、実行時16 MiB）が、JITのコードの上限になる。
- cscはHello Worldで17〜20 MiBを使い、余裕が少ない。
  F#のfscは21〜28 MiBを使い、超えるとコンパイラが落ちてCEに見える。
- コンパイルでも実行でも無効にする。
  ローカルでは、F#のコンパイルと実行の時間は変わらず、C#の6つのfixtureがコンテナで合格した。
- F#の環境変数はC#の写しである。
  テストが、C#とF#の`run_args`が同じであることを確かめる。
- C#の環境変数が変わるので、runtime digestが変わった。
  2026年11月18日の配布で、C#も実機の3台でsmokeに合格した。

### ローカル検証

2026年11月15日に、言語ごとにステップを共有のステージ（`runtime-goose.tar.gz`を展開したもの）で実行し、Ubuntu 24.04のコンテナで提出と同じコマンドを確かめた。

- コンテナは`--network=none --cpus=1 --pids-limit=64`で、開けるファイル数とファイルサイズの上限は`run_args`の値に合わせた。
  メモリはコンパイルで1 GiB、実行で512 MiBである。
- 全fixtureが期待どおりになった。
  共通の13個に加え、F#の`heap`とFixのライブラリの3つも含む。
  各fixtureを新しいボックスで2回ずつ実行した。
- パイプ越しの提出、4つのファイル引数を受け取るinteractor、checker、判定用コードの引数の読み方も確かめた。
- F#、Gleam、Fixでは、コンパイルと実行が`/box`の外に何も書かないことも確かめた。

| 言語 | Hello Worldのコンパイル | Hello Worldの実行 | 64 MiBの上限 | $10^6$段の再帰 |
| --- | --- | --- | --- | --- |
| Common Lisp | 14〜17 ms | 9〜11 ms | 動く（ピーク5 MiB） | 動く（スタック約30 MB） |
| F# | 2.40〜2.62秒 | 42〜54 ms | 動く（ピーク6〜7 MiB） | 動く（ピーク36〜37 MiB） |
| Gleam | CPU 604〜667 ms | CPU 141〜166 ms | 動く（ピーク24 MiB） | ピーク85 MiB。64 MiBではMLE |
| Fix | CPU 1.29〜1.40秒 | CPU 0〜1 ms | 動く（ピーク4〜5 MiB） | 動く（ピーク32 MiB） |

- Common LispとF#の時間は経過時間、GleamとFixはcgroupのCPU時間である。
- F#の64 MiBの値は、isolateと同じく、ボックスのファイルをcgroupの外から置いたときのものである。
- 実機の値は[実機の配布](#実機の配布)にある。
- これらは実機のisolate内での判定検証や公開判定を代替しない。

2026年11月18日に、下の手順で作った`runtime-functional.tar.gz`（SHA-256 `98d7ce12c4edc28237793784a00ae1fb8ad6e8fb4c68817afbcda594daf3d1a4`）のツリーで、同じ条件の検証をやり直した。

- 元のツリー（`runtime-goose.tar.gz`）との差は、4言語の8つのディレクトリ、`addition-native/lib`の`libtinfo.so.6`と`libzstd.so.1`、`build-manifest/additions`の4ファイルだけだった（`diff -rq --no-dereference`）。
- 4言語の全fixtureと、C#の6つのfixtureが期待どおりになった。
- `addition-native/lib`を使う既存の言語（Haskell、Ruby、TruffleRuby、Nibbles、Brainfuck、Whitespace）のfixtureも通した。
  Nibblesの`output-stderr`だけはREになったが、元のツリーでも同じである。
  検証に使ったコンテナは、標準エラー出力の量の上限を再現しない。
- Hello Worldは、4言語とも実行時のメモリを64 MiBにしても動いた。
- 時間はほかの処理と並行して測ったので、上の表は11月15日の値のままにした。
- この配布物は、実機smokeでGleamがCEになった（[Gleam](#gleam)の節）。
  `compile.sh`を直して同じ手順で作り直した配布物のSHA-256は、`41680b3e5b5399146859969d8913ff0045611b70404fec277d8f59b8c1c172fd`である。
  作り直しの前後の差は、4言語のディレクトリの中の生成物（gitのpack、型のキャッシュ、SBCLのイメージなど）と`build-manifest`だけだった。
  作り直した配布物では、isolateと同じシステムコールの制限を付けたコンテナで、4言語の全fixtureとC#の6つのfixtureが期待どおりになった。
  Gleamのコンパイルは、Hello WorldでCPU約0.5秒である。

$2 \times 10^5$行の整数を読んで和を出す時間は、次のとおりである（CPU時間、2回ずつ）。

| 言語 | 読み方 | CPU時間 | ピーク |
| --- | --- | --- | --- |
| Common Lisp | `(read)` | 70〜71 ms | 6 MiB |
| Common Lisp | `(parse-integer (read-line))` | 50〜51 ms | 10〜11 MiB |
| F# | `stdin.ReadLine()` | 74〜80 ms | 9 MiB |
| Gleam | `stdin.read_lines()` | 1.7〜2.3秒 | 30 MiB |
| Gleam | `io:get_chars`でまとめて読み、`string.split`で分ける | 0.73〜0.80秒 | 64〜65 MiB |
| Fix | `CPLib.IO::read_is` | 7〜8 ms | 5 MiB |

- 時間制限1秒を超えるのは、Gleamの`stdin.read_lines()`だけである。
  速い読み方を「使える言語」のページに書いている。

### 配布済みのランタイムへ4言語を加える手順

基にするのは、配布中の`runtime-goose.tar.gz`（SHA-256 `3ba427f14ae6b6bcbe2c89ce4bb6c3497045e0e91190df59c85fcdfed4691d3f`）である。
`runtime-current.tar.gz`はGooseより前の版なので、基にするとGooseが消える。
既存の処理系はビルドし直さない。

```sh
set -e
python3 judge/runtime/prepare-runtime-inputs.py --additions
runtime_stage=$(mktemp -d)
tar -xzf judge/.build/runtime-goose.tar.gz -C "$runtime_stage"
for name in sbcl fsharp-tools fsharp-libs erlang gleam gleam-project fix fix-project; do
  test ! -e "$runtime_stage/judge-runtimes/$name"
done
build_step() {
  step=$1
  shift
  docker run --rm -e DEBIAN_FRONTEND=noninteractive -e OWNER="$(id -u):$(id -g)" -v "$runtime_stage:/opt" \
    -v "$PWD/judge/.build/addition-inputs:/inputs/additions:ro" \
    -v "$PWD/judge/runtime/deps/additions:/build/deps:ro" \
    -v "$PWD/judge/runtime/build-runtime-additions.py:/build/build-runtime-additions.py:ro" \
    ubuntu:24.04@sha256:224a1869083a311ef3f13648a154ba79832fbef6364d31493642ca03082da254 sh -c \
    "apt-get update && apt-get install -y --no-install-recommends python3 $* &&
     python3 /build/build-runtime-additions.py $step; s=\$?; chown -R \"\$OWNER\" /opt/judge-runtimes; exit \$s"
}
build_step sbcl bzip2 ca-certificates gcc libc6-dev libgsl-dev libffi-dev pkg-config
build_step fsharp ca-certificates libicu74
build_step gleam ca-certificates
build_step fix ca-certificates libc6-dev libmpc3 binutils make
build_step finish build-essential ca-certificates curl xz-utils bzip2 unzip git pkg-config cmake libssl-dev \
  libyaml-dev libreadline-dev zlib1g-dev libffi-dev libgmp-dev libnuma-dev libncurses-dev libopenblas-dev \
  liblapack-dev libgsl-dev libglpk-dev libgeos-dev libz3-dev libicu74
tar -C "$runtime_stage" -I 'gzip -1' -cf judge/.build/runtime-functional.tar.gz judge-runtimes
rm -rf "$runtime_stage"
sha256sum judge/.build/runtime-functional.tar.gz
```

- ステップの順は`sbcl`、`fsharp`、`gleam`、`fix`、`finish`である。
- `sbcl`から`fix`までの4行は、2026年11月15日に共有のステージで実行したものと同じパッケージである。
  各ステップは30秒から1分ほどで終わった。
- `finish`のパッケージは`runtime-additions.Dockerfile`のtoolchainsと同じである。
  `finish`は`addition-native/lib`のライブラリを`native-library-sha256.json`と照らし合わせるので、Ubuntuのパッケージが更新されていると止まる。
  差をレビューしてから、ロックを更新する。
  2026年11月18日の実行では一致した。
- `finish`は4言語のディレクトリを`content-sha256.json`に加え、`beam.smp`と`fix`のlddからlibtinfo.so.6とlibzstd.so.1を`addition-native/lib`へ複製する。
  ruby-depsとtruffleruby-depsの共有ライブラリにも`strip`をかけ直す。
  4言語のディレクトリ、`build-manifest`、`addition-native/lib`に加わる2つのファイルのほかに差がないことを、`diff -r`で確かめる。
- `prepare-runtime-inputs.py --additions`は、240 MBの`dotnet.tar.gz`も取得する。
  `judge/.build/extension-inputs/dotnet.tar.gz`を先に`judge/.build/addition-inputs/`へ複製すれば、取得を省ける。
  どちらでもSHA-256を確かめる。
- 各ステップは、自分のディレクトリが既にあると失敗する（`mkdir`や`copytree`が拒む）。
  途中で失敗したら、そのステップのディレクトリだけを消してやり直す。

| ステップ | ディレクトリ |
| --- | --- |
| `sbcl` | `sbcl/` |
| `fsharp` | `fsharp-tools/`、`fsharp-libs/` |
| `gleam` | `erlang/`、`gleam/`、`gleam-project/` |
| `fix` | `fix/`、`fix-project/` |

- ステップの中でも取得がある。
  Quicklispの配布物、NuGet、Hex、GitHubのcloneである。
  Quicklispの取得（`fetch()`）は再試行しない。
  取得に失敗したら、そのステップのディレクトリを消してやり直す。
- 全体のビルド（`runtime-additions.Dockerfile`）にも4つのステップを加えた。
  ただし全体のビルドでは`sbcl`が`finish`より前に動き、`addition-native/lib`にまだGSLなどがない。
  この順序は確かめていない。

### 依存を更新するとき

`docker run`に`-e RESOLVE=1`を足すと、ステップがロックを解決し直す。
`deps/`は読み取り専用でマウントするので、解決したロックはツリーの各言語のディレクトリに書かれる。
手で`judge/runtime/deps/additions/`へ戻し、レビューしてから、新しいステージで`RESOLVE`なしにビルドして確かめる。

| ステップ | 書かれるファイル | 戻す先 |
| --- | --- | --- |
| `sbcl` | `sbcl/quicklisp.lock.json` | `sbcl/quicklisp.lock.json` |
| `fsharp` | `fsharp-tools/packages.lock.json` | `fsharp/packages.lock.json` |
| `gleam` | `gleam-project/manifest.toml` | `gleam/manifest.toml` |
| `fix` | `fix-project/fixdeps.lock`、`fix/fixdeps.sha256.json` | `fix/fixdeps.lock`、`fix/fixdeps.sha256.json` |

- 解決にはネットワークが要る。
  Fixは`fix deps update`でレジストリを読む。
- 入れるライブラリは、Common Lispは`libraries.json`、F#は`main.fsproj`、Gleamは`gleam.toml`、Fixは`fixproj.toml`で変える。
- Fixのライブラリは`fix deps add name@=version`で足す。
  `fixproj.toml`に`preliminary_commands`を書かない。

### 実機の配布

2026年11月18日に`rolling`（`judge/.build/rolling-20261118T030359Z`）で全3台へ配布し、4言語を公開した。

- workerの配布物は`RUNTIME_ARCHIVE=.build/runtime-functional.tar.gz bash judge/build-assets.sh`で作った（SHA-256 `f4cf4fde34e385ef9b17abbaad2569345c421b17669dae248d3b12cf4be82f8d`）。
  次の配布物も、`runtime-functional.tar.gz`を元にする。
- `rollout.json`の`runtimes`は公開中の28個のままにし、`publish_runtimes`に4つの公開IDを加えた32個を書いた。
  APIとWebは、4言語に対応した版を先にGitHub Actionsで配布した。
- 先行台と残りの2台の両方で、C#と4言語を含む32言語の実機smokeに合格した。
  runtime digestは`sha256:e557c9165795b71a8b3c90404928b7e4bcbc673b01e5223bd3ff17a555a38ea1`である。
- レーンの切り替え（aからb）は計測できた。
  最大の待ちは692 ms、切り替え前の基準は629.5 ms、拒否とJEは0件だった。
- 残りの2台の最初のsmokeは、1台が1件のJEで不合格になった。
  TruffleRubyのライブラリ用のfixture（`library-containers`）を対話用ジャッジとして動かす項目である。
  対話用ジャッジの上限はCPU 5秒で、この項目は合格した回でも2ケースに5.5〜8.7秒かかっている。
  同じdigestのほかの2台は同じ項目に合格していて、失敗した`verify-rest`を退避して再開すると、この台も合格した。

実機smokeの記録から、標準入力を読んで答えるfixture（`stdin`）にかかった時間を取った。
コンパイル1回と実行2回の合計で、3台の値である。

| 言語 | コンパイルと2回の実行の合計 |
| --- | --- |
| Common Lisp | 0.41〜0.44秒 |
| F# | 4.69〜4.97秒 |
| Gleam | 1.61〜1.68秒 |
| Fix | 4.46〜5.13秒 |

- 4言語とも、合計が公開の条件（Hello Worldのコンパイルが10秒以内）に収まった。
- コンパイルだけの時間、Gleamの起動のCPU時間、F#のDLLの複製の時間は、実機では分けて測っていない。
  「使える言語」のページの約0.15秒（Gleamの起動）は、ローカルの値のままである。

## Kizuの追加

`kizu025`は[Kizu](https://github.com/kizu-lang/kizu)のv0.25.0である。
公式のLinux x64配布物をSHA-256で固定し、`/opt/judge-runtimes/kizu`へ展開する。
残すのはコンパイラの`bin/kizu`と標準ライブラリの`lib/kizu/std`である。
ブラウザ向けのモジュール読み込み（`lib/kizu/browser`）と、配布物のコンパイラ自身のビルド記録（`bin/kizu.kizu-build.json`）は、ネイティブのビルドで使わないので展開後に削除する。
`bin/kizu`が動的にリンクするのはlibcとlibmだけである。
v0.22.0から、`lib/kizu/`に`std/`と並べて置いたパッケージ（`<名前>/kizu.toml`）は、提出から`import <名前>::…`で使える（[kizu-lang/kizu#2291](https://github.com/kizu-lang/kizu/pull/2291)）。
コンパイラはそのディレクトリに書き込まず、提出がimportしたときだけ読む。
今は`std`だけを置く。

コンパイルは`kizu build --target native --opt /box/main.kizu -o /box/main`で行う。
kizuはオブジェクトファイルまでを自分で作り、リンクだけをホストの`/usr/bin/ld`に任せる。
リンクには`build-essential`のcrtファイル（`Scrt1.o`、`crti.o`、GCC 13の`crtbeginS.o`など）、`libgcc.a`、libcを使う。
RustがホストのGCCでリンクするのと同じ形で、workerは`install.sh`で`build-essential`を入れているため、ボックスのPATH（`/usr/bin:/bin`）のままで足りる。
`ld`が見つからないと、「Linux linking requires ld.lld or ld in PATH」でCEになる。
v0.25.0で加わった`--cpu`は指定せず、既定の`baseline`で生成する。
`baseline`の出力は、`--cpu`がなかった版と同じ命令を使う。
ほかの処理系も、ビルドしたホストのCPUに合わせた命令（`-march=native`など）を使っていない。
ビルドのキャッシュは`KIZU_CACHE_DIR=/box/kizu-cache`、中間のオブジェクトは`TMPDIR=/box`に置くので、ボックスの外に書かない。
キャッシュはファイルの置き換え（rename）で更新し、ファイルロックを使わない。
isolateが拒む`flock`やロック用の`fcntl`を使わないため、Goのような`--syscalls`の例外は要らない。

`print`はC stdioのバッファを通して書き、標準入力を読む前にもフラッシュしない。
ユーザーのコードから`print`のバッファをフラッシュする関数もない。
インタラクティブ問題では`std::io::stdout_writer()`に書いて`flush`を呼ぶ必要があり、smokeの`interactive`と`response`もこの書き方にした。
`print`で書いた出力は、異常終了（`std::testing::fail`、範囲外アクセス）のときに失われる。
使っていない`import`とローカル変数はコンパイルエラーになる。

### Kizu 0.35.0 を追加する

[公式の v0.35.0](https://github.com/kizu-lang/kizu/releases/tag/v0.35.0) を `kizu035` として追加する。
配布物は `runtime-addition-sources.lock.json` の `kizu035.tar.gz` で固定する。
`kizu025` のコンパイラと標準ライブラリは従来の `kizu/` に残し、新版だけ `kizu035/` に展開する。
新規ビルドでは `runtime-additions.Dockerfile` が両方を作る。

既存のアーカイブに追加する場合は、下記の v0.25.0 の手順と同じ `kizu-runtime-builder:local` を用意して次を実行する。
元のアーカイブの SHA-256 は `7fe6fe4de8f1d565c78a8b69000b950ff2ac32cd3ebc6e573e35aa225e073599` である。

```sh
set -e
python3 judge/runtime/prepare-runtime-inputs.py --additions
runtime_stage=$(mktemp -d)
tar -xzf judge/.build/runtime-kizu025.tar.gz -C "$runtime_stage"
test -x "$runtime_stage/judge-runtimes/kizu/bin/kizu"
docker run --rm --network=none -e OWNER="$(id -u):$(id -g)" -v "$runtime_stage:/opt" \
  -v "$PWD/judge/.build/addition-inputs:/inputs/additions:ro" \
  -v "$PWD/judge/runtime/deps/additions:/build/deps:ro" \
  -v "$PWD/judge/runtime/build-runtime-additions.py:/build/build-runtime-additions.py:ro" \
  kizu-runtime-builder:local sh -ec \
  'python3 /build/build-runtime-additions.py kizu035
   chown -R "$OWNER" /opt/judge-runtimes/kizu035 /opt/judge-runtimes/build-manifest'
tar -C "$runtime_stage" -I 'gzip -1' -cf judge/.build/runtime-kizu035.tar.gz judge-runtimes
sha256sum judge/.build/runtime-kizu035.tar.gz
RUNTIME_ARCHIVE=.build/runtime-kizu035.tar.gz bash judge/build-assets.sh
```

2026年12月12日に作成した `runtime-kizu035.tar.gz` の SHA-256 は `fd930f941c45bb96202f9a132ddbf76bf422642f9984260b14869e3c9c732521` である。
公式 Linux amd64 配布物の SHA-256 を照合し、Ubuntu 24.04 のネットワークを切ったコンテナで検証した。
標準入力、標準ライブラリ、ファイルの後始末、対話の両側、誤答、構文エラー、実行時エラー、時間・出力・メモリの上限の11例と、拒否用チェッカーで想定した出力または終了状態を確認した。
新旧両方で標準入力の例が `1 2` に対して `3` を出し、パイプを介した対話でも正答を受け入れ、誤答を拒否した。
標準入力と配列の API が変わったので、[利用者向けの例](../../web/app/content/docs/languages.md)と検証コードは版に合わせる。

実機での検証と公開には [rolling](deployment-checks.md) を使う。`runtimes` は現在の公開一覧、`publish_runtimes` はそこに `kizu035` を足した一覧とする。
新旧が公開されている間は選んだ版で判定する。[移行の確認](runtime-version-bump.md)が終わるまで `kizu025` を外さない。

### Kizuを加える手順

基にするのは、配布中の`runtime-functional.tar.gz`（SHA-256 `41680b3e5b5399146859969d8913ff0045611b70404fec277d8f59b8c1c172fd`）である。
既存の処理系はビルドし直さない。
`kizu`ステップは、ダウンロードしたコンパイラで小さなプログラムを作って動かす。
そのため、aptでパッケージを入れたイメージを先に作り、ステップはネットワークなし（`--network=none`）で動かす。

```sh
set -e
python3 judge/runtime/prepare-runtime-inputs.py --additions
runtime_stage=$(mktemp -d)
tar -xzf judge/.build/runtime-functional.tar.gz -C "$runtime_stage"
test ! -e "$runtime_stage/judge-runtimes/kizu"
printf '%s\n' 'FROM ubuntu:24.04@sha256:224a1869083a311ef3f13648a154ba79832fbef6364d31493642ca03082da254' \
  'RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends python3 build-essential' |
  docker build -t kizu-runtime-builder:local -
docker run --rm --network=none -e OWNER="$(id -u):$(id -g)" -v "$runtime_stage:/opt" \
  -v "$PWD/judge/.build/addition-inputs:/inputs/additions:ro" \
  -v "$PWD/judge/runtime/deps/additions:/build/deps:ro" \
  -v "$PWD/judge/runtime/build-runtime-additions.py:/build/build-runtime-additions.py:ro" \
  kizu-runtime-builder:local sh -c \
  'python3 /build/build-runtime-additions.py kizu; s=$?; chown -R "$OWNER" /opt/judge-runtimes/kizu /opt/judge-runtimes/build-manifest; exit $s'
tar -C "$runtime_stage" -I 'gzip -1' -cf judge/.build/runtime-kizu025.tar.gz judge-runtimes
rm -rf "$runtime_stage"
sha256sum judge/.build/runtime-kizu025.tar.gz
```

- `kizu`ステップは、配布物のSHA-256をロックと照らし合わせてから展開する。
  `build-manifest/additions/sources.json`にKizuの固定値を書き足す。
- 最後に、提出と同じPATHとコマンドで`print(3);`のプログラムをコンパイルして実行し、`ld`やcrtファイルがないと止まる。
- `content-sha256.json`には、次に`finish`まで通したときにkizuが加わる。
  このステップだけでは書き換えない。
- `prepare-runtime-inputs.py --additions`は、240 MBの`dotnet.tar.gz`も取得する。
  `judge/.build/extension-inputs/dotnet.tar.gz`を先に`judge/.build/addition-inputs/`へ複製すれば、取得を省ける。
- 前の版の`kizu.tar.gz`が`addition-inputs/`に残っていると、`prepare-runtime-inputs.py`はチェックサムの不一致で止まる。
  別の名前に変えてから取得し直す。

2026年12月7日にこの手順で作った`runtime-kizu025.tar.gz`のSHA-256は`7fe6fe4de8f1d565c78a8b69000b950ff2ac32cd3ebc6e573e35aa225e073599`である。
元のツリーとの差は、`kizu/`と`build-manifest/additions/sources.json`（Kizuの1件）だけだった（`diff -rq --no-dereference`）。
workerの配布物は、ほかの変更と合わせてmainから`RUNTIME_ARCHIVE=.build/runtime-kizu025.tar.gz bash judge/build-assets.sh`で作る。
配布は[統合コマンドの手順](deployment-checks.md#通常は統合コマンドを使う)で行い、`rollout.json`の`publish_runtimes`に`kizu025`を加える。
全言語の実機smokeに合格してから公開する。
2026年12月8日の`rolling`で配布し、全5台の実機smokeに合格して公開した。

### Kizuのローカル検証

2026年12月7日に、上の手順で作ったツリーを`/opt`に読み取り専用で置き、Ubuntu 24.04と`build-essential`のコンテナで提出と同じコマンドと環境変数を確かめた。

- コンテナは`--network=none --cpus=1 --pids-limit=64`で、開けるファイル数、ファイルサイズ、プロセス数の上限は`run_args`の値に合わせた。
  メモリはコンパイルで1 GiB、実行で512 MiB、interactorで256 MiBである。
- isolateと同じシステムコールの制限（`flock`、ロック用の`fcntl`、`keyctl`、`io_uring_setup`、`AF_VSOCK`のソケットを拒む）を付けた。
- 11個のfixtureがすべて期待どおりになった。
  各fixtureを新しいボックスで2回コンパイルし、それぞれ新しいボックスで2回ずつ実行した。
  REは`main`が返したエラーによる終了コード1、TLEはCPU時間の上限、OLEは`SIGXFSZ`、MLEはcgroupのOOM killで止まった。
- checker（`stdin`のfixture）、拒否するchecker（`failure_program`）、生成、interactor（正しい解とC++の誤答に対して）、パイプ越しの提出（`response`）、256 MiBでのinteractorも期待どおりになった。
- コンパイルと実行は`/box`の外に何も書かなかった（`docker diff`）。
  コンパイル後のボックスには、`main`、`main.kizu-build.json`と約300 KiBの`kizu-cache/`が残る。

| 項目 | CPU時間 | ピーク |
| --- | --- | --- |
| Hello Worldのコンパイル | 0.29秒 | 46 MiB |
| fixtureのコンパイル | 0.12秒（CE）〜0.33秒 | 13〜54 MiB |
| Hello Worldの実行 | 1 ms未満 | 1.5 MiB |
| $10^6$段の再帰 | 18〜21 ms | 17 MiB |
| $2 \times 10^5$行の整数の和（`stdin`のfixture） | 5.7〜7.1 ms | 3.4〜3.6 MiB |

- ピークは子プロセスの最大RSSである。
  コンテナのcgroupの`memory.peak`は、Hello Worldのコンパイルで40 MiBだった。
- 同じ手順で測ったv0.23.0では、Hello Worldのコンパイルが1.19〜1.20秒、fixtureのコンパイルが0.91〜1.25秒だった。
  v0.25.0ではどちらも約4分の1になった。
- Hello Worldと$10^6$段の再帰は、メモリの上限を64 MiBにしても動いた。
- 再帰は`(depth(n - 1) * 31 + n) % 1000000007`の形で測った。
  `depth(n - 1) + 1`のような形は、`--opt`でループになり、スタックを使わない。
- これらは実機のisolate内での判定検証や公開判定を代替しない。

## 依存の固定

対象一覧は[AtCoder 2025年10月一覧](https://img.atcoder.jp/file/language-update/2025-10/language-list.html)から抽出し、`judge/runtime/deps/additions/catalog.json`に保存する。
追加指示によりTorch、LightGBM、Rumaleと専用の推移的依存を除外する。
LibTorchも配布しない。

公式配布物のURLとSHA-256は`judge/runtime/runtime-addition-sources.lock.json`に固定する。
npmは`package-lock.json`、JSRは`deno.lock`、Rubyは処理系別のGemfile.lock、Haskellは`cabal.project.freeze`とビルドplanを使用する。
GHC組み込みパッケージはGHC付属版を維持する。
HaskellのHackage index-stateは2026年9月18日00:00 UTCに固定し、ソースアーカイブのSHA-256も保存する。
Denoは一覧のパッケージの全公開サブパスを事前キャッシュする。
通常ビルドで最新版を再解決しない。

Ruby 4ではfiddleが標準添付から外れているため、numo-linalgの構築依存として固定導入する。
numo-openblasは自前のOpenBLASヘッダーを優先し、ビルドホスト固有のAVX命令へ固定されないようCORE2向けに構築する。
OR-Toolsのネイティブ配布物はgem側で固定されたURLとSHA-256を使用する。
TruffleRuby 40ではOR-Toolsが必要とする`rb_frame_method_id_and_class`が未実装である。
Rice 4.12と4.11.5ではGC root登録時の異常終了、4.10では当該シンボル欠落を確認した。
ユーザー承認によりTruffleRubyだけOR-Toolsを除外し、CRubyでは0.18.0を提供する。

## コンパイルと隔離

内部IDは公開IDに`-isolate`を付ける。
API形式とDBスキーマは変更しない。
JSとRubyは構文検査し、TSは型検査して型エラーをCEにする。
CRubyはベース配布物のRustでYJITを組み込み、実行時に`--yjit`で有効にする。
ビルド時にYJITの有効化を確認し、実機smokeではコードがJITコンパイルされることも検証する。
適用にはランタイムとworkerの再ビルド・配布が必要になる。
Haskellは固定パッケージDBでコンパイルし、提出時にCabalを実行しない。

スクリプトの拡張子を成果物にも保持する。
Node.jsとBun向けのTSでは、コンパイル結果のJSを成果物として保存する。
コンパイラ出力の親ディレクトリとファイルのシンボリックリンクを拒否する。
`node_modules`は読み取り専用でマウントする。
Denoのキャッシュは提出ごとのboxへ複製し、共有領域への書き込みを許可しない。
Bunの自動インストールは無効にする。

CPU、メモリ、ファイル数、ネットワークと秘密ファイルの隔離は現行条件を維持する。
VMのヒープ設定は提出用とinteractor用で分ける。
未知の言語をPythonとして扱うsmokeのフォールバックは廃止する。

実機には開発用パッケージを入れないため、Haskellがリンクに使うGSL、GLPK、BLAS、LAPACK、GMPの非バージョン付きライブラリ名も配布し、検索先を明示する。
ネイティブライブラリの実体は`native-library-sha256.json`でも照合し、通常ビルドで変更を検出したら停止する。
GEOSは`GEOS_LIBRARY_PATH`で固定配布先を指定する。
CRubyとTruffleRubyは固定gemディレクトリを`GEM_HOME`と`GEM_PATH`で直接参照し、提出ごとのBundler起動を省く。
TruffleRubyはJITを有効にした`latency`モードで実行する。
Node.js／Bun向けTypeScriptの型検査時だけファイル数上限を256とし、実行時の64は維持する。

出力上限は16 MiBのままとする。
処理系が`SIGXFSZ`や`EFBIG`を捕捉する場合にも超過を判定できるよう、OSのファイルサイズ制限には出力上限より1 KiBだけ余裕を設け、判定側は上限を超える1バイトまで読み取る。
上限ちょうどの出力を許容し、例外を捕捉しても超過が隠れないことを回帰テストで確認する。

## ビルド

```sh
python3 judge/runtime/prepare-runtime-inputs.py --additions
docker build -f judge/runtime/runtime-additions.Dockerfile -t openoj-runtime:additions judge
docker create --name openoj-additions-export openoj-runtime:additions
docker cp openoj-additions-export:/runtime.tar.gz judge/.build/runtime-additions.tar.gz
docker rm openoj-additions-export
bash judge/build-assets.sh
```

`RESOLVE=1`は依存更新時だけ使用する。
更新後のlockをレビューして保存し、通常ビルドで検証する。
ベースアーカイブはADR 0010適用版で、SHA-256は`4e28c974185c64330731c15d9a0db1504c91b6c322dec92b28ecaa4bc69adfdc`とする。

## 2026年9月18日の配置前検証

以下は最初の配布前に取得した記録である。
修正後の配布物と実環境の適用結果は[適用記録](runtime-rollout.md)に記載した。

実装コミットは`f6bb6d0`。
既存84,718ファイルの内容とシンボリックリンクがベース配布物から変わっていないことを確認した。
Python 56テスト、Goの関連テスト、Webの型検査・ビルド、Terraformの検証と8テストが成功した。
新処理系の構文・型検査と全対象ライブラリの代表操作をローカルで確認した。
Denoはisolateと同じファイルロック拒否条件でも成功し、Ruby・JS系はinteractor用のヒープ設定とファイル数上限でも検証した。
これらは実機smokeの代わりにはならず、公開判定はまだ行っていない。

| 配布物 | SHA-256 |
| --- | --- |
| `runtime-additions.tar.gz` | `67948063ce59af2da3b40b2ef3145ab2d6bf92e7d6c4ea30085ef18b9cec1b11` |
| `worker.tar.gz` | `1d68168d5b710e22a8c1772fcea18db18d03d94ac511192d9c5c0d4cb6c72e99` |

workerのスナップショット`judge-dev-before-language-additions-20260919`は、9月18日に作成して`available`を確認した。
現行Lambdaのコードと設定も非公開のローカル領域へ退避した。
worker上の古いADR 0007退避ツリーを整理し、現行ツリーを保持したまま約31 GiBの空きを確保した。

この時点のDBは`db.t4g.micro`で、適用待ちは`db.t4g.small`への変更のみだった。
DBだけを対象にしたTerraform planは追加・削除・置換がなく、PostgreSQL 17.9と20 GiB/gp3を維持する。
この時点では受付停止、DB変更、実機配置、公開は未実施だった。
配布物のS3転送は、自動承認レビューによる宛先確認を経てユーザーが明示的に許可した。
