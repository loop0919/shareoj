# 採点台のディスクを小さくする Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 採点台のインストーラーが更新用の余白を使わないようにし、`judge/rollout.py rolling`が各台のルートボリュームを34 GiBのものへ差し替えられるようにする。

**Architecture:** ランタイムのアーカイブをリリースから分け、台は旧ツリーを消してからS3の内容を読みながら展開する。`rolling`は、台のワーカーが止まっている2か所（最初のburstの更新前、旧ワーカーの停止後）で、AMIから作った新しいボリュームへルートを差し替え、cloud-initと監視エージェントの導入を待ってから、いまの更新手順を続ける。EC2の操作は新しい`judge/reimage.py`に置き、`rollout.py`は順序と再開だけを持つ。

**Tech Stack:** Python 3標準ライブラリ（`judge/rollout.py`、`judge/reimage.py`、`judge/deploy-ssm.py`）、bash（`judge/deploy/`、`judge/build-assets.sh`）、Terraform（`infra/judge`）、AWS CLI。

**Spec:** [docs/superpowers/specs/2026-11-29-smaller-judge-disks-design.md](../specs/2026-11-29-smaller-judge-disks-design.md)

## Global Constraints

- ディスクは1台34 GiB。ふだんの使用率は80%以下。ディスクのアラーム（85%）は変えない。
- ワーカーのコード（`judge/runner/`）、bridge（Go）、アラームの定義は変えない。
- runtime digestの計算は変えない。`/opt/judge/assets/runtime-archive.sha256`は、いまと同じ値でいまと同じ場所に置く。
- インスタンスを作り直さない。台の名前、ID、タグ、アラームはそのまま使う。
- `reimage`のない`rolling`と、`run`、`prepare`、`finish`の順序と完了条件は変えない。
- 本番のAWSへの操作（`terraform apply`、`rollout.py`の実行、台へのSSMコマンド）は、この計画では行わない。末尾の「計画の外」を利用者が別に指示する。
- このリポジトリは公開されている。アカウントID、バケット名、インスタンスIDなどは書かない。例には`123456789012`、`i-0123456789abcdef0`を使う。
- コミットメッセージは`prefix: 対応内容`の形式で日本語。タスクごとにコミットする。
- コードのコメントは英語、文書は日本語（既存にならう）。Pythonは標準ライブラリだけを使う。
- コードを変えたタスクの最後に`graphify update .`を実行する。
- テストの実行：
  - Python：`python3 -m unittest discover -s judge/tests -v`
  - Terraform：`terraform -chdir=infra/judge validate`と`terraform -chdir=infra/judge test`（`nix develop`の中で実行する）

## Review Focus

1. ボリュームを作った直後、`state.json`に書く前に実行が落ちた。再開した実行は同じボリュームを使い、二重に作らない（Task 5）。
2. ランタイムの展開の途中で通信が切れた。台に半端なツリーも`runtime-archive.sha256`も残さず、同じインストールをやり直すと最初から入る（Task 2）。
3. `reimage-restore`がレーンの切り替えの後に呼ばれた。何も変えずに拒む。`reimage`のない実行の`rolling-revert`は、いまと同じ動きをする（Task 8）。
4. 元のボリュームを消すとき、台に付いているボリュームや、この実行のタグがないボリュームが混ざっていた。それは消さずに残し、理由を記録する（Task 5）。
5. 切り替えの後に再開した`rolling`が、新環境で採点中の最初のburstをもう一度差し替えようとする。差し替えは1回だけで、採点中の台を止めない（Task 5、Task 7）。

---

### Task 1: OSの更新で、使わなくなったパッケージとaptのキャッシュを消す

**Files:**
- Modify: `judge/rollout.py`（`os_update_command`）
- Test: `judge/tests/test_rollout.py`

- [ ] **Step 1: 失敗するテストを書く**

```python
def test_os_update_removes_unused_packages_and_the_apt_cache(self):
    script = rollout.os_update_command('a' * 32)
    subprocess.run(['bash', '-n'], input=script, text=True, check=True)
    order = [script.index(text) for text in ('full-upgrade', 'apt-get -y autoremove --purge', 'apt-get clean', '> "$state/packages.txt"')]
    self.assertEqual(order, sorted(order))
```

- [ ] **Step 2: 失敗を確かめる**

Run: `python3 -m unittest discover -s judge/tests -k removes_unused -v`
Expected: FAIL（`ValueError: substring not found`）

- [ ] **Step 3: `os_update_command`に2つのコマンドを足す**

`full-upgrade`と同じ`if ! { ...; } > "$state/apt.log" 2>&1`の中で、`full-upgrade`の後に`apt-get -y autoremove --purge`と`apt-get clean`を実行する。失敗したら、いまと同じく`apt.log`の末尾を出して終了する。パッケージの一覧を取るのはその後のままにする。

