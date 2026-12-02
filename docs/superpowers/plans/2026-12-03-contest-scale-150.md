# コンテスト150人までの負荷に備える Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 採点台を5台にし、APIの上限を上げ、150人ぶんの負荷を本番にかけて確かめる。

**Architecture:** APIのLambdaは接続プールを環境変数で2本に絞り、予約同時実行と毎秒の上限をTerraformで上げる。bridgeは毎分の台数制御が見た「採点できる台数」をDBの1行に保存し、送り出しの枠をそこから決める。新しい台は、全台のルートボリュームを同じAMIから作り直す`rolling`で既存の台とそろえる。負荷は`judge/load-test.py`がAPIへ直接かける。

**Tech Stack:** Go（API、bridge）、PostgreSQL、Terraform、Python（`judge/`の配布と検証の道具）、AWS（Lambda、EC2、SQS、SSM、CloudWatch）。

**Spec:** `docs/superpowers/specs/2026-12-03-contest-scale-150-design.md`

## Global Constraints

- 採点台はt3.small、1台が同時に採点するのは1件、ディスクはgp3の34 GiB。台の種類を混ぜない。
- 固定費の増加は月10 USDまで。いまはburst 4台（計5台）。
- 提出を取りこぼさない、JEにしない、受付を止めない。受付を止める`run`は使わない。
- 配布と検証は`docs/judge/deployment-checks.md`の定型コマンドを使う。一時的なスクリプトで代えない。
- 公開リポジトリである。アカウントID、バケット名、インスタンスIDやボリュームIDを、追跡対象のファイルとコミットメッセージに書かない。
- コミットメッセージは`prefix: 対応内容`の形式。
- GoとTerraformは`nix develop 'path:.'`の中で実行する。bridgeのGoのテストの前に`make db-up`を実行する。
- `web/`は変えない。

## 設計書からの変更（実装の調査で分かったこと）

設計書は「新しい2台をTerraformで作り、OS更新と同じ`rolling`でそろえる」としていた。
そのままでは通らない。理由は2つある。

- `rolling`は最初にburstのワーカーを止めて控えを取る（`stop_command`）。ワーカーのない台では、`systemctl disable`と`tar`が失敗する。
- `rolling`は、残りの台のパッケージ一覧が最初の台と同じことを求める。既存の台には`install.sh`が入れたパッケージ（`build-essential`など）があり、まっさらな台にはない。

2026-12-01の`reimage`では、全台がまっさらなボリュームから始まったので一致した。
今回も同じ形にする。
`reimage`に`refresh`を足し、同じ大きさのボリュームも作り直せるようにして、5台とも同じAMIから作り直す。

## Review Focus

- 台数の記録が古い（3分超）とき、枠は2に戻る。台数制御が止まっても、提出でない仕事が全台を埋めない。
- 導入済みdigestがbridgeと違う台、`pending`の台は「採点できる台数」に数えない。
- `DATABASE_MAX_CONNS`が数字でない、範囲外のとき、APIは起動を拒む。黙って既定値にしない。
- `refresh`のない`reimage`は、これまでどおり同じ大きさの台を差し替えない。
- 負荷試験は、中断しても後片付けの記録が残り、`judge/smoke-api.py --cleanup`で片付く。

---

### Task 1: APIの接続プールと上限

**Files:**
- Modify: `api/internal/database/config.go`、`api/internal/database/database.go`
- Test: `api/internal/database/config_test.go`
- Modify: `infra/api/main.tf`、`infra/api/variables.tf`、`infra/api/tests/api.tftest.hcl`、`infra/README.md`

**Interfaces:**
- Produces: 環境変数`DATABASE_MAX_CONNS`（1〜16の整数。空なら4）。`OpenConfigured`だけが読む。

