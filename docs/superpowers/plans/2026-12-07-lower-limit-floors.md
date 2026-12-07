# 低い時間制限とメモリ制限 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 問題の時間制限を5〜5000 ms（5 ms刻み）、メモリ制限を1〜512 MiBまで受け付け、低い値には警告を出す。

**Architecture:** 範囲の検査は各層（worker、bridge、API、CLI、JSON Schema、Web）にそれぞれある。前半（Task 1〜3）でworkerとbridgeを新しい範囲に対応させ、後半（Task 4〜7）でAPI、ローカルのジャッジ、CLI、Webの範囲を広げて警告を足す。前半は次の`rolling`に取り込み、後半はその`rolling`が通ってからorigin/mainへ載せる。

**Tech Stack:** Python 3（judge/runner、unittest）、Go（API、judge-bridge、CLI）、Nuxt 3 + Vue（Web、Playwright）、JSON Schema。

**Spec:** `docs/superpowers/specs/2026-12-07-lower-limit-floors-design.md`

## Global Constraints

- `timeLimitMs`: 整数。5以上5000以下で、5の倍数。
- `memoryLimitMb`: 整数。1以上512以下。2の累乗でなくてもよい（222や315も受け付ける）。
- 既定値は2000 msと512 MiBのまま。判定コード、生成、コードテストの固定の上限（5000 msと512 MiB）も変えない。
- 64 MiB以上かつ100 ms以上での採点条件を変えない。ヒープ上限の値は64 MiB以上で今と同じ、Javaの`-Xms16m`は32 MiB以上で今と同じ。
- 警告の条件: 時間制限が100 ms未満、またはメモリ制限が64 MiB未満。ちょうど100 msと64 MiBでは出さない。保存も公開も止めない。
- Webの警告の文（このまま使う）: 「100 ms未満または64 MiB未満では、起動だけで制限を超える言語があります。提出の出力もメモリ制限に数えます。」
- CLIの警告の文（このまま使う）: `time_limit_ms below 100 or memory_limit_mb below 64: some languages exceed these limits just by starting, and a submission's output counts toward memory_limit_mb`
- 作業は`/home/loop/judge/.claude/worktrees/limit-floors`（ブランチ`feat/limit-floors`、origin/mainから）で行う。pushしない。
- コミットメッセージは`prefix: 日本語の対応内容`で、末尾に`Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`を付ける。
- コードを変えたタスクの最後に`graphify update .`を実行する（生成物はコミットしない）。
- 公開リポジトリなので、未修正の弱点、鍵、アカウントIDを書かない。
- Goのテストのうちデータベースを使うものは、`TEST_DATABASE_URL`がないとスキップされる。ローカルのPostgres（メインのチェックアウトの`.local/postgres`）に向けて実行し、`-v`の出力で`SKIP`でないことを確かめる。

## Review Focus

1. 既存の2の累乗でないメモリ制限（222 MiB、315 MiB）: そのまま保存でき、上下ボタンでは最も近い2の累乗（222→256、222→128）へ動く。→ Task 4（APIで222を受け付ける）、Task 7（ボタンの動き）。
2. 刻みに合わない手入力（7 ms、0 ms、6000 ms、空欄）: 5 msの倍数に丸め、範囲に収め、空欄は既定値2000にする。→ Task 7。
3. 警告の境目（ちょうど100 msと64 MiBでは出ない、95 msと63 MiBでは出る）。→ Task 6、Task 7。
4. 対話形式の問題の低いメモリ制限: 提出側のJavaは`-Xms`と`-Xmx`が下がり、interactorは`-Xms16m -Xmx128m`のまま。→ Task 2。
5. 最小の値での提出: 1 MiBの問題に提出でき（409にならず）、bridgeもJEにせずworkerへ送る。→ Task 3、Task 4。

---

## 前半: workerとbridge（次の`rolling`に取り込む）

### Task 1: workerが新しい範囲を受け付ける