- [ ] **Step 4: 通ることを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v`
Expected: PASS

- [ ] **Step 5: Commit**

`git commit -m "feat: OSの更新で使わなくなったパッケージとaptのキャッシュを消す"`

---

### Task 2: ランタイムの導入を、余白を使わないスクリプトへ分ける

**Files:**
- Create: `judge/deploy/install-runtime.sh`
- Modify: `judge/deploy/install.sh:40-62,82`、`judge/build-assets.sh`
- Test: `judge/tests/test_install_runtime.py`（新規）、`judge/tests/test_release.py`

**Interfaces:**
- Produces: `install-runtime.sh <アーカイブのSHA-256> <展開後のバイト数> <URL>`。環境変数`JUDGE_RUNTIME_PARENT`（既定`/opt`）と`JUDGE_ASSETS`（既定`/opt/judge/assets`）で置き場所を変えられる（テスト用）。アーカイブの最上位は`judge-runtimes/`。
- Produces: リリースの中の`runtime-archive.sha256`（64桁の16進と改行）と`runtime-tree-bytes`（10進。アーカイブを伸長したtarのバイト数）。リリースは`runtime.tar.gz`を含まない。
- Produces: `install.sh`は環境変数`JUDGE_RUNTIME_URL`を`install-runtime.sh`の第3引数へ渡す。

`install-runtime.sh`の動き：

1. `$JUDGE_ASSETS/runtime-archive.sha256`が第1引数と同じで、`judge-runtimes`があれば、何もせず0で終わる。URLが空でもよい。
2. 違うのにURLが空なら失敗する。
3. 空き容量を確かめる。`df`の空き＋消すもの（現行ツリー、`judge-runtime.staging`、`judge-runtimes.previous-*`、古い`judge-runtime.??????`）の`du`の合計が、第2引数＋2147483648に足りなければ、何も消さずに失敗する。
4. `runtime-archive.sha256`を消し、手順3で数えたものを消す。
5. `curl --fail --location --proto '=https'`の出力を、SHA-256を計算しながら`judge-runtime.staging`へ`tar -xz`で展開する。`set -o pipefail`で、どの段の失敗も拾う。
6. SHA-256が第1引数と同じなら、`judge-runtime.staging/judge-runtimes`を`judge-runtimes`へ移し、`runtime-archive.sha256`を書く。違えば`judge-runtime.staging`を消して失敗する。

- [ ] **Step 1: `test_install_runtime.py`に失敗するテストを書く**

`test_release.py`と同じく、`PATH`の先頭に偽の`curl`を置く。偽の`curl`は環境変数で指定されたファイルを標準出力へ流す（`truncated`のときは前半だけ流して18で終わる。`forbidden`のときは呼ばれたら失敗する）。アーカイブは`tarfile`で作った`judge-runtimes/marker`入りのgzipを使う。

| テスト | 入力 | 確かめること |
| --- | --- | --- |
| `test_same_archive_touches_nothing` | 記録済みのSHAと同じ、`curl`は`forbidden` | 終了0。ツリーのファイルがそのまま |
| `test_new_archive_replaces_the_tree_and_records_the_sha` | 旧ツリーあり、新しいアーカイブ | 旧ファイルがなく新ファイルがある。SHAの記録が新しい値。`judge-runtime.staging`と`previous-*`がない |
| `test_first_install_on_an_empty_host` | ツリーも記録もない | ツリーと記録ができる |
| `test_insufficient_space_deletes_nothing` | 第2引数が`10**15` | 終了が0でない。旧ツリーとSHAの記録がそのまま |
| `test_sha_mismatch_leaves_no_tree_and_no_sha` | 第1引数が別のSHA | 終了が0でない。`judge-runtimes`、SHAの記録、`judge-runtime.staging`がない |
| `test_truncated_download_then_retry_installs` | 1回目`truncated`、2回目は正常 | 1回目は0でなく、ツリーも記録もない。2回目でツリーと記録ができる |
| `test_previous_trees_and_stale_staging_are_removed` | `judge-runtimes.previous-<sha>`と`judge-runtime.staging`がある | 導入の後、どちらもない |
| `test_a_changed_archive_without_a_url_fails_before_deleting` | SHAが違い、URLが空 | 終了が0でない。旧ツリーがそのまま |

- [ ] **Step 2: 失敗を確かめる**

Run: `python3 -m unittest discover -s judge/tests -p test_install_runtime.py -v`
Expected: FAIL（スクリプトがない）

- [ ] **Step 3: `install-runtime.sh`を書く**

- [ ] **Step 4: `test_release.py`を新しい形式に合わせて直す**

ランタイムのフィクスチャは本物のgzipにする。確かめること：リリースに`runtime.tar.gz`がない。`runtime-archive.sha256`がフィクスチャのSHA-256と改行である。`runtime-tree-bytes`が`len(gzip.decompress(fixture))`である。`install-runtime.sh`が`judge/deploy/install-runtime.sh`と同じ内容で入っている。

- [ ] **Step 5: `build-assets.sh`と`install.sh`を直す**

`build-assets.sh`は、`RUNTIME_ARCHIVE`をリリースへ写す代わりに上の2つのファイルを書き、`install-runtime.sh`を写す。バイト数は`gzip -dc | wc -c`で数え（約2分半かかる）、`.build/runtime-tree-bytes.<SHA-256>`に置いて次からは読む。
`install.sh`は、ランタイムを展開していた部分（40〜62行）を`bash ./install-runtime.sh "$(cat runtime-archive.sha256)" "$(cat runtime-tree-bytes)" "${JUDGE_RUNTIME_URL:-}"`に置き換え、末尾の`rm -f runtime.tar.gz`を消す。

- [ ] **Step 6: 通ることを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v` と `bash -n judge/deploy/install.sh judge/deploy/install-runtime.sh judge/build-assets.sh`
Expected: PASS

- [ ] **Step 7: Commit**

`git commit -m "feat: ランタイムをリリースから分け、旧ツリーを消してから読みながら展開する"`

---

### Task 3: ランタイムを別のS3オブジェクトで配る

