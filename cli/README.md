# ShareOJ CLI

問題文、生成コード、テストケースをローカルで編集し、ShareOJ の下書きへ保存する Go 製 CLI です。
ビルド済みの実行ファイルをインストールでき、利用者の環境に Go は不要です。

## インストールと利用

Linux / WSL と macOS の x86_64 / arm64 に対応しています。
`curl` と `sha256sum` または `shasum` が必要です。

```sh
curl -fsSL https://www.share-oj.net/install.sh | bash
```

GitHub Releases からバイナリを取得し、SHA-256 を照合して `~/.local/bin/shareoj` に保存します。
sudo は不要です。
初回に PATH の案内が表示された場合は、表示された設定を `~/.bashrc` や `~/.zshrc` に追加し、端末を開き直してください。
同じコマンドを再実行すると最新版に更新します。
ダウンロードや検証が失敗した場合、既存のバイナリは保持します。

`login` / `pull` / `push` の成功後、1日1回まで GitHub の Latest を確認します。
新しい安定版があれば、バージョンと更新方法を標準エラー出力へ表示します。
確認は最大1秒で打ち切り、通信に失敗してもコマンドの成功・失敗には影響しません。
結果と確認日時は OS のユーザーキャッシュディレクトリ内の `shareoj/update.json` に保存します。
`guide` / `init` / `check` / `preview` / `samples` / `logout` では保存済みの情報だけで案内し、更新確認の通信は行いません。
ヘルプ、`version`、`completions`、開発ビルド（`dev`）では確認も案内も行いません。
`SHAREOJ_NO_UPDATE_CHECK=1` を設定すると、確認と案内を無効にできます。
この機能を含む CLI へ一度更新すると、以降の新版を案内できるようになります。

```sh
shareoj version
shareoj init a-plus-b
shareoj check a-plus-b
shareoj login --google
shareoj push a-plus-b
```

バージョンや保存先を指定する場合は次のように実行します。

```sh
curl -fsSL https://www.share-oj.net/install.sh | bash -s -- cli-v0.1.0
curl -fsSL https://www.share-oj.net/install.sh | SHAREOJ_INSTALL_DIR="$HOME/bin" bash
```

