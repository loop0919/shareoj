# 配布と検証の定型コマンド

APIとfrontendは既存のGitHub Actionsで配布する。
ジャッジの長時間検証はSSM上で動かし、AIに待機や繰り返しのログ確認をさせない。
運用者は配布を開始した後、保存されたJSONと終了コードで合否を確認する。
新しいランタイム、OS更新、ホスト増設でも実機検証を省略しない。

## 通常は統合コマンドを使う

既存の全台へ更新版を配布する場合は`judge/rollout.py run`を使う。
EC2の台では停止中の増設の台も起動してから配布し、配布対象と`JudgePool`タグの台が一致しなければ中断する。
設定は[EC2の採点台の運用と切り替え](ec2-pool.md)の「配布の設定」に従う。
受付停止、DBとキューの排出、配布、全言語検証、起動、設定同期、受付再開、本番APIテストを順に実行する。
合格時だけ`state.json`が`status: passed`、`step: complete`になる。
SSMへの登録成功だけでは配布完了にしない。
配布が終わったかは`judge/rollout.py verdict --run-dir <dir>`で判定する。終了コードは0が合格、1が不合格、2が何も配っていない（`unchanged`、`restored`、`reverted`）、3が未完了で、標準出力のJSONに理由と報告に使う数値が入る。