**Files:**
- Modify: `judge/deploy-ssm.py`、`judge/rollout.py`（`prepare_hosts`、`main`）、`judge/rollout.example.json`、`judge/README.md`
- Delete: `judge/deploy.sh`
- Test: `judge/tests/test_deploy_ssm.py`（新規）、`judge/tests/test_rollout.py`

**Interfaces:**
- Consumes: Task 2のリリースの形式と`JUDGE_RUNTIME_URL`。
- Produces: `deploy-ssm.py`の関数`runtime_reference(release: Path) -> str`（リリースが指すアーカイブのSHA-256）と`install_command(release_url: str, release_sha: str, runtime_url: str) -> str`。引数`--runtime-archive PATH`。
- Produces: S3のキー`runtimes/<アーカイブのSHA-256>/runtime.tar.gz`。
- Produces: `rollout.json`の`runtime_archive`（パス。省略できる）。`state.json`の`runtimeArchiveSHA256`（リリースが指すSHA-256。リリースのある実行で書く）。

`deploy-ssm.py`の動き：

- `runtime_reference`は、リリースに`runtime-archive.sha256`がないか、`runtime.tar.gz`が入っていれば`ValueError('old-format release')`を出す。34 GiBの台には古い形式が入らない。
- `runtimes/<SHA>/runtime.tar.gz`がS3になければ、`--runtime-archive`のファイルのSHA-256が一致することを確かめてアップロードする。ファイルの指定がないか、SHA-256が違えば、台に何も送らずに終わる。
- リリースとランタイムの両方に、いまと同じ方法（dualstackのエンドポイント、3600秒）で署名付きURLを作る。
- 台のコマンドは、いまの内容の最後を`JUDGE_RUNTIME_URL=<URL> bash /opt/judge-release/install.sh`にする。

`rollout.py`は、`deploy-ssm.py`を呼ぶ2か所で`runtime_archive`があれば`--runtime-archive`を渡す。`main`は、`release`と`bridge_package`のSHA-256を確かめているところで`runtime_archive`も同じように確かめ、`runtimeArchiveSHA256`を書く。

- [ ] **Step 1: 失敗するテストを書く**

`test_deploy_ssm.py`は`importlib.util.spec_from_file_location`で`deploy-ssm.py`を読む。

```python
def test_an_old_format_release_is_refused(self):       # runtime.tar.gz入りのtar → ValueError
def test_the_reference_is_the_bundled_sha(self):       # runtime-archive.sha256の値を返す
def test_the_host_command_passes_the_runtime_url_to_the_installer(self):
    command = module.install_command('https://example.com/w?a=1&b=2', 'a' * 64, 'https://example.com/r?c=3&d=4')
    subprocess.run(['bash', '-n'], input=command, text=True, check=True)
    self.assertIn("JUDGE_RUNTIME_URL='https://example.com/r?c=3&d=4' bash /opt/judge-release/install.sh", command)
    self.assertLess(command.index('sha256sum -c'), command.index('install.sh'))
```

`test_rollout.py`には、`prepare_hosts`が`runtime_archive`を`--runtime-archive`として渡すこと、`runtime_archive`のない設定では渡さないことを足す（`test_rest_of_pool_must_match_the_first_package_list_and_digest`の組み方にならう）。

- [ ] **Step 2: 失敗を確かめる**（Expected: FAIL、関数がない）
- [ ] **Step 3: 実装する**
- [ ] **Step 4: `judge/deploy.sh`と、`judge/README.md`のそれを使う手順を削除する**

`grep -rn "deploy\.sh" --include=*.md --include=*.py --include=*.sh --include=*.yml . | grep -v "\.claude/worktrees\|graphify-out"`で、ほかに参照がないことを確かめる。

- [ ] **Step 5: `rollout.example.json`に`"runtime_archive": "judge/.build/runtime-functional.tar.gz"`を足す**
- [ ] **Step 6: 通ることを確かめる**（`python3 -m unittest discover -s judge/tests -v`、Expected: PASS）
- [ ] **Step 7: Commit**

`git commit -m "feat: ランタイムのアーカイブを別のS3オブジェクトで配り、Lightsail向けの配布スクリプトを消す"`

---

### Task 4: S3に、公開中の版と直前の版を残す

**Files:**
- Modify: `judge/rollout.py`（`prune_worker_releases`、`cleanup_after_success`）
- Test: `judge/tests/test_rollout.py`

**Interfaces:**
- Consumes: `state['releaseSHA256']`、`state['runtimeArchiveSHA256']`（Task 3）。
- Produces: S3のオブジェクト`releases/published.json`。内容は`{"current": {"release": "<SHA>", "runtime": "<SHA>"}, "previous": {"release": "<SHA>", "runtime": "<SHA>"} | null}`。
- Produces: `record_published(config, state) -> dict`（書いた内容を返す）。

動き：

- `cleanup_after_success`は、掃除の前に`record_published`を呼ぶ。いまの`current`が今回の組と同じなら何も変えない。違えば、いまの`current`を`previous`へ移す。オブジェクトがなければ`previous`は`null`にする。
- `prune_worker_releases`は、`published.json`の`current`と`previous`が指すもの以外の`releases/<SHA>/worker.tar.gz`と`runtimes/<SHA>/runtime.tar.gz`の全バージョンを消す。いまある確認（アカウント、公開中のdigest、公開中のリリースより新しいアップロードがないこと、バージョンのないオブジェクトがないこと）は残す。
- `published.json`がJSONとして読めないか、上の形でなければ、`ValueError`を出して何も消さない。いまの`releasePruneError`の経路に乗る。
- リリースのない`rolling`（OSの更新だけ）は、いまと同じく何もしない。