**Files:**
- Modify: `judge/runner/host.py:92-96`（`validate_job`の範囲の検査）
- Modify: `judge/runner/sandbox.py:93-97`（`execute`の範囲の検査）
- Modify: `judge/runner/smoke.py:132-141`（メモリのsmoke）
- Test: `judge/tests/test_runner.py`
- Docs: `judge/README.md:61`、`docs/judge/execution-model.md:64,67`、`docs/judge/runtime-policy.md:72`、`docs/judge/run-twice.md:116`

**Interfaces:**
- Produces: `host.validate_job`と`sandbox.execute`が、5〜5000（5の倍数）msと1〜512 MiBを受け付ける。エラーの文（`'memory limit'`、`'time limit'`、`'invalid limits'`）は今のまま。

- [ ] **Step 1: 失敗するテストを書く**

`test_memory_limits_reach_isolate_and_reject_invalid_jobs`の値を変える。

```python
for memory in (None, True, '315', 315.5, 512.0, 0, -1, 513):   # 無効
...
for memory in (1, 2, 63, 64, 222, 315, 512):                   # 有効。--cg-mem={memory * 1024}
```

`test_invalid_time_limits_are_rejected`の値を変える。

```python
for ms in (None, True, '1000', 1000.0, 0, 4, 7, 99, 5001, 5005, 5100, 1052):   # 無効
...
for ms in (5, 10, 95, 100, 150, 1050, 1000, 5000):                             # 有効
```

`sandbox.execute`にも同じ時間制限が届くことを確かめるため、新しいテスト`test_time_limits_reach_isolate`を足す。`timeLimitMs=5`で`--time=0.005`と`--wall-time=1.015`が、`timeLimitMs=4`で`ValueError('invalid limits')`になることを確かめる（invokeの差し替えは`test_memory_limits_reach_isolate_and_reject_invalid_jobs`と同じ形）。

- [ ] **Step 2: テストが失敗することを確かめる**

Run: `python3 -m unittest discover -s judge/tests -p test_runner.py -v 2>&1 | tail -20`
Expected: 1 MiBや5 msなどのsubTestがFAIL

- [ ] **Step 3: 範囲を変える**

`host.py`は`1 <= memoryLimitMb <= 512`と`5 <= ms <= 5000 and ms % 5 == 0`、`sandbox.py`の`execute`も同じ条件にする。

- [ ] **Step 4: smokeに最小の値を足す**

`smoke.py`のメモリのsmokeの後に、境目でACを求めない2項目を足す。

- 1 MiBで16 MiBを確保する提出（今の`allocate`の`MEMORY`を16に）が`MLE`。
- 5 msで回り続ける提出`int main(){volatile unsigned long x=0;for(;;)x++;}`が`TLE`。

表示は今の形に合わせて`print('memory', 1, 'MLE', 'OK', flush=True)`と`print('time', 5, 'TLE', 'OK', flush=True)`にする。

