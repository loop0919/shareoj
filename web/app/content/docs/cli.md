## できること {#overview}

作問CLI（`shareoj`）を使うと、問題文、生成コード、テストケースを手元のファイルで編集し、ShareOJの下書きに保存できます。
保存した問題の公開は、Webのエディタの「公開・応募」か、問題一覧の「問題投稿」から行います。
CLIは問題を公開したり、解答を提出したりしません。

すべての設定とオプションは、GitHubの[CLIのREADME](https://github.com/loop0919/shareoj/blob/main/cli/README.md)に書いています。

## インストールと更新 {#install}

LinuxとmacOSでは、次のコマンドでインストールします。
WSLも同じ手順です。
`curl` と、`sha256sum` または `shasum` が必要です。

```sh
curl -fsSL https://www.share-oj.net/install.sh | bash
```

`~/.local/bin/shareoj` にインストールし、sudoは不要です。
PATHの設定を案内された場合は、表示された設定をシェルの設定ファイルに追加してください。
Windowsでは、[GitHub Releases](https://github.com/loop0919/shareoj/releases) から `shareoj-windows-amd64.exe` または `shareoj-windows-arm64.exe` を取得し、`shareoj.exe` に名前を変えて使います。

更新するときは、同じインストールコマンドをもう一度実行します。
新しい版が出ていると、`login`、`pull`、`push` のあとに案内を表示します。

## シェルの補完 {#completions}

`shareoj completions` が出力するスクリプトで、コマンドやオプションをTabで補完できます。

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

設定したら、端末を開き直してください。

## ログイン {#login}

```sh
shareoj login
shareoj login --google
```

`shareoj login` はメールアドレスとパスワードでログインします。
Googleアカウントでは `--google` を付けると、ブラウザーで認証します。
初めて使うアカウントは、先にWebでプロフィールを登録してください。
ログイン情報を消すには `shareoj logout` を実行します。

## 問題を作って保存する {#workflow}

```sh
shareoj init a-plus-b
shareoj check a-plus-b
shareoj push a-plus-b
```

`init` は、問題文と解説の雛形、A + Bの生成コード、テストケースの例を入れたディレクトリを作ります。
`check` は設定ファイル、文字コード、容量、テストケースの組み合わせを検査します。
コードのコンパイルや実行はしません。
`push` は内容をShareOJの下書きに保存します。

Webで作った問題やテスターとして参加している問題は、`pull` で手元に取得できます。
問題IDには、問題ページのURL（`/problems/<ID>`）にある22文字のIDも使えます。

```sh
shareoj pull <問題ID> ./my-problem
```

取得したディレクトリで `push` すると、取得元の問題を更新します。
Webなどで先に更新されていた場合、`push` は保存せずに止まります。
内容を確かめてから、表示された更新番号を `--expect-version` に指定して再実行してください。

## 問題文と解説をプレビューする {#preview}

```sh
shareoj preview a-plus-b
```

問題ディレクトリの中では `shareoj preview` だけで起動できます。
ブラウザーで「問題文」と「解説」を切り替えられます。Markdownファイルを保存すると表示が更新されます。
`problem.toml` に `editorial` がない場合は問題文だけを表示します。

ログインや下書きの送信は不要です。数式やコードの色分けも手元で確認できます。
画像は問題ディレクトリ内のPNGとJPEGを相対パスで指定してください。外部サイトやShareOJ上の画像は取得しません。

ブラウザーを自分で開く場合は、`shareoj preview --no-browser` で表示されたURLを開いてください。
終了するときは端末でCtrl+Cを押します。

## problem.toml {#problem-toml}

問題の設定は `problem.toml` に書きます。
ファイルのパスは、問題ディレクトリからの相対パスです。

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

スペシャルジャッジは `[checker]`、インタラクティブは `[interactor]`、2ステップ形式の2ステップ用ジャッジは `[run_twice]` に `source` と `runtime` を書きます。
双方向コミュニケーションでは `[interactor]` に `protocol = "communication"` を指定し、テーブルの前に `memory_limit_mb = 256` のように1〜256の値を書きます。
testlib形式の判定コードでは、`protocol = "testlib"` も指定します。
判定コードの書き方は[判定方法の設定](/docs/checkers)を見てください。

通常判定と誤差ジャッジで半角英字の大文字と小文字を区別しない場合は、`problem.toml` の最初のテーブルより前に `ignore_case = true` と書きます。
区別する設定に戻すには `ignore_case = false` と書きます。省略すると、`push` は下書きの設定を引き継ぎます。判定コードを指定すると、この設定は解除されます。

誤差ジャッジはコードを書かず、`[error_judge]` に `mode`、`epsilon`、`margin_percent` を文字列で書きます。
`[checker]`、`[interactor]`、`[run_twice]`、`[error_judge]` の4つのうち、2つ以上は同時に指定できません。
`margin_percent` は判定の余裕（パーセント）で、省略すると 0.1 になります。

```toml
[error_judge]
mode = "either"
epsilon = "1e-6"
margin_percent = "0.5"
```

`init` と `pull` は、`problem.toml` の1行目に設定のスキーマを書きます。
[Even Better TOML](https://marketplace.visualstudio.com/items?itemName=tamasfe.even-better-toml)（VS Code）や [Tombi](https://tombi-toml.github.io/tombi/) を入れたエディタでは、キーと値を補完し、書き間違いを指摘します。
この行がない `problem.toml` では、先頭に次の1行を足してください。

```toml
#:schema https://www.share-oj.net/schemas/problem.schema.json
```

## 問題文のサンプル {#samples}

```sh
shareoj samples a-plus-b
```

`samples` は、サンプルのテストケースの入出力を問題文のファイルに書き込みます。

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

- マーカーの間は実行のたびに作り直します。問題文にないサンプルは末尾に追加します。
- マーカーのある問題文がテストケースとずれていると、`check` が警告します。
- 問題文にないサンプルがあるときも、`check` が警告します。インタラクティブ問題と2ステップ形式の問題は対象外です。
- Webの「サンプルを問題文に追加」も同じ形式で読み書きします。

## 画像 {#images}

問題文と解説では、問題ディレクトリ内の画像を相対パスで参照できます。

```md
![図](images/fig.png)
```

- `push` が画像をアップロードし、保存する本文だけをそのURLに置き換えます。手元のファイルは書き換えません。
- 使えるのはPNGとJPEGで、1枚512 KiB、縦横2,048ピクセルまでです。
- ファイルが見つからない参照は `check` が警告し、`push` はそのまま保存します。
- `pull` は画像を取得しません。取得した本文はURLのままです。

## AIエージェントに作問を頼む {#agents}

CodexやClaude Codeに、作問の手順をまとめたスキルを登録できます。

```sh
shareoj guide --install-skill all
```

Codexだけなら `codex`、Claude Codeだけなら `claude` を指定します。
登録したあと、新しいセッションで「ShareOJで作問して」と頼んでください。
`shareoj guide` を実行すると、エージェント向けの作問手順を直接読めます。