- [ ] **Step 1: 失敗するテストを書く**

S3は、キーからバージョンの一覧と内容を引ける辞書の偽物にする。

| テスト | 確かめること |
| --- | --- |
| `test_prune_keeps_the_current_and_previous_versions` | 3世代あるとき、2世代前のリリースとランタイムだけが消える |
| `test_first_publication_has_no_previous` | `published.json`がないとき、`previous`が`null`で書かれ、公開中の組だけが残る |
| `test_republishing_the_same_release_keeps_the_previous_one` | 同じ組でもう一度通しても`previous`が変わらない |
| `test_a_release_that_keeps_the_runtime_keeps_one_runtime_archive` | リリースだけが変わったとき、`current`と`previous`が同じランタイムを指し、そのアーカイブは消えない |
| `test_prune_deletes_nothing_when_published_json_is_malformed` | `ValueError`。`delete-objects`が呼ばれない |

いまの掃除のテストは、新しい規則に合わせて直す。

- [ ] **Step 2: 失敗を確かめる**
- [ ] **Step 3: 実装する**
- [ ] **Step 4: 通ることを確かめる**
- [ ] **Step 5: Commit**

`git commit -m "feat: S3に公開中の版と直前の版のリリースとランタイムを残す"`

---

### Task 5: ルートボリュームを差し替える（`judge/reimage.py`）

**Files:**
- Create: `judge/reimage.py`
- Test: `judge/tests/test_reimage.py`（新規）

**Interfaces:**
- Consumes: `verify.aws(region, *args)`。
- Produces（`persist`は`state`を`state.json`へ書く引数なしの関数）:

```python
UBUNTU_AMI_PARAMETER = '/aws/service/canonical/ubuntu/server/24.04/stable/current/amd64/hvm/ebs-gp3/ami-id'
def check_config(config) -> None
def start_run(config, state, persist) -> None          # state['reimage'] = {'run', 'ami', 'snapshot', 'hosts': {}} を1回だけ作る
def swap_in(config, state, node, persist, untag=False) -> None
def swap_back(config, state, node, persist) -> None
def delete_old_volumes(config, state, persist) -> list  # 消したボリュームのID
def render_user_data(template: str, region: str, worker_environment: str) -> str
def user_data_differences(stored: str, rendered: str) -> list  # 違う行
```

- Produces: `state['reimage']['hosts'][node] = {'old': <ID>, 'new': <ID>, 'device': <名前>, 'swapped': bool, 'started': bool}`。`state['reimage']['deleted']`と`state['reimage']['kept']`（IDから理由への辞書）。
- Produces: ボリュームのタグ`JudgeReimageRun`（実行のID）、`JudgeReimageHost`（インスタンスID）、`JudgeReimageRole`（`old`か`new`）。

`check_config`が拒むもの：`reimage.volume_size`が30〜200の整数でない。`cloudwatch_agent.key`が`agents/<64桁の16進>/amazon-cloudwatch-agent.deb`でない。`cloudwatch_agent.sha256`がキーの中の値と違う。`pool`、`release`、`runtime_archive`のどれかがない。

`swap_in`の手順。どの手順も、EC2のいまの状態を読んで、済んでいれば飛ばす。

1. 台の記録があり`started`なら、何もせずに戻る（採点中の台を止めない）。
2. 台の記録がなく、いまのルートボリュームが`volume_size`と同じ大きさなら、何もせずに戻る。小さければ`ValueError`。
3. 元のボリュームのIDとデバイス名を記録して`persist`する。
4. 新しいボリュームを探す。記録にIDがあればそれを使う。なければ、3つのタグ（`Role=new`）で`describe-volumes`を引く。それでもなければ作る：`state['reimage']['snapshot']`から、同じAZに、gp3、`volume_size`、暗号化あり、元のボリュームと同じKMSの鍵で作る。タグは元のボリュームのもの（`aws:`で始まるものを除く）に3つを足す。IDを記録して`persist`し、`available`を待つ。
5. 元のボリュームに3つのタグ（`Role=old`）を付ける。
6. `untag`なら、インスタンスの`JudgeInstalledDigest`タグを消す。
7. インスタンスを止め、`stopped`を待つ。
8. 元のボリュームが付いていれば外し、`available`を待つ。新しいボリュームが付いていなければ、記録したデバイス名で付け、`in-use`を待つ。
9. そのデバイスの`DeleteOnTermination`を`true`にする。
10. 新しいボリュームから3つのタグを消す（Terraformのplanに差を出さないため）。`swapped`を記録して`persist`する。
11. インスタンスを起動し、`running`を待つ。`started`を記録して`persist`する。

`swap_back`は、記録のある台だけを受け付ける。台を止めて待ち、新しいボリュームを外し、元のボリュームを同じデバイス名で付け、`DeleteOnTermination`を`true`にする。新しいボリュームを消し、元のボリュームから3つのタグを消し、台の記録を消して`persist`する。最後に台を起動して`running`を待つ。途中から再開しても同じ結果になるようにする。

`delete_old_volumes`は、`swapped`の台の元のボリュームのうち、`available`で、`JudgeReimageRun`がこの実行のIDで、`JudgeReimageRole`が`old`のものだけを消す。それ以外は消さず、`kept`に理由を書く。例外は出さない。

`user_data_differences`は、`JUDGE_REQUEST_QUEUE_URL=`と`JUDGE_RUNTIME_DIGEST=`で始まる行を除いて比べる。`render_user_data`は`${region}`と`${worker_environment}`だけを置き換える。

- [ ] **Step 1: 偽のEC2と失敗するテストを書く**

