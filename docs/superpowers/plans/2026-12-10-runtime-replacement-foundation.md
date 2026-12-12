# 言語の版上げの土台とC++17の移行 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 旧言語IDを新IDへ移す仕組み（対応表、APIでの読み替え、DBの書き換え、集計とソースの取り出し、コンパイル確認、ベルの通知）を作り、それを使って`cpp17`のジャッジコードと生成コードを`cpp23-gcc`へ移す。

**Architecture:** 対応表はAPIの言語一覧（`api/internal/submissions/runtimes.go`）に1つだけ置き、提出、問題の保存、`GET /runtimes`の3か所がそれを読む。DBの書き換えはSQLの関数として1回だけ定義し、版上げごとに、その関数を呼ぶ1行のマイグレーションを足す。本番のデータの読み出しと通知の作成は、運用者がマイグレーション用Lambdaを呼んで行う。コンパイル確認は、手元のDockerで本番のランタイムアーカイブのコンパイラを使って行う。

**Tech Stack:** Go（pgx、`api/internal/{database,submissions,problems,httpapi}`、`api/cmd/migrate-lambda`、`cli/`）、PostgreSQL 17、Nuxt 4（Vue 3、zod）、Playwright、Python 3（標準ライブラリだけ）、Docker。ライブラリは足さない。

**Spec:** [docs/superpowers/specs/2026-12-10-runtime-version-bump-design.md](../specs/2026-12-10-runtime-version-bump-design.md)。各タスクの前に、対応する節を読む。

この計画は設計書の前半だけを扱う。Python 3.15とKizu 0.35.0への版上げ（新しいランタイム、結果を公開しない比較、旧版を公開から外す`rollout.py`の操作、確認を通らなかった問題を旧IDのまま残す仕組み）は、この計画を配った後に別の計画で扱う。

## Global Constraints

- 今回の対応表は`"cpp17": "cpp23-gcc"`の1件だけである。`python314`と`kizu025`はこの計画では足さない。
- 読み替えの決まり（提出、問題の保存、`GET /runtimes`で共通）: 旧IDが今使える言語に入っていないときだけ、対応表をたどって最初に使える新IDへ読み替える。旧IDが使えるとき（ローカルの`cpp17-local`のモードや、`cpp17`だけを有効にしたテスト）は読み替えない。
- 言語IDを持つコードは7種類で、名前と順序は次のとおり。集計、置き換え、応答のどれでもこの名前を使う。
  `checker`、`interactor`、`runTwice`、`aggregator`（JSONでは`scoring.aggregator`）、`validation`、`input`、`output`（JSONでは`generators.*`）
- 問題の写しの名前: `draft`（`problem_drafts.draft`）、`published`（`published_draft`）、`scheduled`（`scheduled_draft`）、`contest`（`contest_problems.draft`）。
- DBの書き換えは、`problem_drafts.version`、`updated_at`、`published_version`を変えない。編集中の画面を競合させないためである。
- 提出とコードテストの記録（`submissions.runtime`、`code_runs.runtime`）は書き換えない。
- 新しいベルの通知の種類は`runtime_replacement`。文面は`notificationMessages.runtime_replacement = 'が言語の版を上げました。この問題に、新しい版でコンパイルできないコードがあります'`。リンク先は問題の編集画面`/problems/new?problem=<問題のUUID>`。
- マイグレーションは`056_runtime_replacement.sql`（仕組み）と`057_replace_cpp17_judge_code.sql`（C++17の適用）。`057`はTask 11で、ソースを取り出した後にpushする。
- 問題のID、作問者、取り出したソースは、追跡対象のファイルとコミットメッセージに書かない。運用の結果は`.local/runtime-bump/`に置く。
- APIのGoのテストは、ローカルDBを`nix develop --command node scripts/db.mjs`で起こしてから、`cd api && nix develop /home/loop/judge --command env TEST_DATABASE_URL='postgresql://openoj:openoj-local@127.0.0.1:15432/openoj?sslmode=disable' go test -count=1 <パッケージ>`で流す。
- `web/server`を変えたら、pushの前に`cd web && bun run package:lambda && bun run test:lambda`を流す。
- 月曜と木曜の22:00〜23:00（日本時間）にはpushしない。CIの注目問題のテストがその時間だけ落ち、Deploy devが止まる。
- 各タスクの終わりに`graphify update .`を流し、`prefix: 対応内容`の形でコミットする。

## Review Focus

- ブラウザに保存された言語（`openoj.submission-runtime`、`openoj.code-run-draft`）が廃止したIDのときは、既定のC++23ではなく、読み替え先の言語を選ぶ。Pythonのコードが黙ってC++で提出されるのを防ぐ。→ Task 6のテスト。
- ジャッジのメンテナンス中（使える言語が0）に旧IDのまま問題を保存しても、400にならずそのまま保存される。→ Task 4のテスト。
- 1つの問題が複数のコンテストに入っているとき、集計はコンテストごとに1行ずつ返し、書き換えは全部の写しを変える。→ Task 1とTask 7のテスト。
- 書き換えは`version`を変えず、`generators`や`scoring`がない写し、`runtime`が空の項目を壊さない。→ Task 7のテスト。
- ソースの合計が大きすぎるときは、途中で切らずにエラーにする。→ Task 2のテスト。