- [ ] **Step 5: テストが通ることを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v 2>&1 | tail -5`
Expected: `OK`

- [ ] **Step 6: ドキュメントの範囲を直す**

`judge/README.md`の「CPU 100〜5000 ms」を「CPU 5〜5000 ms」に、`execution-model.md`の「100〜5000 msの問題設定」を「5〜5000 ms（5 ms刻み）の問題設定」に、「64〜512 MiB（1 MiB単位）」を「1〜512 MiB（1 MiB単位）」にする。`runtime-policy.md:72`と`run-twice.md:116`も1〜512 MiBにする。`execution-model.md`の最大メモリの行に「提出が箱に書いた標準出力と受け渡しファイルも含む」と書き足す。

- [ ] **Step 7: コミット**

```bash
git add judge/runner/host.py judge/runner/sandbox.py judge/runner/smoke.py judge/tests/test_runner.py judge/README.md docs/judge/execution-model.md docs/judge/runtime-policy.md docs/judge/run-twice.md
git commit -m "feat: ジャッジが5 msからの時間制限と1 MiBからのメモリ制限を受け付ける"
```

### Task 2: ヒープ上限の下限とJavaの`-Xms`

**Files:**
- Modify: `judge/runner/sandbox.py:247-257`（`scaled_heap`、`java_heap`）
- Test: `judge/tests/test_runner.py`（`test_submission_heap_caps_scale_with_the_memory_limit`）、`judge/tests/test_runtime_additions.py`（`test_sbcl_collects_garbage_before_its_heap_growth_reaches_the_memory_limit`）、`judge/tests/test_interactive.py`（`test_java_interactor_heap_comes_from_the_flag_not_the_memory_value`）
- Docs: `docs/judge/runtime-policy.md:81-83`

**Interfaces:**
- Consumes: Task 1の範囲。
- Produces: `scaled_heap(at_512: int, memory: int) -> int`は`max(1, at_512 * memory // 512)`を返す。`java_heap(command: list[str], memory: int, *, interactor: bool = False) -> list[str]`は`-Xmx256m`を`-Xmx{xmx}m`に、`-Xms16m`を`-Xms{min(16, xmx)}m`に置き換える。`xmx`はinteractorなら128、提出なら`max(2, scaled_heap(256, memory))`。

- [ ] **Step 1: JDK 25の最小の`-Xmx`を確かめる**

Run: `docker run --rm eclipse-temurin:25-jdk java -Xms2m -Xmx2m -XX:+UseSerialGC -version; echo exit=$?`
Expected: `exit=0`。拒まれたら、受け付ける最小の値（3m、4m、…）を探し、以下の「2」をその値に読み替え、計画のこのステップに結果を書き足す。

- [ ] **Step 2: 失敗するテストを書く**

`test_submission_heap_caps_scale_with_the_memory_limit`の表に1と16を足し、Javaの期待値に`-Xms`を加える。

| memory | csharp | go | truffle | v8 | `-Xms` | `-Xmx` |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | `0x100000` | `1MiB` | `--vm.Xmx1m` | 1 | `-Xms2m` | `-Xmx2m` |
| 16 | `0x600000` | `12MiB` | `--vm.Xmx8m` | 10 | `-Xms8m` | `-Xmx8m` |
| 64 | `0x1800000` | `48MiB` | `--vm.Xmx32m` | 40 | `-Xms16m` | `-Xmx32m` |
| 256、315、512 | 今の値 | 今の値 | 今の値 | 今の値 | `-Xms16m` | 今の値 |

最後の比較は`[['-Xms…', '-Xmx…']]`の形にする。

`test_sbcl_collects_garbage_…`に`self.assertEqual(nursery(1), [1])`と`self.assertEqual(nursery(8), [1])`を足す。

`test_java_interactor_heap_comes_from_the_flag_not_the_memory_value`の`memory`に1と16を足し、interactorの`-Xm`で始まる引数が`['-Xms16m', '-Xmx128m']`であることを確かめる形にする。

- [ ] **Step 3: テストが失敗することを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v 2>&1 | grep -E "FAIL|ERROR" | head`
Expected: 上の3つのテストがFAIL

- [ ] **Step 4: `scaled_heap`と`java_heap`を直す**

- [ ] **Step 5: テストが通ることを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v 2>&1 | tail -5`
Expected: `OK`

- [ ] **Step 6: ドキュメントを直す**

`runtime-policy.md`のJavaの行に「`-Xms`は16 MiBと`-Xmx`の小さい方、`-Xmx`は2 MiB以上」と、ヒープ上限は1 MiBを下回らないことを書く。

- [ ] **Step 7: コミット**

```bash
git add judge/runner/sandbox.py judge/tests/test_runner.py judge/tests/test_runtime_additions.py judge/tests/test_interactive.py docs/judge/runtime-policy.md
git commit -m "fix: 低いメモリ制限でヒープ上限が0にならず、Javaが設定の矛盾で起動を拒まないようにする"
```

### Task 3: bridgeが1〜512 MiBを受け付ける

**Files:**
- Modify: `api/cmd/judge-bridge/dispatch.go:239`
- Test: `api/cmd/judge-bridge/dispatch_test.go`

**Interfaces:**
- Produces: `job.MemoryLimitMB`が1〜512ならworkerへ送り、範囲外なら今と同じく`runtime_mismatch`でJEにする。

- [ ] **Step 1: 失敗するテストを書く**

`TestMemoryLimitsOutsideTheRangeBecomeJE`を足す。`submissions.Job{Image: testDigest, TimeLimitMS: 5, MemoryLimitMB: m, Cases: []submissions.Case{{Input: "1", Output: "1"}}}`を`newDispatchFixture`に渡し、`f.b.dispatch`の後で次を確かめる（`TestConflictingJudgeModesBecomeJE`と同じ形）。

- `m`が1、222、512: `len(f.sent) == 1`。
- `m`が0、513: `f.state(f.ids[0]) == "DONE/JE/true/false"`かつ`len(f.sent) == 0`。

- [ ] **Step 2: テストが失敗することを確かめる**

Run: `cd api && TEST_DATABASE_URL=… go test ./cmd/judge-bridge -run TestMemoryLimitsOutsideTheRangeBecomeJE -v`
Expected: `m=1`のsubtestがFAIL（JEになる）

- [ ] **Step 3: 検査を`job.MemoryLimitMB < 1 || job.MemoryLimitMB > 512`にする**

- [ ] **Step 4: テストが通ることを確かめる**

Run: `cd api && TEST_DATABASE_URL=… go test ./cmd/judge-bridge -v 2>&1 | grep -E "^(ok|FAIL|--- SKIP)"`
Expected: `ok`、SKIPなし

- [ ] **Step 5: コミット**

```bash
git add api/cmd/judge-bridge/dispatch.go api/cmd/judge-bridge/dispatch_test.go
git commit -m "feat: bridgeが1 MiBからのメモリ制限の提出をworkerへ送る"
```

---

## 後半: API、ローカルのジャッジ、CLI、Web（`rolling`の後にorigin/mainへ）

### Task 4: APIの下書きの範囲

**Files:**
- Modify: `api/internal/problems/validation.go:100-101,136-139`（`ValidDraft`）
- Test: `api/internal/problems/limits_test.go`（新規）、`api/internal/httpapi/submissions_test.go:404-407`
- Docs: `api/README.md:386`

**Interfaces:**
- Produces: `ValidDraft(d Draft, knownRuntimes []string) bool`が新しい範囲で真を返す。

- [ ] **Step 1: 失敗するテストを書く**

`TestValidDraftLimitRanges`を`limits_test.go`に書く。`base := Draft{TimeLimitMS: "1000", MemoryLimitMB: "256"}`（`run_twice_test.go`と同じ基準）の片方だけを変えて`ValidDraft(d, nil)`を確かめる。

- 時間: `"4"`→false、`"5"`→true、`"7"`→false、`"95"`→true、`"150"`→true、`"5000"`→true、`"5005"`→false。
- メモリ: `"0"`→false、`"1"`→true、`"63"`→true、`"222"`→true、`"512"`→true、`"513"`→false。

`submissions_test.go`の`for _, memory := range []int{63, 513, 64, 315, 512}`を`[]int{0, 513, 1, 64, 315, 512}`に、409の条件を`memory < 1 || memory > 512`にする。

- [ ] **Step 2: テストが失敗することを確かめる**

Run: `cd api && go test ./internal/problems -run TestValidDraftLimitRanges -v`
Expected: `"5"`や`"1"`のsubtestがFAIL

- [ ] **Step 3: `ValidDraft`の範囲を変える**

- [ ] **Step 4: テストが通ることを確かめる**

Run: `cd api && TEST_DATABASE_URL=… go test ./internal/problems ./internal/httpapi -v 2>&1 | grep -E "^(ok|FAIL)|--- SKIP" | head`
Expected: 2つとも`ok`、SKIPなし

- [ ] **Step 5: `api/README.md`を「時間制限は5〜5,000 msの5 ms刻み、メモリ制限は1〜512 MiBの整数」に直す**

- [ ] **Step 6: コミット**

```bash
git add api/internal/problems/validation.go api/internal/problems/limits_test.go api/internal/httpapi/submissions_test.go api/README.md
git commit -m "feat: 問題の下書きで5 msからの時間制限と1 MiBからのメモリ制限を受け付ける"
```

### Task 5: ローカルのジャッジでDockerの最小値を守る

**Files:**
- Modify: `api/internal/submissions/runner.go:49-64`（`container`）
- Test: `api/internal/submissions/runner_test.go`（なければ新規）
- Docs: `docs/judge/local-cpp.md:92`

**Interfaces:**
- Produces: `dockerMemoryMB(memory int) int`（`runner.go`）。`max(memory, 6)`を返す。`container`は`--memory`と`--memory-swap`にこの値を使う。

- [ ] **Step 1: 失敗するテストを書く**

`TestDockerMemoryKeepsDockersMinimum`: `dockerMemoryMB(1) == 6`、`dockerMemoryMB(6) == 6`、`dockerMemoryMB(64) == 64`、`dockerMemoryMB(1536) == 1536`。

- [ ] **Step 2: テストが失敗することを確かめる**

Run: `cd api && go test ./internal/submissions -run TestDockerMemoryKeepsDockersMinimum -v`
Expected: `undefined: dockerMemoryMB`

- [ ] **Step 3: `dockerMemoryMB`を書き、`container`で使う**

Dockerが6 MiB未満を拒むことを1行のコメントで残す。

- [ ] **Step 4: テストが通ることを確かめる**

Run: `cd api && go test ./internal/submissions -run TestDockerMemoryKeepsDockersMinimum -v`
Expected: PASS

- [ ] **Step 5: `local-cpp.md`の実行メモリの行を「問題のメモリ制限（1〜512 MiB）。ただしDockerの最小値の6 MiBを下回らない。6 MiB未満の制限はローカル版では再現できない」に直す**

- [ ] **Step 6: コミット**

```bash
git add api/internal/submissions/runner.go api/internal/submissions/runner_test.go docs/judge/local-cpp.md
git commit -m "fix: ローカルのジャッジでDockerに6 MiB未満のメモリを渡さない"
```

### Task 6: CLIとJSON Schemaの範囲と警告

**Files:**
- Modify: `cli/problem.go:265-266`（`buildDraft`）
- Modify: `web/public/schemas/problem.schema.json:25-39`
- Test: `cli/schema_test.go:226-231`（`TestSchemaAgreesWithCheck`）、`cli/scoring_test.go`（`check`の警告）
- Docs: `cli/guide.md:83`

**Interfaces:**
- Produces: スキーマの`time_limit_ms`は`minimum: 5`、`multipleOf: 5`。`memory_limit_mb`は`minimum: 1`。説明は「時間制限（ミリ秒）。5〜5000の5刻み。省略すると2000。100未満では起動だけで超える言語がある。」と「メモリ制限（MiB）。1〜512。省略すると512。提出の出力も数える。64未満では起動だけで超える言語がある。」
- Produces: `buildDraft`が新しい範囲を受け付け、時間制限が100未満またはメモリ制限が64未満なら、`notes`にGlobal ConstraintsのCLIの警告の文を1つ足す。範囲外のエラーの文は`time_limit_ms: 5..5000 in steps of 5; memory_limit_mb: 1..512`を含む形にする。

- [ ] **Step 1: 失敗するテストを書く**

`TestSchemaAgreesWithCheck`の表の時間とメモリの行を次にする（`top(...)`はそのまま）。

```go
{"time limit bounds", top("time_limit_ms = 100"), true},
{"shortest time limit", top("time_limit_ms = 5"), true},
{"time limit too short", top("time_limit_ms = 4"), false},
{"time limit step", top("time_limit_ms = 152"), false},
{"time limit in steps of 5", top("time_limit_ms = 150"), true},
{"time limit too long", top("time_limit_ms = 5005"), false},
{"time limit as text", top("time_limit_ms = \"2000\""), false},
{"memory limit bounds", top("memory_limit_mb = 64"), true},
{"smallest memory limit", top("memory_limit_mb = 1"), true},
{"memory limit zero", top("memory_limit_mb = 0"), false},
{"memory limit too large", top("memory_limit_mb = 1024"), false},
```

`TestCheckWarnsAboutLowLimits`: `template`の`time_limit_ms = 2000`と`memory_limit_mb = 512`を置き換えて`run(ctx, []string{"check", dir}, &out)`する（`scoring_test.go:82-96`と同じ形）。

| time | memory | 警告 |
| --- | --- | --- |
| 2000 | 512 | なし（`warning:`を含まない） |
| 100 | 64 | なし |
| 95 | 512 | 1つ |
| 2000 | 63 | 1つ |
| 5 | 1 | 1つ（2つ出さない） |

警告ありのときは`"warning: "+lowLimitWarning`を含み、`"OK:"`も含む。`time_limit_ms = 4`は`run`がエラーを返す。

- [ ] **Step 2: テストが失敗することを確かめる**

Run: `cd cli && go test -run 'TestCheckWarnsAboutLowLimits|TestSchemaAgreesWithCheck' -v`
Expected: FAIL

- [ ] **Step 3: スキーマと`buildDraft`の範囲、警告を書く**

警告の文は`const lowLimitWarning`として`problem.go`に置く。警告は`imageWarnings`より前、`notes`の先頭に入れる。

- [ ] **Step 4: `cli/guide.md`を直す**

「時間制限は5〜5,000 msの5 ms刻み、メモリ制限は1〜512 MiBです。」の後に「100 ms未満と64 MiB未満では起動だけで制限を超える言語があり、`check`が警告します。提出の出力もメモリ制限に数えます。」を足す。

- [ ] **Step 5: CLIのテストをすべて通す**

Run: `cd cli && go test ./... 2>&1 | tail -3`
Expected: `ok`

- [ ] **Step 6: コミット**

```bash
git add web/public/schemas/problem.schema.json cli/problem.go cli/schema_test.go cli/*_test.go cli/guide.md
git commit -m "feat: CLIとスキーマで低い制限を受け付け、100 ms未満と64 MiB未満を警告する"
```

### Task 7: Webの編集画面

**Files:**
- Modify: `web/app/pages/problems/new.vue:73-76,183-189`（選ぶ値、刻み、警告）と同ファイルの`<style>`
- Test: `web/tests/editor.spec.ts`
- Docs: `web/app/content/docs/authoring.md:26-31`

**Interfaces:**
- Consumes: Task 4のAPIの範囲（保存に必要）。
- Produces: `timeLimitOptions = [5, 100, 200, …, 5000]`、`step = 5`。`memoryLimitPresets = [1, 2, 4, 8, 16, 32, 64, 128, 256, 512]`、`memoryLimitOptions`の絞り込みは`value >= 1 && value <= 512`。`lowLimits`（computed）が真のとき、`#problem-settings`の中、メモリ制限の欄の後に`<p id="limit-warning" class="limit-warning" role="status">`でWebの警告の文を出す。デスクトップで`display: contents`の中に入るので`grid-column: 1 / -1`で全幅にする。色は`ScoringEditor.vue`の`.scoring-warning p`（`var(--color-error)`、`.8125rem`）に合わせる。

- [ ] **Step 1: 失敗するテストを書く**

`test('limit steppers move by 100 ms and powers of two, and low limits warn', …)`を`editor.spec.ts`に足す。`/problems/new`で次を確かめる（ボタンは`getByRole('button', { name: '実行時間制限を増やす' })`など）。

- 時間: 235を入れて↑で300、235を入れて↓で200、100で↓で5、5で↑で100、50で↓で5。
- 手入力の丸め: 7→5、8→10、0→5、6000→5000、空欄→2000（入力欄からフォーカスを外した後の値）。
- メモリ: 222を入れて↑で256、222を入れて↓で128、1で↑で2、512で↑のボタンは無効。
- 警告: 既定値（2000、512）で`#limit-warning`がない。時間100・メモリ64でもない。時間95で出て、文がWebの警告の文と一致する。時間2000・メモリ63で出る。
- 保存: 時間5・メモリ1で保存し、再読み込み後も5と1が残る（`editing, math preview, save, and reload work together`の保存の待ち方に合わせる）。

`legacy memory limits are clamped to the current maximum`は今のまま通ることを確かめる。

- [ ] **Step 2: テストが失敗することを確かめる**

Run: `cd web && bun --bun playwright test tests/editor.spec.ts -g "limit steppers" --output /tmp/claude-1000/s/111810865738/scratchpad/pw`（ローカルのDB向けの環境は`nix develop`の中で。メモリの記録「Web test results root-owned」を参照）
Expected: FAIL

- [ ] **Step 3: `new.vue`を直す**

- [ ] **Step 4: テストが通ることを確かめる**

Run: `cd web && bun --bun playwright test tests/editor.spec.ts tests/test-case-editor.spec.ts --output /tmp/claude-1000/s/111810865738/scratchpad/pw`
Expected: すべてpassed

- [ ] **Step 5: Lambdaのテストを通す**

Run: `cd web && bun run package:lambda && bun run test:lambda`
Expected: 成功（`/schemas/problem.schema.json`の中身を比べる箇所がある）

- [ ] **Step 6: `authoring.md`の表を直す**

実行時間制限を「5〜5,000ミリ秒（5ミリ秒単位）」、メモリ制限を「1〜512 MiB」にし、表の後に「100ミリ秒未満と64 MiB未満では、起動だけで制限を超える言語があります。提出の出力もメモリ制限に数えます。」を足す。

- [ ] **Step 7: コミット**

```bash
git add web/app/pages/problems/new.vue web/tests/editor.spec.ts web/app/content/docs/authoring.md
git commit -m "feat: 問題の編集画面で低い制限を選べるようにし、100 ms未満と64 MiB未満を警告する"
```

### Task 8: ADRと設計の状態

**Files:**
- Create: `docs/adr/0053-lower-limit-floors.md`
- Modify: `docs/adr/README.md`（一覧に足す）、`docs/superpowers/specs/2026-12-07-lower-limit-floors-design.md`（状態の行）

- [ ] **Step 1: ADRを書く**

既存のADR（0052など）の形に合わせ、決めたこと（範囲、ボタンの動き、警告、出力も数えること、ヒープの下限とJavaの`-Xms`、配る順番）と、設計文書の「本番の実測」の表を根拠として書く。ADR 0041の言語追加の条件（Hello Worldが64 MiBで動く）は変えないこと、64 MiB未満と100 ms未満ではすべての言語が起動できるとは限らないことを書く。

- [ ] **Step 2: 一覧と設計の状態を直す**

設計の状態を「実装済み（決定は[ADR 0053](../../adr/0053-lower-limit-floors.md)）。配布はまだ」にする。

- [ ] **Step 3: コミット**

```bash
git add docs/adr/0053-lower-limit-floors.md docs/adr/README.md docs/superpowers/specs/2026-12-07-lower-limit-floors-design.md
git commit -m "docs: 低い時間制限とメモリ制限をADR 0053に記録する"
```

---

## 実装の後（このブランチの作業ではない。利用者が決める）

1. Task 1〜3のコミットを、次の`rolling`を作るコミットに取り込み、`judge/rollout.py rolling`を`status: passed`、`step: complete`まで進める。smokeの`memory 1 MLE OK`と`time 5 TLE OK`を確かめる。
2. その後、ブランチ全体をorigin/mainへ載せる（Deploy devがAPIとWebを配る）。
3. CLIをリリースする。