`test_reimage.py`に、インスタンスとボリュームを辞書で持つ`FakeEC2`を置く。`__call__(region, service, operation, *args)`が`reimage.aws`の代わりになり、`describe-instances`、`describe-volumes`、`describe-images`、`get-parameter`、`create-volume`、`create-tags`、`delete-tags`、`stop-instances`、`start-instances`、`detach-volume`、`attach-volume`、`modify-instance-attribute`、`delete-volume`、`wait`に答え、呼ばれた操作を`calls`に残す。`fail_at`番目の呼び出しで例外を出せるようにする。

| テスト | 確かめること |
| --- | --- |
| `test_swap_in_replaces_the_root_volume` | ルートが新しいボリュームになる。34 GiB、gp3、暗号化あり、同じAZと鍵。タグは元のボリュームと同じで`JudgeReimage*`がない。`DeleteOnTermination`が`true`。台は`running`。元のボリュームは`available`で`Role=old`。`create-volume`が`stop-instances`より前 |
| `test_untag_removes_the_digest_tag_before_the_stop` | `untag=True`で、`JudgeInstalledDigest`の`delete-tags`が`stop-instances`より前。`untag=False`では呼ばれない |
| `test_a_crash_between_create_and_save_reuses_the_volume` | `create-volume`の直後の`persist`で例外を出し、やり直す。`create-volume`は合計1回 |
| `test_a_resume_from_any_call_ends_in_the_same_state` | `fail_at`を0から最後まで動かし、落として再開する。どの場合も最後の状態が中断なしの実行と同じで、新しいボリュームは1つ |
| `test_a_started_host_is_never_stopped_again` | `started`の台に`swap_in`を呼ぶ。`stop-instances`が呼ばれない |
| `test_a_host_already_at_the_size_is_skipped` | 記録がなくルートが34 GiBの台。`create-volume`が呼ばれない |
| `test_swap_back_restores_the_old_volume_and_deletes_the_new` | ルートが元のボリュームに戻る。新しいボリュームがない。元のボリュームに`JudgeReimage*`がない。台の記録がない。途中で落として再開しても同じ |
| `test_delete_old_volumes_skips_attached_and_untagged_volumes` | 付いているもの、`JudgeReimageRun`が違うもの、タグのないものは残り、`kept`に載る。条件を満たすものだけ消える |
| `test_check_config_rejects_bad_values` | 上に挙げた設定をそれぞれ拒む |
| `test_user_data_differences_ignores_lane_and_digest` | レーンとdigestの行だけ違うとき空のリスト。ほかの行が違えばその行を返す |

- [ ] **Step 2: 失敗を確かめる**（Expected: FAIL、`reimage`がない）
- [ ] **Step 3: `reimage.py`を書く**
- [ ] **Step 4: 通ることを確かめる**
- [ ] **Step 5: Commit**

`git commit -m "feat: 採点台のルートボリュームを差し替える処理を加える"`

---

### Task 6: 差し替えた台の確認と、監視エージェントの導入

**Files:**
- Modify: `judge/reimage.py`
- Test: `judge/tests/test_reimage.py`

**Interfaces:**
- Produces:

```python
def bootstrap_check_command(volume_size: int) -> str
def observability_command(deb_url: str, sha256: str, agent_config: str, installer: str) -> str
```

`bootstrap_check_command`の台での動き：`cloud-init status --wait`を待ち、状態が`done`でなければ失敗する。`/`のファイルシステムが`(volume_size * 1024 - 1024) * 0.95` MiB以上であること、`swapon --noheadings`が空であること、`nftables`が動いていること、`/opt/judge/worker.env`が空でないことを確かめる。

`observability_command`の台での動き：一時ディレクトリに、`installer`（`judge/deploy/install-observability.sh`の内容）と`agent_config`（JSON）をbase64から書き戻す。`deb_url`を`curl --fail --location --proto '=https'`で取る。`bash install-observability.sh <deb> <sha256> <json> ec2`を実行し、`amazon-cloudwatch-agent`が動いていることを確かめる。`sha256`が64桁の16進でなければ、Pythonの側で`ValueError`を出す。

「計画の外」の手順1（棚卸し）で、user-data、インストーラー、監視の導入のどれも作らない設定が見つかったら、このタスクのどちらかのコマンドに足す。見つからなければ何も足さない。

- [ ] **Step 1: 失敗するテストを書く**

```python
def test_host_scripts_parse_and_carry_their_inputs(self):
    check = reimage.bootstrap_check_command(34)
    subprocess.run(['bash', '-n'], input=check, text=True, check=True)
    self.assertIn(str(int((34 * 1024 - 1024) * 0.95)), check)
    install = reimage.observability_command("https://example.com/a?x=1&y='2'", 'a' * 64, '{"agent": {}}', '#!/bin/bash\necho ok\n')
    subprocess.run(['bash', '-n'], input=install, text=True, check=True)
    self.assertIn(base64.b64encode(b'{"agent": {}}').decode(), install)
    self.assertIn(' ec2', install)
    with self.assertRaises(ValueError):
        reimage.observability_command('https://example.com/a', '$(id)', '{}', '')
```

- [ ] **Step 2: 失敗を確かめる**
- [ ] **Step 3: 実装する**
- [ ] **Step 4: 通ることを確かめる**
- [ ] **Step 5: Commit**

`git commit -m "feat: 差し替えた台の起動を確かめ、監視エージェントを入れるコマンドを加える"`

---

### Task 7: `rolling`に差し替えを組み込む

