## graphify

This project has a knowledge graph at graphify-out/ with god nodes, community structure, and cross-file relationships.

When the user types `/graphify`, use the installed graphify skill or instructions before doing anything else.

Rules:
- For codebase questions, first run `graphify query "<question>"` when graphify-out/graph.json exists. Use `graphify path "<A>" "<B>"` for relationships and `graphify explain "<concept>"` for focused concepts. These return a scoped subgraph, usually much smaller than GRAPH_REPORT.md or raw grep output.
- Dirty graphify-out/ files are expected after hooks or incremental updates; dirty graph files are not a reason to skip graphify. Only skip graphify if the task is about stale or incorrect graph output, or the user explicitly says not to use it.
- If graphify-out/wiki/index.md exists, use it for broad navigation instead of raw source browsing.
- Read graphify-out/GRAPH_REPORT.md only for broad architecture review or when query/path/explain do not surface enough context.
- After modifying code, run `graphify update .` to keep the graph current (AST-only, no API cost).

## git commit

指示を遂行してコードを変更したときは、毎度コミットをしてください。
コミットメッセージは `prefix: 対応内容` の形式にしてください。
プルリクエストのCIが`scripts/check-commits.py`で形式を確かめる。使えるprefixはそのファイルの`PREFIXES`。

## テストを減らさない

プルリクエストのCIは`scripts/test-guard.py`で、テストの数とスキップの数をベースと比べる。テストが減るか、スキップが増えると落ちる。`test.only`などのfocusは常に落ちる。
減らす理由があるときは、コミットメッセージに`Test-Guard-Override: 理由`の行を書く。
CIのAPIのテストは`REQUIRE_TEST_DATABASE`を設定しているので、DBのテストはスキップせずに失敗する。DBを使うGoのテストは`testdb.URL(t)`でURLを受け取る。

## lint

CIはGoに`golangci-lint`（gofumptを含む、設定は`api/.golangci.yml`と`cli/.golangci.yml`）、Pythonに`ruff`（設定は`ruff.toml`）を使う。Goは変更した行の指摘だけで落ちる。既存の指摘は、その行を変えるときに直す。
手元では`api`と`cli`で`golangci-lint run --new-from-rev=origin/main ./...`、ルートで`ruff check .`を実行する。golangci-lintはCIと同じv2.16.0を使う（Go 1.26で作ったものが要る）。

## 外から見える形を変えない

クライアントが頼る形は、契約ファイルとして追跡し、テストで今のコードと比べる。違えばテストが落ち、変えるときは更新したファイルの差分がPRに出る。

| 契約 | ファイル | 更新するコマンド |
| --- | --- | --- |
| APIのルートとサインインの要否 | `api/internal/httpapi/testdata/contract/routes.txt` | `go test ./internal/httpapi -run Contract -update`（`api`で） |
| 公開APIのOpenAPI | `api/internal/httpapi/testdata/contract/openapi.json` | 同上 |
| DBスキーマ | `api/internal/database/testdata/schema.txt` | `TEST_DATABASE_URL=… go test ./internal/database -run SchemaContract -update`（`api`で） |
| CLIのコマンドとオプション | `cli/testdata/contract/help.txt` | `go test -run HelpContract -update`（`cli`で） |
| BFFのルート | `web/server/contract-routes.txt` | `python3 scripts/bff-routes.py --update` |
| Webが読むAPIの応答型 | `api/internal/httpapi/testdata/contract/types.json` | `go test ./internal/httpapi -run Contract -update`（`api`で） |

`web/shared/types`のzodスキーマと手書きのTypeScriptの型は、`bun scripts/check-api-types.mjs`（`web`で）が`types.json`のGoの型と照合する。Webの型が読むフィールドをGoが送らない、送らないことがある（`omitempty`）、値の種類が違う、と落ちる。新しいzodスキーマや型は、照合するGoの型か照合しない理由をこのスクリプトに書く。照合するGoの型は`api/internal/httpapi/types_contract_test.go`の`responseTypes`に足す。

`refactor:`のコミットだけのPRは、契約ファイル、マイグレーション、`api/features/`の仕様、`scripts/adr-specs-exempt.txt`、`go.mod`・`go.sum`・`bun.lock`・`package.json`、`infra/`を変えると`scripts/refactor-guard.py`で落ちる。動作や依存を変える変更は、`feat:`、`fix:`、`build:`などの別のコミットにする。

## 振る舞いの仕様

決めた振る舞いは、`api/features/`にGherkin（日本語、`# language: ja`）で書き、`api/internal/httpapi/features_test.go`がgodogで実行する。`TEST_DATABASE_URL=… go test ./internal/httpapi -run TestFeatures`（`api`で）。シナリオごとにスキーマを作り、APIをHTTPで呼んで確かめる。