---

### Task 1: 集計にコンテスト用の写しを加える

**Files:**
- Modify: `api/internal/database/judge_code_runtimes.go`
- Test: `api/internal/database/judge_code_runtimes_test.go`

**Interfaces:**
- Produces: `JudgeCodeUse`に`ContestID string \`json:"contestId,omitempty"\``を足す。`Copy`は`draft`、`published`、`scheduled`、`contest`のどれか。並びは`runtime`、`problemId`、`copy`、`contestId`、`code`の順。

- [ ] **Step 1: テストを足す**

`TestJudgeCodeRuntimes`の準備に、コンテストを2つ作り、`published`の問題を両方に入れる。`contest_problems.draft`には`{"title":"p","checker":{"runtime":"python314","source":"c"}}`を入れる。コンテストの行に要る列は`api/internal/database/012_contests.sql`と`025_contest_drafts.sql`を見て埋める。期待値に次の2行を、並びの決まりどおりの位置に足す。

```go
{Runtime: "python314", ProblemID: published, Copy: "contest", ContestID: contestA, Code: "checker"},
{Runtime: "python314", ProblemID: published, Copy: "contest", ContestID: contestB, Code: "checker"},
```

`contestA`と`contestB`は`contestA < contestB`になるUUIDにする。

- [ ] **Step 2: 失敗を確かめる**

Run: Global Constraintsのコマンドで`-run TestJudgeCodeRuntimes ./internal/database/`
Expected: FAIL（`ContestID`が未定義）

- [ ] **Step 3: 実装する**

`judgeCodeUses`の`copies`に`contest_problems`の行を`'contest'`として足し、`contest_id`を列に持たせる。ほかの写しの`contest_id`は空文字にする。

- [ ] **Step 4: 通ることを確かめる**