**Files:**
- Modify: `judge/rollout.py`（`ensure_pool`、`check_rolling_config`、`rolling`、`main`）
- Test: `judge/tests/test_rollout.py`

**Interfaces:**
- Consumes: Task 5とTask 6の`reimage`の関数。`terraform -chdir=infra/judge output -json`の`pool_hosts`（名前から`{id, role}`）、`cloudwatch_agent_configs`（名前から設定）、`pool_worker_environments`（名前から`worker.env`の内容）。
- Produces:

```python
def wait_ssm_online(region, nodes) -> None     # ensure_poolの待ちを取り出したもの
def reimage_preflight(config) -> None
def reimage_hosts(config, directory, state, nodes, label, untag=False) -> None
def plan_gate(directory) -> None
```

- Produces: 手順の名前`reimage-first`、`reimage-plan`、`reimage-rest`、`delete-old-volumes`。`state`の`firstReimaged`と`restReimaged`。

動き：

- `reimage_preflight`は、`reimage.check_config`を呼び、監視エージェントのパッケージがS3にあることを確かめ、全台について、保存されているuser-data（`describe-instance-attribute`）と`infra/judge/user-data-ec2.sh.tftpl`から作った内容を`reimage.user_data_differences`で比べる。違いがあれば、その行を添えて`ValueError`を出す。EC2とS3は読むだけにする。
- `main`は、`rolling`で`check_rolling_config`の後、`ensure_pool`の前に、`reimage`があれば`reimage_preflight`を呼ぶ。`run`、`prepare`、`finish`は、`reimage`があれば何もせずに`ValueError('reimage is only for rolling')`を出す。
- `reimage_hosts`は、各台に`reimage.swap_in`を呼び、`wait_ssm_online`で待ち、`ssm_step`で`bootstrap_check_command`（名前は`reimage-check-<label>`）を全台に、`observability_command`（名前は`reimage-agent-<インスタンスID>`）を台ごとに実行する。
- `plan_gate`は、`terraform -chdir=infra/judge plan -input=false -out=<実行ディレクトリ>/reimage.tfplan`を取り、`terraform show -json`の`resource_changes`のうち`type == 'aws_instance'`かつ`name == 'pool'`のものに`['no-op']`以外の`actions`があれば、そのアドレスを添えて`ValueError`を出す。ほかのリソースの変更は見ない。
- `rolling`は、`reimage`があるときだけ次を行う。
  - `hold-bursts`の`ssm_step`の後、`prepare-first`の前：`firstReimaged`でなければ、`reimage-first`を記録し、`reimage.start_run`、`reimage_hosts([first], 'first', untag=True)`を呼んで`firstReimaged`を書く。続けて`reimage-plan`を記録して`plan_gate`を呼ぶ。
  - `prepare-rest`の記録の後、残りの台の`prepare_hosts`の前：`restReimaged`でなければ、`reimage-rest`を記録し、`reimage_hosts(rest, 'rest')`を呼んで`restReimaged`を書く。
  - 全台の`api_smoke`が通った後、`refresh-state`の前：`delete-old-volumes`を記録し、`reimage.delete_old_volumes`を呼ぶ。切り替えの計測が不合格でも呼ぶ。
  - `NothingToSwitch`になったら、`finish_unchanged`へ進まず、`ValueError`で`reimage-restore`を案内する。

- [ ] **Step 1: 失敗するテストを書く**

`RollingTests.run_rolling`の偽物に、`reimage_hosts`（`('reimage', label, tuple(nodes), untag)`を記録）、`plan_gate`（`('plan-gate',)`）、`reimage_preflight`、`reimage.start_run`、`reimage.delete_old_volumes`（`('delete-old',)`）を足す。`reimage`は`run_rolling(reimage=dict(volume_size=34, cloudwatch_agent=...))`で渡す。

```python
def test_reimage_runs_where_the_workers_are_stopped(self):
    state, events = self.run_rolling(reimage=self.reimage)
    rest = (self.primary, self.other)
    self.assertEqual((state['status'], state['step']), ('passed', 'complete'))
    self.assertInOrder(events, ('ssm', 'hold-bursts', (self.first, self.other)), ('reimage', 'first', (self.first,), True),
                       ('plan-gate',), ('prepare', 'first', (self.first,), None), ('ssm', 'switch-stop', rest),
                       ('reimage', 'rest', rest, False), ('prepare', 'rest', rest, self.new),
                       ('api', (self.primary, self.first, self.other)), ('delete-old',))
```

| テスト | 確かめること |
| --- | --- |
| `test_rolling_without_reimage_does_not_touch_volumes` | `reimage`のない実行に、`reimage`、`plan-gate`、`delete-old`の記録がない |
| `test_a_failed_plan_gate_stops_before_the_switch` | `plan_gate`が例外を出すと、`('env', 'bridge', ...)`の記録がない |
| `test_resume_after_the_switch_does_not_reimage_the_first_host_again` | 排出の途中で止めて再開する。`('reimage', 'first', ...)`は合計1回 |
| `test_old_volumes_are_deleted_even_when_the_watch_failed` | 計測が不合格の実行でも`('delete-old',)`がある |
| `test_reimage_with_an_unchanged_digest_asks_for_restore` | `prepared=self.old`で`ValueError`。メッセージに`reimage-restore`。`start`の記録がない |
| `test_run_refuses_reimage` | `main`の`run`が`ensure_pool`を呼ばずに`ValueError` |
| `test_plan_gate_refuses_a_change_to_a_pool_host` | `actions`が`['update']`と`['delete', 'create']`で`ValueError`。`['no-op']`と、ほかのリソースの`['update']`では通る |
| `test_preflight_refuses_changed_user_data` | 1行違うuser-dataで`ValueError`。EC2を変える操作が呼ばれない |

