# EC2の採点台の運用と切り替え

採点ホストは、Lightsailの2台から、EC2の常時稼働1台とコンテスト時に起動する増設の台へ移行する。
判断の経緯は[ADR 0012](../adr/0012-run-judge-on-ec2-pool.md)に記録している。
この文書では、台の役割、台数を制御する仕組み、配布の設定、初回構築から切り替えまでの手順を説明する。
切り替えが終わるまでは、Lightsailの台が本番の採点を続ける。

## 台の役割とタグ

EC2の台は`infra/judge/ec2.tf`で作る。
どの台もt3.small（Intel Xeon、unlimitedモード）で、1台が同時に採点するのは1件である。

| 名前 | 役割 | 平常時 |
| --- | --- | --- |
| `judge-dev-judge-primary` | **primary**：常時稼働する | 起動 |
| `judge-dev-judge-burst-1`〜`-4` | **burst**：コンテストと採点待ちの滞留時に起動する | 停止 |

[配布用に予備機を加える構成](deployment-checks.md#予備機を使って5台を並行で検証する)では、
`judge-dev-judge-primary` と `judge-dev-judge-spare` が交代で常時稼働する。
現在の役割は `JudgeRole` タグで確認する。`spare` はコンテストの台数に含めない。

台の数は`burst_worker_count`（0〜6）で変える。
増やす手順は[台を増やす](#台を増やす)にある。
インスタンスIDは`terraform -chdir=infra/judge output -json pool_hosts`で確認できる。
ワーカーは`/opt/judge/worker.env`の`JUDGE_POOL_ROLE`で自分の役割を知る。
この値はuser-dataが作成時に書き込む。

台数の制御と配布は、次のインスタンスタグでやり取りする。

| タグ | 書き込むもの | 意味 |
| --- | --- | --- |
| `JudgePool` | Terraform | bridgeと配布ツールが対象にする台の目印 |
| `JudgeRole` | Terraform | `primary`または`burst` |
| `JudgeHoldUntil` | bridge | コンテストや滞留のために台を動かしておく期限。台を手放すときは今の時刻にする |
| `JudgePlanHoldUntil` | bridge | 設定のあるコンテストのために台を動かしておく期限。これが今より後の台だけを手放す。手放すときに空にする |
| `JudgeRelease` | bridge | 手放しの印。値は付けた時刻。再び要る台になると空にする |
| `JudgeMaintenanceHoldUntil` | `judge/rollout.py` | 配布中に台を動かしておく期限。`rolling`では6時間 |
| `JudgeInstalledDigest` | `judge/rollout.py` | 検証を通って導入されたruntime digest。`rolling`では起動した台から順に付け替える。`rolling-revert`は準備したburstから外し、その台を止める。`reimage`のある`rolling`は、最初のburstのタグが公開中のdigestでなければ差し替えを拒み、差し替えの直前にそのタグを外す。`reimage-restore`と`rolling-revert`は元のボリュームへ戻した後に旧digestを付ける |

Terraformは`JudgeHoldUntil`から下の5つを`ignore_tags`で無視し、applyで消さない。
採点台と専用VPCには`Component=judge-worker`タグも付き、GitHubの配布ロールはこれらを参照しかできない。

## 台数制御の動き

bridgeは毎分のEventBridge実行のたびに、あるべき稼働状態を計算する。
提出ごとの即時dispatchと`deployment-status`の呼び出しでは、EC2を操作しない。
判断の経緯は[ADR 0052](../adr/0052-choose-contest-capacity-from-discord.md)にある。

### 目標の台数

台数は、採点できる台（primaryを含む）の数で数える。
毎分、コンテストごとに目標を決め、その最大を全体の目標にする。
どのコンテストの期間にも入っていなければ、目標はprimaryの1台である。

| コンテスト | 期間 | 目標 |
| --- | --- | --- |
| 設定なし、参加登録が`burst_min_participants`人（既定5人）以上、隠していない | 開始30分前から`min(終了, 開始+3時間)+15分`まで | `contest_default_hosts`（既定3台） |
| 「x台で一定」 | 開始30分前から終了の15分後まで | x |
| 「x台から始めて最小y台」 | 開始30分前から開始30分後まで | x |
| 同上 | 開始30分後から終了の15分後まで | `clamp(直近30分の負荷の最大 + 1, y, x)` |

- 設定は、運営者がDiscordの`/capacity`で決める（[手順](../moderation.md#採点台の台数)）。設定のあるコンテストは、参加登録の人数を見ない。隠したコンテストは、設定があっても台を増やさない。
- 設定のないコンテストの期間は、合計で24時間に8時間までとし、超えた分は`capacity_capped`を記録して起動しない。設定のあるコンテストは、この計算に入れない。
- 負荷は、isolateのランタイムで終わっていない、新しい提出（リジャッジと作問中の実行を除く）とコード実行の数である。送り出し前、SQS、採点中を含む。bridgeが毎分`judge_load_samples`に1件記録し、1日より古い記録を消す。
- 負荷を記録できなかった回は、`capacity_load_unavailable`を記録し、設定のあるコンテストをxにする。
- 設定を読めなかった回は、`capacity_failed`になり、台を操作しない。「設定なし」として扱うと、設定のために動いている台をすべて手放すからである。
- 全体の目標が変わると、`capacity_target`を記録する。

### 起動

burstを起動するのは次の場合である。

- **目標**：目標からprimaryの1台を引いた数のburstを動かす。primaryが止まっていれば、その分もburstで埋める。足りない分はまとめて起動する。
- **primaryの停止**：primaryが止まっていて採点待ちがあれば、burstを1台、30分の保持期限で起動する。
- **採点待ちの滞留**：SQSへ送った提出が2分以上受け取られていなければ、burstをもう1台、30分の保持期限で起動する。

動かすburstは、動いている台、止まっていてdigestの合う台の順に、それぞれ名前の順で選ぶ。
目標のために動かす台の`JudgeHoldUntil`は、そのコンテストの期間の終わりまで延ばす。
設定のあるコンテストのための台は、`JudgePlanHoldUntil`にも同じ期限を書く。
bridgeが保持期限を縮めるのは、台を手放すときだけである。
起動するのは`JudgeInstalledDigest`がbridgeの`JUDGE_RUNTIME_DIGEST`と一致する台に限る。
一致しない台を起動すると受け取った提出をすべてJEにしてしまうので、`capacity_stale_instance`を記録して起動しない。
停止処理中の台は、次の実行で起動し直す。

### 手放す

設定のあるコンテストのために動いている台が要らなくなると、bridgeはその台を手放す。
目標が下がったとき、設定を消したとき、コンテストが隠されたとき、終了が早まって期間が縮んだときである。

- 手放すのは、動いていて、`JudgePlanHoldUntil`が今より後の台だけである。1分に1台まで、名前の最後のburstから手放す。
- bridgeは1回のタグ付けで、`JudgeHoldUntil`と`JudgeRelease`を今の時刻にし、`JudgePlanHoldUntil`を空にする。`capacity_release`を記録する。
- 手放すのは毎分の処理の最後である。その前の起動やタグ付けに失敗した回は、手放さない。
- 再び要る台になったら、保持期限を延ばし、止まっていれば起動してから、`JudgeRelease`を空にする。`JudgeRelease`と`JudgePlanHoldUntil`を書けなくても、台は起動する。
- 設定どおりに期間が終わったコンテストの台は、手放さない。`JudgePlanHoldUntil`と`JudgeHoldUntil`が期間の終わりで切れ、`idle_stop`の規則で止まる。
- 自動の規則と予備の起動で動いた台も、手放さない。

### burstの停止

burstは自分で電源を切る。
ワーカーは60秒ごとに、IMDSから`JudgeHoldUntil`、`JudgeMaintenanceHoldUntil`、`JudgeRelease`を読み、次のどちらかに当たれば、採点と採点の間で記録を残して停止する。

| 記録 | 条件 |
| --- | --- |
| `release_stop` | `JudgeRelease`の時刻が台（OS）の起動以降で、`JudgeMaintenanceHoldUntil`を60秒以上過ぎている。暇になるのは待たない |
| `idle_stop` | 10分以上提出を受け取らず、`JudgeHoldUntil`と`JudgeMaintenanceHoldUntil`の遅いほうを60秒以上過ぎている |

- 採点中の提出は最後まで採点する。受け取りの長いポーリング（最長20秒）の最中に受け取った提出も、採点してから止まる。
- 台（OS）の起動より前に付いた`JudgeRelease`は無視する。手放して止まった台を、あとで配布ツールや手で起動しても、`idle_stop`の規則でだけ止まる。台の起動中やワーカーの再起動の前に付いた印は無視しない。起動の時刻は`/proc/stat`の`btime`で、読めなければワーカーの起動の時刻を使う。
- 配布ツールの保持期限の間は、`JudgeRelease`があっても止まらない。
- タグをIMDSから読めない場合や値が不正な場合は停止せず、1時間に1回`pool_hold_unavailable`を記録する。
- `JudgeRelease`を読まない旧ワーカーも、`JudgeHoldUntil`が今の時刻になるので、`idle_stop`の規則で止まる。

primaryは自分では停止しない。

### 採点できる台の数

毎分の実行は、採点できる台の数（`running`で、`JudgeInstalledDigest`がbridgeのdigestと一致する台）をDBの`judge_pool_status`にも保存する。
同じ行に、プールの台数、全体の目標、`burst_min_participants`、`contest_default_hosts`も保存する。
APIはこれを読んで、`/capacity`の返事を作る。
送り出しは、新しい提出でない採点（コード実行、作問中の実行、リジャッジ）を、送り出し済みで終わっていない採点が`max(2, 採点できる台数 − 1)`件より少ないときだけ送る。
3台までは2件、5台では4件である。
提出でない採点だけで全台を埋めないので、新しい提出が来たとき、少なくとも1台はそれらを抱えていない。
保存した数が3分より古いとき（台数制御が無効、または失敗している）は、2件に戻る。

台数制御は`capacity_enabled`で有効にする。
既定は無効で、bridgeはEC2を操作しない。

## 配布の設定

EC2の台へ配布するときは、`judge/rollout.example.json`を元に次の値を設定する。

- `pool`：`JudgePool`タグの値（`judge-dev`）。
- `nodes`：`pool_hosts`のインスタンスID。停止中のburstも含める。予備機を含めるのは`parallel_pool`を有効にした配布だけ。
- `worker_alarms`：`judge-dev-judge-primary`などの台ごとのアラーム名。
- `retire_nodes`：切り替え時だけ、退役させるLightsailのSSM ID（`mi-`形式）を指定する。

`pool`を指定すると、`rollout.py`は`prepare`、`run`、`finish`の最初に次を行う。

1. `JudgePool`タグの付いた全インスタンス（通常配布では停止中の予備機を除く）と`nodes`が一致することを確かめる。一致しなければ中断する。
2. 全台の`JudgeMaintenanceHoldUntil`を現在+4時間にし、停止中の台を起動して、`running`とSSMのOnlineを待つ。

`finish`では健全性を確かめた後に`JudgeInstalledDigest`を付け、完了時に`JudgeMaintenanceHoldUntil`を現在+15分に縮める。
縮められなかった場合は`state.json`の`maintenanceHoldReleased`が`false`になり、burstは4時間の期限まで動き続ける。

bridgeのパッケージは、本番のAPIとDBのマイグレーションと同じコミットからビルドする。
bridgeは毎分のdispatchで、コンテストの問題公開や定期便の出題もDBに対して行う。
本番より進んだコミットから作ったbridgeは、まだ適用されていないマイグレーションのテーブルを参照し、dispatch全体が失敗する。
2026-09-29の切り替えでは、未リリースの定期便の変更を含む`main`からbridgeを作ったため、約2時間dispatchが止まった。
`rollout.py`の`prepare`は`bridge_package`の内容でbridgeを更新するので、配布の前にビルド元のコミットを確かめる。

`rolling`を使うには、次も設定する。

- `rollout.json`の`request_queue_b`：レーンbの要求キューのURL。`queues`の要求にはレーンaを書く。ない設定では`rolling`を拒む。`run`は従来どおり動く。
- `infra/judge`の`request_lane`（`a`または`b`）：bridgeの送り先を決める。既定値はなく、初回だけ`terraform.tfvars`へ`a`と書く。以後は`rollout.py`が`zz-rollout.auto.tfvars.json`へ書き込む。稼働中のbridgeの送り先と違えばplanが失敗する。
- `check_live_request_lane = false`は、bridgeがまだない最初の構築のときだけ使う。

手順は[配布と検証の定型コマンド](deployment-checks.md#レーンを使う導入の順序)にある。

`infra/judge`は公開言語を`enabled_runtimes`として必須の変数に持つ。
applyでbridgeの`JUDGE_ENABLED_RUNTIMES`を消さないためである。
初回だけは`terraform.tfvars`へ手で設定し、以後は`rollout.py`が`zz-rollout.auto.tfvars.json`へ書き込む。
未設定のままでは、`rollout.py`の事前確認で実行する`terraform plan`も失敗する。

## 台を増やす

新しい台は、まっさらなディスクから始まる。
既存の台には、ワーカーの導入で入ったパッケージがある。
`rolling`は全台のパッケージ一覧が同じことを求めるので、そのままでは一致しない。
そこで、全台のルートボリュームを同じAMIから作り直す`rolling`で、新旧をそろえる。
提出の受付も採点も止めない。

1. 参加者のいるコンテストが近くないときに始める。作った台は、`rolling`が終わるまで採点せず、起動したまま課金される。
2. `infra/judge/terraform.tfvars`の`burst_worker_count`を増やし、planを確かめてapplyする。planに出てよいのは、新しい台とそのアラームの作成だけである。bridgeのコードの更新が出たら、`api/.build/judge-bridge.zip`が本番と違う。applyの対象を新しい台とアラームに絞る（`-target`）。
3. `judge/.build/rollout.json`の`nodes`と`worker_alarms`に、新しい台を足す。IDは`terraform -chdir=infra/judge output -json pool_hosts`で確かめる。
4. `rollout.json`に`reimage`を足し、`refresh`を`true`にする。準備は[ルートボリュームを差し替える](deployment-checks.md#ルートボリュームを差し替える)と同じである。`volume_size`はいまのボリュームと同じ大きさでよい。
5. `rolling`を流す。完了条件は、ほかの`rolling`と同じである。
6. `rollout.json`から`refresh`を外す。

- `rolling`は、ワーカーのない台を最初に調べ、`state.json`の`newHosts`に残す。`refresh`がなければ、何もする前に拒む。
- 新しい台は、ほかの台と同じ順で差し替え、OSを更新し、配布物を導入し、smokeを通してから採点に入る。監視エージェントも`rolling`が入れる。
- `rolling-revert`と`reimage-restore`は、新しい台のワーカーを起動しない。新しい台はワーカーのないまま残るので、原因を直してから、新しい実行ディレクトリで手順5をやり直す。
- 名前順で最初のburst（`-burst-1`）は、既存の台でなければならない。`rolling`はこの台を公開中の環境から最初に切り替える。

## 初回構築と切り替え

以下はAWSの認証情報を更新し、リポジトリルートで実行する。
各段階は本番の費用や受付に影響するため、段階ごとに結果を確認してから次へ進む。

### 1. 台を作る

t3.smallを使えるアベイラビリティゾーンを確認し、`worker_availability_zones`に指定する。
2026年9月時点では`ap-northeast-1a`、`ap-northeast-1c`、`ap-northeast-1d`で使える。
既定値は、最初に検討したt3a.smallが使えた`ap-northeast-1a`と`ap-northeast-1d`である。

```sh
aws ec2 describe-instance-type-offerings --region ap-northeast-1 \
  --location-type availability-zone --filters Name=instance-type,Values=t3.small
```

`infra/judge/terraform.tfvars`に`enabled_runtimes`を設定し、`capacity_enabled = false`と`pool_alerts_enabled = false`のままplanを確認する。
primaryのプロセス監視アラームは、ワーカーが動くまでALARMになる。
`pool_alerts_enabled = false`の間は、EC2の台のアラームだけ通知しない。
planでLightsailの台、キュー、bridgeが置換されないことと、作成されるのがEC2の台とその周辺、変更されるのがbridgeの権限と環境変数とアラームであることを確かめる。
`infra/deploy-access`のDenyも、管理者の権限で適用する。

```sh
terraform -chdir=infra/judge plan -out="$PWD/judge/.build/pool.tfplan"
terraform -chdir=infra/judge apply "$PWD/judge/.build/pool.tfplan"
terraform -chdir=infra/judge output -json pool_hosts
```

作成直後は3台とも起動している。
ワーカーはまだ導入されておらず、提出を受け取らない。

### 2. IPv6専用の構成で動くことを確かめる

primaryで、SSMの接続、IPv6のIMDSとインスタンスロール、時刻同期、APTを確かめる。
SSMがOnlineになれば、エージェントはIMDSからインスタンスロールの認証情報を取得できている。
`JUDGE_PRIMARY`には`pool_hosts`で`role`が`primary`の台のIDを入れる。

```sh
aws ssm describe-instance-information --filters Key=tag:JudgePool,Values=judge-dev \
  --query 'InstanceInformationList[].[InstanceId,PingStatus]'
cat > judge/.build/pool-check.json <<'JSON'
{"commands": [
  "token=$(curl -sf -X PUT 'http://[fd00:ec2::254]/latest/api/token' -H 'X-aws-ec2-metadata-token-ttl-seconds: 60')",
  "curl -sf -H \"X-aws-ec2-metadata-token: $token\" 'http://[fd00:ec2::254]/latest/meta-data/iam/security-credentials/'",
  "chronyc tracking || timedatectl timesync-status",
  "apt-get update >/dev/null && echo apt ok"
]}
JSON
aws ssm send-command --instance-ids "$JUDGE_PRIMARY" --document-name AWS-RunShellScript \
  --parameters file://judge/.build/pool-check.json
```

出力にインスタンスロール名（`judge-dev-judge-pool`）が含まれていれば、IPv6のIMDSに届いている。

2026-09-29の構築では、3台とも作成から数分でSSMがOnlineになり、この確認に通った。
IPv6専用のサブネットでも、IPv4のIMDS（169.254.169.254）とAmazon Time Sync（169.254.169.123）に届いた。
SSMエージェントはec2messagesに接続できず、ログに`GetMessages`のエラーを残す。
ec2messagesは2026年9月時点でIPv6のアドレスを公開していないためだ。
Run CommandはMGS（ssmmessages）経由で届くので、配布と検証には影響しない。

SSMがOnlineにならない場合や認証情報を取得できない場合は、デュアルスタックへの切り替えを検討する。
サブネットにIPv4のCIDRとインターネットゲートウェイを追加し、台にパブリックIPv4を付ける変更で、起動中の台1台あたり月約3.7 USD増える。

### 3. 監視と配布物を導入し、実機で検証する

各台にCloudWatchエージェントを`ec2`モードで導入する。
設定は`terraform -chdir=infra/judge output -json cloudwatch_agent_configs`の台の名前に対応する値を使う。
`judge/deploy/install-observability.sh`を各台へ`install-observability.sh`として配置し、ホスト上で次を実行する。

```sh
sudo bash install-observability.sh amazon-cloudwatch-agent.deb 記録したSHA256 agent.json ec2
```

`reimage`を付けた`rolling`で作り直した台には、`rollout.py`が同じインストーラーと同じ設定でエージェントを入れる。
パッケージはジョブ用バケットの`agents/<SHA-256>/amazon-cloudwatch-agent.deb`から取り、全台に同じものを入れる。
手順は[ルートボリュームを差し替える](deployment-checks.md#ルートボリュームを差し替える)にある。

続いて、[定型コマンド](deployment-checks.md)の「配布の開始と回収」と「全ホストの実機検証」に従い、3台へ配布してsmokeを通す。
この段階では`verify.py start`を実行しない。
EC2の台はカーネルがLightsailと異なるため、新しいruntime digestになる。
検証後、各台で`df -h /`と`du -sh /opt/judge-runtimes`を記録する。
2026-09-29の初回導入後は、60 GBのうち23 GB（40%）を使っていた。
2026年9月時点のランタイムは展開後に約20 GBある。
当時のインストーラーは、更新のたびに現行ツリー、アーカイブ、展開中のツリーを同時に置いて約50 GBを使ったので、台を60 GBで作った。
いまのインストーラーは旧ツリーを消してから展開するので、更新中も「OS＋ツリー1つ」に収まる。
`worker_volume_size`の既定値は34 GiBで、根拠にした2026-11-29の実測値は[ADR 0050](../adr/0050-keep-one-runtime-tree-and-reimage-hosts.md)にある。

代表的な提出をLightsailとEC2で繰り返し実行し、CPU時間の中央値とばらつきを比べる。
この比較のための専用ツールはまだない。
差が大きい場合は、既存の問題の制限時間を見直してから切り替える。

### 4. 受付を止めて切り替える

Lightsailのプロセス監視アラーム（`judge-dev-judge-worker`、`judge-dev-judge-worker-2`）は、退役後に鳴り続ける。
切り替えの前にアクションを止めておく。

```sh
aws cloudwatch disable-alarm-actions --alarm-names judge-dev-judge-worker judge-dev-judge-worker-2
```

`rollout.json`の`nodes`をEC2の3台、`retire_nodes`をLightsailの2台にして、段階を分けて実行する。
`prepare`は受付を止めて排出し、EC2とLightsailの両方のworkerを停止する。
手順3で`verify.py submit`に使った実行ディレクトリを`JUDGE_VERIFY_RUN`とし、`verify.py start`を実行してから`finish`で公開する。
`worker_alarms`にはEC2の3台のアラームだけを指定する。

```sh
python3 judge/rollout.py prepare --config judge/.build/rollout.json --run-dir "$JUDGE_RELEASE_RUN"
python3 judge/verify.py start --run-dir "$JUDGE_VERIFY_RUN"
python3 judge/verify.py collect --run-dir "$JUDGE_VERIFY_RUN" --wait
python3 judge/rollout.py finish --config judge/.build/rollout.json --run-dir "$JUDGE_RELEASE_RUN" \
  --report "$JUDGE_VERIFY_RUN/report.json"
```

`finish`はLightsailのworkerが停止して無効になっていることを確かめてから、配信を再開する。
完了条件は`state.json`が`status: passed`かつ`step: complete`になることである。

2026-09-30（日本時間）の切り替えでは、受付の停止は約29分だった。
`prepare`に約5分、ワーカーの起動（ランタイム全体の照合を含む）に約4.5分、`finish`に約3分かかった。
残りは、bridgeの問題の調査と差し替えに使った時間である。
t3.smallでの全ランタイムのsmokeは、3台並列で約28分、1台あたりのCPU時間は22〜24分だった。

### 5. 台数制御を有効にする

`capacity_enabled = true`と`pool_alerts_enabled = true`にしてapplyする。
試験のため、一時的に`burst_min_participants = 1`にし、運営者のアカウントで参加登録した試験コンテストを35分後に開始する設定で作る。
開始30分前にbridgeのログに`capacity_start`が出てburstが起動すること、対象期間の後に10分で`idle_stop`が出て停止することを確かめる。
確認後に`burst_min_participants`を5へ戻す。

### 6. 安定期間の後に片付ける

切り替え後にコンテストを1回以上運用して問題がなければ、次を行う。

- `worker_count = 0`をapplyし、Lightsailの台とそのアラームを削除する。
- LightsailのworkerのIAMユーザーのアクセスキーを無効化してから削除し、`mi-`形式のSSM管理ノードの登録を解除する。
- EC2 Instance Savings Plans（t3、東京、1年、前払いなし、1時間あたり0.0171 USD）を購入する。unlimitedモードの追加料金は割引の対象外で、`CPUSurplusCreditsCharged`で確認できる。

安定期間中にLightsailへ戻す場合は、台数制御を無効にし、`nodes`と`retire_nodes`を入れ替えて配布する。
旧digestの配布物は、切り替え前にローカルへ保存しておく。
配布が成功すると、S3には公開中の版とその直前の版だけが残るためである。

## 監視

プロセス監視アラームは台ごとに作られ、名前は台の名前と同じである。
primaryは欠測を異常として扱う。
burstは停止中に何も送らないのが正常なので、欠測を正常として扱う。
起動中にワーカーが止まった場合は、エージェントがプロセス数0を送るため検知できる。

台数制御とburstの停止に関する障害は`category: platform`として記録され、`platform`アラームで通知される。

| `reason` | 意味 | 最初に確認する対象 |
| --- | --- | --- |
| `capacity_failed` | bridgeがEC2の操作またはDBの読み取りに失敗した | bridgeのログ、EC2 APIのエラー、容量不足 |
| `capacity_stale_instance` | 起動したい台の導入済みdigestが古い | その台を含めた配布のやり直し。ルートボリュームの差し替えで台を止めている間は[想定どおり](deployment-checks.md#想定どおりの通知)である |
| `capacity_start_timeout` | 起動を指示した台が5分たっても`running`にならない | EC2コンソールの状態遷移理由 |
| `capacity_load_unavailable` | bridgeが負荷を記録できなかった。設定のあるコンテストは、その回は始めの台数（x）になる | bridgeのログ、DBのマイグレーション（055）が入っているか |
| `pool_hold_unavailable` | burstが保持期限のタグを読めない | IMDSの設定、nftables、タグの値 |
| `request_release_failed` | 停止時に処理中の提出をキューへ戻せなかった | SQSへの接続。提出は35分後に再配信される |
| `pool_status_unavailable` | 送り出しが、採点できる台数（`judge_pool_status`）を読めなかった。新しい提出でない採点の枠は2件に戻る | DBのマイグレーション（054）が入っているか、bridgeのDB接続 |

台数の動きは、次の`event`で追える。
どれも`category`を持たず、アラームは鳴らない。

| `event` | 出すもの | 意味 |
| --- | --- | --- |
| `capacity_target` | bridge | 全体の目標が変わった。`target`（目標の台数）、`peak`（直近30分の負荷の最大。読めなければ`-1`）、`contestIds`（期間に入っている設定のあるコンテスト）を持つ。新しいbridgeの最初の回にも出る |
| `capacity_start` | bridge | burstを起動した（`instanceId`） |
| `capacity_release` | bridge | burstを手放した（`instanceId`） |
| `capacity_capped` | bridge | 8時間の制限で、自動の規則の期間を起動しなかった。その期間の間は毎分出る |
| `release_stop` | burstのワーカー | 手放しの印で停止する |
| `idle_stop` | burstのワーカー | 暇になり、保持期限を過ぎたので停止する |

## ディスクを広げる

34 GiBのルートボリュームで使えるのは、約31.9 GiBである。
ランタイムを増やす配布の後に使用率が80%を超える見込みなら、配布の前にボリュームを広げる。
見込みは、いまの`df -h /`の使用量に、新しいアーカイブと公開中のアーカイブの展開後のバイト数の差を足して出す。
展開後のバイト数は、アーカイブを作った端末の`judge/.build/runtime-tree-bytes.<アーカイブのSHA-256>`にある。
公開中のアーカイブのものがなければ、台の上で`du -sb /opt/judge-runtimes`を測って代わりに使う。
ディスクのアラーム（使用率85%以上が5分）は変えない。
広げ忘れて、空き容量（消す旧ツリーの分を含む）が展開後のバイト数＋2 GiBに足りないときは、インストーラーが何も消さずに失敗する（`Not enough disk space for the runtime tree`）。
足りても使用率が85%を超えれば、ディスクのアラームが鳴る。
5台を1 GiB広げると、月約0.48 USD増える。

Terraformは`aws_instance.pool`のルートボリュームの大きさを無視するので、`terraform apply`では広がらない。
EBSは台を動かしたまま広げられるが、小さくはできない。
同じボリュームを次に変更できるのは、前の変更が`completed`になってからで、24時間に4回までである（[Amazon EBSのユーザーガイド](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-modify-volume.html)）。

1. 台ごとにボリュームを広げる。例の値は台のインスタンスIDとボリュームIDに置き換える。
   ```sh
   aws ec2 describe-volumes --filters Name=attachment.instance-id,Values=i-0123456789abcdef0 \
     --query 'Volumes[].[VolumeId,Size]' --output text
   aws ec2 modify-volume --volume-id vol-0123456789abcdef0 --size 36
   aws ec2 describe-volumes-modifications --volume-ids vol-0123456789abcdef0 \
     --query 'VolumesModifications[].ModificationState' --output text
   ```
   状態が`optimizing`か`completed`になったら次へ進む。
2. 動いている台の上で、区画とファイルシステムを広げる。Session Managerか`aws ssm send-command`で実行する。
   ```sh
   lsblk
   sudo growpart /dev/nvme0n1 1
   sudo resize2fs /dev/nvme0n1p1
   df -h /
   ```
   ルートの区画が`nvme0n1p1`であることを`lsblk`で確かめてから実行する。
   区画がもう広がっていれば、`growpart`は`NOCHANGE`と表示する。そのときは`df -h /`で大きさを確かめるだけでよい。
   止まっているburstは、次に起動したときにcloud-initがルートの区画とファイルシステムを広げる。そのときに`df -h /`で確かめる。
3. `infra/judge/terraform.tfvars`の`worker_volume_size`を同じ大きさにする。新しく作る台にだけ効き、いまの台のplanには変更が出ない。

## 費用

月額はAWSの公開料金（東京）で約31 USDと見込む。
primaryのSavings Plans約12.5 USD、ディスク（gp3で34 GiB × 5台）約16.3 USD、burst 2台の稼働（設定のないコンテストで毎週4時間）約2.0 USD、burstのアラーム2つ約0.2 USDの合計である。
`/capacity`で台数を設定したコンテストの稼働は、これとは別にかかる。目安は[ADR 0052](../adr/0052-choose-contest-capacity-from-discord.md#費用)にある。
停止中の台もディスク代はかかる。
設定のないコンテストで起動するburstは、ADR 0052で4台から2台に減らした。それまでは、burstの稼働が約4.0 USDで、合計約33 USDだった。
台は2026-12-03に3台から5台へ増やした（[ADR 0051](../adr/0051-size-pool-and-api-for-150-people.md)）。
それまでは、ディスクが34 GiB × 3台で約9.8 USD、合計約24 USDだった。
ディスクは2026-12-01に、`reimage`を付けた`rolling`で60 GiBから34 GiBへ移した（[ADR 0050](../adr/0050-keep-one-runtime-tree-and-reimage-hosts.md)）。
その前は60 GiB × 3台で約17.3 USD、合計約32 USDだった。