- [ ] **Step 1:** `config_test.go`に失敗するテストを書く。`poolSize(getenv)`が、空で4、`"2"`で2、`"0"`、`"17"`、`"x"`、`"2 "`で`invalid DATABASE_MAX_CONNS`のエラーを返す。
- [ ] **Step 2:** `poolSize(getenv func(string) string) (int32, error)`を`config.go`に足す。`OpenConfigured`は最初にこれを呼び、`DATABASE_URL`の経路と秘密の経路の両方で`cfg.MaxConns`に入れる。`Open(ctx, url)`の既定の4本は変えない。
- [ ] **Step 3:** プール2本で安全かを確かめる。`Open`の`MaxConns`を一時的に2にして`go test ./internal/... ./cmd/api/...`を通す（終わったら戻す）。トランザクションの中から`Pool`を直接使う箇所を探し、3本以上を同時に持つ経路があれば、その経路を直す。
- [ ] **Step 4:** `infra/api`を変える。APIのLambdaの環境変数に`DATABASE_MAX_CONNS = "2"`、予約同時実行80、`throttling_rate_limit`の既定200、`throttling_burst_limit`の既定400。`api.tftest.hcl`の期待値を合わせ、`terraform test`を通す（実際のtfvarsを自動で読まない写しで）。
- [ ] **Step 5:** `infra/README.md`の上限の説明と根拠を、設計書の「APIとDB」の実測と接続の計算（80 × 2 + 5 × 4 + 4 = 184）で書き換える。
- [ ] **Step 6:** コミットする（`feat: APIの接続プールを2本にし、同時実行と毎秒の上限を上げる`）。

### Task 2: サンプル実行の枠を台数に合わせる

**Files:**
- Create: `api/internal/database/054_judge_pool_status.sql`
- Modify: `api/internal/database/database.go`（埋め込みと一覧）
- Modify: `api/cmd/judge-bridge/capacity.go`、`api/cmd/judge-bridge/dispatch.go`
- Test: `api/cmd/judge-bridge/capacity_test.go`、`api/cmd/judge-bridge/dispatch_test.go`

**Interfaces:**
- Produces: 表`judge_pool_status(singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton), judging_hosts integer NOT NULL CHECK (judging_hosts >= 0), observed_at timestamptz NOT NULL)`。行は多くて1つ。
- Produces: `judgingHosts(hosts []host, digest string) int`。`State == "running"`かつ`Digest == digest`の台の数（役割は問わない）。
- Produces: `spareLimit(ctx, tx) (int, error)`。`max(2, judging_hosts − 1)`。行がない、`observed_at`が3分より古いときは2。

- [ ] **Step 1:** `capacity_test.go`に`TestJudgingHostsCountsRunningHostsOfTheDigest`を書く。`running`で一致が2台、`running`で不一致が1台、`pending`で一致が1台、`stopped`で一致が1台のとき2。
- [ ] **Step 2:** `dispatch_test.go`に次を書く（既存の`TestCodeRunsCountTowardSpareCapacity`の作りに合わせる）。
  - `TestSpareCapacityFollowsJudgingHosts`: 行が5台・現在時刻のとき、送り出し済みが3件でもサンプル実行を送り、4件で送らない。
  - `TestSpareCapacityFallsBackWithoutAFreshCount`: 行がない、行が4分前、行が1台のとき、2件で送らない。
- [ ] **Step 3:** マイグレーション054を書いて登録する。`lock_timeout`は053と同じ5秒。
- [ ] **Step 4:** `capacity.apply`が`Hosts`の後に台数を保存する（`INSERT ... ON CONFLICT (singleton) DO UPDATE`、`observed_at`は`clock_timestamp()`）。保存の失敗は、台の起動（`execute`）を止めない。両方を試み、最初のエラーを返す。
- [ ] **Step 5:** `dispatchOne`の`inFlight >= spareInFlight`を`inFlight >= spare`にする。`spare`は`spareLimit`で読む。定数`spareInFlight`は下限の2として残し、コメントを式に合わせる。
- [ ] **Step 6:** `make db-up`の後、`go test ./cmd/judge-bridge/ ./internal/database/`を通す。
- [ ] **Step 7:** コミットする（`feat: サンプル実行の枠を、採点できる台数に合わせる`）。