- [ ] **Step 2: 失敗を確かめる**
- [ ] **Step 3: 実装する**
- [ ] **Step 4: 通ることを確かめる**（既存の`RollingTests`がすべて通ること）
- [ ] **Step 5: Commit**

`git commit -m "feat: rollingが台のルートボリュームを差し替えられるようにする"`

---

### Task 8: `reimage-restore`を足し、`rolling-revert`が最初のburstを元のボリュームへ戻す

**Files:**
- Modify: `judge/rollout.py`（`main`、`refuse_reverted`、`revert`、新しい`restore`）
- Test: `judge/tests/test_rollout.py`

**Interfaces:**
- Consumes: `reimage.swap_back`、`wait_ssm_online`、既存の`tag_digest`、`restore_alarms`、`ENABLE_WORKER`、`lane_worker_ready`、`release_hold`、`end_stale_watch`、`bridge_switched`。
- Produces: サブコマンド`reimage-restore`。`def restore(config, directory, state) -> None`。`status: restored`と`step: restored`。`state`の`volumeRestored`と`revertVolumeRestored`。

`restore`の動き：

- 拒む場合（何も変えない）：`status`が`passed`、`reverted`、`restored`、`unchanged`のどれかである。`state['reimage']['hosts']`に最初のburstの記録がない。`digestSwitched`である。`laneSwitchAttempted`で、かつ`bridge_switched`が真である。最後の2つのメッセージは、再開か`rolling-revert`を案内する。
- `restore-volume`：`volumeRestored`でなければ、`reimage.swap_back`で最初のburstを戻し、`tag_digest`で`previousDigest`を書き戻し、`wait_ssm_online`で待って、`volumeRestored`を書く。
- `restore-pool`：`end_stale_watch`、`restore_alarms`を呼ぶ。全burstに`ENABLE_WORKER`（`ssm_step`の名前は`restore-bursts`）を実行し、`lane_worker_ready`で全burstが`previousQueue`を`previousDigest`で読んでいることを確かめる。`release_hold`の結果を`maintenanceHoldReleased`に書く。
- `status: restored`で終える。

`main`は、`reimage-restore`を`rolling-revert`と同じ扱いにする（成果物の確認、`ensure_pool`、`preflight`を行わない）。`refuse_reverted`は`restored`の実行も拒む。

`revert`は、最初のburstに`reimage`の記録があるときだけ、`revert-bursts`の前に次を行う。`revertVolumeRestored`でなければ、`revert-volume`を記録し、`reimage.swap_back`、`tag_digest([first], previous)`、`wait_ssm_online`を呼んで`revertVolumeRestored`を書く。その場合の`revert-bursts`は、最初のburstも含む全burstを起こして確かめる。記録がなければ、いまと同じ動きにする。

- [ ] **Step 1: 失敗するテストを書く**

偽物に`reimage.swap_back`（`('swap-back', node)`を記録）と`wait_ssm_online`を足す。

| テスト | 確かめること |
| --- | --- |
| `test_restore_puts_the_first_burst_back_before_the_switch` | `('prepare', 'first', ...)`で止めた実行に`restore`を呼ぶ。`('swap-back', first)`、最初のburstへの旧digestの`create-tags`、`('ssm', 'restore-bursts', (first, other))`、`('ready', (first, other), 'qa', old)`の順。`status`が`restored`。`env`の記録がない |
| `test_restore_refuses_after_the_switch` | `digestSwitched`の実行と、`laneSwitchAttempted`でbridgeが切り替わっている実行。どちらも`ValueError`で、記録が1つも増えない |
| `test_restore_refuses_a_run_without_reimage` | `ValueError`。記録が増えない |
| `test_rolling_and_restore_refuse_a_restored_run` | `restored`の実行に`rolling`と`restore`を呼ぶと、どちらも`ValueError` |
| `test_an_interrupted_restore_does_not_swap_back_twice` | `restore-bursts`で止めて再開する。`swap-back`は合計1回 |
| `test_revert_with_reimage_restores_the_first_volume_and_tag` | `('sync', old, new, 'a')`の後に`('swap-back', first)`、旧digestの`create-tags`、`('ssm', 'revert-bursts', (first, other))`の順。`status`が`reverted` |
| `test_revert_without_reimage_leaves_the_first_host_stopped` | `swap-back`の記録がない。`revert-bursts`の対象が`(other,)`だけ |
| `test_main_restores_without_rollout_checks` | `main`の`reimage-restore`が`ensure_pool`と`preflight`を呼ばない |

- [ ] **Step 2: 失敗を確かめる**
- [ ] **Step 3: 実装する**
- [ ] **Step 4: 通ることを確かめる**
- [ ] **Step 5: Commit**

`git commit -m "feat: 差し替えた台を元のボリュームへ戻すreimage-restoreを加え、rolling-revertでも戻す"`

---

### Task 9: Terraformがボリュームの大きさを変えないようにする

**Files:**
- Modify: `infra/judge/ec2.tf`（`aws_instance.pool`の`lifecycle`）、`infra/judge/variables.tf`（`worker_volume_size`）

- [ ] **Step 1: `lifecycle`の`ignore_changes`に`root_block_device[0].volume_size`を足す**