Windows で直接使う場合は [Releases](https://github.com/loop0919/shareoj/releases) から `shareoj-windows-amd64.exe` または `shareoj-windows-arm64.exe` を取得し、`shareoj.exe` に名前を変更してください。
削除する場合はインストール先の実行ファイルを削除します。
認証情報を削除するには、その前に `shareoj logout` を実行してください。

`login` は端末からパスワードを非表示で入力します。
メールアドレスとパスワードによるログイン、SMS / TOTP / メールの追加認証、初回パスワード変更に対応します。
初めて利用するアカウントは Web でプロフィールを登録してください。
Google アカウントを利用する場合は次のコマンドでブラウザーを開きます。

```sh
shareoj login --google
```

ブラウザーで Google 認証を完了すると CLI に戻り、トークンを保存します。
ブラウザーを自動起動できない環境では、表示された URL を同じコンピューターのブラウザーで開いてください。
`--no-browser` を指定すると自動起動を省略できます。
待機は最大 10 分で、Ctrl+C で中止できます。
ブラウザーを開く前に Web 側の CLI 対応を確認し、未配布または未設定ならエラーを表示して終了します。
MFA の新規登録は Web で行ってください。

`push` は既存の `PUT /my/problems/{id}` を利用します。
単独の問題を公開する操作は含みません。
コンテストに登録済みの問題では、既存 API の仕様に従い、保存時にコンテスト側の問題も更新されます。

| コマンド | 動作 |
| --- | --- |
| `guide` | AIエージェント向けの作問手順を表示（通信と認証は不要） |
| `guide --install-skill <codex\|claude\|all>` | 作問スキルをユーザーのスキルディレクトリへ登録 |
| `init <directory>` | 新しいディレクトリに画面と同じ問題文・解説の雛形と A + B の生成器・テスト例を作成。既存ディレクトリは上書きしない |
| `check <directory>` | TOML、ファイル、文字コード、容量、テストの対応関係を検査 |
| `preview [--no-browser] [directory]` | 問題文と解説をブラウザーでプレビュー。保存すると自動で更新 |
| `samples <directory>` | 問題文のサンプルを、サンプルのテストケースの内容に書き換える |
| `pull <problem-id> <directory>` | 自分または参加済みテスターの問題の下書きを新しいディレクトリへ取得 |
| `login [--username <email>]` | メールアドレスとパスワードでログイン |
| `login --google [--no-browser]` | ブラウザーで Google 認証を行いトークンを保存 |
| `push <directory>` | 指定されたファイルを読み、下書きを作成または更新 |
| `logout` | 接続先のローカル認証情報を削除 |
| `version` / `--version` | インストール済みのバージョンを表示 |
| `completions <bash\|zsh\|fish>` | シェルの補完スクリプトを出力 |

`check` はプログラムをコンパイルしたり実行したりしません。
言語 ID は形式のみを検査し、サーバーで利用可能かどうかや公開条件は判定しません。
生成器の実行と解答の正しさの検証は、ShareOJ の Web 画面または rime で行ってください。

### 問題文と解説をプレビューする

```sh
shareoj preview a-plus-b
```

問題ディレクトリの中なら `shareoj preview` だけで起動できます。
ブラウザーで「問題文」と「解説」を切り替えられます。
`problem.toml` の `statement` や `editorial` が指すファイルを保存すると、表示が自動で更新されます。
`editorial` を省略した場合は問題文だけを表示します。

Web と同じ Markdown の描画処理と数式フォントを CLI に同梱しています。
`::submission 提出ID` はタイトルと提出 ID を折りたたんで表示します。提出は取得しないので、コードと判定は Web のプレビューで確認してください。
画像は問題ディレクトリ内の PNG と JPEG を相対パスで指定してください。外部 URL や `/api/images/...` の画像は読み込みません。
ログインは不要で、下書きや画像を送信せずに確認できます。生成器やテストケースが未完成でも使えます。

`--no-browser` を付けるとブラウザーの自動起動を省略できます。
端末に表示された URL を同じコンピューターのブラウザーで開いてください。
プレビューを終了するには、端末で Ctrl+C を押します。

### シェルの補完

`completions` が出力するスクリプトで、コマンド、オプション、ディレクトリ、`--install-skill` などの値を Tab で補完できます。

```sh
# bash: ~/.bashrc に追加
eval "$(shareoj completions bash)"

# zsh: 保存し、~/.zshrc の compinit より前に fpath=(~/.zfunc $fpath) を追加
mkdir -p ~/.zfunc
shareoj completions zsh > ~/.zfunc/_shareoj

# fish
mkdir -p ~/.config/fish/completions
shareoj completions fish > ~/.config/fish/completions/shareoj.fish
```

設定後は端末を開き直してください。
zsh で反映されない場合は `~/.zcompdump` を削除してから開き直します。
zsh と fish では、CLI の更新でオプションが増えたら同じコマンドで保存し直します。

## AIエージェントに作問を頼む

一度、利用するエージェントのスキルを登録してください。
CodexとClaude Codeの両方に登録する場合は次のコマンドを使います。

```sh
shareoj guide --install-skill all
```

Codexだけなら `codex`、Claude Codeだけなら `claude` を指定します。
登録先はそれぞれ `~/.agents/skills/shareoj-authoring/SKILL.md` と `~/.claude/skills/shareoj-authoring/SKILL.md` です。
同じ内容なら再実行でき、内容の異なる既存ファイルは上書きしません。

新しいエージェントセッションで「ShareOJで作問して」と頼むと、作問スキルが選択候補になり、選択された場合は最初に `shareoj guide` を読みます。
たとえば「ShareOJで二分探索の問題を作問して。ローカルで検証して、下書きまで保存して」と依頼できます。
スキルの自動選択はエージェント側の判断に依存します。
選択されない場合はCodexで `$shareoj-authoring`、Claude Codeで `/shareoj-authoring` を明示するか、「最初に `shareoj guide` を読んで」と指定してください。
ローカルのスキルが使えない環境でも、CLIが実行できればガイドを直接読めます。

ガイドとスキルはCLIバイナリに同梱されます。
スキルはガイドへの入口を持ち、CLIを更新するとガイドも更新されます。
`shareoj --help` にもガイドへの案内があります。
登録を解除するには、上記の該当スキルディレクトリを削除します。

スキル配置と自動選択の仕様: [OpenAI Docs](https://learn.chatgpt.com/docs/build-skills)、[Claude Code Docs](https://code.claude.com/docs/en/skills)。

## 既存の下書きを取得

問題 ID には、Web の問題編集 URL に含まれる UUID か、問題ページの URL（`/problems/<ID>`）にある 22 文字の ID を指定します。
テスターの問題は、Web で招待を受け入れたアカウントでログインしてください。
作者・テスターとも同じコマンドを使います。

```sh
shareoj login
shareoj pull <problem-id> ./my-problem
shareoj check ./my-problem
# ファイルを編集後、取得元の下書きへ保存
shareoj push ./my-problem
```

問題文、解説、生成器、チェッカーまたはインタラクター、非公開を含む全テストケースを取得します。
コードは `input.txt`、`output.txt`、`validation.txt`、`checker.txt`、`interactor.txt`、`run_twice.txt`、`aggregator.txt` に保存し、実行言語は `problem.toml` に保持します。
テストファイルは `tests/case001.in` / `case001.out` のような連番で保存します。
元のケース名（空の名前を含む）は `[tests.names]` に記録し、ケースの順序とサンプル指定も保持します。
`samples` は元のケース名ではなく `case001` のようなファイル名の幹を指定します。
部分点の問題では `[scoring]` と `[[tests.groups]]` も書き出し、グループのケースも同じ幹で指定します。

取得先がすでに存在する場合は上書きせずエラーにします。
取得中に失敗した場合は、作成途中のディレクトリを削除します。
外部保存されたテストファイルはサイズと SHA-256 を検証します。
取得した問題 ID と版番号を `.shareoj.json` に保存するため、後続の `push` は同じ問題を更新し、他の編集と競合した場合は停止します。
再取得するときは別の新しいディレクトリを指定してください。
接続先を変える場合は `shareoj pull --api <URL> <problem-id> <directory>` または `SHAREOJ_API_URL` を使います。

## 問題ディレクトリ

```text
a-plus-b/
  problem.toml
  statement.md
  editorial.md
  input.cpp
  output.cpp
  validate.cpp
  tests/
    sample1.in
    sample1.out
```

`problem.toml` の例です。
ファイルのパスは問題ディレクトリからの相対パスで指定します。
未知の設定キーとディレクトリ外を参照するパスはエラーになります。

```toml
title = "A + B"
statement = "statement.md"
editorial = "editorial.md"
time_limit_ms = 2000
memory_limit_mb = 512
# difficulty = 1

[generators.input]
source = "input.cpp"
runtime = "cpp23-gcc"

[generators.output]
source = "output.cpp"
runtime = "cpp23-gcc"

[generators.validation]
source = "validate.cpp"
runtime = "cpp23-gcc"

[tests]
directory = "tests"
output_suffix = ".out"
samples = ["sample1"]
```

`init` と `pull` は、1 行目に `problem.toml` の [JSON Schema](../web/public/schemas/problem.schema.json) を指定する行を書きます。
[Even Better TOML](https://marketplace.visualstudio.com/items?itemName=tamasfe.even-better-toml)（VS Code）や [Tombi](https://tombi-toml.github.io/tombi/) を入れたエディタでは、キーと値を補完し、書き間違いを指摘します。
この行がない `problem.toml` では、先頭に次の 1 行を足してください。

```toml
#:schema https://www.share-oj.net/schemas/problem.schema.json
```

実行言語の候補にない ID も、形式が合っていればスキーマは受け付けます。
ファイルの有無やサンプルの一致など、ファイルを読まないと分からない誤りは `shareoj check` で確かめてください。

入力生成器はケース番号を標準入力で受け取り、1 ケースの入力を標準出力へ書きます。
出力生成器は問題の入力を読み、期待出力を書きます。
入力検証器は入力を読み、妥当なら終了コード 0 を返します。
詳細は [生成器ガイド](../web/app/content/docs/generator.md) を参照してください。

カスタム判定器は `[checker]`、対話プログラムは `[interactor]`、2ステップ用ジャッジは `[run_twice]` に同じ `source` と `runtime` を指定します。
双方向コミュニケーションでは `[interactor]` に `protocol = "communication"` を指定し、テーブルの前に `memory_limit_mb = 256` のように1〜256の値を書きます。
これらのテーブルだけ `protocol = "legacy"` または `protocol = "testlib"` を指定できます。
`testlib` は `cpp23-gcc` と `cpp23-clang` に対応し、生成器には `protocol` を指定しません。

通常判定と誤差ジャッジで半角英字の大文字と小文字を区別しない場合は、`problem.toml` の最初のテーブルより前に `ignore_case = true` と書きます。
区別する設定に戻すには `ignore_case = false` と書きます。省略すると、`push` は下書きの設定を引き継ぎます。判定コードを指定すると、この設定は解除されます。

数値の出力を誤差を許して比較する「誤差ジャッジ」は、コードを書かずに `[error_judge]` で設定します。
`[checker]`、`[interactor]`、`[run_twice]`、`[error_judge]` の4つのうち、2つ以上は同時に指定できません。
`mode` は `absolute`、`relative`、`either` のいずれかです。
`epsilon` は `"1e-1"` から `"1e-12"` までのいずれかです。
`margin_percent` は判定の余裕（パーセント）で、省略すると 0.1 になります。
値はすべて文字列で書きます。

```toml
[error_judge]
mode = "either"
epsilon = "1e-6"
margin_percent = "0.5"
```

部分点を付ける問題では、`[scoring]` に採点方式を、`[[tests.groups]]` にグループの名前、配点、ケースを指定します。

```toml
[scoring]
mode = "aggregate"

[scoring.aggregator]
source = "aggregator.cpp"
runtime = "cpp23-gcc"

[[tests.groups]]
name = "小課題1"
points = 30
cases = ["01", "02"]

[[tests.groups]]
name = "小課題2"
points = 70
cases = ["0*"]
```

`mode` は、属するケースがすべて AC のグループに配点を与える `"groups"` か、集計コードがグループごとの得点を決める `"aggregate"` です。
集計コードは `[scoring.aggregator]` に `source` と `runtime` を指定し、`protocol` は指定しません。
入出力は [判定方法ガイド](../web/app/content/docs/checkers.md) の「集計コード」を参照してください。
`cases` には `samples` と同じくファイル名の幹かパターンを指定し、1 つのケースを複数のグループに入れられます。
同じグループの複数の項目が同じケースに一致しても、1 回だけ数えます。
グループは 100 個まで、名前は 64 文字までで、前後の空白を除いて重複できません。
配点は 0 以上の整数で、満点（配点の合計）は 1〜1,000,000 点です。
`[scoring]` には `[tests]` が、`[[tests.groups]]` には `[scoring]` が必要です。
ケースのないグループと、どのグループにも属さないサンプル以外のケースは、`check` が警告します。
下書きには保存できますが、公開の条件を満たしません。

## 問題文のサンプル

`shareoj samples <directory>` は、`samples` に指定したテストケースの入出力を問題文のファイルに書き込みます。

~~~md
<!-- sample-begin: sample1 -->
## サンプル 1
### 入力
```text
1 2
```
### 出力
```text
3
```
<!-- sample-end: sample1 -->

サンプルの説明は、終わりのマーカーの後に書く。
~~~

- テストケースが正です。マーカーの間は実行のたびに作り直します。見出しの番号は元のまま保ちます。
- マーカーのないサンプルは、問題文の末尾にマーカー付きで追加します。
- 対応するサンプルのないマーカーは、そのまま残します。
- ケース名は `[tests.names]` の名前、なければファイル名の幹です。`-->` を含む名前と前後に空白のある名前は対象外です。
- マーカーのある問題文がテストケースとずれていると、`check` が警告します。`push` は問題文を書き換えません。
- 問題文にないサンプルがあるときも、`check` が警告します。マーカーの間にあるか、入力と出力がそれぞれコードブロックにあれば、問題文にあるものとして扱います。対話形式と2ステップ形式の問題は対象外です。
- Web のテストケース画面の「サンプルを問題文に追加」も同じ形式で読み書きします。

## 画像

問題文と解説では、問題ディレクトリ内の画像を相対パスで参照できます。

```md
![図](images/fig.png)
```

- `push` は参照された画像をアップロードし、保存する本文だけをそのURL（`/api/images/<id>`）に置き換えます。手元のファイルは書き換えません。
- 使えるのは PNG と JPEG で、1 枚 512 KiB、縦横 2,048 ピクセルまでです。超えるファイルは `check` と `push` がエラーにします。CLI は縮小も変換もしません。
- ファイルが見つからない参照は `check` が警告し、`push` はそのまま保存します。
- コードブロックとインラインコードの中、URL、`/` で始まるパスは置き換えません。
- アップロード済みの画像は `.shareoj.json` の `images`（ファイルの SHA-256 → URL）に記録し、同じ画像を送り直しません。Web の画像ライブラリで画像を消した場合は、この項目を削除してから `push` してください。
- `pull` は画像を取得しません。取得した本文は URL のままです。

## テストケースと rime

`tests.directory` 直下の `*.in` と同名の `*.out` を、ファイル名の順で取り込みます。
`samples` には拡張子を除いたサンプルの名前を指定します。
`samples` と `[[tests.groups]]` の `cases` には、`*`（任意の文字列）、`?`（任意の 1 文字）、`[...]`（括弧内のいずれか 1 文字、`[^...]` は括弧内以外の 1 文字）のパターンも使えます。
たとえば `samples = ["sample*"]` は、ファイル名が `sample` で始まるケースをすべてサンプルにします。
どのケースにも一致しない項目はエラーになります。
文字としての `*` `?` `[` `\` は、`'\*'` のように前に `\` を置いて指定します。
空ファイルと空白をそのまま保存します。
改行のCRLFとCRはLFに変換し、空でないファイルの末尾に改行がなければ足します。
入力と出力の片方だけがある場合はエラーになります。

テストは最大 100 件、各入力と出力は 16 MiB、合計 512 MiB までです。
64 KiB を超える本文と、JSON 内の合計が 256 KiB を超える分は、署名付き URL でアップロードします。
ファイルの検証が完了するまで下書きを更新しません。
本文とコードを含む全ファイルは UTF-8 とし、NUL は受け付けません。

rime の問題ディレクトリに `problem.toml` と問題文を追加すれば、生成済みテストを利用できます。
例えば標準の出力先が `rime-out/tests` の場合は次のように設定します。

```toml
[tests]
directory = "rime-out/tests"
output_suffix = ".diff"
samples = ["00-sample1"]
```

先に rime で生成と検証を完了し、実際の出力先とサンプル名を設定してください。
CLI は `PROJECT` / `PROBLEM` / `TESTSET` を読み込まず、rime も実行しません。
生成コードを ShareOJ に登録する場合は、ShareOJ の入出力規約に合わせて別途指定します。

## 更新と競合

初回の `push` は問題 ID を発行し、接続先と更新番号を `.shareoj.json` に記録します。
再実行は同じ ID を使います。
このファイルは問題のソースと一緒に配布せず、手元に保持してください。
`init` が作る `.gitignore` では除外しています。

`push` はタイトル、問題文、時間制限、メモリ制限を毎回更新します。
設定した生成器、解説、難易度、判定器も更新します。
省略した任意項目はサーバー側の内容を保持します。
`[tests]` を指定すると全テストをローカルの一覧に置き換え、省略すると既存テストを保持します。
空のテストディレクトリを明示すると全テストを削除します。
判定器の種類を変更した場合は、以前の種類の設定を削除します。
`[scoring]` を指定すると採点方式とグループを置き換え、省略するとサーバー側の設定を保持します。
集計コード方式で `[scoring.aggregator]` を省略した場合は、サーバー側の集計コードを保持します。
部分点の問題で `[scoring]` を省略して `[tests]` を指定すると、ケースの所属が消えるため保存せずに停止します。
一括採点に戻す操作は Web で行ってください。
部分点の設定に対応していない古い CLI は、部分点の問題に `[tests]` を push するとケースの所属を消すため、更新してから編集してください。

公開中の問題と、結果確定前のコンテストに入っている問題は、公開の条件を満たさない内容では保存できず、`incomplete_problem` で失敗します。
コンテストの開始後に採点方式とグループの名前・配点・順番を変える保存は、`problem_scoring_locked` で拒否されます。

Web 側で編集されて更新番号が変わっていれば、`push` は停止します。
Web の下書きとローカルの内容を比較して必要な変更を取り込んだ後、表示された更新番号を指定して再実行できます。

```sh
shareoj push a-plus-b --expect-version 4
```

この指定でも、確認した番号からさらに変更されていれば保存を拒否します。
通信断で保存結果が不明な場合も `.shareoj.json` を残し、同じ ID で再実行してください。
保存済みなら更新番号の競合が表示されるので、Web で内容を確認してから同じ手順で再開できます。
ロックファイル `.shareoj.lock` が異常終了後に残った場合は、他の `push` が動いていないことを確認して削除してください。

## 認証と接続先

既定の接続先は `https://api.share-oj.net` です。
`login` / `pull` / `push` / `logout` の `--api`、または環境変数 `SHAREOJ_API_URL` で変更できます。
オプションは問題 ID やディレクトリ名の前にも後にも指定できます。
`-` で始まるディレクトリ名は `--` の後に書きます。

```sh
shareoj login --api http://localhost:8080
shareoj push --api http://localhost:8080 a-plus-b
```

Google ログインで既定以外の API を使う場合は、対応する Web サイトも `--site` で指定します。

```sh
shareoj login --google --api http://localhost:8080 --site http://localhost:3000
```

Google ログインには、この変更を含む Web サーバーの配布が必要です。
既存の Cognito のクライアントシークレットと登録済みの Web コールバックを再利用するため、CLI 用のクライアント作成やコールバック URL の追加は不要です。
CLI はクライアントシークレットを持たず、PKCE の検証情報を手元だけに保持します。
ブラウザーは Web の認証コールバックから `127.0.0.1` の一時ポートへ戻り、60 秒で期限が切れる署名付き認証コードを渡します。
CLI は Web の `/api/auth/cli/exchange` でトークンへ交換し、指定された API の `/auth/me` で利用できることを確認してから保存します。
アクセストークンと更新トークンはブラウザーの URL に含めません。
SSH 先で実行する場合はローカル受信ポートへの転送が必要になるため、通常はブラウザーと CLI を同じコンピューターで使ってください。
WSL や Docker を使う場合も、ホスト側のブラウザーから CLI の `127.0.0.1` の受信ポートへ到達できる構成が必要です。
Google 認証後に通常のマイページへ移る場合は CLI に通知されていません。
Web の配布と、使用している CLI バイナリが最新かどうかを確認してください。

認証情報は OS のユーザー設定ディレクトリ内の `shareoj/` に、接続先ごとに保存します。
Linux では通常 `~/.config/shareoj/` です。
`SHAREOJ_CONFIG_DIR` で保存先を変更できます。
POSIX 環境のファイル権限は `0600` で、トークンは有効期限に応じて更新します。
パスワードは保存しません。

自動化では `SHAREOJ_ACCESS_TOKEN` に Cognito のアクセストークンを設定できます。
ID トークンは使えません。
この環境変数は保存済みトークンより優先し、期限切れ時の更新は呼び出し側が行います。
`logout` は環境変数を変更せず、サーバー上のセッションも失効させません。
HTTPS を必須とし、ローカル開発用の `localhost` / `127.0.0.1` / `::1` のみ HTTP を許可します。

## 検証と配布

ソースからビルドする場合は Go 1.26 以降を使用し、`cli/` で実行します。

```sh
go test ./...
go vet ./...
CGO_ENABLED=0 go build -trimpath -o shareoj .
# macOS / Apple Silicon 向けの例
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o shareoj-darwin-arm64 .
```

テストはローカルの模擬 HTTP API を使い、本番へ問題を作成しません。
ビルド時の依存は TOML パーサーと端末入力用ライブラリで、実行時に Go や Python のインストールは不要です。

Web の Markdown 描画処理やスタイルを変更したら、`web/` で `bun scripts/build-cli-preview.mjs` を実行し、
`cli/preview/` の変更も一緒にコミットしてください。CI で再生成して差分がないことを確かめます。

### リリース手順（メンテナー向け）

インストーラーは `web/public/install.sh` で、通常の Web 配布に含まれます。
最初にこの変更を main へ push し、Web の配布を完了してください。
続いて、配布するコミットに `cli-vX.Y.Z` 形式のタグを付けて push します。

```sh
git tag cli-v0.1.0
git push origin cli-v0.1.0
```

`Release CLI` ワークフローがテスト・検査後、Linux / macOS / Windows の amd64 / arm64 向けにビルドします。
全バイナリと `SHA256SUMS` のアップロード後に Release を公開し、Latest に指定します。
初回 Release が公開されるまではインストールできません。
インストーラーのバージョン省略時は GitHub の Latest を参照するため、このリポジトリの Latest は CLI の安定版に指定してください。
アップロード失敗で draft が残った場合は、その draft を削除してからワークフローを再実行します。

Web の配布前に試す場合は GitHub 上のスクリプトも使えます（バイナリの Release は必要です）。

```sh
curl -fsSL https://raw.githubusercontent.com/loop0919/shareoj/main/web/public/install.sh | bash
```