### Task 3: 台を増やせる`rolling`

**Files:**
- Modify: `judge/rollout.py`（`stop_command`）、`judge/reimage.py`（`check_config`、`swap_in`）
- Test: `judge/tests/test_rollout.py`、`judge/tests/test_reimage.py`
- Modify: `infra/judge/variables.tf`（`burst_worker_count`の既定4、上限6）、`infra/judge/tests/judge.tftest.hcl`
- Modify: `docs/judge/deployment-checks.md`、`docs/judge/ec2-pool.md`、`judge/rollout.example.json`

**Interfaces:**
- Produces: `rollout.json`の`reimage.refresh`（真偽値、省略時は偽）。真のとき、ボリュームが`volume_size`と同じ大きさの台も差し替える。

- [ ] **Step 1:** `test_reimage.py`に書く。`refresh`が真でないとき同じ大きさの台を差し替えない（既存の挙動）。真のとき差し替える。`refresh`が真偽値でない設定を`check_config`が拒む。真でも、ボリュームが`volume_size`より小さい台は拒む。
- [ ] **Step 2:** `test_rollout.py`に書く。`stop_command`のスクリプトが、ワーカーのユニットも`/opt/judge`もない台では何もせず成功する形になっている（スクリプトを一時ディレクトリの偽の`systemctl`で実行する既存の方法があればそれに合わせ、なければ文字列で確かめる）。
- [ ] **Step 3:** 実装する。`stop_command`は、`/etc/systemd/system/judge-worker.service`も`/opt/judge`もなければ`no worker installed`と出して0で終わる。`swap_in`は`current == size and not refresh`のときだけ戻る。
- [ ] **Step 4:** `burst_worker_count`の既定を4、検証の上限を6にする。`terraform test`を通す。
- [ ] **Step 5:** `deployment-checks.md`の「ルートボリュームを差し替える」に`refresh`を、`ec2-pool.md`に「台を増やす」手順と5台の費用を書く。手順は、Terraformで台を作る、`rollout.json`の`nodes`と`worker_alarms`に足す、`reimage`に`refresh: true`を付けた`rolling`を流す、終わったら`refresh`を外す、の順である。
- [ ] **Step 6:** `python3 -m unittest discover -s judge/tests`を通す。
- [ ] **Step 7:** コミットする（`feat: rollingで採点台を増やせるようにする`）。

### Task 4: pushとAPIの配布

- [ ] **Step 1:** `web/`を変えていないことを確かめる。`cd api && go vet ./... && go test ./...`を通す。
- [ ] **Step 2:** `main`へpushし、CIとDeploy devの成功を待つ。
- [ ] **Step 3:** APIのLambdaの設定（予約同時実行80、`DATABASE_MAX_CONNS=2`）、HTTP APIの上限、マイグレーション054の適用を確かめる。`judge/smoke-api.py`で本番の提出を1回通す。

### Task 5: 採点台を足して`rolling`を流す

- [ ] **Step 1:** 参加者のいるコンテストが、これから6時間以内に始まらないことを確かめる。
- [ ] **Step 2:** `infra/judge/terraform.tfvars`に`burst_worker_count = 4`を書き、planを取る。作成が新しい2台とそのアラームなど、変更が台数に伴うものだけであることを確かめてapplyする。bridgeのコードの更新が出たら、対象を絞る（`-target`）。
- [ ] **Step 3:** `make -C api package`でbridgeを、`RUNTIME_ARCHIVE=.build/runtime-functional.tar.gz bash judge/build-assets.sh`でリリースを、pushしたコミットから作る。
- [ ] **Step 4:** `judge/.build/rollout.json`の`nodes`と`worker_alarms`を5台にし、`reimage`（`volume_size: 34`、`refresh: true`、監視エージェント）を足す。エージェントのパッケージがS3にあることを確かめる。
- [ ] **Step 5:** 既存の3台のEBSスナップショットを作り、`completed`を待つ。
- [ ] **Step 6:** `rolling`を`nohup`で始める。完了条件は`state.json`の`status: passed`、`step: complete`。止まったら原因を直して同じコマンドで再開する。
- [ ] **Step 7:** `rollout.json`から`refresh`を外す。5台とも`JudgeInstalledDigest`が公開中のdigestであること、burstが保持期限の後に自分で止まることを確かめる。