- 文に対応する定義がないと落ちる。どの文にも使われない定義があっても落ちる。新しい言い回しが要るときは、定義を足すか既存の文に合わせる。
- シナリオか機能に、確かめるADRを`@ADR-0023`のように付ける。
- 既にあるテストがADRの決定を確かめているときは、そのテストにも同じ印を付ける。印は決定の中身を確かめるテストにだけ付け、通るだけのテストには付けない。
  - Go：`func Test…`か`func Fuzz…`の直上のコメントに`// @ADR-0024`。
  - Python：`def test…`かテストのクラスの直上に`# @ADR-0008`（間にデコレーターがあってよい）。
  - Terraform：`run "…" {`の直上に`# @ADR-0012`。
  - Playwright：`test('…', { tag: '@ADR-0028' }, async …)`のようにtagで付ける。`--grep @ADR-0028`で選んで動かせる。
  - テストのファイルで、テストに付いていない印のコメントがあると落ちる。
- `scripts/adr-specs.py`は、状態がAcceptedのADRのそれぞれに、その印のシナリオかテストがあるか、`scripts/adr-specs-exempt.txt`に載っているかを確かめる。この一覧は減らすだけで、既にあるADRを足すとPRで落ちる。仕様を書くか印を付けたら、そのADRの行を消す（残すと落ちる）。新しいADRは、同じ変更で仕様を書くか印を付けるか、一覧に足す。

## 公開する情報

このリポジトリは公開されている。追跡対象のファイルとコミットメッセージは、誰でも読める前提で書く。

- 設計、手順、過去の実測値、修正済みの不具合の記録は書いてよい。
- まだ直していない弱点（認可、隔離、情報の漏えいに関わるもの）と、まだ適用していない更新やCVEは、直すまで書かない。記録が要るなら`.local/`に置く。
- 鍵、パスワード、Webhook URLは書かない。
- AWSアカウントID、バケット名、リソースのID（インスタンス、UUIDなど）は書かない。例にはダミー（アカウントIDは`123456789012`）を使う。
- 鍵、トークン、Webhook URL、AWSアカウントID、リソースのID、バケット名、エンドポイントは、CIの`scripts/public-info.py`が追跡対象のファイルとPRのコミットメッセージから探して落とす。手元では`python3 scripts/public-info.py --commits origin/main..HEAD`で確かめる。
- 検査を通るダミーは、アカウントIDの`123456789012`、16進の部分が`0123456789abcde`で始まる17桁か`0123abcd`の8桁のリソースID（例：`i-0123456789abcdef0`）、`EXAMPLE`で終わるアクセスキー、`example`か`test`を含むバケット名。
- 本物でない値がどうしても検査に掛かる行だけ、行内に`public-info: allow`と書く。本物の値には使わない。未修正の弱点とCVEは検査できないので、上の規則を守る。

## ジャッジの配布と検証

- `docs/judge/deployment-checks.md`の定型コマンドを使う。配布ごとに一時的な監視スクリプトを作り直さない。
- 既存2台への通常配布は`judge/rollout.py run`を使う。受付停止・DB排出・設定同期を個別の一時スクリプトで代替しない。
- 配布が終わったかは`judge/rollout.py verdict --run-dir <dir>`で判定する。終了コード0（`verdict: passed`）だけを配布の完了として報告し、1は不合格、2は何も配っていない（`unchanged`、`restored`、`reverted`）、3は未完了である。報告には出力の`reason`と数値（切り替えの待ち、`rejected`、`je`）をそのまま使い、`switchMeasured: false`なら待ちを報告しない。`cleanup`があれば、その手順でテスト用の利用者を片付ける。
- OSのセキュリティ更新は`judge/rollout.py rolling`で、受付も送り出しも止めずに配布する。レーンの切り替えとdigestの切り替えを個別の一時スクリプトで代替しない。
- 形式が変わる配布も、`docs/judge/deployment-checks.md`の3条件を満たせば`rolling`を使う。満たせなければ`run`を使う。
- 新しい環境が壊れていたときは、旧ワーカーを止める前に限り`judge/rollout.py rolling-revert`で戻す。手でbridgeやAPIを戻さない。`status: reverted`になるまで再開する。
- `reimage`のある`rolling`が止まったときは、原因を直して同じコマンドで再開する。諦めるときは、レーンを切り替える前なら`judge/rollout.py reimage-restore`で、切り替えた後で旧ワーカーを止める前なら`rolling-revert`で戻す。
- 差し替えに失敗した台は`judge/rollout.py reimage-redo`でやり直す。手でボリュームを付け替えたり消したりしない。
- 要求のDLQからレーンへ再送しない。
- 長時間の実機検証は`judge/verify.py`でSSMに登録し、receiptとJSONレポートを保存する。待機は`collect --wait`に任せ、単発のSSM進捗確認を何十回も繰り返さない。
- 本番提出の検証は`judge/smoke-api.py`を使い、必要な場合だけ失敗ログを調査する。処理中や起動準備中を成功として報告しない。