コメントに、`rollout.py`がボリュームを差し替えること、広げるときは`docs/judge/ec2-pool.md`の手順を使うことを英語で書く。`validate`がこの書き方を受け付けなければ、`root_block_device`全体を無視に変え、タグも無視されることをコメントに書く。

- [ ] **Step 2: `worker_volume_size`の既定値を34にし、説明を直す**

説明は「これから作る台のルートの大きさ。既にある台の大きさはTerraformが変えない。導入済みのランタイムは約20 GBで、更新のときも1つしか置かない」という内容を英語で書く。`validation`（30〜200）は変えない。

- [ ] **Step 3: 確かめる**

Run: `nix develop -c terraform -chdir=infra/judge validate` と `nix develop -c terraform -chdir=infra/judge test`
Expected: どちらも成功

- [ ] **Step 4: Commit**

`git commit -m "feat: 採点台のルートボリュームの大きさをTerraformの管理から外し、既定値を34 GiBにする"`

---

### Task 10: 文書

**Files:**
- Create: `docs/adr/0050-keep-one-runtime-tree-and-reimage-hosts.md`
- Modify: `docs/adr/README.md`、`docs/adr/0012-run-judge-on-ec2-pool.md`（状態の行）、`docs/judge/ec2-pool.md`、`docs/judge/deployment-checks.md`、`docs/judge/runtime-rollout.md`

- [ ] **Step 1: ADR 0050を書く**

状態は「Accepted（実装済み、未配布）」。決定は2つ：台に旧ツリーを残さずS3に直前の版を残すこと、ルートボリュームを差し替えて台を作り直すこと。採用しなかった方法（共有ストレージ、別ボリューム、burstのスナップショット、32 GiB）と、影響（費用が月約7.5 USD減ること、`platform`の通知が1回出ること、旧版へ戻す元がS3になること）を、設計書から写す。実測値（2026-11-29）を根拠に書く。

- [ ] **Step 2: ADR 0012の状態の行に、ディスクの大きさと費用をADR 0050で一部変更したことを書き、`docs/adr/README.md`の一覧に足す**

- [ ] **Step 3: `docs/judge/ec2-pool.md`を直す**

ディスクの大きさの根拠（60 GBと約50 GBの頂点の記述）、費用の節、監視エージェントの導入（`reimage`では`rollout.py`が行うこと）を直す。新しい節「ディスクを広げる」を足す：広げる条件（配布の後の使用率が80%を超える見込み）、`aws ec2 modify-volume`、台の上での`growpart`と`resize2fs`、3台を1 GiB広げると月約0.29 USDであること。

- [ ] **Step 4: `docs/judge/deployment-checks.md`に`reimage`を付けた`rolling`の手順を足す**

準備（監視エージェントのパッケージを`agents/<SHA-256>/`へ置く、`rollout.json`へ`reimage`と`runtime_archive`を足す）、手順の順序（`reimage-first`、`reimage-plan`、`reimage-rest`、`delete-old-volumes`）、primaryの差し替え中に`capacity_stale_instance`の`platform`通知が1回出ること、失敗時の操作（設計書の「戻し方」の表、`reimage-restore`、`status: restored`）、完了の後に`reimage`を外すことを書く。旧版へ戻す手順は、戻す元をS3の直前の版に直す。

- [ ] **Step 5: `docs/judge/runtime-rollout.md`の、旧ツリーを`previous-*`へ退避する記述を直す**

- [ ] **Step 6: 公開してよい内容だけであることを確かめる**

Run: `git diff main --stat` と `git diff main | grep -nE "[0-9]{12}|i-[0-9a-f]{17}|vol-[0-9a-f]{17}|ami-[0-9a-f]{17}"`
Expected: ダミー（`123456789012`、`i-0123456789abcdef0`など）のほかに一致がない

- [ ] **Step 7: Commit**

`git commit -m "docs: 採点台のディスクを小さくする決定と手順を書く"`

---

## 計画の外（利用者の指示で行う）

本番のAWSに触る作業で、実装とは別に利用者が指示する。

1. **棚卸し**（Task 6の前に行う）。primaryで、手作業で入れた設定が残っていないかを読み取りだけで調べる。調べるもの：`/opt/judge-observability`と`/etc/judge`の中身、監視エージェントの版、`apt-mark showmanual`と`apt-mark showhold`、`/etc/apt`、`/etc/systemd/system`の手で置いたユニットとドロップイン、`/etc/sysctl.d`、cron、`/etc/tmpfiles.d`、`snap list`と`snap get system refresh.hold`、失敗しているユニット。user-data、`install.sh`、`install-observability.sh`が作るものと比べ、差があればTask 6に足す。状態を変えるコマンド（`snap refresh --hold`など）は使わない。
2. **監視エージェントのパッケージを置く**。AWS公式のUbuntu amd64向けパッケージを操作端末で取り、SHA-256を記録して、ジョブ用バケットの`agents/<SHA-256>/amazon-cloudwatch-agent.deb`へ置く。
3. **新しい形式のリリースを作る**。`judge/build-assets.sh`でビルドし、`rollout.json`に`runtime_archive`と`reimage`を足す。
4. **`reimage`を付けた`rolling`を実行する**。次のOSの更新に合わせる。完了条件は`state.json`の`status: passed`と`step: complete`、切り替えの計測の合格、3台の`df`が34 GiBのディスクと80%以下の使用率を示すこと。
5. **後始末**。`terraform -chdir=infra/judge plan`に採点台の変更が出ないことを確かめ、`rollout.json`から`reimage`を外す。翌月の請求で、EBSの容量が102 GiBぶんになったことを確かめる。