### Task 6: 負荷試験の道具

**Files:**
- Create: `judge/load-test.py`、`judge/load-profile.json`
- Test: `judge/tests/test_load_test.py`
- Modify: `docs/judge/deployment-checks.md`（「負荷試験」の節）

**Interfaces:**
- Consumes: `smoke-api.py`の`create_test_user`、`cleanup`、`request`、`login`（`importlib`で読む）。`rollout.py`の`ensure_pool`、`release_hold`。
- Produces: `python3 judge/load-test.py --config judge/.build/rollout.json --run-dir DIR --people N [--minutes 20] [--cleanup]`。`DIR/report.json`と`DIR/cleanup.json`を書く。

決めること。

- `load-profile.json`は、2026-11-23の最初の20分の送り出しの件数を10秒ごとに並べた配列（120個）と、元の人数53を持つ。`schedule(profile, people, rng)`は、各区間の件数に`people / 53`を掛け、端数を乱数で丸め、区間の中の時刻を一様に振る。
- 送る仕事は、提出6割、サンプル実行4割（2026-11-23は842件のうち提出が368件）。言語はC++23が65%、PyPyが25%、Python 10%。
- 読み取りは、1人あたり、最初の5分は毎分29件、その後は毎分10件。5件に1件は、6件を同時に送る塊にする。経路は、自分の提出1件、自分の提出の一覧、過去のコンテストの順位表、そのコンテストの詳細、言語の一覧を回す。
- 中止の条件と合格の条件は、設計書の表のとおり。CloudWatchは30秒ごとに読む。
- 報告には、人数、送った件数、断られた件数、待ちの最長と99パーセンタイル（道具が見た「受け付けから採点開始まで」）、サンプル実行の90パーセンタイル、APIのスロットル、5xx、DBのCPU、接続、`EBSByteBalance%`の最大と最小、合否と理由を入れる。

- [ ] **Step 1:** `test_load_test.py`を書く。`schedule`が、人数53で件数の合計が元と同じ、人数106でほぼ2倍、時刻が区間の中に収まる。`verdict(report)`が、表の条件を1つでも外すと不合格にして理由を返す。後片付けの記録が、利用者を作る前に保存される。
- [ ] **Step 2:** 道具を実装する。
- [ ] **Step 3:** テストを通す。
- [ ] **Step 4:** 手順を`deployment-checks.md`に書く。
- [ ] **Step 5:** コミットする（`feat: 本番に負荷をかけて確かめる道具を足す`）。

### Task 7: 負荷試験の実行と記録

- [ ] **Step 1:** 少数（5人、3分）で流し、採点の時間の平均が6〜7秒に近いかを見て、テストケースの数を合わせる。
- [ ] **Step 2:** 50人、100人、150人の順に流す。段階の間で報告を読み、不合格なら原因を調べてから次へ進む。
- [ ] **Step 3:** テスト用の利用者が残っていないこと、burstが止まったこと、DLQが空であることを確かめる。
- [ ] **Step 4:** ADR 0051を書き、`ec2-pool.md`、`infra/README.md`、ADR 0012の見積もりを実測で書き換える。設計書の状態を更新する。
- [ ] **Step 5:** コミットしてpushする（`docs: 採点台5台と負荷試験の結果を記録する`）。