実行前に更新したランタイムの配布物をビルドし、AWS CLI、GitHub CLI、Terraformを使える状態にする。
C++17とJava 24を外す最初の配布では、[旧JDKを除く手順](runtime-rollout.md#c17とjava-24を外す配布)で保存済みランタイムアーカイブも作り直す。
`rollout.py`は`nix develop`のシェルの中で起動する。
PATHに古いTerraform（1.9未満）があると、`infra/api`の変数の検証で失敗する。
AWSのprofileは明示し、GitHub CLIは対象リポジトリのEnvironment変数を書き込める権限を使う。
Terraformは`infra/api`と`infra/judge`のbackendと入力変数を設定済みであることが前提である。
bridgeは旧workerとも互換な版を用意する。

```sh
export AWS_PROFILE=loop0919
export AWS_DEFAULT_REGION=ap-northeast-1
mkdir -p judge/.build
# ランタイム本体のビルド方法は、変更した言語のビルド手順に従う。
make -C api package-judge
bash judge/build-assets.sh
# 設定がまだないときだけ例を写す。既にある設定は上書きしない。
cp -n judge/rollout.example.json judge/.build/rollout.json
sed -i "s/123456789012/$(aws configure get sso_account_id)/g" judge/.build/rollout.json
```

例のAWSアカウントID、`bucket`、`result_mapping`、`nodes`はダミーである。
例から写した設定は、次の値を本番の値にしてから使う。
ダミーのまま実行すると、`rollout.py`はAWSとの対応の確認で止まる。

| 値 | 本番の値の調べ方 |
| --- | --- |
| アカウントID（`account`とキューのURL） | 上の`sed`がプロファイルの値に置き換える |
| `bucket` | `terraform -chdir=infra/judge output -raw job_bucket` |
| `nodes` | `terraform -chdir=infra/judge output pool_hosts`の全台の`id` |
| `result_mapping` | 下のコマンドが返すUUID |

```sh
aws lambda list-event-source-mappings --function-name judge-dev-judge-bridge \
  --query 'EventSourceMappings[].[UUID,EventSourceArn]' --output text
```

`rollout.json`の配布物パス、対象の全台、公開言語一覧を確認する。
言語のIDを更新した場合は`runtimes`も更新し、API確認用の`smoke_runtime`へ公開するCPythonまたはPyPyのIDを指定する。
例のリソース名（関数、キュー、アラーム）は本番の名前であり、構成を変えたら置き換える。
要求、結果、要求DLQ、結果DLQの順で`queues`へ指定する。
スクリプトはAWSアカウントと、bridge、キュー、dispatch、結果受信の対応も確認する。

`release`にはリリース（`worker.tar.gz`）、`runtime_archive`には`build-assets.sh`の`RUNTIME_ARCHIVE`に渡したランタイムのアーカイブのパスを書く。
`rollout.json`のパスはリポジトリのルートから（`judge/.build/…`）、`RUNTIME_ARCHIVE`は`judge/`から（`.build/…`）数えるので、同じファイルでも書き方が違う。
例えば`RUNTIME_ARCHIVE=.build/runtime-functional.tar.gz bash judge/build-assets.sh`で作ったリリースには、`"runtime_archive": "judge/.build/runtime-functional.tar.gz"`を書く。
リリースはランタイムを含まず、アーカイブのSHA-256と展開後のバイト数だけを持つ。
リリースが指すアーカイブがS3になければ、`rollout.py`は`runtime_archive`のファイルをアップロードする。
S3にあるアーカイブを使う配布では、`runtime_archive`を省いてよい。
S3になく`runtime_archive`もない設定と、`runtime_archive`がリリースの指すアーカイブと違う設定は、何も変える前に拒む。
拒まれたら、設定かファイルを直して新しい実行ディレクトリで始める。

```sh
export JUDGE_RELEASE_RUN="judge/.build/rollout-$(date -u +%Y%m%dT%H%M%SZ)"
nohup python3 judge/rollout.py run --config judge/.build/rollout.json \
  --run-dir "$JUDGE_RELEASE_RUN" > "$JUDGE_RELEASE_RUN.log" 2>&1 < /dev/null &
```

実行中はAIによるポーリングを行わず、後で`$JUDGE_RELEASE_RUN/state.json`を確認する。
配布物のSHA-256、停止段階、公開digest、本番APIテストのレポートパスが残る。
詳細は`commands.log`と各段階の`receipt.json`、`status.json`、`report.json`で確認する。
ローカルの待機プロセスが中断されても、同じコマンドと同じ実行ディレクトリで、登録済みSSMコマンドの回収から再開できる。
配布物の内容や設定を変更した場合は、同じ実行として再開することを拒否する。
同じ端末から同じAPIへ同時に2つの更新を実行することも拒否する。
別端末との排他は行わないため、更新作業の運用者は1人に限定する。

### bridgeのコードだけを更新する

稼働中のワーカーの結果をそのまま読めて、ジョブの形式、DBスキーマ、環境変数を変えない修正には、`bridge`を使える。
コンテストの保護時間帯は`rolling`と同じ条件で確認する。
受付と送り出しを続けたまま、現在の配布物を退避してbridgeを更新し、コードのハッシュとDBへの接続、要求キューとランタイムの設定を確認する。
ワーカーは更新しない。配布物を変えたら、新しい実行ディレクトリを使う。

```sh
make -C api package-judge
export JUDGE_RELEASE_RUN="judge/.build/bridge-$(date -u +%Y%m%dT%H%M%SZ)"
python3 judge/rollout.py bridge --config judge/.build/rollout.json --run-dir "$JUDGE_RELEASE_RUN"
python3 judge/rollout.py verdict --run-dir "$JUDGE_RELEASE_RUN"
```

### 受付停止と排出の判定

bridgeを先に更新し、IAM認証付きのLambda呼び出し`{"operation":"deployment-status"}`でDBを確認する。
この呼び出しは公開HTTP APIには追加していない。
`pending`には処理中と未dispatchの両方を含み、`undispatched`は未dispatchだけを数える。
送り出しと期限切れと同じく、ランタイムの一覧（`submissions.Runtimes`）にある言語の提出だけを数える。
古いbridgeが返す`null`は空件数として扱わない。

APIの受付停止後は、変更前の設定で開始していたAPI呼び出しが終了するまで待つ。
DBの両件数と、4キューの可視、処理中、遅延件数が3回連続で0になってからdispatchと結果受信を止める。
実行中のdispatchが終了するまで待ち、再度排出を確認した後にworkerを停止する。
1時間で空にならない場合は終了し、受付停止を維持する。
DLQのメッセージを削除して見かけ上空にする処理は行わない。

### 設定の同期と受付再開

合格レポートが対象の全ホストを含むことを確認し、実際に稼働中のプロセスのdigestと起動完了も再確認する。
bridgeのdigest、GitHub Environmentの`JUDGE_RUNTIME_DIGEST`と`JUDGE_ENABLED_RUNTIMES`を更新し、読み戻して一致を確認する。
Terraformの入力は、各rootの`zz-rollout.auto.tfvars.json`へ出力する。
これはGit管理対象外で、既存の`terraform.tfvars`や`runtime.auto.tfvars`より後に読み込まれる。
配布後に手動でdigestを変更する場合も、このファイルの優先順位を考慮する。

dispatchと結果受信を再開し、停止前に有効だった監視通知を戻してからAPIの受付を再開する。
公開言語一覧の一致と、本番APIの4提出、2台の同時採点、後片付けが通過して初めて成功とする。
通過した時点で、この版をS3の`releases/published.json`に記録する（`step: record-published`。下の配布物の説明）。
最後にTerraformを`refresh-only`で同期する。
通常の`terraform apply`で予定外のインフラ変更を適用することはない。

配布物はジョブ用バケットに次のキーで置く。

| キー | 中身 |
| --- | --- |
| `releases/<SHA-256>/worker.tar.gz` | リリース。ワーカーのコード、インストーラー、isolate、ランタイムのアーカイブのSHA-256と展開後のバイト数 |
| `runtimes/<SHA-256>/runtime.tar.gz` | ランタイムのアーカイブ |
| `agents/<SHA-256>/amazon-cloudwatch-agent.deb` | 監視エージェントのパッケージ。[ルートボリュームの差し替え](#ルートボリュームを差し替える)で使う |
| `releases/published.json` | 公開中の版（`current`）と、その直前の版（`previous`）。それぞれ、リリースとランタイムのSHA-256と、全台で確かめた時刻（`liveAt`）を持つ |

S3の版は、全台で確かめた時点で記録し、成功記録を保存した後に整理する。
記録は「いま採点に使っている版」に従い、整理は合格した実行だけが行う。

1. 記録（`step: record-published`）。全台の本番APIテストが通ると、実行はその時刻を`state.json`の`liveAt`に書く。書くのは1回だけで、再開しても変えない。続けて、公開中のAPIとbridgeのdigestがこの実行のものであることを確かめ、この実行のリリースとランタイムを`liveAt`とともに`releases/published.json`の`current`に書く。それまでの`current`は`previous`に移る。
2. 整理。`status: passed`と`step: complete`で終わった実行だけが行う。`current`と`previous`が指すリリースとランタイムの最新の1バージョンだけを残し、`releases/`と`runtimes/`のほかのアーカイブを全バージョン消す。

- `rolling`は、切り替えの計測を判定する前に記録する。計測が不合格（`step: switch-watch-failed`）の実行も、全台がその版で採点しているので記録され、次の配布では`previous`として残る。
- 記録は1つの実行につき1回である（`state.json`の`publishedRecorded`）。`current`がこの実行のリリースとランタイムなら、書かない。
- 記録の順序は、実行どうしの`liveAt`で決める。記録されている`current`の`liveAt`が、この実行の`liveAt`と同じかそれより後なら、書かない。後の配布の記録を、古い実行で戻さないためである。旧版へ戻す配布は新しい実行なので、記録される。
- `liveAt`のない実行は、何も書かない。全台の本番APIテストまで進まなかった実行と、`reverted`、`restored`、`unchanged`で終わった実行である。
- 記録に失敗しても、配布は失敗にしない。`state.json`に`publishRecordError`を残して先へ進み、成功記録の後の整理が、記録からやり直す。それも失敗したときは、下の`prune`でやり直す。
- `publishRecordError`が残った実行は、次の配布を始める前に`prune`で記録する。次の配布が公開されると、公開中のdigestがこの実行のものでなくなるので記録できず、この実行の版は次の配布の整理で消える。
- 残す版のどれかがS3にないときは、何も消さず、`state.json`に`releasePruneError`を残す。
- 残す版でないリリースかランタイムが、この実行のリリースと同時かそれより後に上げられているときも、準備中の配布のものとみなして何も消さず、`releasePruneError`を残す。合格しなかった実行が上げたアーカイブが、この実行のリリースより新しいときに起きる。
- `previous`の版へ戻した配布では、残す版でないアーカイブはふつう残っていないので、整理は通り、消すアーカイブはない。
- `agents/`と`releases/published.json`は整理しない。
- `release`のない`rolling`は、記録も整理もしない。
- 整理に失敗しても配布の成功記録は維持し、`state.json`に`releasePruneError`を残す。認証や一時的なAWSエラーを解消した後は、同じ実行ディレクトリで`python3 judge/rollout.py prune --config "$JUDGE_RELEASE_RUN/config.json" --run-dir "$JUDGE_RELEASE_RUN"`を実行して再試行する。
- `prune`は、まだ記録していない実行なら上の条件で記録し、続けて整理する。整理するのは`status: passed`と`step: complete`の実行だけである。`step: switch-watch-failed`の実行では、記録だけを行い、何も消さずに`only a run that ended as passed and complete deletes archives`で終わる。

### バックアップと失敗時の操作

実行ディレクトリにAPIとbridgeの変更前コードと設定を保存する。
設定には秘密情報が含まれ得るため、ディレクトリは0700、ファイルは0600とし、Gitや公開成果物へアップロードしない。
worker停止時には`/var/lib/judge-backups/<停止コマンドのrunId>/control.tar.gz`へ制御コード、環境設定、isolateを保存する。
インストーラーは台に旧ランタイムのツリーを残さない（[ランタイムの再構築と段階公開](runtime-rollout.md#ランタイム配布物の構築)）。
旧版のリリースとランタイムは、S3に残した版から入れ直す（下の「旧版へ戻す」）。

この退避はOS全体のバックアップではない。
OSパッケージやカーネルの変更を含む配布では、開始前にLightsailのスナップショット、またはEC2の台のEBSスナップショットを作成し、`available`を確認する。
通常のインストーラーでもAPTを実行するため、更新内容によってはOSパッケージが変わる。
復旧用スナップショットの作成と保持、ホスト作成やSSM登録、DBスキーマの破壊的変更は、統合コマンドでは実行しない。

失敗時は受付を再度停止し、`state.json`へ`status: failed`と失敗段階を残す。
`admissionPaused: false`の場合は停止操作自体が失敗しているため、AWS接続を復旧して受付状態を確認する。
ローカルの強制終了や端末断では終了処理を保証できないため、その場合も状態を確認する。
旧版への自動ロールバックは行わない。
新digestの提出を受け付けた後に旧workerへ戻すと、その提出を正しく採点できないためである。

- ローカルの待機中断：同じ`run`コマンドで再開する。登録済みSSM処理は再送しない。
- SSM処理そのものの失敗：コマンドIDから原因を確認する。実行中の処理が残っていないことを確認し、失敗した段階のディレクトリを退避してから再実行する。実行中のreceiptは削除しない。
- workerの再停止が必要：同じディレクトリで`prepare`を明示的に実行して排出と停止をやり直す。その後、完了済みの`verify`ディレクトリを退避して、新しい実機検証と起動確認を行う。起動済みホストに対してsmokeを再実行しない。
- 本番APIテストの後片付け失敗：保存されたAPIレポートと同じ引数で`smoke-api.py --cleanup`を実行する。`finish`の再試行で別のテストアカウントを作る前に片付ける。
- 旧版へ戻す：下の「旧版へ戻す」のとおり、S3に残した版のリリースを新しい配布として入れ直す。OSとカーネルはS3からは戻らないので、戻すならスナップショットを使う。

配布と検証を別々に行う場合は、前半と後半だけを呼び出せる。

```sh
python3 judge/rollout.py prepare --config judge/.build/rollout.json --run-dir "$JUDGE_RELEASE_RUN"
# 配布と verify.py の submit / collect / start を実行する。
python3 judge/rollout.py finish --config judge/.build/rollout.json --run-dir "$JUDGE_RELEASE_RUN" \
  --report "$JUDGE_RELEASE_RUN/verify/report.json"
```

`request_queue_b`を設定しているときは、`verify.py start`の`--request-queue`に使用中のレーン（bridgeの`JUDGE_REQUEST_QUEUE_URL`）を渡す。
`finish`は、全台のワーカーがそのレーンを読んでいることを確かめる。

### 旧版へ戻す

台には旧ランタイムのツリーを残さないので、旧版のリリースとランタイムはS3から入れ直す。
戻す版は`releases/published.json`から選ぶ。
`current`は、最後に全台の本番APIテストまで通った配布の版、`previous`はその前の版である。
切り替えの計測が不合格（`switch-watch-failed`）で終わった配布も、全台がその版で採点しているので`current`になる。
全台の本番APIテストまで進まなかった配布の版は記録されないので、その配布の前へ戻すなら`current`を使う。

```sh
bucket=$(terraform -chdir=infra/judge output -raw job_bucket)
aws s3 cp "s3://$bucket/releases/published.json" -
# <リリースのSHA-256>は、戻す版のreleaseの値に置き換える。
aws s3 cp "s3://$bucket/releases/<リリースのSHA-256>/worker.tar.gz" judge/.build/worker-previous.tar.gz
```

- `rollout.json`の`release`をダウンロードしたファイルにし、`runtime_archive`を外して、新しい実行ディレクトリで`run`を実行する。[`rolling`を使える3条件](#rollingを使える配布)を満たせば`rolling`でもよい。
- ランタイムはS3にあるので、台はそこから展開する。
- OSのパッケージは戻らないので、digestは戻す前の公開と同じになるとは限らない。
- 全台の本番APIテストが通ると、この配布の版が`current`に、その前の`current`が`previous`になる。
- ランタイムを中に持つ古い形式のリリースは、`rollout.py`も`deploy-ssm.py`も拒む。新しい形式で最初に記録したときは`previous`が`null`で、そのときの整理でそれより前のリリースは消える。

## 部分点を有効にする前の配布

[ADR 0025](../adr/0025-score-partially-with-test-groups.md)の部分点は、ジョブと結果の形式を変えるので、次の順で配布する。

1. ワーカー、bridge、結果の形式を部分点に対応させ、APIが部分点の設定の保存を拒む版のコミットをpushする。
   APIとWebはGitHub Actionsで配布されるが、部分点の設定を保存できないので、採点は変わらない。
2. 参加者のいるコンテストのない時間に、そのコミットからワーカーとbridgeの配布物を作り、`judge/rollout.py run`を実行する。
   `state.json`が`status: passed`と`step: complete`になるまで完了させる。
3. 完了を確かめてから、部分点の設定の保存と表示を有効にするコミットをpushする。

この節は、`rolling`が送り出しを止めていた当時に`run`で配布した手順である。
同じ形の変更は、[`rolling`を使える3条件](#rollingを使える配布)を満たせば`rolling`で配布できる。
`run`はコンテストの予定を確かめないので、受付停止から完了までの間にコンテストが重ならないことを、開始前に確かめる。
手順2の前に部分点の設定を保存できると、古いbridgeがジョブの`scoring`を落とし、ワーカーは一括方式で採点する。
手順3の後にbridgeを手順1より前の版へ戻すと、部分点の設定がワーカーに届かず、得点のない結果をJEにする安全網も働かない。
手順3以降にbridgeのコード（結果の確認と保存）を変えた場合は、もう一度`run`で配布する。

[2ステップ形式](run-twice.md#配置)を配布した後にワーカーを2ステップ形式のない版へ戻すと、2ステップ形式の提出はJEになる。
新しい版へ戻した後に、それらの提出をリジャッジする。

[誤差ジャッジ](error-judge.md#配置)も同じで、配布した後にワーカーを誤差ジャッジのない版へ戻すと、誤差ジャッジの提出はJEになり、`platform`の`unmarked_error_judge_result`が記録される。
新しい版へ戻した後に、それらの提出をリジャッジする。

誤差ジャッジの比較時間（しきい値ちょうどの100万組を1回の比較で比べたミリ秒）は、`judge/verify.py`が束ねた検証レポートの`hosts.<インスタンスID>.toleranceMillionPairsMs`にある。
合否には使わない。測れなかったホストでは、このキーがない。

## コード実行を有効にする配布

[ADR 0031](../adr/0031-run-code-without-problem.md)のコード実行は、`code_runs`の表とジョブの形式を加えるので、次の順で配布する。

1. 参加者のいるコンテストのない時間に、コード実行を含むコミットをmainへpushする。
   GitHub Actionsがマイグレーション（`code_runs`の表）、API、Webを配布する。
   この時点のbridgeとワーカーは旧版のままで、コード実行は受け付けても送り出されず、待機中のまま残る。
2. 続けて、そのコミットからワーカーとbridgeの配布物を作り、`judge/rollout.py run`を実行する。
   `state.json`が`status: passed`と`step: complete`になるまで完了させる。
3. 新しいbridgeは、受付停止中の排出で待機中のコード実行を旧ワーカーへ送ることがある。
   旧ワーカーはこれをJEとして返し、bridgeはそのコード実行をJEで終える。
   受け付けから10分を過ぎたものは「混雑」で打ち切る。

Text（`text`）も同じ`run`で公開する。
`rollout.json`の`runtimes`に`text`を加えると、ホストのsmoke、bridgeの設定、CIの変数`JUDGE_ENABLED_RUNTIMES`まで同期される。

同じコミットで、定期便の出題が23時から22時に変わる（ADR 0011）。
bridgeも毎分のdispatchで定期便を出題するので、手順1から2の完了までを月曜・木曜の22時から23時（JST）に重ねない。
重ねると、移行で22時に移った回を旧bridgeが出題し、解禁を翌21時に、次回を23時にしてしまう。

`rollout.py run`をpushより先に実行しない（新しいbridgeが`code_runs`を読めず、送り出しが止まる）。
当時は`run`で配布した。3条件を満たせない変更は、今も`run`を使う。
手順1と2の間にコード実行をした人には、JEか「混雑」が表示される。

## OS更新はローリング更新で配布する

OSのセキュリティ更新は`judge/rollout.py rolling`で配布する。
提出の受付も、bridgeの送り出しも止めない。
要求キューを2本（レーンaとb）にし、新しい環境のワーカーを空いているレーンで待たせてから、bridgeの送り先を切り替える。
判断の経緯は[ADR 0039](../adr/0039-switch-judge-environments-by-request-lanes.md)と[ADR 0014](../adr/0014-roll-out-os-updates-without-stopping-judging.md)に記録している。

### `rolling`を使える配布

次の3つを満たす配布は、形式が変わるものも`rolling`で行う。
満たせない配布と、旧bridgeが読めなくなるDBの変更（列の削除や意味の変更）を伴う配布は`run`を使う。

- 新しいbridgeは、旧workerの結果も新workerの結果も受け取れる。
- 新しいbridgeが既存の機能の提出について送るジョブは、旧workerがそのまま採点できる。
- 新しいジョブの項目や結果の項目を使う機能は、`rolling`が完了してからAPIで有効にする。

- DBのスキーマの変更はAPIの配布（GitHub Actions）で入る。列やテーブルを足すだけなら、旧bridgeと旧workerが動いたまま入れられる。
- mainへpushするとAPIが自動で配布される。workerの配布物は「APIが新機能の設定の保存を拒む版」のコミットから作り、新機能を有効にするコミットは`rolling`の完了後にpushする。
- この順序は配布ツールでは検査しない。運用者が守る。

### 予備機を使って5台を並行で検証する

[ADR 0056](../adr/0056-rotate-judge-primary.md) の構成を使う場合も、上の3条件とコンテスト前の時間制限を守る。
採点するのは最大5台である。予備機は配布の間だけ起動する。停止中にもディスクの費用がかかる。

1. 初回は `infra/judge` で `burst_worker_count = 4`、`deployment_spare = true` を設定する。Terraform の plan で既存の台の差し替えがないことを確認してから適用する。予備機は起動した状態で作られるので、続けて初回の配布を行う。
2. `judge/.build/rollout.json` の `parallel_pool` を `true` にする。`terraform -chdir=infra/judge output -json pool_hosts` にある6台のIDを `nodes`、名前を `worker_alarms` に指定する。レーン2本と `release` が必要である。運用者には両方の台のタグを変更し、CloudWatch のアラームを更新する権限が要る。
3. 初回は[ルートボリュームを差し替える](#ルートボリュームを差し替える)の手順で `reimage.refresh` を `true` にする。環境をそろえるこの回は先行1台と残り5台の2段階で検証する。予備機は全言語の検証後、ワーカーを起動せずに停止する。次の回からは `reimage` を設定から外す。
4. 毎回新しい実行ディレクトリで次を実行する。中断した配布の再開には同じディレクトリと設定を使う。

```sh
python3 judge/rollout.py rolling --config judge/.build/rollout.json --run-dir "$RUN_DIR"
python3 judge/rollout.py verdict --run-dir "$RUN_DIR"
```

旧 primary が採点を続ける間に、予備機と burst 4台のパッケージとカーネルをそろえ、同じ配布物で全言語を検証する。
同一 digest の5台が待機レーンで受信できる状態になってから切り替える。
API の同時採点、旧レーンの排出、5台の再確認を終えるまで旧 primary を止めない。
その後、旧 primary のワーカーを無効化し、役割タグ、アラーム、Terraform の `spare_is_primary` を更新して旧 primary を停止する。
新しい言語を公開する場合はこの5台の合格記録を使う。digest に変更がなければ交代せず、元の予備機を停止する。

- 実行ディレクトリの `steps.jsonl` に各工程の開始時刻、`timings.jsonl` にOS更新、インストール、全言語の検証、起動の秒数を記録する。切り替えの待ち時間と配布の合否には `verdict` を使う。
- 検証に失敗した場合は、原因を確認して同じ配布を再開する。SSMで失敗、時間切れ、取消しが確定した台だけ、検証前のインストールまたは全言語の検証をやり直す。成功した台と実行中の台のコマンドIDは引き継ぐ。報告の欠落や digest の不一致は合格にしない。
- 切り替え後に異常があれば、旧ワーカー停止前に限り下記の `rolling-revert` を使う。並行検証した5台はすべて更新済みなので停止し、旧 primary だけで採点する。増設の能力は修正版を配布して回復させる。
- 受付を止める `run` や、従来の2段階の `rolling` を行う場合は、停止中の `spare` を除いた5台とそのアラームを指定し、`parallel_pool` を外す。

### レーンを使う導入の順序

初回の1回だけ、次を行う。

1. `infra/judge`の`terraform.tfvars`に`request_lane = "a"`を書き、planを確かめてからapplyする。planに出てよい変更は次の表だけである。
   bridgeのコードの更新が出たら、applyしない。`api/.build/judge-bridge.zip`が本番と違うコミットからビルドされていて、`rolling`の外でbridgeが変わる。本番と同じコミットからビルドし直す。
   applyのログで、`aws_sqs_queue_redrive_allow_policy.dead["requests"]`の更新が`aws_sqs_queue.queue["requests-b"]`の作成より先に終わったことを確かめる。SQSは、DLQを指すキューを作るときにDLQの許可ポリシーを確かめる。
2. `judge/.build/rollout.json`に`request_queue_b`（レーンbのキューURL）を足す。`queues`の要求にはレーンaを書いたままにする。`request_queue_b`がない設定では`rolling`を拒む。
3. 最初の`rolling`が、新しい状態項目（`requestQueueUrl`、`previousInFlight`）と`requeue-digest`に対応したbridgeを配布する。bridgeがこれらを返さなければ`rolling`は拒む。

| 手順1のplanの変更 | 種類 |
| --- | --- |
| `aws_sqs_queue.queue["requests-b"]` | 作成 |
| `aws_sqs_queue_redrive_allow_policy.dead["requests"]` | その場の更新。`sourceQueueArns`にレーンbが加わり、レーンaのARNは同じ文字列のまま |
| bridgeのロール、EC2の台のロール、LightsailのIAMユーザーのポリシー | その場の更新（レーンbの許可） |
| `aws_sqs_queue_redrive_allow_policy.dead["results"]`、bridgeの環境変数、既存のキュー、採点ホスト | 変更なし |
| 破棄、作り直し（`-/+`） | 0件 |
| 出力`request_queue_b_url` | 追加 |

- レーンを切り替えるのは`rolling`と`rolling-revert`だけである。切り替え後に、配布ツールが`zz-rollout.auto.tfvars.json`へ`request_lane`を書く。
- `request_lane`が稼働中のbridgeの送り先と違えば、`infra/judge`のplanは失敗する。古い入力ファイルや別のチェックアウトからのapplyでレーンが戻るのを防ぐためである。
- `check_live_request_lane = false`は、bridgeがまだない最初の構築のときだけ使う。
- `run`はレーンを切り替えない。全台を使用中のレーンに向けて起動し、全台がそのレーンを読んでいることを確かめる。
- 要求のDLQから、どちらのレーンへも再送しない。

設定は`run`と同じ`rollout.json`を使い、`pool`の指定を必須とする。
`release`を指定すると、OS更新の後にその配布物を導入する。
省略すると、導入済みの配布物のまま指紋だけを作り直す。
`retire_nodes`は空にする。
bridgeは`bridge_package`の内容に更新されるため、`run`と同じく本番のAPIと同じコミットからビルドする。

互換性を保った言語追加も、同じ`rolling`で配布できる。
`runtimes`には現在有効な言語を維持し、`publish_runtimes`に追加後の一覧を指定する。
[Kizu の更新](runtime-version-bump.md#kizu-の新規提出を-0350-に切り替える)では、両方の一覧に既存コード用の旧版も含める。
削除は許可しない。
APIとfrontendは追加言語に対応した版を先にGitHub Actionsで配布し、公開設定は既存言語のままにする。
先行台と残りの全台がsmokeと起動確認に合格してから、bridge、APIの順に言語を追加公開し、CIとTerraformの設定を同期する。
公開後のAPI検証も含め、完了条件は`status: passed`かつ`step: complete`である。

開始前に全台のEBSスナップショットを作成し、`completed`になったことを確認する。
スナップショットの作成と保持は`rolling`でも実行しない。

事前確認の`terraform plan`は、CIと同じTerraform 1.16系でないと変数の検証で失敗する。
リポジトリの開発環境（direnvまたは`nix develop`）の中で実行する。
2026-10-10の初回は開発環境の外の古いTerraformを使い、事前確認で止まった。

```sh
export JUDGE_RELEASE_RUN="judge/.build/rolling-$(date -u +%Y%m%dT%H%M%SZ)"
nohup nix develop . --command python3 judge/rollout.py rolling --config judge/.build/rollout.json \
  --run-dir "$JUDGE_RELEASE_RUN" > "$JUDGE_RELEASE_RUN.log" 2>&1 < /dev/null &
```

完了条件は`run`と同じく、`state.json`の`status: passed`かつ`step: complete`である。
ほかの終わり方は次の2つで、どちらも成功ではない。

| `state.json` | 意味 |
| --- | --- |
| `status: unchanged`、`step: unchanged` | 準備したdigestが公開中と同じで、何も配っていない（[digestが変わらないとき](#digestが変わらないとき)） |
| `status: failed`、`step: switch-watch-failed` | 配布は終わったが、切り替えの計測が合格しなかった（[計測が不合格のとき](#計測が不合格のとき)） |

t3.smallの3台では、smokeを2回含めて2時間程度かかる。
途中でAWSのSSOの認証が切れると、手元の回収が止まる（SSM上の処理は続く）。
開始前に`aws sso login`でログインし直し、止まった場合も再ログインの後に同じコマンドと実行ディレクトリで再開する。
実行中はポーリングせず、後で`state.json`の`step`を確認する。

### 処理の順序

1. 次の順で進める。最後の項目より前で拒めば、旧環境のまま採点を続ける。
   - 全台を起動し、保守用の保持期限を6時間にする。
   - 設定とAWSの対応を確かめ（`preflight`）、使用中のレーンを`zz-rollout.auto.tfvars.json`の`request_lane`へ書き、両rootで`terraform plan -refresh-only`を通す。
   - bridgeを`bridge_package`の内容に更新する。
   - 参加者のいるコンテストの期間（開始30分前から終了15分後）が`rolling_guard_hours`（既定4時間）以内に始まらないことを確かめる。
   - APIとbridgeが同じdigestを公開し、APIの公開言語が`runtimes`と同じことを確かめる。
   - 使用中のレーンと空いているレーンを決め、空いているレーンが空であることを確かめる。
   - 全primaryのワーカーが、使用中のレーンを公開中のdigestで読んでいることをSSMで確かめる。読んでいなければ拒む。前の実行が切り替えと旧ワーカーの停止の間で止まっているか、primaryのワーカーが止まっている。
   - ワーカーのアラームのアクションを止め、全burstのワーカーを止めて無効にする。primaryは旧digestで採点を続ける。
2. 名前順で最初のburstを更新する。`apt-get update --error-on=any`の後に`full-upgrade`し、使わなくなったパッケージ（`autoremove --purge`。古いカーネルを含む）とaptのキャッシュ（`clean`）を消してから、SSMの終了コード194で再起動する。配布物の導入または指紋の再作成の後、全言語のsmokeを通して新しいdigestを得る。準備したdigestが公開中のdigestと同じなら、切り替えるものがないので、下の「digestが変わらないとき」のとおり終える。
3. その台を空いているレーンに向けて起動し、35秒待つ。ワーカーが動いていて、直近60秒に受信の失敗がないことを確かめる。続けて切り替えの計測（下）を始め、切り替え前の提出が6件採点を始めるまで最大180秒待つ。ここまでは旧環境のままで、利用者に影響はない。
4. コンテストの期間をもう一度確かめ、bridgeの送り先、`JUDGE_RUNTIME_DIGEST`、`JUDGE_PREVIOUS_RUNTIME_DIGEST`を1回の更新で切り替える。以後の新しい提出は新しいワーカーへ流れる。
5. bridgeのタイムアウト＋5秒待ってから、APIの`JUDGE_CPP_IMAGE`を新しい値にし、準備したburstに`JudgeInstalledDigest`を付ける。60秒後に計測を止め、テスト用の利用者を片付ける。続けて、CI変数とTerraformの入力（`previous_runtime_digest`と`request_lane`を含む）を同期し、準備したburstだけで本番APIテストを通す。
6. 旧レーンのキューと、直前のdigestの処理中の提出が3回連続で0になるまで待ち、旧ワーカーを止める。キューが3回連続で空なのに処理中の提出が残るときは、`requeue-digest`で新しい環境へ送り直し、件数を`state.json`の`requeued`に残す。45分で終わらなければ、旧ワーカーを動かしたまま失敗として終わる。
7. primaryと残りのburstを同じ手順で更新する。パッケージ一覧が最初の台と違えば、再起動する前に止まる。指紋が切り替えたdigestと一致することを確かめ、smokeを通してから、使用中のレーンに向けて起動し、`JudgeInstalledDigest`を付ける。
8. 全台が新しいdigestで使用中のレーンを読んでいることを確かめる。追加の言語があれば公開し、2台の同時採点を含む本番APIテストを通す。通った時刻を`liveAt`に書き、`release`のある配布ではこの版をS3の`releases/published.json`に記録する（`step: record-published`）。ワーカーのアラームのアクションを元へ戻し、Terraformを`refresh-only`で同期し、保持期限を15分に縮める。計測が合格なら`step: complete`、不合格なら`step: switch-watch-failed`（`status: failed`）で終わる。

- 切り替えの瞬間に採点中だった提出は、旧ワーカーが旧レーンで最後まで採点する。
- 切り替え前のdigestで作られた未送出の提出は、新しい環境で公開中の言語に限ってbridgeが付け替える。それ以外のdigestの提出は、従来どおりJEにする。
- DLQに落ちたメッセージは消さない。
- 手順1の最後から手順4の切り替えまでと、その間で中断したときは、ワーカーのアラームのアクションが止まり、burstは増設に使えない。採点はprimaryだけで続く。

#### 切り替えの計測

すべての`rolling`が切り替えの前後の採点待ちを測り、合格しなければ`passed`にしない。
計測は`judge/smoke-api.py --watch`の子プロセスが行う。

- 一時的なCognitoの利用者8人と、それぞれの非公開の問題を作る。5秒ごとに、利用者を順に替えて1件ずつ提出する。1人あたりの提出制限（60秒に2件）には当たらない。
- 各提出の状態を0.5秒ごとに読み、`QUEUED`または`PENDING`を抜けた時点を採点開始とする。提出から採点開始までが待ちで、誤差は0.5秒程度である。
- 合格の条件は3つ。切り替えの時点で待っていた提出と、その後の提出の待ちの最大から、その前に採点を始めた提出の待ちの中央値を引いて10秒以内。拒まれた提出が0件。終わった提出にJEが0件。
- 不合格になるのは、ほかに次の場合である。
  - `switchWatch`が`not-started`（計測を始められない）か`died`（計測が報告を残さずに終わった）。
  - 切り替えの前か後の提出が1件もない。
  - 片付けられないテスト用の利用者が残った（`switchWatchLeftovers: true`）。
- `rolling`が切り替えの途中で落ち、再開時に報告がなければ`switchWatch: "interrupted"`になる。この実行は`passed`になれるが、切り替えは測っていない。
- 計測の子プロセスは、止める指示がなくても15分で自分で終わり、片付けをする。
- 実行ディレクトリのファイルは次のとおり。

| ファイル | 中身 |
| --- | --- |
| `switch-watch.json` | 報告。`status`、`maxWaitMs`、`baselineWaitMs`、`rejected`、`je`と、提出ごとの記録 |
| `switch-watch.progress.json` | 採点を始めた提出の数。切り替え前の待ちに使う |
| `switch-watch.cleanup.json` | まだ片付けていないテスト用の利用者と問題 |
| `switch-watch.log` | 子プロセスの出力 |
| `switch-watch.stop` | 計測を止める合図。`rolling`が作る |
| `switch-at` | bridgeを切り替えた時刻（UNIX秒） |

#### digestが変わらないとき

更新するパッケージも配布物の変更もなければ、準備したdigestは公開中のdigestと同じになる。
切り替えるものがないので、`rolling`は次を行って`status: unchanged`、`step: unchanged`で終わる。
digestが同じなら、最初のburstのカーネル、パッケージ、ワーカーのコード、ランタイムは公開中の環境と同じなので、採点に戻してよい。

- ワーカーのアラームのアクションを元へ戻す。burstの起動は時間がかかり、失敗もあり得るので、その前に戻す。
- 最初のburstを、使用中のレーンに向けて`verify.py start`で起動し、`JudgeInstalledDigest`を付ける。
- 残りのburstのワーカーを有効にして起動する。
- どちらも、その起動回の`worker_started`を待つ。ワーカーは起動のたびにランタイム全体を検証するので、数分かかる。待ちは最大1時間である。
- 全burstが使用中のレーンを公開中のdigestで読んでいることを確かめる。
- 保持期限を15分に縮める。

手順1で更新したbridgeは、そのまま残る。
同じコマンドを再実行しても、AWSのアカウントの確認のほかは何もせずに同じ結果を表示する。
同じ実行ディレクトリでの`prepare`、`run`、`finish`、`rolling-revert`は拒む。
途中で止まったら（`step: restore-unchanged`）、同じコマンドで再開する。再開はburstを止め直さず、アラームのアクションも止め直さない。
残りのburstの起動（`release-bursts`）が失敗したら、そのburstのワーカーのログを調べる。
時間切れなら、その起動回の`worker_started`が出るまで待ち、`release-bursts/`を退避してから再開する。
起動の後の確認だけが通らない（別のレーンや別のdigestを読んでいる）ときに限り、そのburstの`/opt/judge/worker.env`を直してワーカーを起動し直し、`worker_started`を待ってから再開する。
OS更新を配る必要があるなら、更新が公開されてから新しい実行ディレクトリで始める。

採点台はIPv6専用で、IPv6のアドレスを持たないsnapshot.ubuntu.comには届かない。
そのためAPTのスナップショットで時点を固定せず、後の台のパッケージ一覧が最初の台と一致することで版をそろえる。
`apt-get update`は一覧の取得に失敗しても警告だけで成功を返し、古い一覧のまま何も更新しないため、`--error-on=any`で失敗として扱う。
最初の台と残りの台の更新の間（1時間程度）にパッケージが公開されると一致しない。
その場合は再起動前に止まるので、準備したburstが採点を続けている間に原因を確かめ、全台をそろえる配布をやり直す。

### 失敗時の操作

失敗すると`state.json`に`status: failed`と失敗した`step`が残る。
受付停止は使わない。送り出しも止めない。

| 失敗した場所 | 状態 | 対応 |
| --- | --- | --- |
| 手順1でアラームとburstを止める前 | 旧環境のまま採点している。変わったのは、全台の6時間の保持期限と、bridgeのコード（`bridge_package`の版）だけである | 原因を直して同じコマンドで再開する |
| primaryが使用中のレーンを読んでいない（`an earlier rolling has not finished`） | 上と同じ。前の実行が切り替えと旧ワーカーの停止の間で止まっているか、primaryのワーカーが止まっている | 前の実行ディレクトリで`rolling`を再開するか、`rolling-revert`で戻す。前の実行がなければ、primaryのワーカーを調べる。拒まれた実行ディレクトリは再開せず、新しい実行ディレクトリで始める。拒まれる前に、その時点の公開中のdigestを記録しているので、前の実行を`rolling-revert`で戻した後は同じ理由で拒まれ続ける |
| 切り替え前で、アラームとburstを止めた後（`laneSwitchAttempted`がない） | 旧環境のまま採点している。アラームのアクションは止まり、burstのワーカーは止まって無効のままである。ワーカーが無効の台は自分で電源を切らないので、保持期限を過ぎても動き続け、増設にも使えない | 原因を直して同じコマンドで再開する。中止するなら、下の「切り替え前に中止する」で戻す |
| 待機のワーカーが受信できない | 旧環境のまま採点している | 原因（レーンbのIAMなど）を直し、約1分待ってから同じ実行を再開する。確認は直近60秒の失敗だけを見るので、直後の再開は同じ失敗で止まる |
| 待機のワーカーが動いていない | 旧環境のまま採点している | 再開はワーカーを起動し直さない（起動は回収だけ）。原因を直し、最初のburst（`state.json`の`firstHost`）で`systemctl restart judge-worker.service`をSSMで実行する。ランタイムの検証に数分かかるので、その起動回の`worker_started`がジャーナルに出てから再開する |
| bridgeの更新そのもの（`step: switch-lane`で`laneSwitchAttempted: true`） | 切り替わったかどうかは`deployment-status`でしか分からない。Lambdaの更新は全部入るか全く入らないかである | 同じコマンドで再開する。再開は`deployment-status`でbridgeの状態を見て、切り替え済みなら更新を繰り返さない。中止するなら、切り替わっていれば`rolling-revert`、いなければ「切り替え前に中止する」 |
| 切り替え後のAPI、設定の同期、本番APIテスト | 新しいレーンが使用中で、旧ワーカーも旧レーンで動いている | 失敗ログを調べ、直せるなら再開する。新しい環境が壊れているなら`rolling-revert`で戻す |
| 旧レーンの排出が45分で終わらない | 新しいレーンで採点している。旧ワーカーは残りを処理中 | まずprimaryのワーカーが動いているかを確かめる。止まっていて旧レーンにメッセージが残ると、送り直しはレーンが空になるのを待つので、排出は終わらない。ワーカーを起動し直してから再開する。動いていれば、旧レーンに残る提出を調べて再開する。再開はまた45分待つ |
| 切り替え後の残りの台 | 新しい環境の1台で採点している | 同じコマンドで再開する。smokeが不合格だったときは、再開しても同じ結果を回収するだけである。対象ホストの`smoke.log`で原因を調べ、ほかの台のsmokeが終わってから`verify-rest/`を退避して再開する。再開は残りの台のsmokeを登録し直す |
| 全台の健全性の確認（`step: api-smoke`） | 全台が新しい環境で動いている | 最初のburstのワーカーは切り替えの前から動いていて、その起動回に一度でも`judge_code`以外の失敗があると確認を通らない。原因を調べ、そのワーカーを`systemctl restart judge-worker.service`で起動し直し、その起動回の`worker_started`がジャーナルに出てから再開する |
| 計測が不合格（`step: switch-watch-failed`） | 配布そのものは終わっている。全台が新しい環境で、アラームのアクションも保持期限も戻してある | 下の「計測が不合格のとき」 |
| ルートボリュームの差し替え（`reimage-first`、`reimage-plan`、`reimage-rest`、`delete-old-volumes`） | 止まった時点による | 下の[差し替えで止まったとき](#差し替えで止まったとき) |

- 再開には、同じ`rolling`コマンドと同じ`--run-dir`を使う。切り替え済みなら、再開はbridgeを更新し直さず、保存したレーンとdigestを使う。
- bridgeの更新を送った後（`laneSwitchAttempted`か`digestSwitched`がある）の再開は、コンテストの期間が近くても拒まない。止まったままのほうが、burstもアラームも止まったままになるからである。bridgeが切り替わっていなければ、切り替える直前にもう一度期間を確かめる。
- 切り替えから`switched: true`までの間で止まった実行があるときは、新しい実行ディレクトリで始めない。その実行を再開するか、`rolling-revert`で戻す。新しい実行は、primaryが使用中のレーンを読んでいないことで拒まれる。
- 旧版（送り出しを一時停止する版）で作った実行ディレクトリは、この版では再開できない。保存した設定に`request_queue_b`がないので、`configuration changed`か`a rolling update needs request_queue_b`で、台を起動する前に拒む。
- 切り替え後の自動ロールバックは行わない。

#### 切り替え前に中止する

切り替え前に失敗した実行を再開しないと決めたら、次の順で戻す。
この実行ディレクトリは、以後は使わない。

```sh
run="$JUDGE_RELEASE_RUN"
first=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["firstHost"])' "$run/state.json")
alarms=$(python3 -c 'import json, sys; print(*[k for k, v in json.load(open(sys.argv[1]))["alarm_actions"].items() if v])' "$run/state.json")
nodes=$(python3 -c 'import json, sys; print(*json.load(open(sys.argv[1]))["nodes"])' "$run/config.json")
# 止める前に有効だったアラームのアクションを戻す。
[ -z "$alarms" ] || aws cloudwatch enable-alarm-actions --alarm-names $alarms
# 最初のburst以外のburstのワーカーを戻す。結果はlist-command-invocationsで確かめる。
others=$(aws ec2 describe-instances --filters Name=tag:JudgePool,Values=judge-dev Name=tag:JudgeRole,Values=burst \
  --query 'Reservations[].Instances[].InstanceId' --output text | tr '\t' '\n' | grep -vx "$first")
aws ssm send-command --document-name AWS-RunShellScript --instance-ids $others \
  --parameters 'commands=["systemctl enable --now judge-worker.service"]'
# 保持期限を15分に縮める。
aws ec2 create-tags --resources $nodes \
  --tags "Key=JudgeMaintenanceHoldUntil,Value=$(date -u -d '+15 min' +%Y-%m-%dT%H:%M:%SZ)"
```

- 最初のburstは、実行ディレクトリに`os-first/`がなければ、`send-command`の`--instance-ids`に加えて他のburstと同じく戻す。
- `os-first/`があれば、OSの更新を始めているので旧digestでは起動できない。`aws ec2 delete-tags --resources "$first" --tags Key=JudgeInstalledDigest`でタグを外し、`aws ec2 stop-instances --instance-ids "$first"`で止める。タグがないので、bridgeはこの台を起動しない。次の`rolling`か`run`が準備し直す。
- `reimage`のある実行で、`state.json`の`reimage.hosts`に最初のburstがあれば、この手順を使わない。[`reimage-restore`](#reimage-restore)で元のボリュームへ戻す。

#### 計測が不合格のとき

`step: switch-watch-failed`（`status: failed`）は、配布は終わったが計測が合格しなかった状態である。
成功として報告しない。

1. `state.json`の`switchWatch`と`switchWatchLeftovers`、`switch-watch.json`の`maxWaitMs`、`baselineWaitMs`、`rejected`、`je`を読む。
2. テスト用の利用者が残っていれば（`switchWatchLeftovers: true`か、`switch-watch.cleanup.json`の`users`が空でない）、片付ける。
   ```sh
   python3 judge/smoke-api.py --cleanup --function judge-dev-api --api-url https://api.share-oj.net \
     --region ap-northeast-1 --report "$JUDGE_RELEASE_RUN/switch-watch.json"
   ```
3. 計測が不合格だったことを、数値と`switchWatch`の値を添えて報告する。待ちの増加、拒否、JE、計測そのものの失敗のどれかを調べる。
4. 同じコマンドで再開しても、同じ判定を表示するだけで何もしない。
5. この実行の版は、全台の本番APIテストが通った時点で`releases/published.json`の`current`に記録してある（`state.json`の`publishedRecorded: true`）。全台がこの版で採点しているからである。`publishRecordError`が残っていれば、次の配布を始める前に`prune`を実行して記録する。
6. S3の古い版は、この実行では消さない。`prune`はこの実行では記録だけを行い、何も消さずにエラーで終わる。次に`release`を含む配布が合格すると、その配布の版と、`previous`になったこの実行の版が残り、それより前の版が整理で消える。

`switchWatch: "interrupted"`で`passed`になった実行は、切り替えを測っていない。待ちが10秒以内だったとは報告しない。

#### 切り替えを戻す

新しい環境が壊れていたときに、`rolling-revert`で旧環境へ戻す。

```sh
nohup nix develop . --command python3 judge/rollout.py rolling-revert --config "$JUDGE_RELEASE_RUN/config.json" \
  --run-dir "$JUDGE_RELEASE_RUN" > "$JUDGE_RELEASE_RUN-revert.log" 2>&1 < /dev/null &
```

- `--config`には実行ディレクトリに保存した設定を渡す。`judge/.build/rollout.json`を実行の開始後に変えていると、`configuration changed`で拒まれる。
- 使えるのは、bridgeを切り替えた後、旧ワーカーを止める前だけである。旧ワーカーの停止を始めた後（`oldWorkersStopped`、または実行ディレクトリの`switch-stop/`がある）と、切り替える前の実行では、何も変えずに拒む。`laneSwitchAttempted`があって`digestSwitched`がない実行だけは、`deployment-status`を1回読んで切り替わったかを確かめる。
- 戻す前に、旧レーンを旧digestで読んでいるprimaryのワーカーがあることをSSMで確かめる。1台もなければ、何も変えずに拒む。旧ワーカーを起動し直してから、もう一度実行する。
- まだ動いている`rolling`（旧レーンの排出待ちなど）は、先に止める。同じロックを使うので、動いたままでは起動できない。
  - `pgrep -af 'rollout.py rolling --config'`でpythonのプロセスのPIDを確かめ、`kill <PID>`（SIGTERM）を送る。
  - SIGINT（Ctrl-Cや`kill -INT`）は使わない。スクリプトやAIのシェルのような対話のないシェルから`&`で起動したプロセスは、SIGINTを無視する。
  - `rollout.py`はSIGTERMを受けるとすぐに終わり、ロックを放す。`state.json`は最後の`step`のまま`status: running`で残り、`error`は付かない。
  - 計測の子プロセスは別のセッションなので止まらず、15分まで提出を続けてから片付ける。`rolling-revert`と、再開した`rolling`は、残った子プロセスを止めて片付けをやり直す。
  - 実行中だった子のコマンド（`verify.py collect`や`smoke-api.py`）は、そのまま最後まで動くことがある。SSMの処理と同じく、再開がその結果を回収する。
- 順序は次のとおり。
  1. 旧ワーカーが動いていることを確かめる。
  2. bridgeを旧レーンと旧digestへ戻す。直前のdigestは新digestにする。
  3. bridgeのタイムアウト＋5秒待ってから、APIのdigestを旧へ戻す。
  4. 新ワーカーを止め、準備したburstの`JudgeInstalledDigest`を外す。
  5. 準備したburstの台を止める。タグがないので、bridgeはこの台を起動しない。ワーカーのない台はアラームを鳴らすので、アラームのアクションを戻す前に止める。
  6. 新レーンを消去（purge）する。
  7. 新しい環境で終わらなかった提出を、`requeue-digest`で旧環境へ送り直す。新レーンが空になるのは待たない。
  8. 設定（GitHubの変数、Terraformの入力、`request_lane`）を旧へ戻し、ワーカーのアラームのアクションを元へ戻す。ここまでで、戻した状態がそろう。
  9. 新レーンが空になるのを最大180秒待つ。
  10. 残っている計測の子プロセスを止め、テスト用の利用者を片付ける。
  11. 準備したburstのルートボリュームを差し替えた実行（[`reimage`](#ルートボリュームを差し替える)）では、その台を元のボリュームへ戻し（`step: revert-volume`）、新しいボリュームを消して、`JudgeInstalledDigest`に旧digestを付ける。元のボリュームは旧環境のままなので、この台も採点に戻す。差し替えのない実行では、何もしない。
  12. 残りのburst（11で戻したburstを含む）のワーカーを有効にして起動し、その起動回の`worker_started`を待つ（数分、最大1時間）。続けて、旧レーンを旧digestで読んでいることを確かめる。
  13. 保持期限を15分に縮める。
  14. primary 1台で本番APIテストを通す。
- 新しい環境で採点が終わった提出は、そのまま残す。採点し直さない。
- 本番APIテストが通って初めて`status: reverted`になり、再開できなくなる。同じ実行ディレクトリでの`rolling`や`run`は拒まれる。原因を直してから、新しい実行ディレクトリで始める。
- 途中で止まった場合は、同じコマンドで続きから再開する。終わった段階は繰り返さない。bridgeを戻した後に失敗しても、`rolling`には戻らない。
- 戻した後もTerraformの`refresh-only`は実行しない。止めた台は、次の`rolling`か`run`が起動して準備し直す。準備したburstを差し替えた実行では、その台も手順11で採点に戻るので、止めた台は残らない。
- 準備したburstが保持期限（6時間）を過ぎて自分で止まっていると、新ワーカーの停止（`revert-stop`）が失敗する。ホストを起動し、中身のない`revert-stop/`が実行ディレクトリに残っていれば削除してから、同じコマンドで再開する。
- 残りのburstの起動（`step: revert-bursts`）が失敗しても、利用者はprimaryで採点され、設定とアラームのアクションは戻っている。ホストとワーカーのログを調べる。
  - 時間切れなら、その起動回の`worker_started`が出るまで待ち、`revert-bursts/`を退避してから同じコマンドで再開する。
  - ホストが止まっていた、SSMに届かなかったなら、ホストを起動し、`revert-bursts/`を退避してから再開する。
  - 起動の後の確認だけが通らない（別のレーンや別のdigestを読んでいる）ときに限り、そのburstの`/opt/judge/worker.env`を直してワーカーを起動し直し、`worker_started`を待ってから再開する。
- 本番APIテスト（`step: revert-smoke`）が失敗しても、bridgeとAPIは旧環境に戻っている。失敗ログを調べ、同じコマンドで再開する。再開はテストからやり直す。
- 新レーンが180秒で空にならなければ失敗する。送り直しは済んでいる。再開すると65秒待ってから、メッセージが残っていれば消去し直す。

### ルートボリュームを差し替える

`rollout.json`に`reimage`があると、`rolling`は各台のルートボリュームを、Ubuntu 24.04の最新AMIから作ったボリュームに差し替える。
60 GiBの台を34 GiBへ移すために使う（[ADR 0050](../adr/0050-keep-one-runtime-tree-and-reimage-hosts.md)）。
インスタンスID、台の名前、タグ、アラームは変わらない。
`reimage`がなければ、`rolling`はこれまでと同じである。
ワーカーを一度も導入していない台（Terraformが作ったばかりの台）がプールにあると、`rolling`は`reimage.refresh`のない設定を、何もする前に拒む。
`run`、`prepare`、`finish`は、`reimage`のある設定を、何もする前に拒む。

#### 準備

1. 監視エージェントのパッケージ（AWS公式のUbuntu amd64向け）を操作端末で取り、ジョブ用バケットの`agents/<SHA-256>/amazon-cloudwatch-agent.deb`へ置く。
   ```sh
   curl --fail --location -o judge/.build/amazon-cloudwatch-agent.deb \
     https://amazoncloudwatch-agent.s3.amazonaws.com/ubuntu/amd64/latest/amazon-cloudwatch-agent.deb
   agent_sha=$(sha256sum judge/.build/amazon-cloudwatch-agent.deb | cut -d ' ' -f1)
   aws s3 cp judge/.build/amazon-cloudwatch-agent.deb \
     "s3://$(terraform -chdir=infra/judge output -raw job_bucket)/agents/$agent_sha/amazon-cloudwatch-agent.deb"
   echo "$agent_sha"
   ```
2. 新しい形式のリリースを`build-assets.sh`で作る。ランタイムを中に持つ古い形式のリリースは、`rollout.py`が拒む。34 GiBの台にも入らない。
   ```sh
   RUNTIME_ARCHIVE=.build/runtime-functional.tar.gz bash judge/build-assets.sh
   ```
3. `judge/.build/rollout.json`に`runtime_archive`と`reimage`を足す。`runtime_archive`は手順2の`RUNTIME_ARCHIVE`と同じファイルを、リポジトリのルートから書く。`<SHA-256>`は手順1で表示した値である。
   ```json
   "runtime_archive": "judge/.build/runtime-functional.tar.gz",
   "reimage": {
     "volume_size": 34,
     "cloudwatch_agent": {
       "key": "agents/<SHA-256>/amazon-cloudwatch-agent.deb",
       "sha256": "<SHA-256>"
     }
   }
   ```

- 移行は、ADR 0050の変更を取り込んだ後の最初の`rolling`として行う。3台が同じAMIから作り直され、以後は同じ履歴を持つ。
- `reimage`では、`pool`、`release`、`runtime_archive`のどれも省けない。ランタイムのアーカイブがS3にあっても、`runtime_archive`が要る。
- `volume_size`は30から200までの整数（GiB）にする。いまのボリュームより大きいと、その台の差し替えで止まる。同じ大きさの台は差し替えない。
- `refresh`を`true`にすると、同じ大きさの台も差し替える。台を増やすときに使う（[台を増やす](ec2-pool.md#台を増やす)）。省くか`false`なら、同じ大きさの台は差し替えない。使い終わったら外す。残すと、次の`rolling`でも全台を差し替える。
- `cloudwatch_agent.key`は`agents/<SHA-256>/amazon-cloudwatch-agent.deb`の形にし、`sha256`はキーの中の値と同じにする。
- 空の`reimage`も、形の違う`reimage`も拒む。

新しいボリュームに入るのは、user-data、`rolling`の手順（`install.sh`を含む）、`install-observability.sh`が作るものだけである。
台に手で入れた設定は差し替えで消え、下のuser-dataの比較でも見つからない。
移行の前に、primaryとburstの1台で、手で入れた設定が残っていないかを、読み取りだけで調べる。
primaryとburstは役割が違い、台ごとに手を入れた履歴も違うので、両方を見る。
対象は`/etc/systemd/system`、`/etc/apt`、`/etc/sysctl.d`、`/etc/tmpfiles.d`、cron、`apt-mark showmanual`と`apt-mark showhold`、`/etc/judge`などである。
user-dataやインストーラーが作らないものがあれば、差し替えの前にそちらへ足す。

- 台の`/opt/judge/worker.env`を、`terraform -chdir=infra/judge output -json pool_worker_environments`のその台の値と比べる。レーンとdigestの行（`JUDGE_REQUEST_QUEUE_URL=`と`JUDGE_RUNTIME_DIGEST=`）のほかに違いがあれば、差し替えの前にTerraformの側を直す。新しいボリュームの`worker.env`は、user-dataがTerraformの値から書くからである。
- `journalctl --disk-usage`でジャーナルの大きさを記録する。2026-11-29のprimaryは約217 MiBだった。上限は既定でファイルシステムの10%で、34 GiBの台では約3.2 GiBになる。

実行のコマンドは、差し替えのない`rolling`と同じである（[OS更新はローリング更新で配布する](#os更新はローリング更新で配布する)）。
差し替えた台にもOSの更新を行うので、OSの更新と同じ配布になる。
差し替えは、1台あたり10分ほど`rolling`を長くすると見込む。

`rollout.py`は、`reimage`のある`rolling`を始めるときと再開するたびに、全台を起動する前に次を確かめる。
どれかが違えば、その場で止まる。

- `reimage`の設定の形（上）。
- 監視エージェントのパッケージがS3にあること。
- `terraform -chdir=infra/judge output`の`pool_hosts`、`pool_worker_environments`、`cloudwatch_agent_configs`に全台があること。
- 各台に保存されているuser-dataが、`infra/judge/user-data-ec2.sh.tftpl`からいま作る内容と、レーンとdigestの行（`JUDGE_REQUEST_QUEUE_URL=`と`JUDGE_RUNTIME_DIGEST=`）のほかは同じであること。新しいボリュームはuser-dataを最初から実行し、Terraformは`user_data`の変更を無視しているからである。ワーカーを起動する手順が、レーンとdigestを書き直す。

#### 差し替えの順序

[処理の順序](#処理の順序)に、次の段階（`state.json`の`step`）が入る。

| `step` | 入る場所 | すること |
| --- | --- | --- |
| `reimage-first` | 手順1の後（`hold-bursts`の後） | 最初のburstを差し替える。primaryは旧環境で採点を続ける |
| `reimage-plan` | 手順2の前（`reimage-first`の後、`prepare-first`の前） | `terraform -chdir=infra/judge plan`を取り、`aws_instance.pool`に変更か置換が出ていれば止まる。ほかのリソースは見ない。bridgeの更新を送るまでは、再開のたびに行う |
| `reimage-rest` | 手順6の後（`stop-old-workers`の後、残りの台を更新する前。`state.json`では`prepare-rest`の次） | primaryと残りのburstを差し替える。新しい環境の最初のburstだけが採点している |
| `delete-old-volumes` | 手順8の本番APIテストの後（`refresh-state`の前） | 元のボリュームを消す |

1台の差し替えは、次の順に進む。

1. 新しいボリュームを作り、`available`になるのを待つ。AMIのルートのスナップショットから、元のボリュームと同じAZに、gp3、`volume_size`の大きさで、元のボリュームと同じ鍵で暗号化して作り、元のボリュームのタグを写す。AMIは最初の台で`/aws/service/canonical/ubuntu/server/24.04/stable/current/amd64/hvm/ebs-gp3/ami-id`から決め、3台とも同じものを使う。新しいボリュームが`available`になるまで、台は止めず、タグも外さない。
2. 元のボリュームに、`JudgeReimageRun`（この実行のID）、`JudgeReimageHost`（インスタンスID）、`JudgeReimageRole=old`のタグを付ける。
3. 最初のburstだけ、`JudgeInstalledDigest`を外す。公開中のdigestのままだと、採点待ちが滞留したときに、bridgeが差し替えの途中で起動してしまう。
4. 台を止め、元のボリュームを外し、新しいボリュームを同じデバイス名で付けて、インスタンスの終了時に消す設定にする。
5. 台を起動する。cloud-initがuser-dataを最初から実行してSSMエージェントを設定し直すので、SSMに戻るまで数分かかる。10分で戻らなければ止まる。
6. `reimage-check-first`（残りの台は`reimage-check-rest`）で、cloud-initが`status: done`で終わったこと、ルートのファイルシステムが広がったこと（`volume_size`から1 GiBを引いた大きさの95%以上）、swapがないこと、nftablesが動いていること、`/opt/judge/worker.env`があることを確かめる。
7. `reimage-agent-<インスタンスID>`で、監視エージェントのパッケージをS3から取り、`cloudwatch_agent_configs`のその台の設定で`judge/deploy/install-observability.sh`を`ec2`モードで実行する。インストーラーがSHA-256を確かめる。続けて、エージェントが動いていることを確かめる。

その後は、差し替えのない`rolling`と同じく、OSの更新、リリースの導入、指紋の作成、全言語のsmokeが続く。
差し替えた台にはランタイムがないので、インストーラーはS3のアーカイブを読みながら展開する。
パッケージの一覧が変わるので、digestは必ず変わる。

`state.json`の`reimage`に、この実行のID、AMI、スナップショット、台ごとの元と新しいボリュームのIDと進み具合を書く。
再開した実行は、終わった差し替えをやり直さず、新しいボリュームを二重に作らない。
作成に失敗した（`error`の）ボリュームは引き継がず、消して作り直す。
起動まで終えた台は、もう一度止めない。

最初のburstを差し替える前に、その台の`JudgeInstalledDigest`が公開中のdigestであることを確かめる。
タグがないか、別のdigestなら、`prepare the burst by an ordinary rollout`で拒む。
`reimage-restore`と`rolling-revert`は、最初のburstを元のボリュームへ戻して旧digestのタグを付けるので、元のボリュームが公開中の環境でなければならないからである。
確かめるのは、アラームとburstを止める前と、差し替えの直前（`step: reimage-first`）の2回である。
最初のburstの差し替えを記録した後は、差し替えがタグを外すので確かめない。

元のボリュームは、全台の本番APIテストが通るまで残す。
`delete-old-volumes`は、この実行の`JudgeReimageRun`と`JudgeReimageRole=old`が付いていて、どの台にも付いていない（`available`）ボリュームだけを消す。
消したボリュームは`state.json`の`oldVolumesDeleted`に、残したボリュームは理由とともに`oldVolumesKept`に書き、ログに`old root volume kept: <ボリュームID> (<理由>)`と出す。
切り替えの計測が不合格（`step: switch-watch-failed`）でも、配布は終わっているので消す。
60 GiBのボリュームは、残すと1本で月約5.8 USDかかる。
残ったボリュームは理由を調べ、どの台にも付いていないことを確かめてから`aws ec2 delete-volume`で消す。

#### 想定どおりの通知

- primaryを差し替えるために止めている間、primaryのタグは旧digestで、bridgeは新しいdigestを公開している。bridgeはprimaryを起動せず、毎分`capacity_stale_instance`を記録する。`platform`アラームがALARMとOKを1回ずつ通知する。アラームもbridgeも変えない。
- burstを差し替えのために止めている間に、採点待ちが2分以上滞留したときも、その台について同じ記録が出る。
- ワーカーのアラームのアクションは、差し替えのない`rolling`と同じく、`hold-bursts`の前から全台の本番APIテストの後まで止まっている。
- `reimage-restore`と、準備したburstを差し替えた実行の`rolling-revert`では、そのburstのワーカーのアラームが、ALARMとOKを1回ずつ通知することがある。アラームのアクションを戻すのが、その台のワーカーを起動する前だからである。
- 同じとき、ワーカーを止めていたほかのburstのアラームは、アクションを戻す時点でもうALARMなので、ALARMは通知しない。ワーカーが起動すると、それぞれOKを1回通知する。

#### 差し替えで止まったとき

| 止まった時点 | 利用者の状態 | 操作 |
| --- | --- | --- |
| レーンの切り替えの前（`reimage-first`、`reimage-plan`、`prepare-first`など） | 旧環境で採点している | 原因を直して同じコマンドで再開する。`step: reimage-first`で、差し替えた最初のburstが起動しない、SSMに戻らないときは、下の`reimage-redo`で差し替えをやり直す。諦めるときは、下の`reimage-restore`で最初のburstを元のボリュームへ戻す |
| 切り替えの後、旧ワーカーを止める前 | 新しい環境で採点している | 再開する。新しい環境が壊れていれば[`rolling-revert`](#切り替えを戻す)で戻す。最初のburstも元のボリュームへ戻る |
| 旧ワーカーを止めた後（`reimage-rest`以降） | 新しい環境の最初のburstだけで採点している | 再開する。旧環境へ戻す手段はない。`step: reimage-rest`で、差し替えた台が起動しない、SSMに戻らないときは、下の`reimage-redo`でその台の差し替えをやり直す。元のボリュームは`delete-old-volumes`まで残る |

失敗の種類ごとの操作は、次のとおりである。

| 失敗 | 見え方 | 操作 |
| --- | --- | --- |
| 差し替えの途中で止まった（元のボリュームを外した後など） | 台にルートボリュームがなく、起動できない | 同じコマンドで再開する。`rollout.py`は、全台を起動する前に、途中の差し替えを終える |
| 新しいボリュームの作成に失敗した | `the new root volume ... is error; the host was not stopped`か、ボリュームを待つAWSのエラー。台は止まっていない | 同じコマンドで再開する。失敗したボリュームを消して作り直す |
| 差し替えた台がSSMに戻らない | `EC2 pool hosts did not come online in SSM`。再開しても、全台の起動待ちで同じように止まる。user-dataがSSMエージェントを設定する前に失敗している | `reimage-redo`でその台の差し替えをやり直す |
| `reimage-check-*`が通らず、台の上では直せない（cloud-initの失敗など） | `reimage-check-first did not finish`など | `reimage-redo`でその台の差し替えをやり直す |
| `reimage-check-*`か`reimage-agent-*`が失敗し、台の上で直せる | 再開しても同じ結果を回収するだけである | 台のログで原因を調べて直し、そのディレクトリを退避してから再開する（[SSM処理そのものの失敗](#バックアップと失敗時の操作)と同じ） |
| 差し替えた台のsmokeが、時間切れで不合格になる。やり直すたびに項目が違う | `smoke.log`の不合格が、TLEかコンパイルの時間切れだけである。起動し直した台が、混んだ物理ホストに載っている | 下の計測で確かめる。横取りが多ければ、ワーカーが止まっている台に限り、`aws ec2 stop-instances`と`start-instances`で起動し直して別のホストへ移し、測り直してから、`verify-first/`か`verify-rest/`を退避して再開する。採点中の台は止めない |
| 最初のburstのタグが公開中のdigestでない | `prepare the burst by an ordinary rollout` | `state.json`に`alarm_actions`がなければ、アラームもburstも変えていない。そのまま差し替えのない配布を先に行う。あれば、[切り替え前に中止する](#切り替え前に中止する)で戻してから行う |

- CPUの横取り（steal）は、台の上でCPUを使い続けて測る。SSMで次を実行する。3分で終わり、1回の時間の中央値と、横取りされた時間の合計を出す。2026-12-01の移行では、混んだホストの台が中央値1.20秒で合計13.7秒、ほかの台が1.0秒前後で合計1〜3秒だった。横取りされた時間は採点のCPU時間に上乗せされるので、上限に近いsmokeの項目が落ちる。
  ```sh
  python3 - <<'PY'
  import time
  def steal(): return int(open('/proc/stat').readline().split()[8])
  end, rows = time.time() + 170, []
  while time.time() < end:
      before, started, x = steal(), time.perf_counter(), 0
      for i in range(5_000_000): x += i * i % 7
      rows.append((time.perf_counter() - started, (steal() - before) / 100))
  times = sorted(row[0] for row in rows)
  print(f'median {times[len(times) // 2]:.2f}s max {times[-1]:.2f}s steal {sum(row[1] for row in rows):.1f}s')
  PY
  ```
- `reimage-plan`で止まったら、実行ディレクトリの`reimage.tfplan`を読み、採点台に出た変更を調べる。`-chdir`の後の相対パスは`infra/judge`から数えるので、絶対パスで渡す。Terraformはルートボリュームの大きさを無視するので、出ているのはそれ以外の変更である。
  ```sh
  terraform -chdir=infra/judge show "$PWD/$JUDGE_RELEASE_RUN/reimage.tfplan"
  ```
- 最初のburstを差し替えた実行で、準備したdigestが公開中と同じになったときは、`status: unchanged`にせずに止まる。差し替えた台は公開中のdigestの環境ではないので、`reimage-restore`で戻す。
- 最初のburstを差し替えなかった実行（もう`volume_size`の大きさだった）は、`reimage`があっても、差し替えのない`rolling`と同じく`status: unchanged`で終わる。

#### `reimage-restore`

レーンを切り替える前に止まった実行を諦めるときに、最初のburstを元のボリュームへ戻す。

```sh
nohup nix develop . --command python3 judge/rollout.py reimage-restore --config "$JUDGE_RELEASE_RUN/config.json" \
  --run-dir "$JUDGE_RELEASE_RUN" > "$JUDGE_RELEASE_RUN-restore.log" 2>&1 < /dev/null &
```

- 受け付けるのは、最初のburstの差し替えを記録した実行で、bridgeの送り先を切り替えていないものだけである。`passed`、`reverted`、`restored`、`unchanged`で終わった実行と、切り替えた実行は、何も変えずに拒む。`laneSwitchAttempted`があって`digestSwitched`がない実行は、`deployment-status`を読んで切り替わっていないことを確かめる。
- 最初のburstの差し替えを始める前に止まった実行は、記録がないので拒む。その実行は[切り替え前に中止する](#切り替え前に中止する)で戻す。
- まだ動いている`rolling`は、[`rolling-revert`](#切り替えを戻す)と同じく、SIGTERMで先に止める。
- 順序は次のとおり。
  1. `step: restore-volume`：最初のburstを止め、元のボリュームを付け直し、新しいボリュームを消す。元のボリュームからこの実行のタグを外して台を起動し、`JudgeInstalledDigest`に旧digestを付ける。
  2. `step: restore-pool`：残っている計測の子プロセスを止め、ワーカーのアラームのアクションを元へ戻す。全burstのワーカーを有効にして起動し（`restore-bursts`）、旧レーンを旧digestで読んでいることを確かめる。保持期限を15分に縮める。
- `status: restored`、`step: restored`で終わり、以後は再開できない。原因を直してから、新しい実行ディレクトリで始める。
- 途中で止まったら、同じ`reimage-restore`で再開する。`restore-volume`を始めた実行は、`rolling`では再開できない。
- 全burstの起動（`restore-bursts`）が時間切れになったら、その起動回の`worker_started`が出るまで待ち、`restore-bursts/`を退避してから再開する。

#### `reimage-redo`

差し替えた台が起動しない、SSMに戻らないときに、その台の新しいボリュームを捨てて、差し替えをやり直せるようにする。

```sh
# i-0123456789abcdef0は、やり直す台のインスタンスIDに置き換える。
nix develop . --command python3 judge/rollout.py reimage-redo --config "$JUDGE_RELEASE_RUN/config.json" \
  --run-dir "$JUDGE_RELEASE_RUN" --node i-0123456789abcdef0
# 続けて、同じrollingのコマンドで再開する。
```

- 受け付けるのは、その台の差し替えで止まっている実行だけである。次のどれかに当たれば、何も変えずに拒む。
  - `passed`、`reverted`、`restored`、`unchanged`で終わった実行と、`reimage-restore`か`rolling-revert`を始めた実行。
  - `state.json`の`reimage.hosts`に、その台の記録がない実行。
  - `step: reimage-first`では、最初のburst（`firstHost`）のほかの台と、bridgeの更新を送った後（`laneSwitchAttempted`か`digestSwitched`がある）。
  - `step: reimage-rest`では、最初のburst。新しい環境で採点しているからである。
  - それ以外の`step`。
  - その段階のOSの更新を登録した後（実行ディレクトリに`os-first/`か`os-rest/`がある）。その段階の台はどれも差し替えを終えているので、失敗した段階を調べて再開する。
- この2つの`step`で名指しできる台は、ワーカーが止まっている。採点中の台は名指しできない。
- することは次のとおり。
  1. 台を止め、新しいボリュームを外して消す。元のボリュームには触らない。
  2. `state.json`のその台の記録を、差し替えの前へ戻す。`firstReimaged`か`restReimaged`があれば消す。
  3. その段階の確認（`reimage-check-first/`か`reimage-check-rest/`）と、その台の`reimage-agent-<インスタンスID>/`を、`.redo-<時刻>`を付けた名前へ退避する。再開した実行が登録し直す。
- 終わると、台は止まったまま残る。新しいボリュームを付けた後だった台には、ルートボリュームがない。`state.json`の`status`と`step`は変えない。
- 続けて同じ`rolling`で再開すると、全台を起動する前に、その台を新しいボリュームで差し替え直す。
- 途中で止まったら、同じ`reimage-redo`をもう一度実行する。
- まだ動いている`rolling`は、[`rolling-revert`](#切り替えを戻す)と同じく、SIGTERMで先に止める。
- 最初のburstをやり直した後で諦めるときも、`reimage-restore`で元のボリュームへ戻せる。
- ボリュームを手で付け替えたり消したりしない。記録と実際がずれると、再開も`reimage-restore`も止まる。

#### 前の`rolling`を`rolling-revert`で戻した後

`reimage-restore`と、準備したburstを差し替えた実行の`rolling-revert`は、そのburstを元のボリュームへ戻し、旧digestのタグを付ける。
前の`rolling`を`rolling-revert`で戻した後は、最初のburstにタグがなく、ディスクには戻した新しい環境が残っている。
この状態の台を差し替えてから戻すと、公開中のdigestの台として採点に戻せない。
そのため`rollout.py`は、`reimage`のある`rolling`を、最初のburstを差し替える前に拒む（[差し替えの順序](#差し替えの順序)）。
`rolling-revert`の後は、差し替えのない配布を1回終えてから、`reimage`を付けた`rolling`を始める。

#### 完了の後

- 完了条件は、`state.json`の`status: passed`と`step: complete`である。
- `step: switch-watch-failed`で終わった実行も、差し替えと元のボリュームの削除は終わっている。[計測が不合格のとき](#計測が不合格のとき)の対応に加えて、下の確認と`reimage`を外すことを行う。
- 続けて、3台のディスクとファイルシステムを確かめる。`lsblk`でディスク（`nvme0n1`）が34G、`df -h /`でSizeが約32G（`/boot`とEFIの区画と管理領域を引いた大きさ）、Use%が80%以下であればよい。burstは完了の15分ほど後から止まるので、その前に確かめる。
  ```sh
  nodes=$(python3 -c 'import json, sys; print(*json.load(open(sys.argv[1]))["nodes"])' "$JUDGE_RELEASE_RUN/config.json")
  command=$(aws ssm send-command --document-name AWS-RunShellScript --instance-ids $nodes \
    --parameters 'commands=["lsblk -d -o NAME,SIZE /dev/nvme0n1","df -h /"]' --query Command.CommandId --output text)
  # 数秒待ってから読む。
  aws ssm list-command-invocations --command-id "$command" --details \
    --query 'CommandInvocations[].[InstanceId,CommandPlugins[0].Output]' --output text
  ```
- 各台の監視エージェントのメトリクスが届いていることを確かめる。burstのアラームは欠測を正常として扱うので、エージェントが止まっていても鳴らない。台ごとに直近10分のデータ点の数を出し、0の台がないことを見る。止まったburstも0になるので、これも完了の15分以内に行う。
  ```sh
  alarms=$(python3 -c 'import json, sys; print(*json.load(open(sys.argv[1]))["worker_alarms"])' "$JUDGE_RELEASE_RUN/config.json")
  for worker in $alarms; do
    echo "$worker $(aws cloudwatch get-metric-statistics --namespace Judge/judge-dev \
      --metric-name procstat_lookup_pid_count --dimensions "Name=Worker,Value=$worker" --period 60 --statistics Maximum \
      --start-time "$(date -u -d '-10 min' +%Y-%m-%dT%H:%M:%SZ)" --end-time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
      --query 'length(Datapoints)' --output text)"
  done
  ```
- `terraform -chdir=infra/judge plan`に、採点台の変更が出ないことを確かめる。
- `judge/.build/rollout.json`から`reimage`を外す。残したままの`rolling`は、大きさが同じ台を差し替えないが、全台の確認（`reimage-check-*`）と監視エージェントの導入を毎回繰り返す。
- 途中でやめて`reimage-restore`もしなかった実行は、元のボリュームと、タグのないburstを残す。次の2つで探す。`JudgeReimageRole=old`のボリュームが`available`で残っていれば、その実行の`state.json`と照らし、同じ実行ディレクトリで再開するか`reimage-restore`で戻す。`JudgeInstalledDigest`が`None`で動いているburstは、bridgeが増設に使わず、自分でも止まらない。
  ```sh
  aws ec2 describe-volumes --filters Name=tag:JudgeReimageRole,Values=old \
    --query 'Volumes[].[VolumeId,State,Tags[?Key==`JudgeReimageRun`]|[0].Value,Tags[?Key==`JudgeReimageHost`]|[0].Value]' --output text
  aws ec2 describe-instances --filters Name=tag:JudgePool,Values=judge-dev Name=tag:JudgeRole,Values=burst \
    Name=instance-state-name,Values=running \
    --query 'Reservations[].Instances[].[InstanceId,Tags[?Key==`JudgeInstalledDigest`]|[0].Value]' --output text
  ```
- 翌月の請求で、EBSの容量が102 GiBぶんになったことを確かめる。

以下の個別コマンドは、`run`の統合処理を分けて実行したい場合や、障害調査時に使用する。

## 配布前の条件

[ランタイムの再構築と公開](runtime-rollout.md)に従い、APIの受付を止めてから、DBの未dispatch提出と処理中の提出、SQSの要求と結果が空になるまで待つ。
空になった後にdispatchと結果受信を止め、全workerを停止する。
SQSが空というだけでは、DBの未dispatch提出がないことを保証できない。
`rollout.py prepare`は受付停止、排出、処理停止、制御コードのバックアップ、bridgeの先行配布を実行する。
SSM登録とインフラの作成、OS全体のバックアップは別途行う。
失敗時に受付を自動再開する処理も置かない。

以下はリポジトリルートで実行する。
AWS CLIのprofileとregionを設定し、SSMノードはTerraformのホスト一覧と照合する。
新しい配布ごとに異なる実行ディレクトリを使う。
既存のディレクトリは上書きしない。

```sh
export AWS_PROFILE=loop0919
export AWS_DEFAULT_REGION=ap-northeast-1
export JUDGE_RELEASE_RUN="judge/.build/rollout-$(date -u +%Y%m%dT%H%M%SZ)"
# 配布対象のSSMノードのIDに置き換える。
export JUDGE_NODE_1=i-0123456789abcdef0
export JUDGE_NODE_2=i-0123456789abcdef1
export JUDGE_RELEASE_BUCKET="$(python3 -c "import json; print(json.load(open('judge/.build/rollout.json'))['bucket'])")"
export JUDGE_RUNTIME_ARCHIVE="$(python3 -c "import json; print(json.load(open('judge/.build/rollout.json')).get('runtime_archive', ''))")"
mkdir -p "$JUDGE_RELEASE_RUN"
```

## 配布の開始と回収

既存の`deploy-ssm.py`で、SHA-256を固定した配布物を送る。
`--no-wait`ならSSMコマンドの登録後に戻る。
停止済みの各ホストに対して実行する。
例では配布物は事前に`judge/.build/worker.tar.gz`へ構築済みとする。
リリースが指すランタイムのアーカイブがS3になければ、`--runtime-archive`のファイルがそのアーカイブであることを確かめてからアップロードする。
S3にあればアップロードせず、`--runtime-archive`は省いてよい。
S3になく`--runtime-archive`もなければ、SSMに何も登録せずに止まる。
`rollout.json`に`runtime_archive`がなく`JUDGE_RUNTIME_ARCHIVE`が空なら、下のコマンドから`--runtime-archive "$JUDGE_RUNTIME_ARCHIVE"`を外す。

```sh
python3 judge/deploy-ssm.py --instance "$JUDGE_NODE_1" --bucket "$JUDGE_RELEASE_BUCKET" \
  --runtime-archive "$JUDGE_RUNTIME_ARCHIVE" --run-dir "$JUDGE_RELEASE_RUN/install-1" --no-wait
python3 judge/deploy-ssm.py --instance "$JUDGE_NODE_2" --bucket "$JUDGE_RELEASE_BUCKET" \
  --runtime-archive "$JUDGE_RUNTIME_ARCHIVE" --run-dir "$JUDGE_RELEASE_RUN/install-2" --no-wait
```

次の`collect --wait`は通常のPythonプロセスで待機する。
AIのツール呼び出しで待ち続ける必要はない。
端末を閉じる場合は`nohup`やtmuxを使う。
途中でローカルの待機が止まってもSSMの処理は続き、同じディレクトリで結果を再取得できる。

```sh
python3 judge/verify.py collect --run-dir "$JUDGE_RELEASE_RUN/install-1" --wait
python3 judge/verify.py collect --run-dir "$JUDGE_RELEASE_RUN/install-2" --wait
```

## 全ホストの実機検証

両ホストの配布が成功してから実行する。
全ランタイムのsmokeを両ホストで同時に開始する。
通常問題・対話問題の64・315・512 MiB制限について、上限内のACと上限超過のMLEも検証する。
開始だけなら待機は発生しない。

```sh
python3 judge/verify.py submit --run-dir "$JUDGE_RELEASE_RUN/verify" \
  --instance "$JUDGE_NODE_1" --instance "$JUDGE_NODE_2"
nohup python3 judge/verify.py collect --run-dir "$JUDGE_RELEASE_RUN/verify" --wait \
  > "$JUDGE_RELEASE_RUN/verify-wait.log" 2>&1 < /dev/null &
```

初回ディスク読み込みを含め、smokeサービスには90分の待機上限を設ける。
検証は既存の`smoke.sh`を使い、言語の一部だけを選択する環境変数は解除する。
失敗時の詳細ログは、対象ホストの`/var/lib/judge-verification/<runId>/smoke.log`に残る。
`runId`とSSMコマンドIDはローカルの`receipt.json`に記録される。

## 起動と公開

全ホストで同じdigestと同じランタイム一覧が合格した場合だけ起動できる。
起動後は、そのsystemd起動回に属する`worker_started`を待つ。
単にプロセスが存在するだけでは合格にしない。
dispatchと結果受信は、この確認が終わるまで停止したままにする。

```sh
python3 judge/verify.py start --run-dir "$JUDGE_RELEASE_RUN/verify"
nohup python3 judge/verify.py collect --run-dir "$JUDGE_RELEASE_RUN/verify" --wait \
  > "$JUDGE_RELEASE_RUN/start-wait.log" 2>&1 < /dev/null &
```

`collect`が成功すると、`report.json`の`ready`が`true`になる。
そのレポートを既存の`admission.py`へ渡す。
複数ホストを含むレポートは、全ホストの起動完了を確認できなければ公開を拒否する。
公開対象の言語一覧は承認済みの一覧を指定し、smokeに通った全言語を自動公開しない。

公開前にbridgeのdigestをレポートと一致させ、dispatchと結果受信を再開する。
公開後はGitHub Environmentの`JUDGE_RUNTIME_DIGEST`、`JUDGE_ENABLED_RUNTIMES`とTerraform設定を同期する。
これらの設定変更は`rollout.py finish`で実行できる。

```sh
python3 judge/admission.py --function judge-dev-api \
  --smoke-report "$JUDGE_RELEASE_RUN/verify/report.json" \
  --runtimes "$JUDGE_APPROVED_RUNTIMES"
```

## 本番APIでの確認

Python 3.14の公開後、次のコマンドで一時的な非公開問題を作成して確認する。
PythonのIDが変わった場合は`--runtime`で指定する。
Cognitoの招待メールは送信しない。
4件の提出で、非連続の累計2回TLE、TLEが1回の場合、サンプル検証を確認する。
一時問題のメモリ制限は315 MiBとし、512 MiB以外でもAPIから採点完了まで通ることを確認する。
複数台のIDを渡した場合は、2台以上のログに採点区間の重なりがあることも必須とする。
提出を受け取らなかった台は失敗として扱わない。
キューの分配によって同時採点を観測できなかった場合も失敗として返すため、結果を確認して新しいレポート名で再実行する。

```sh
python3 judge/smoke-api.py --function judge-dev-api --api-url https://api.share-oj.net \
  --instance "$JUDGE_NODE_1" --instance "$JUDGE_NODE_2" \
  --report "$JUDGE_RELEASE_RUN/api-report.json"
```

成功時は一時問題と一時アカウントを削除してから`status: passed`を保存する。
プロフィールと提出の監査記録は残る。
後片付けに失敗した場合やプロセスが中断された場合は、同じ引数に`--cleanup`を追加する。
対象を`api-report.cleanup.json`に保存するため、AIがユーザー名をログから探し直す必要はない。
このファイルにパスワードやトークンは保存しない。

### 双方向コミュニケーションの確認

ワーカーの配布に合格し、APIが双方向コミュニケーションの保存を受け付けるようになってから実行する。
非公開の問題で提出1から提出2へ整数を渡し、和を答えたらAC、差を答えたらWAになることを確認する。
後片付けは通常のAPIテストと同じ手順を使う。

```sh
python3 judge/smoke-api.py --function judge-dev-api --api-url https://api.share-oj.net \
  --communication --report "$JUDGE_RELEASE_RUN/communication.json"
```

## 負荷試験

`judge/load-test.py`は、コンテストと同じ形の負荷を本番にかけ、持ちこたえたかを報告する。
採点台の台数やAPIの上限を変えた後に使う。
設計と合格の条件の根拠は[コンテスト150人までの負荷に備える設計](../superpowers/specs/2026-12-03-contest-scale-150-design.md)にある。

- 使い捨ての利用者（メールを送らない`@example.invalid`）を作り、それぞれの非公開の問題へ提出とサンプル検証を送り、コード実行を送る。公開の一覧、順位表、通知には何も出ない。
- 件数と時刻は、コンテストの20分間の記録を、人数の比で増やして使う。採点の重さも、記録の分ごとの採点時間に合わせる。コンテストの序盤は軽い問題が多く、全体の平均（6〜7秒）で流すと、開始直後を実際の約2倍重くしてしまう。
- 記録は2つある。`--profile`で選ぶ。
  - `judge/load-profile.json`（既定）：2026-11-23の100分のコンテスト（53人）の最初の20分。開始直後の集中を見る。採点時間の平均は3.7秒。
  - `judge/load-profile-sustained.json`：2026-11-22の3.5時間のコンテスト（79人）で、採点の仕事量がいちばん多かった20分。重い採点が続く状態を見る。採点時間の平均は6.4秒。
- 開いたタブと同じ頻度で、自分の提出、過去のコンテストの順位表などを読む。順位表を読むコンテストは`--contest`で指定する。終了済みで公開のものにする。
- 要求は利用者のトークンを付けてAPIへ直接送る。フロントエンドのLambdaは通らない。
- 始める前に全台を起動し、ワーカーの準備を待つ。終わると保持期限を15分に縮め、burstは自分で止まる。
- 参加者のいるコンテストが開催中か、3時間以内に始まるなら、何もせずに拒む。

```sh
export JUDGE_LOAD_RUN="judge/.build/load-$(date -u +%Y%m%dT%H%M%SZ)"
python3 judge/load-test.py --config judge/.build/rollout.json --run-dir "$JUDGE_LOAD_RUN" \
  --contest 終了済みの公開コンテストのID --people 50 --people 100 --people 150
```

`--people`を並べると、その順に段階を分けて実行する。
段階が不合格なら、次の段階へ進まない。
1段階は20分で、その後にCloudWatchの値がそろうのを3分待つ。

次のどれかになったら、新しい負荷を止める。送り出し済みの採点は、そのまま終わらせる。

- 採点開始までの待ちが120秒を超えた。
- APIが、利用者ごとの制限でない429か5xxを、10秒続けて返した。
- DBのCPUが80%を超えた、または`EBSByteBalance%`が80%を下回った。
- `Ctrl+C`を受けた。

結果は実行ディレクトリの`report.json`に残る。
完了条件は`status: passed`である。
段階ごとの`failed`に、外した条件が入る。

| 測るもの | 合格の条件 |
| --- | --- |
| 提出とサンプル検証の、採点開始までの待ち（`judge.maxWaitSeconds`。道具が1秒ごとに状態を読んで測る） | 最長60秒以内 |
| コード実行の、受け付けから結果まで（`judge.codeRunP90Seconds`） | 90%が60秒以内 |
| 結果の出なかった採点、JE、段階の間に増えたDLQのメッセージ | 0件 |
| 受け付けられなかった採点、成功でも想定した404でもない応答（401や400など）、道具の中のエラー | 0件 |
| 受け付けられた採点と送った読み取り | 計画の95%以上 |
| APIのLambdaのスロットル、HTTP APIの5xx、制限でない429、bridgeのErrorsとThrottles | 0件 |
| DBのCPU | 最大70%未満 |
| DBの接続 | 最大150本未満 |
| DBの`EBSByteBalance%` | 90%以上 |

- `judge.logMaxWaitSeconds`は、bridgeとワーカーのログから出した待ち（送り出しから受け取りまで）である。同じ時間帯のほかの利用者の採点も含む。
- `judge.logJudgeMeanSeconds`は、ログから出した採点の時間（受け取りから終了まで）の平均である。記録の平均（`judge.recordedJudgeMeanSeconds`）の9割に届かなければ、その段階は不合格にする。軽すぎる負荷で合格させないためである。届かないときは`--work`で重さを上げる。
- 終わると、問題を消し、アカウントをAPIの退会で消す。プロフィールは退会済みになり、提出の記録は残る。
- 中断したときや後片付けに失敗したときは、同じ`--run-dir`に`--cleanup`を付けて片付ける。保持期限も15分に縮める。対象は`load.cleanup.json`にある。記録の形は`smoke-api.py`と同じなので、`judge/smoke-api.py --cleanup --report "$JUDGE_LOAD_RUN/load.json"`でも問題とCognitoの利用者を消せる（プロフィールは退会済みにならない）。
- `rolling`の実行中には流さない。道具は全台の保持期限を3時間にし、終わると15分に縮めるので、`rolling`の保持期限を短くしてしまう。

## 終了コードと記録

| コマンド | 0 | 1以上 |
| --- | --- | --- |
| `deploy-ssm.py --no-wait` / `verify.py submit` / `verify.py start` | SSM登録済み（処理完了ではない） | 登録失敗 |
| `verify.py collect` | 対象ホストすべて成功 | 3は処理中、1は失敗 |
| `smoke-api.py` | 判定確認と後片付けが成功 | 検証または後片付けに失敗 |

`status.json`は直近の回収結果であり、バックグラウンドの回収プロセスを起動していなければ自動更新されない。
SSMがまだ処理中なら、同じ`collect`で再開する。
SSM自体が失敗した場合は原因を解消して新しい実行ディレクトリで検証し直す。
SSM登録直後からIDの保存までの間にプロセスが中断された場合、`collect`は不足IDを検出して停止する。
その場合はSSMのコメントにあるrunIdから登録済みコマンドを確認し、二重に配布を開始しない。

配布記録にはコミット、配布物SHA-256、`receipt.json`、`report.json`、API検証結果を残す。
通常は結果JSONだけを確認し、失敗時に限ってAIへ該当ログを渡す。

## 自動テスト

```sh
python3 -m unittest discover -s judge/tests -v
```

既存CIがこのコマンドを実行するため、追加のCI設定は不要である。
AWS呼び出しを模擬し、ホスト欠落、digest不一致、古いrunId、実機テスト失敗、起動前の公開拒否、APIテストと後片付けを検証する。
実機の28ランタイムテストと本番APIテストは運用時に実行し、単体テストで代替しない。