Run: Step 2と同じ
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add api/internal/database/judge_code_runtimes.go api/internal/database/judge_code_runtimes_test.go
git commit -m "fix: ジャッジコードの言語の集計にコンテスト用の写しを含める"
```

### Task 2: 旧IDのソースをまとめて取り出す

**Files:**
- Create: `api/internal/database/judge_code_sources.go`
- Test: `api/internal/database/judge_code_sources_test.go`
- Modify: `api/cmd/migrate-lambda/main.go`、`api/cmd/migrate-lambda/main_test.go`

**Interfaces:**
- Consumes: Task 1の`JudgeCodeUse`。
- Produces:
  - `type JudgeCodeSource struct { Runtime string \`json:"runtime"\`; SHA256 string \`json:"sha256"\`; Source string \`json:"source"\`; Uses []JudgeCodeUse \`json:"uses"\` }`
  - `func JudgeCodeSources(ctx context.Context, pool *pgxpool.Pool, runtimes []string) ([]JudgeCodeSource, error)`。`runtimes`は1つ以上必須（空なら`ErrNoRuntimes`）。同じ`runtime`と同じソースは1件にまとめ、使っている箇所を`Uses`に並べる。並びは`runtime`、`sha256`の順。`SHA256`はソースのUTF-8バイト列のSHA-256の16進小文字。
  - `var ErrNoRuntimes = errors.New("name at least one runtime")`
  - `var ErrJudgeCodeSourcesTooLarge = errors.New("judge code sources exceed 5 MiB; name fewer runtimes")`。`Source`の合計バイト数が`5<<20`を超えたら、途中まで返さずにこれを返す。Lambdaの同期応答の上限（6 MB）に収めるためである。
  - Lambdaの`request`はそのまま。`report`が`"judge-code-sources"`のとき`{"judgeCodeSources": [...]}`を返す。

- [ ] **Step 1: テストを書く**

`TestJudgeCodeSources`（DBを使う。`judge_code_runtimes_test.go`と同じ準備）:
- 2つの問題の`checker`が同じソース`"print(1)"`で`python314`、1つの問題の`generators.input`が`"print(2)"`で`python314`、別の問題が`rust2024`。
- `JudgeCodeSources(ctx, pool, []string{"python314"})`が2件を返す。`"print(1)"`の件の`Uses`は2つの問題の`draft`の`checker`の2行。`SHA256`は`fmt.Sprintf("%x", sha256.Sum256([]byte("print(1)")))`。
- `nil`を渡すと`ErrNoRuntimes`。
- 1件で`5<<20+1`バイトのソースを入れた問題を作り、その言語で呼ぶと`ErrJudgeCodeSourcesTooLarge`（`errors.Is`）で、結果は`nil`。

Lambdaのテスト（`main_test.go`）に`TestJudgeCodeSourcesReportDoesNotMigrate`を足す。`{"report":"judge-code-sources","runtimes":["cpp17"]}`で`judgeCodeSources`が`[]string{"cpp17"}`で1回呼ばれ、移行は呼ばれず、応答が`{"judgeCodeSources":[...]}`になる。

- [ ] **Step 2: 失敗を確かめる**

Run: `-run 'TestJudgeCodeSources' ./internal/database/`と`./cmd/migrate-lambda/`
Expected: FAIL（未定義）

- [ ] **Step 3: 実装する**

SQLは`judge_code_runtimes.go`の`copies`と7種類の`VALUES`を共有する（定数を2つのクエリで使えるように切り出す）。ソースは`#>> '{checker,source}'`のように取る。読み取り専用のトランザクションで読む。まとめるのはGoの側で行ってよい。`operations`に`judgeCodeSources`を足し、`invoke`で`database.JudgeCodeSources`につなぐ。エラーの文言は、`ErrNoRuntimes`と`ErrJudgeCodeSourcesTooLarge`はそのまま返し、それ以外は`"judge code source report failed"`にする。

- [ ] **Step 4: 通ることを確かめる**

Run: Step 2と同じ
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add api/internal/database/judge_code_sources.go api/internal/database/judge_code_sources_test.go api/internal/database/judge_code_runtimes.go api/cmd/migrate-lambda/
git commit -m "feat: マイグレーション用Lambdaで、指定した言語のジャッジコードのソースを取り出せるようにする"
```

### Task 3: 対応表と提出の読み替え

**Files:**
- Modify: `api/internal/submissions/runtimes.go`、`api/internal/submissions/config.go`、`api/internal/submissions/service.go`、`api/internal/httpapi/docs.go`（`runtimesResponse`）、`api/internal/httpapi/submissions.go`（`runtimes`、`Replacements: p.Replacements()`を足す）
- Test: `api/internal/submissions/runtimes_test.go`、`api/internal/submissions/service_test.go`（なければ作る）、`api/internal/httpapi/runtimes_test.go`

**Interfaces:**
- Produces:
  - `var runtimeReplacements = map[string]string{"cpp17": "cpp23-gcc"}`（`retiredRuntimes`の隣。設計書へのリンクをコメントに書く）
  - `func Replacement(id string, available []string) (string, bool)`: `id`が`available`にあれば`("", false)`。なければ`runtimeReplacements`を`id`からたどり、最初に`available`に入っているIDを返す。たどる回数は`len(runtimeReplacements)`までで、輪になっていても止まる。
  - `func (p Config) Replacements() map[string]string`: `runtimeReplacements`の各キーについて、`Replacement(key, p.RuntimeIDs())`が成り立つものだけを入れる。空なら空のmap（`nil`にしない）。
  - `storedRuntime(id)`: 今の決まりで見つからなければ、`strings.TrimSuffix(id, suffix)`を`Replacement`に渡し、見つかれば`新ID+suffix`を返す。今のモードと違う接尾辞（isolateのモードでの`-local`）は読み替えない。
  - `runtimesResponse`に`Replacements map[string]string \`json:"replacements" doc:"廃止した処理系のIDと、それを読み替える先のID。今使える読み替えだけを返す。"\``。

- [ ] **Step 1: テストを書く**

- `TestReplacementFollowsChainToAvailableRuntime`（`runtimes_test.go`、テストの中で`runtimeReplacements`を一時的に`{"a":"b","b":"c"}`に差し替えて戻す）:
  - `Replacement("a", []string{"c"})` → `("c", true)`
  - `Replacement("a", []string{"b","c"})` → `("b", true)`
  - `Replacement("a", []string{"a","c"})` → `("", false)`
  - `Replacement("a", nil)` → `("", false)`
  - `{"a":"b","b":"a"}`で`Replacement("a", []string{"z"})` → `("", false)`（止まる）
- `TestStoredRuntimeReadsRetiredCPP17AsCPP23`（`service_test.go`）: `JudgeRuntime:"cpp17-isolate"`、`JudgeEnabledRuntimes:"cpp23-gcc,python314"`の`Service`で、`storedRuntime("cpp17")`と`storedRuntime("cpp17-isolate")`が`"cpp23-gcc-isolate"`、`storedRuntime("cpp17-local")`と`storedRuntime("java24")`が`""`。`JudgeEnabledRuntimes:"cpp17,cpp23-gcc"`では`storedRuntime("cpp17")`が`"cpp17-isolate"`。
- `TestRetiredCPP17IsHiddenAndRejected`（`httpapi/runtimes_test.go`）を書き換える: 名前を`TestRetiredCPP17IsHiddenAndReadAsReplacement`にし、一覧の確認はそのまま、400を期待する入力を`"cpp17-local"`と`"java24"`にする。`GET /runtimes`の応答の`replacements`が`{"cpp17":"cpp23-gcc"}`であることも確かめる。`JudgeEnabledRuntimes:"none"`では`{}`。

- [ ] **Step 2: 失敗を確かめる**

Run: `go test -count=1 ./internal/submissions/ ./internal/httpapi/ -run 'Replacement|StoredRuntime|RetiredCPP17'`
Expected: FAIL（未定義）

- [ ] **Step 3: 上の`Interfaces`のとおりに実装する**

- [ ] **Step 4: APIのテスト全体を流す**

Run: Global ConstraintsのコマンドでAPI全体（`./...`）。`cpp17`だけを有効にしているフィクスチャ（`contest_teams_test.go`など）が変わらず通ることも、これで確かめる。
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add api/internal/submissions/ api/internal/httpapi/
git commit -m "feat: 廃止したC++17での提出をC++23 (GCC)として受け付け、読み替えを処理系の一覧で返す"
```

### Task 4: 問題の保存で旧IDを読み替える

**Files:**
- Create: `api/internal/problems/runtime_replacement.go`
- Test: `api/internal/problems/runtime_replacement_test.go`、`api/internal/httpapi/private_problems_test.go`
- Modify: `api/internal/problems/store.go`（`Problem`）、`api/internal/httpapi/private_problems.go`

**Interfaces:**
- Consumes: Task 3の`submissions.Replacement`。
- Produces:
  - `type RuntimeReplacement struct { Code string \`json:"code"\`; From string \`json:"from"\`; To string \`json:"to"\` }`
  - `func ReplaceRuntimes(d *Draft, replace func(string) (string, bool)) []RuntimeReplacement`: 7種類のコードを、Global Constraintsの順に見る。`runtime`が空の項目と、ないコードは飛ばす。置き換えがなければ`nil`。
  - `Problem`に`ReplacedRuntimes []RuntimeReplacement \`json:"replacedRuntimes,omitempty"\``。`PUT /my/problems/{id}`の応答だけが入れる。
  - ハンドラーは`ValidDraft`の前に`problems.ReplaceRuntimes(&input.Draft.Draft, func(id string) (string, bool) { return submissions.Replacement(id, p.Judging.RuntimeIDs()) })`を呼び、`withReadiness`の後で`result.ReplacedRuntimes`に入れる。

- [ ] **Step 1: テストを書く**

- `TestReplaceRuntimesVisitsEveryJudgeCode`（単体）: 7種類すべてが`"old"`の下書きと、`"old"`→`"new"`の`replace`で、7件が順に返り、下書きの7か所が`"new"`になる。`Generators.Validation`が`runtime:""`のときは飛ばす。`Checker`だけの下書きでは1件。置き換えがなければ`nil`。
- `TestPrivateProblemsPostgres`に足す（または同じファイルに`TestProblemSaveReadsRetiredRuntimePostgres`を作る）:
  - `cpp23-gcc`を有効にし、`checker`と`generators.input`が`cpp17`の下書きを`PUT`すると200で、応答の`draft`の両方が`cpp23-gcc`、`replacedRuntimes`が`[{"code":"checker","from":"cpp17","to":"cpp23-gcc"},{"code":"input","from":"cpp17","to":"cpp23-gcc"}]`。`GET`の応答には`replacedRuntimes`がない。
  - `JudgeEnabledRuntimes:"none"`（メンテナンス中）では200で、`cpp17`のまま保存され、`replacedRuntimes`がない。

- [ ] **Step 2: 失敗を確かめる**

Run: `go test -count=1 ./internal/problems/ ./internal/httpapi/ -run 'ReplaceRuntimes|ReadsRetiredRuntime|PrivateProblems'`
Expected: FAIL

- [ ] **Step 3: 上の`Interfaces`のとおりに実装する**

- [ ] **Step 4: 通ることを確かめる**

Run: Step 2と同じ
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add api/internal/problems/ api/internal/httpapi/private_problems.go api/internal/httpapi/private_problems_test.go
git commit -m "feat: 問題の保存で、廃止した言語のIDを読み替え先のIDにして受け付ける"
```

### Task 5: CLIで読み替えを知らせる

**Files:**
- Modify: `cli/main.go`（`problem`構造体と`push`）
- Test: `cli/main_test.go`

**Interfaces:**
- Consumes: Task 4の応答の`replacedRuntimes`。
- Produces: `problem`に`ReplacedRuntimes []struct{ Code, From, To string } \`json:"replacedRuntimes"\``（フィールドのタグは`code`、`from`、`to`）。`push`は保存の行（`Saved draft ...`）の後に、1件ごとに`note: <code> runtime <from> was saved as <to>`を`out`へ書く。手元のファイルは書き換えない。

- [ ] **Step 1: テストを書く**

`TestPushReportsReplacedRuntimes`: `TestPushLifecycle`のhttptestサーバーと同じ作りで、PUTの応答に`"replacedRuntimes":[{"code":"checker","from":"cpp17","to":"cpp23-gcc"}]`を入れる。出力に`note: checker runtime cpp17 was saved as cpp23-gcc`の行があり、手元の`problem.toml`の`runtime`は`cpp17`のまま。

- [ ] **Step 2: 失敗を確かめる**

Run: `cd cli && nix develop /home/loop/judge --command go test -count=1 -run TestPushReportsReplacedRuntimes .`
Expected: FAIL

- [ ] **Step 3: 実装する**

- [ ] **Step 4: CLIのテスト全体と`go vet`**

Run: `cd cli && nix develop /home/loop/judge --command sh -c 'go test -count=1 ./... && go vet ./...'`
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add cli/main.go cli/main_test.go
git commit -m "feat: CLIのpushで、APIが読み替えた言語のIDを知らせる"
```

### Task 6: Webが保存済みの言語を読み替え先に移す

**Files:**
- Modify: `web/server/api/runtimes.get.ts`、`web/app/utils/judge-catalog.ts`、`web/app/components/SubmissionForm.vue`、`web/app/components/CodeRunner.vue`、`web/scripts/test-lambda.mjs`（`/runtimes`の応答の形を確かめている箇所があれば）
- Test: `web/tests/runtime-replacement.spec.ts`

**Interfaces:**
- Consumes: Task 3の`GET /runtimes`の`replacements`。
- Produces:
  - `runtimes.get.ts`の`catalog`に`replacements: z.record(z.string(), z.string()).default({})`。古いAPIは送らない。
  - `judge-catalog.ts`に`export function restoredRuntime(saved: string, replacements: Record<string, string> | undefined): string`。`replacements?.[saved] ?? saved`を返す。
  - `SubmissionForm.vue`の保存値の復元（今の22行目付近）と、`CodeRunner.vue`の保存値の復元（46〜50行目付近）で、比べる前に`restoredRuntime`を通す。読み替えた値は保存し直す。

- [ ] **Step 1: テストを書く**

`web/tests/runtime-replacement.spec.ts`。`/api/runtimes`を、`items`に`cpp23-gcc`と`python314`、`replacements`に`{"cpp17":"cpp23-gcc"}`を返すようにモックする（モックの書き方は`web/tests/checker.spec.ts`などに合わせる）。
- `openoj.submission-runtime`に`"cpp17"`を入れて問題ページを開くと、提出の言語の選択が`cpp23-gcc`で、localStorageも`"cpp23-gcc"`になる。
- 対応表を一時的に`{"python313":"python314"}`にしたモックで`"python313"`を保存しておくと、選択が`python314`になる（既定のC++に落ちない）。
- `openoj.code-run-draft`の`runtime`が`"cpp17"`のとき、コード実行の画面の選択が`cpp23-gcc`。

- [ ] **Step 2: 失敗を確かめる**

Run: `cd web && bun --bun playwright test tests/runtime-replacement.spec.ts`
Expected: FAIL

- [ ] **Step 3: 実装する**

- [ ] **Step 4: Webのテストを流す**

Run: `cd web && bun --bun playwright test tests/runtime-replacement.spec.ts tests/submission.spec.ts tests/code-run.spec.ts && bun run package:lambda && bun run test:lambda`
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add web/
git commit -m "feat: ブラウザに保存した言語が廃止済みなら、読み替え先の言語を選ぶ"
```

### Task 7: DBの書き換えの関数と通知の種類（マイグレーション056）

**Files:**
- Create: `api/internal/database/056_runtime_replacement.sql`
- Modify: `api/internal/database/database.go`（`//go:embed`と`migrations()`）
- Test: `api/internal/database/runtime_replacement_test.go`

**Interfaces:**
- Produces（SQL）:
  - `replace_judge_code_runtime(draft jsonb, old_runtime text, new_runtime text) RETURNS jsonb LANGUAGE sql IMMUTABLE STRICT`: 7種類のパスのうち、値が`old_runtime`のものだけを`new_runtime`にする。パスがない写しはそのまま返す。
  - `replace_judge_code_runtimes(old_runtime text, new_runtime text) RETURNS bigint LANGUAGE plpgsql`: `problem_drafts`の`draft`、`published_draft`、`scheduled_draft`と、`contest_problems.draft`を書き換え、変わった行の数（`problem_drafts`の行と`contest_problems`の行の合計）を返す。中身が変わる行だけを`UPDATE`する。`version`、`updated_at`、`published_version`、`published_at`は触らない。
  - `notifications`の`kind`のCHECKを、`043_rejudge_notifications.sql`の10種類に`runtime_replacement`を足したものに定義し直す。`runtime_replacement`は`problem_id`を持つ種類として、`042_contest_notifications.sql`の`notifications_subject`の決まりに従う。

- [ ] **Step 1: テストを書く**

`TestReplaceJudgeCodeRuntimes`（DBを使う。`judge_code_runtimes_test.go`と同じ準備）:
- 公開済みの問題: 下書きの`checker`と`generators.output`が`cpp17`、`scoring.aggregator`が`cpp17`、`generators.validation`が`runtime:""`、公開版の`interactor`が`cpp17`、`version`は3。
- 予約公開版を持つ問題: `scheduled_draft`の`runTwice`が`cpp17`。
- この公開済みの問題を2つのコンテストの`contest_problems`に入れ、両方の写しの`checker`を`cpp17`にする。
- 関係のない問題（`checker`が`rust2024`、`generators`も`scoring`もない）。
- 未公開の問題に`featured_applications`の行を1つ入れておく（`021_featured_problems.sql`を見て埋める）。
- `SELECT replace_judge_code_runtimes('cpp17','cpp23-gcc')`が`4`（`problem_drafts`は公開済みの問題と予約公開の問題の2行、`contest_problems`は2行。関係のない問題と未公開の問題は変わらない）。
- その後`JudgeCodeRuntimes(ctx, pool, []string{"cpp17"})`が空、`[]string{"cpp23-gcc"}`が書き換えた全箇所を返す。
- `generators.validation.runtime`は`""`のまま。関係のない問題の`draft`はバイト列が変わらない（`draft::text`を前後で比べる）。
- 公開済みの問題の`version`、`updated_at`、`published_version`、`published_at`が前と同じ。
- `featured_applications`の行が残っている。
- もう一度呼ぶと`0`。
- `replace_judge_code_runtime(NULL,'a','b')`が`NULL`。

`TestRuntimeReplacementNotificationKind`: `INSERT INTO notifications(owner_id,problem_id,actor_id,kind) VALUES(...,'runtime_replacement')`が通り、`contest_id`を入れると`notifications_subject`で失敗する。

- [ ] **Step 2: 失敗を確かめる**

Run: `-run 'TestReplaceJudgeCodeRuntimes|TestRuntimeReplacementNotificationKind' ./internal/database/`
Expected: FAIL（関数がない）

- [ ] **Step 3: マイグレーションを書き、`database.go`に足す**

`database_test.go`の番号の確認が通るように、`//go:embed 056_runtime_replacement.sql`と`migrations()`の末尾に足す。

- [ ] **Step 4: 通ることを確かめる**

Run: `./internal/database/`全体
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add api/internal/database/
git commit -m "feat: ジャッジコードと生成コードの言語IDを一括で書き換えるDB関数と、その通知の種類を足す"
```

### Task 8: コンパイルできなかった問題をベルで知らせる

**Files:**
- Create: `api/internal/database/runtime_replacement_notifications.go`
- Test: `api/internal/database/runtime_replacement_test.go`（Task 7と同じファイル）、`api/internal/httpapi/notifications_test.go`
- Modify: `api/cmd/migrate-lambda/main.go`、`api/cmd/migrate-lambda/main_test.go`、`web/shared/types/notification.ts`、`web/app/components/EventHistory.vue`（空のときの文に種類を並べている箇所）
- Test（Web）: `web/tests/runtime-replacement.spec.ts`（Task 6のファイルに足す）

**Interfaces:**
- Consumes: Task 7の`runtime_replacement`。
- Produces:
  - `func NotifyRuntimeReplacement(ctx context.Context, pool *pgxpool.Pool, actorHandle string, problemIDs []string) (int, error)`: `actorHandle`の`user_profiles`がなければ`ErrUnknownActor`。各問題について、`can_manage_problem(problem, user)`が真のユーザー（持ち主、テスター、結果確定前のコンテストの主催者と`contest_setters`の作問者。候補はこの4つの表から集めて関数で絞る）に、`kind='runtime_replacement'`の通知を1件ずつ入れる。`actor`自身には入れない。存在しない問題のIDは飛ばす。入れた件数を返す。1つのトランザクションで行う。
  - `var ErrUnknownActor = errors.New("unknown actor handle")`
  - Lambdaの`request`に`Operation string \`json:"operation"\``、`Actor string \`json:"actor"\``、`Problems []string \`json:"problems"\``を足す。`operation`が`"notify-runtime-replacement"`のとき`{"notified": n}`を返す。`report`と`operation`の両方があればエラー。どちらもなければ今までどおり移行する。
  - Web: `problemNotification`の`kind`に`'runtime_replacement'`、`notificationMessages`にGlobal Constraintsの文面、`notificationLink`で`/problems/new?problem=${item.problemId}`。

- [ ] **Step 1: テストを書く**

- `TestNotifyRuntimeReplacement`（DB）: 持ち主、テスター、結果確定前のコンテストの作問者、結果確定済みのコンテストの作問者、運用者（`actor`、かつその問題のテスター）を用意する。`NotifyRuntimeReplacement(ctx, pool, "operator", []string{problem, "00000000-0000-4000-8000-0000000000ff"})`が`3`を返し、通知は持ち主、テスター、確定前の作問者の3人に入る。確定済みの作問者と`actor`には入らない。知らないハンドルでは`ErrUnknownActor`で、行は増えない。
- `main_test.go`の`TestNotifyRuntimeReplacementOperation`: `{"operation":"notify-runtime-replacement","actor":"operator","problems":["p"]}`で関数が`"operator"`と`[]string{"p"}`で呼ばれ、応答が`{"notified":1}`（偽物が1を返す）。`{"report":"judge-code-runtimes","operation":"notify-runtime-replacement"}`はエラーで、何も呼ばれない。
- `notifications_test.go`の種類ごとの数の確認に`runtime_replacement`を足し、`GET /my/notifications`がその種類と問題の題名を返すことを確かめる。
- Playwright: `/api/my/notifications`のモックに`kind:'runtime_replacement'`を入れ、ベルに「（actor）が言語の版を上げました。この問題に、新しい版でコンパイルできないコードがあります」が出て、リンクが`/problems/new?problem=<UUID>`である（`web/tests/contest-notifications.spec.ts`の`rejudge`のテストに合わせる）。

- [ ] **Step 2: 失敗を確かめる**

Run: `go test`（`./internal/database/ ./internal/httpapi/ ./cmd/migrate-lambda/`）と`bun --bun playwright test tests/runtime-replacement.spec.ts tests/contest-notifications.spec.ts`
Expected: FAIL

- [ ] **Step 3: 実装する**

- [ ] **Step 4: 通ることを確かめる**

Run: Step 2と同じに加え、`cd web && bun run package:lambda && bun run test:lambda`
Expected: PASS

- [ ] **Step 5: コミット**

```bash
git add api/ web/
git commit -m "feat: 言語の版上げでコンパイルできないコードがある問題を、管理できるユーザーにベルで知らせる"
```

### Task 9: 手元でコンパイルを確かめる道具

**Files:**
- Create: `judge/compile-check.py`
- Test: `judge/tests/test_compile_check.py`

**Interfaces:**
- Consumes: Task 2のLambdaの応答（`{"judgeCodeSources":[...]}`）を保存したファイル。`judge/runner/runtimes.py`の`RUNTIMES`と`ROOT`。
- Produces:
  - 使い方: `python3 judge/compile-check.py --archive <runtime-*.tar.gz> --sources <sources.json> --map cpp17=cpp23-gcc [--map ...] --out <report.json>`
  - `def compile_command(target: str) -> tuple[str, list[str]]`: `RUNTIMES[target + '-isolate']`の`source`（ファイル名）と`compile`（引数）を返す。知らない言語は`ValueError`。
  - `def required_trees(argv: list[str]) -> set[str]`: 引数のうち`/opt/judge-runtimes/<名前>`を指すもの（`-I`、`-Wl,-rpath,`、`@`の前置きを含む）の`<名前>`の集合。
  - `def check(sources: list[dict], mapping: dict[str, str], run) -> dict`: `run(argv: list[str], filename: str, source: str) -> tuple[bool, str]`を各ソースに1回呼ぶ。返す報告は`{"map": mapping, "results": [{"sha256", "runtime", "target", "compiled", "log", "uses"}], "failedProblems": [...]}`。`log`は先頭4096文字。`failedProblems`はコンパイルできなかったソースの`uses`の`problemId`を重複なく並べたもの。`mapping`にない`runtime`のソースがあれば、何も実行せずに`ValueError`。
  - 実際の`run`は、アーカイブから`required_trees`の`judge-runtimes/<名前>`だけを一時ディレクトリへ展開し、`ubuntu:24.04`に`build-essential`を入れたイメージ（`judge-compile-check:local`、無ければ作る）で、`docker run --rm --network=none --cpus=1 --memory=1g --pids-limit=64 --ulimit fsize=33554432`、ツリーを`/opt/judge-runtimes`に読み取り専用、作業用の空ディレクトリを`/box`にマウントして、40秒で打ち切る。手順は`docs/judge/runtime-additions.md`の「Kizuのローカル検証」に合わせる。
  - 判定のホストでは動かさない。標準ライブラリだけを使う。

- [ ] **Step 1: テストを書く**

`judge/tests/test_compile_check.py`（`importlib`で読み込む。`judge/tests/test_deploy_ssm.py`に合わせる）:
- `compile_command('cpp23-gcc')`の引数が`/opt/judge-runtimes/gcc/bin/g++`で始まり`-std=c++23`を含み、ファイル名が`main.cpp`。`compile_command('python314')`のファイル名が`main.py`。`compile_command('nope')`は`ValueError`。
- `required_trees(compile_command('cpp23-gcc')[1]) == {'gcc', 'include'}`。
- `check`に2件のソース（片方は2つの問題で使われる）と、1件目だけ失敗する偽の`run`を渡すと、`results`の`compiled`が`[False, True]`、`failedProblems`が1件目の問題IDだけ。`mapping`にない言語のソースでは`ValueError`で、`run`は呼ばれない。

- [ ] **Step 2: 失敗を確かめる**

Run: `python3 -m unittest judge.tests.test_compile_check -v`（CIと同じ`python3 -m unittest discover -s judge/tests -v`でもよい）
Expected: FAIL

- [ ] **Step 3: 実装する**

- [ ] **Step 4: 通ることを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v`
Expected: PASS

- [ ] **Step 5: 本物のアーカイブで1件確かめる**

正しいC++と、わざと誤ったC++の2件を入れたソースのファイルを作業ディレクトリに作り、`judge/.build/runtime-kizu025.tar.gz`（2026年12月8日から本番で使っているアーカイブ）で流す。1件目が`compiled: true`、2件目が`false`で、`log`にg++のエラーが入ることを確かめる。

- [ ] **Step 6: コミット**

```bash
git add judge/compile-check.py judge/tests/test_compile_check.py
git commit -m "feat: 本番のランタイムのコンパイラでジャッジコードのコンパイルを手元で確かめる道具を足す"
```

### Task 10: 文書

**Files:**
- Create: `docs/judge/runtime-version-bump.md`、`docs/adr/0054-move-judge-code-to-new-runtime-versions.md`
- Modify: `infra/README.md`（「ジャッジコードが使う言語の集計」の節）、`docs/superpowers/specs/2026-12-10-runtime-version-bump-design.md`（状態の行）、`web/app/content/docs/api.md`（`GET /runtimes`を説明していれば`replacements`）

- [ ] **Step 1: 書く**

- `runtime-version-bump.md`: 版上げの手順。集計（Task 1）→ソースの取り出し（Task 2、`.local/runtime-bump/<旧ID>/sources.json`）→コンパイル確認（Task 9）→対応表と書き換えのマイグレーションをpush（Task 3、Task 7の関数を呼ぶ1行のマイグレーション）→集計が空になったことの確認→通知（Task 8）。Python 3.15とKizu 0.35.0では、この前後に`rolling`での追加と、旧版を外す手順が入ることと、それは別の計画で足すことを書く。呼び出しのコマンドは`infra/README.md`と同じ形で書く。
- ADR 0054: 決めたこと（設計書の「利用者と決めたこと」）と採らなかった案（非推奨の表示、旧版を残す案、公開の再ジャッジでの確認、Bの`run`、Cの`rolling`の緩和）を、既存のADRの形で書く。状態は「採用」。
- `infra/README.md`: `copy`に`contest`と`contestId`があること、`judge-code-sources`と`notify-runtime-replacement`の呼び方。ソースと結果は`.local/`に置き、リポジトリに入れないこと。
- 設計書の状態を「計画1を実装中（docs/superpowers/plans/2026-12-10-runtime-replacement-foundation.md）」にする。

- [ ] **Step 2: コミット**

```bash
git add docs/ infra/README.md web/app/content/docs/api.md
git commit -m "docs: 言語の版上げの手順とADR 0054を書く"
```

### Task 11: 配ってC++17を移す

運用のタスク。各段階の結果を`.local/runtime-bump/cpp17/`に保存する。AWSは`AWS_PROFILE=loop0919`、`AWS_REGION=ap-northeast-1`、関数は`judge-dev-api-migrate`。SSOが切れていたら、利用者に`aws sso login --profile loop0919`を頼む。

- [ ] **Step 1: Task 1〜10をpushし、Deploy devの成功を待つ**

Run: `git push origin main`の後、`gh run list --branch main --limit 3`でDeploy devの実行を見つけ、完了まで待つ。
Expected: Deploy devの全ジョブが`success`。`aws lambda get-function-configuration --function-name judge-dev-api-migrate`の`LastUpdateStatus`が`Successful`。

- [ ] **Step 2: 書き換える前の数を取る**

Run: `{"report":"judge-code-runtimes","runtimes":["cpp17"]}`で呼び、`.local/runtime-bump/cpp17/before.json`に保存する。
Expected: 2026年12月10日の111問に、コンテスト用の写しの分が加わった数。問題の数と写しごとの数を数えておく。

- [ ] **Step 3: ソースを取り出す**

Run: `{"report":"judge-code-sources","runtimes":["cpp17"]}`で呼び、`.local/runtime-bump/cpp17/sources.json`に保存する。
Expected: `FunctionError`がなく、`judgeCodeSources`の`uses`の合計がStep 2の行数と一致する。

- [ ] **Step 4: 書き換えのマイグレーションを足してpushする**

`api/internal/database/057_replace_cpp17_judge_code.sql`を`SELECT replace_judge_code_runtimes('cpp17', 'cpp23-gcc');`の1行（と、設計書とADR 0054を指すコメント）で作り、`database.go`に足す。APIのテスト全体を流してからコミットし（`feat: C++17のジャッジコードと生成コードをC++23 (GCC)へ移す`）、pushしてDeploy devの成功を待つ。
Expected: Deploy devが`success`。`{"report":"judge-code-runtimes","runtimes":["cpp17"]}`が`{"judgeCodeRuntimes":[]}`。

- [ ] **Step 5: コンパイルを確かめる**

Run: `python3 judge/compile-check.py --archive judge/.build/runtime-kizu025.tar.gz --sources .local/runtime-bump/cpp17/sources.json --map cpp17=cpp23-gcc --out .local/runtime-bump/cpp17/compile.json`
Expected: 全件に結果がある。通らなかったソースの数と`failedProblems`の数を数える。

- [ ] **Step 6: 通らなかった問題を知らせる**

`failedProblems`が空でなければ、`actor`に使うハンドル（利用者のアカウント）を利用者に確かめてから、`{"operation":"notify-runtime-replacement","actor":"<ハンドル>","problems":[...]}`で呼ぶ。
Expected: `{"notified": n}`。`n`は0以上で、通らなかった問題を管理できるユーザーの数と合う。

- [ ] **Step 7: 記録する**

`docs/judge/runtime-version-bump.md`に、2026年の実施日と、数（書き換えた問題と写しの数、コンパイルできなかったソースと問題の数、送った通知の数）だけを書く。問題のIDは書かない。`graphify update .`の後、`docs: C++17の移行の結果を記録する`でコミットしてpushする。
