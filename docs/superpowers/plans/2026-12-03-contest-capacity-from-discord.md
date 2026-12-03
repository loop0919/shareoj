# Discordからコンテストごとの採点台の台数を決める Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 運営者がDiscordの`/capacity`で、コンテストごとに「x台で一定」か「x台から始めて最小y台」を決められるようにし、設定のないコンテストの自動の台数を5台から3台に減らす。

**Architecture:** 期間、受け入れ、目標の計算、設定の保存は、APIとbridgeが共有する新しいパッケージ`api/internal/capacity`に置く。bridgeの毎分の処理は、設定と直近30分の負荷から全体の目標を決め、burstを起動し、要らなくなった台に`JudgeRelease`タグを付ける。ワーカーは`JudgeRelease`を見たら採点の合間に電源を切る。Discordの受け口は、ADR 0049の`POST /discord/interactions`にサブコマンドを足す。

**Tech Stack:** Go（API、bridge）、PostgreSQL、Python（`judge/runner`）、Terraform（`infra/judge`）、Bun（`scripts/discord-commands.mjs`）、AWS（EC2のタグ、IMDS、Lambda）。

**Spec:** `docs/superpowers/specs/2026-12-03-contest-capacity-from-discord-design.md`

## Global Constraints

- 台数は、採点できる台（primaryを含む）の数で数える。上限は`MaxHosts = 7`（`burst_worker_count`の上限6＋primary）。実際の上限はプールの台数。
- 自動の規則：参加登録`burst_min_participants`（既定5）人以上、隠していない、設定のないコンテスト。期間は`開始−30分`から`min(終了, 開始+3時間)+15分`。台数は`contest_default_hosts`（既定3）。24時間で合計8時間まで。
- 設定のあるコンテスト：期間は`開始−30分`から`終了+15分`。参加登録と8時間の制限を見ない。
- 「x台から始めて最小y台」：`開始+30分`までx。その後は`clamp(直近30分の負荷の最大 + 1, y, x)`。負荷が分からなければx。
- 負荷：終わっていない、isolateのランタイムの、新しい提出（リジャッジと作問中の実行を除く）とコード実行の数。送り出し前、SQS、採点中を含む。毎分1件記録し、1日より古い記録は消す。
- 増やすときはまとめて起動する。手放すのは1分に1台まで、名前の最後のburstから。手放すのは「設定のために保持期限を延ばした台」だけ。自動の規則と予備の起動で動いた台は、今と同じく暇になってから止まる。
- 手放した台は採点の合間に止まる。採点中の提出を途中で止めない。配布ツールの保持期限の間は止まらない。
- Discordの返事は、サーバーの全員に見える通常のメッセージで、メンションが効かない（`allowed_mentions.parse = []`）。使えるのは設定した運営者のサーバーの運営者だけ。1通は2,000文字以内。コンテスト名は`moderation.QuoteTitle`で囲む。
- 日時は「12/30 0:00」の形（JST、月と日と時は0を付けない、分は2桁）。
- 公開リポジトリである。アカウントID、インスタンスID、実在のコンテストのIDを、追跡対象のファイルとコミットメッセージに書かない。試験のIDは作り物にする。
- コミットメッセージは`prefix: 対応内容`の形式で、末尾に`Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`を付ける。タスクごとにコミットする。
- Go、Terraform、Bunは`nix develop 'path:.'`の中で実行する。DBを使うGoの試験の前に`make db-up`を実行し、`TEST_DATABASE_URL='postgresql://openoj:openoj-local@127.0.0.1:15432/openoj?sslmode=disable'`を渡す。
- コードを変えたら`graphify update .`を実行する。
- bridge（`package main`）には`type capacity`があるので、新しいパッケージは`capacityplan "judge/api/internal/capacity"`の別名で取り込む。以下のbridgeのタスクで`capacity.X`と書いたものは、bridgeの中では`capacityplan.X`である。
- `web/`は変えない。

## Review Focus

1. **主催者が、設定したあとでコンテストの日時を変える。** 期間は毎回コンテストの日時から求めるので、設定は新しい日時についていく。終了が早まったら、古い終了まで延ばしていた台を手放す。→ Task 3の`"shortened contest releases its planned host"`。
2. **負荷の記録が読めない、書けない。** 台を減らさず（xのまま）、自動の規則と予備の起動は止めない。→ Task 4の`TestLoadDemandKeepsPlansAtMaxWithoutLoad`。
3. **手放して止まった台が、配布ツールや手で起動される。** 古い`JudgeRelease`が残っていても、ワーカーの起動より前の印は無視し、今の規則で動く。→ Task 5の`test_release_before_the_worker_started_is_ignored`。
4. **`max:1`や`min`と`max`が同じ設定。** `max:1`は台を増やさない設定で、返事に「台を増やします」と書かない。`min == max`は「一定」として保存する。→ Task 2の`TestSetNormalizesEqualMinAndMax`、Task 6の`TestCapacitySetWithOneHostSaysNoHostsStart`。
5. **長い題名や、バッククォート、`@everyone`を含む題名のコンテストが多い。** 一覧は2,000文字に収まり、メンションが効かない。→ Task 6の`TestCapacityListFitsOneMessage`。

---

## File Structure

| ファイル | 役割 |
| --- | --- |
| `api/internal/capacity/plan.go`（新規） | 期間、受け入れ（8時間の制限）、`Plan`と目標の計算、`ParseContest` |
| `api/internal/capacity/store.go`（新規） | 設定の保存、消去、一覧、負荷の記録と読み取り、`judge_pool_status`の読み取り |
| `api/internal/database/055_contest_capacity_plans.sql`（新規） | 設定と負荷の記録の表、`judge_pool_status`の列 |
| `api/internal/database/database.go` | マイグレーションの一覧に055を足す |
| `api/cmd/judge-bridge/capacity.go` | 目標から台を決める、タグを付ける、需要を読む、状態を保存する |
| `api/cmd/judge-bridge/main.go` | `JUDGE_CONTEST_DEFAULT_HOSTS`を読む |
| `judge/runner/pool.py` | `JudgeRelease`を読み、採点の合間に止まる |
| `api/internal/httpapi/discord.go`、`discord_capacity.go`（新規） | `/capacity`のサブコマンド |
| `api/internal/httpapi/routes.go`、`handler.go`、`config.go` | `capacity.Store`を受け口へ渡す |
| `api/internal/moderation/bursts.go` | `quoteTitle`を`QuoteTitle`として公開する |
| `scripts/discord-commands.mjs` | `/capacity`を登録する |
| `infra/judge/bridge.tf`、`providers.tf`、`variables.tf`、`terraform.tfvars.example`、`tests/judge.tftest.hcl` | タグの権限、`ignore_tags`、変数、環境変数 |
| `docs/adr/0052-choose-contest-capacity-from-discord.md`（新規）ほか | 決定と運用の記録 |

---

### Task 1: 共有パッケージの計算（期間、受け入れ、目標、URL）

**Files:**
- Create: `api/internal/capacity/plan.go`
- Test: `api/internal/capacity/plan_test.go`
- Modify: `api/cmd/judge-bridge/capacity.go`（`admitWindows`を`capacity.Admit`へ委ねる。定数`windowBudget`を消す）

**Interfaces:**
- Produces:
  - `const Lead = 30 * time.Minute; Tail = 15 * time.Minute; AutoSpan = 3 * time.Hour; Budget = 8 * time.Hour; Ramp = 30 * time.Minute; Lookback = 30 * time.Minute; MaxHosts = 7`
  - `const DefaultMinParticipants = 5; DefaultHosts = 3`（`judge_pool_status`に値がないときだけ使う。`infra/judge`の既定と同じ）
  - `type Window struct{ Opens, Closes time.Time }`、`func (w Window) Open(at time.Time) bool`（`!Opens.After(at) && Closes.After(at)`）
  - `func AutoWindow(start, end time.Time) Window`、`func PlanWindow(start, end time.Time) Window`
  - `func Admit(windows []Window) []bool` — 開く順に並んだ窓を、今の`admitWindows`と同じ規則で受け入れるかどうか
  - `type Plan struct{ Max, Min int }` — `Min == 0`は「Max台で一定」
  - `func (p Plan) Valid() bool`、`func (p Plan) Target(start, now time.Time, peak int) int`（`peak < 0`は不明でMax）、`func (p Plan) String() string`
  - `func ParseContest(raw string) (id string, ok bool)`

- [ ] **Step 1: 失敗する試験を書く**

```go
func TestAutoWindowCapsAtThreeHours(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	long := AutoWindow(start, start.Add(7*time.Hour))
	if !long.Opens.Equal(start.Add(-30*time.Minute)) || !long.Closes.Equal(start.Add(3*time.Hour+15*time.Minute)) { t.Fatal(long) }
	short := AutoWindow(start, start.Add(100*time.Minute))
	if !short.Closes.Equal(start.Add(115 * time.Minute)) { t.Fatal(short) }
}

func TestPlanWindowCoversTheWholeContest(t *testing.T) {
	start, end := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC), time.Date(2027, 1, 2, 15, 0, 0, 0, time.UTC)
	w := PlanWindow(start, end)
	// Opens 2026-12-29T14:30Z, Closes 2027-01-02T15:15Z
}

func TestAdmit(t *testing.T) // 今のTestAdmitWindowsの3例を移す：24時間に3つ目は不許可、24時間より前の窓は数えない
                             // 例: 3時間45分の窓を開始-10h,-5h,0hに置くと [true true false]

func TestPlanTarget(t *testing.T) {
	start := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ p Plan; now time.Duration; peak, want int }{
		{Plan{5, 0}, 2 * time.Hour, 0, 5},
		{Plan{5, 2}, -10 * time.Minute, 0, 5},
		{Plan{5, 2}, 29 * time.Minute, 0, 5},
		{Plan{5, 2}, 30 * time.Minute, 0, 2},
		{Plan{5, 2}, time.Hour, 2, 3},
		{Plan{5, 2}, time.Hour, 10, 5},
		{Plan{5, 2}, time.Hour, -1, 5},
	} { /* p.Target(start, start.Add(tc.now), tc.peak) == tc.want */ }
}

func TestPlanValid(t *testing.T)  // 正: {1,0} {7,0} {5,2} {5,5}  誤: {0,0} {8,0} {2,5} {5,8} {5,-1}
func TestPlanString(t *testing.T) // {5,0} → "5台で一定"、{5,2} → "5台→最小2台"

func TestParseContest(t *testing.T) {
	const id = "c0000000-0000-4000-8000-000000000001"
	// 受け付ける: "https://www.share-oj.net/contests/"+id、".../contests/"+id+"/problems/c0000000-0000-4000-8000-000000000002"、
	//             ".../contests/"+strings.ToUpper(id)+"/standings?tab=1#top"（小文字のidを返す）、id そのもの、"  "+id+"  "
	// 断る: "https://www.share-oj.net/problems/"+id、"alice"、""、"https://www.share-oj.net/contests/not-a-uuid"
}
```

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && go test ./internal/capacity/'`
Expected: FAIL（`undefined: AutoWindow`など）

- [ ] **Step 3: `api/internal/capacity/plan.go`を実装する**

`ParseContest`は`moderation.ParseTarget`と同じく、パスだけを小文字にして読む。パスの1つ目が`contests`で2つ目がUUIDならそれを返し、`/`を含まない文字列はUUIDならそのまま返す。`Admit`は今の`admitWindows`の内側のループを移したもので、bridgeの`admitWindows(windows, now)`は`Admit`の結果から「今開いている受け入れた窓の最も遅い終わり」と「今開いている窓が断られたか」を求める。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && go test ./internal/capacity/ ./cmd/judge-bridge/ -run "Admit|Window|Plan|ParseContest"'`
Expected: PASS（bridgeの`TestAdmitWindows`も通る）

- [ ] **Step 5: コミットする**

```bash
git add api/internal/capacity api/cmd/judge-bridge/capacity.go
git commit -m "feat: 台数の期間と目標の計算を共有パッケージにする"
```

---

### Task 2: 設定の表と`capacity.Store`

**Files:**
- Create: `api/internal/database/055_contest_capacity_plans.sql`、`api/internal/capacity/store.go`
- Modify: `api/internal/database/database.go`（`//go:embed 055_contest_capacity_plans.sql`と一覧への追加）
- Test: `api/internal/capacity/store_test.go`

**Interfaces:**
- Consumes: Task 1の`Plan`、`AutoWindow`、`PlanWindow`、`Admit`、`Lookback`
- Produces:
  - 表`contest_capacity_plans(contest_id uuid PK → contests ON DELETE CASCADE, max_hosts int NOT NULL CHECK 1..7, min_hosts int NULL CHECK 1..7 AND <= max_hosts, updated_at timestamptz NOT NULL DEFAULT clock_timestamp())`
  - 表`judge_load_samples(observed_at timestamptz PRIMARY KEY, load integer NOT NULL CHECK (load >= 0))`
  - `judge_pool_status`の列`pool_hosts`、`target_hosts`、`min_participants`、`default_hosts`（どれも`integer`、NULL可。旧bridgeは書かない）
  - `type Store struct{ Pool *pgxpool.Pool }`
  - `var ErrNotFound, ErrHidden, ErrEnded, ErrInvalid error`、`type TooManyError struct{ Pool int }`（`errors.As`で受ける）
  - `type Auto int`、`const (AutoOn Auto = iota; AutoFew; AutoCapped)`
  - `type Contest struct{ ID, Title string; StartsAt, EndsAt time.Time; Participants int; Plan *Plan; Auto Auto; Target int }` — `Target`は今開いている期間の目標（期間外は0）。`Auto`は`Plan == nil`のときだけ意味を持つ
  - `type PoolStatus struct{ Known bool; Judging, Pool, Target, MinParticipants, DefaultHosts int }` — `Known`は3分以内の記録があること。`MinParticipants`と`DefaultHosts`は記録の新しさによらず読み、行がなければ`DefaultMinParticipants`と`DefaultHosts`
  - `func (s *Store) Set(ctx context.Context, contestID string, p Plan) (c Contest, previous *Plan, status PoolStatus, err error)`
  - `func (s *Store) Clear(ctx context.Context, contestID string) (c Contest, previous *Plan, err error)`
  - `func (s *Store) List(ctx context.Context) (contests []Contest, more int, status PoolStatus, err error)`
  - `type Querier interface{ QueryRow(ctx context.Context, sql string, args ...any) pgx.Row; Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) }`（`*pgxpool.Pool`と`pgx.Tx`が満たす）
  - `func RecordLoad(ctx context.Context, q Querier) (peak int, err error)` — 今の負荷を1行足し、1日より古い行を消し、直近`Lookback`の最大を返す
  - `func Peak(ctx context.Context, q Querier) (int, error)` — 直近`Lookback`の最大。記録がなければ0

- [ ] **Step 1: 失敗する試験を書く**

`moderation/store_test.go`の`newStoreTest`と同じく、試験ごとのスキーマに`database.Migrate`する。フィクスチャ（時刻はDBの`now()`からの相対）：

| 名前 | 開始 | 終了 | 参加登録 | ほか |
| --- | --- | --- | --- | --- |
| Long | +1日 | +5日 | 12 | |
| Small | +2時間 | +4時間 | 3 | |
| Ended | −3時間 | −1時間 | 6 | |
| Hidden | +1日 | +2日 | 6 | `hidden_at`あり |
| Far | +40日 | +41日 | 0 | |
| Running | −1時間 | +1時間 | 8 | |

`judge_pool_status`：`judging_hosts 3, pool_hosts 5, target_hosts 3, min_participants 5, default_hosts 3, observed_at now()`。

```go
func TestSetSavesAndReplacesPlans(t *testing.T)
	// Set(Long, Plan{5,2}) → previous == nil, c.Title == "Long", status.Known && status.Pool == 5
	// Set(Long, Plan{5,0}) → *previous == Plan{5,2}; 行のmin_hostsはNULL
func TestSetNormalizesEqualMinAndMax(t *testing.T)
	// Set(Long, Plan{4,4}) → 保存されるのは Plan{4,0}
func TestSetRefuses(t *testing.T)
	// Ended → ErrEnded、Hidden → ErrHidden、存在しないUUID → ErrNotFound、Plan{2,5} → ErrInvalid、
	// Plan{6,0} → TooManyError{Pool: 5}
	// observed_atを4分前にすると Plan{6,0} は通り、status.Known == false
func TestClearReturnsToTheAutomaticRule(t *testing.T)
	// Set(Long,{5,2}) のあと Clear(Long) → *previous == Plan{5,2}, c.Plan == nil, c.Auto == AutoOn
	// Clear(Small)（設定なし）→ previous == nil, c.Auto == AutoFew
func TestListShowsUnfinishedContestsInStartOrder(t *testing.T)
	// Set(Far,{3,0}) のあと List → ID順 [Running, Small, Long, Far]（Ended、Hiddenは出ない。Farは30日より先でも設定があるので出る）
	// Running: Plan nil, Auto AutoOn, Target 3（自動の期間が開いている）; Small: AutoFew, Target 0; more == 0
func TestListCapsAtTen(t *testing.T)
	// +1〜+12時間に始まるコンテストを12個足す → len == 10, more == 全体 − 10
func TestListMarksCappedAutoWindows(t *testing.T)
	// 参加登録6人、4時間のコンテストを +30時間, +34時間, +38時間 に置く → 3つ目だけ AutoCapped
func TestRecordLoadKeepsADayAndReturnsTheThirtyMinutePeak(t *testing.T)
	// 記録: now−2日 50、now−2時間 9、now−20分 4
	// 終わっていないもの: 新しい提出2、リジャッジ1（rejudged_atあり）、作問中の実行1（job {"generate":true}）、
	//                    コード実行1、DONEの提出1、isolateでないランタイムの提出1
	// RecordLoad → 4（今の負荷は3）; −2日の行は消え、今の行の load == 3; Peak → 4
```

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && TEST_DATABASE_URL=... go test ./internal/capacity/ ./internal/database/'`
Expected: FAIL（`undefined: Store`、表がない）

- [ ] **Step 3: マイグレーションと`store.go`を実装する**

マイグレーションの冒頭は`054_judge_pool_status.sql`と同じく`SET LOCAL lock_timeout = '5s';`にする。`Set`は1つのトランザクションで、コンテストを`FOR UPDATE`で読み、`hidden_at`、`ends_at + Tail <= now()`、`Valid()`、プールの台数の順に確かめてから`INSERT ... ON CONFLICT (contest_id) DO UPDATE`する。負荷の問い合わせは、bridgeの`dispatchOne`と同じく`runtime=ANY(submissions.IsolateRuntimeIDs())`で絞り、作問中の実行は`submissions.AuthoringJob`で除く。`List`と`Clear`の`Auto`は、設定がなく隠していない、参加登録が`MinParticipants`以上で、開始が`now()−48時間`より後のコンテストの`AutoWindow`を開く順に並べて`Admit`で求める。`Target`は、設定があれば`PlanWindow`が開いているときに`Plan.Target(start, now, Peak)`、なければ受け入れた`AutoWindow`が開いているときに`DefaultHosts`。`List`の対象は、隠していない、`ends_at + Tail > now()`で、`starts_at <= now() + 30日`か設定のあるもの。開始、IDの順に10件。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && TEST_DATABASE_URL=... go test ./internal/capacity/ ./internal/database/'`
Expected: PASS

- [ ] **Step 5: コミットする**

```bash
git add api/internal/database/055_contest_capacity_plans.sql api/internal/database/database.go api/internal/capacity
git commit -m "feat: コンテストごとの台数の設定と負荷の記録を保存する"
```

---

### Task 3: bridgeが目標から台を決め、手放す台に印を付ける

**Files:**
- Modify: `api/cmd/judge-bridge/capacity.go`
- Test: `api/cmd/judge-bridge/capacity_test.go`

**Interfaces:**
- Consumes: Task 1の`capacity.Plan`（間接）
- Produces:
  - タグの定数`planHoldTag = "JudgePlanHoldUntil"`、`releaseTag = "JudgeRelease"`
  - `host`に`PlanHold, Release time.Time`（空の値と読めない値はゼロ）
  - `fleet`に`Tag(ctx context.Context, ids []string, tags map[string]string) error`
  - `type planned struct{ ContestID string; Target int; Until time.Time }`
  - `demand`に`AutoHosts int`（自動の規則の台数）、`Planned []planned`、`Peak int`（ログ用、不明なら−1）
  - `plan`に`Target int`、`PlanHolds map[string]time.Time`、`Keeps []string`、`Release string`
  - `planCapacity(d demand, hosts []host, digest string) plan`（シグネチャは今のまま）

- [ ] **Step 1: 失敗する試験を書く**

`TestPlanCapacity`の既存の例は、`Contest`を持つ`demand`に`AutoHosts: 3`を足し、期待する`plan`に`Target`を足して残す。「contest starts every burst host」は「automatic contest starts bursts up to three hosts」に変え、burst 4台のうち2台だけ起動することを確かめる。`fakeFleet.Tag`は`"tag i-a,i-b JudgePlanHoldUntil=…,JudgeRelease="`の形（キーの順）で記録する。足す例：

```go
// u := poolNow.Add(72 * time.Hour)（設定したコンテストの期間の終わり）
{"planned contest holds and marks its bursts",
	demand{Planned: []planned{{Target: 5, Until: u}}}, poolHosts(stopped, stopped, stopped, stopped),
	plan{Target: 5, Holds: 4台 = u, PlanHolds: 4台 = u, Starts: 4台}},
{"lower planned target releases only the last burst",
	demand{Planned: []planned{{Target: 2, Until: u}}}, 4台 running, PlanHold u,
	plan{Target: 2, Release: "i-burst5"}},  // burst2は要る台で、保持期限はすでにu
{"cleared plan releases planned hosts",
	demand{}, 2台 running, PlanHold u,
	plan{Target: 1, Release: "i-burst3"}},
{"shortened contest releases its planned host",
	demand{Planned: []planned{{Target: 2, Until: poolNow.Add(time.Hour)}}}, 2台 running, PlanHold u,
	plan{Target: 2, Release: "i-burst3"}},   // burst2は要る台。PlanHoldは縮めない
{"plan ending on time releases nothing",
	demand{}, 1台 running, PlanHold poolNow,
	plan{Target: 1}},
{"fallback host is never released",
	demand{}, 1台 running, Hold poolNow.Add(20*time.Minute),
	plan{Target: 1}},
{"wanted host loses its release mark",
	demand{Planned: []planned{{Target: 2, Until: u}}}, 1台 running, Release poolNow.Add(-time.Minute), Hold poolNow,
	plan{Target: 2, Holds: burst2 = u, PlanHolds: burst2 = u, Keeps: ["i-burst2"]}},
{"stopped primary is covered by bursts",
	demand{Planned: []planned{{Target: 3, Until: u}}}, primary stopped + 4台 stopped,
	plan{Target: 3, Starts: [primary, burst2, burst3, burst4], Holds/PlanHolds: burst2〜4 = u}},
{"overlapping rules take the larger target and the later hold",
	demand{Contest: a, AutoHosts: 3, Planned: []planned{{Target: 2, Until: b}}}, // a < b
	4台 stopped,
	plan{Target: 3, Holds: burst2 = b, burst3 = a, PlanHolds: burst2 = b, Starts: [burst2, burst3]}},
```

`TestExecuteTagsBeforeStartingAndRetriesStateChanges`に、呼び出しの順と`capacity_release`のログを足す：`Keeps`のタグ → 保持期限 → `PlanHolds`のタグ → 起動 → 手放し（`JudgeHoldUntil=今, JudgePlanHoldUntil=, JudgeRelease=今`）。

`TestEC2FleetReadsTagsAndMapsStateErrors`に、`JudgePlanHoldUntil`と空の`JudgeRelease`を読むこと、`Tag`が1回の`CreateTags`で複数のタグを送ること（`Tag.1.Key`、`Tag.2.Key`）を足す。

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && go test ./cmd/judge-bridge/ -run "PlanCapacity|Execute|EC2Fleet"'`
Expected: FAIL

- [ ] **Step 3: `planCapacity`、`execute`、`ec2Fleet.Tag`を実装する**

`planCapacity`の中心は次のとおり。burstの並べ方、`ensure`、予備の起動（`fallback`）は今のまま使う。

```go
type rule struct{ hosts int; until time.Time; planned bool }
var rules []rule
if d.Contest.After(d.Now) { rules = append(rules, rule{d.AutoHosts, d.Contest, false}) }
for _, pc := range d.Planned { rules = append(rules, rule{pc.Target, pc.Until, true}) }
p.Target = 1
for _, r := range rules { p.Target = max(p.Target, r.hosts) }
covered := 0 // the primary counts toward every rule while it is up
if primaryUp { covered = 1 }
for i, h := range bursts {
	for _, r := range rules {
		if i < r.hosts-covered {
			want[h.ID] = maxTime(want[h.ID], r.until)
			if r.planned { planWant[h.ID] = maxTime(planWant[h.ID], r.until) }
		}
	}
}
// fallback: as today, bursts[:fallback] get d.Now.Add(fallbackHold)
// for each wanted h that ensure() will run: Holds if until.After(h.Hold); PlanHolds if planWant[h.ID].After(h.PlanHold);
//   Keeps if !h.Release.IsZero()
// Release: among bursts that are pending or running, not wanted, with h.PlanHold.After(d.Now),
//   the one with the greatest Name
```

`execute`は`Keeps`（`releaseTag: ""`）、保持期限、`PlanHolds`（`planHoldTag`）、起動、手放しの順に呼ぶ。手放しのあとに`observe("capacity_release", "", "", "", "", "instanceId", id)`を出す。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && go test ./cmd/judge-bridge/ -run "PlanCapacity|Execute|EC2Fleet|JudgingHosts"'`
Expected: PASS

- [ ] **Step 5: コミットする**

```bash
git add api/cmd/judge-bridge/capacity.go api/cmd/judge-bridge/capacity_test.go
git commit -m "feat: bridgeが目標の台数で台を起動し、要らない台に手放しの印を付ける"
```

---

### Task 4: bridgeが設定と負荷を読み、状態を保存する

**Files:**
- Modify: `api/cmd/judge-bridge/capacity.go`（`capacity`構造体、`apply`、`loadDemand`）、`api/cmd/judge-bridge/main.go`
- Test: `api/cmd/judge-bridge/capacity_test.go`

**Interfaces:**
- Consumes: Task 2の`capacity.RecordLoad`、`capacity.PlanWindow`、`capacity.Plan.Target`、Task 3の`demand`、`planned`
- Produces:
  - `capacity`構造体に`defaultHosts int`
  - `loadDemand(ctx context.Context, db *pgxpool.Pool, minParticipants, defaultHosts int) (demand, error)`
  - 環境変数`JUDGE_CONTEST_DEFAULT_HOSTS`（1以上の整数でなければ起動時にpanic）
  - ログ`capacity_target`（`target`、`peak`、`contestIds`）、`failure`/`capacity_load_unavailable`

- [ ] **Step 1: 失敗する試験を書く**

```go
func TestLoadDemandReadsPlans(t *testing.T)
	// 自動の規則のコンテスト A（参加登録10、+10分開始、+2時間終了）と、設定 {5,2} のコンテスト P（参加登録10、40分前に開始、+3日終了）
	// judge_load_samplesに now−10分 load 3 を入れる
	// loadDemand(ctx, db, 10, 3) → d.AutoHosts == 3; d.Contest は A の窓の終わり（P は自動の規則から外れる）;
	//   d.Planned == [{ContestID: P, Target: 4, Until: Pの終了+15分}]; d.Peak == 3
	// Pをhidden_atにすると d.Planned は空
func TestLoadDemandKeepsPlansAtMaxWithoutLoad(t *testing.T)
	// judge_load_samplesの名前を変えて読めなくする → loadDemandはエラーにならず d.Planned[0].Target == 5, d.Peak == -1,
	//   ログに reason "capacity_load_unavailable"
```

`TestCapacityRunsOnlyOnScheduleAndReadsDemand`に足す：

- `capacity{fleet, minParticipants: 10, defaultHosts: 3}`で動かす。
- 定期実行のあと、`judge_pool_status`の`pool_hosts`がプールの台数（primaryとburst 1台で2）、`target_hosts`が3、`min_participants`が10、`default_hosts`が3であること。
- 1回目の定期実行で`capacity_target`が1回出て、目標の変わらない2回目では出ないこと。

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && TEST_DATABASE_URL=... go test ./cmd/judge-bridge/ -run "LoadDemand|CapacityRuns"'`
Expected: FAIL

- [ ] **Step 3: 実装する**

`loadDemand`は、今の問い合わせの自動の規則に`AND NOT EXISTS (SELECT 1 FROM contest_capacity_plans p WHERE p.contest_id=c.id)`を足す。設定は`contest_capacity_plans`と`contests`を結び、隠していない、`starts_at − Lead <= now < ends_at + Tail`のものを読む。負荷は`capacity.RecordLoad(ctx, db)`で記録して読み、失敗したら`peak = -1`にしてログを出し、処理を続ける。`apply`は、保存の前に`judge_pool_status.target_hosts`を読み、`plan.Target`と違えば（行がなければ）`capacity_target`を出す。保存は今のupsertに4列を足す。`pool_hosts`は`Role`が`primary`か`burst`の台の数。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && TEST_DATABASE_URL=... go test ./cmd/judge-bridge/'`
Expected: PASS（bridgeの全試験）

- [ ] **Step 5: コミットする**

```bash
git add api/cmd/judge-bridge
git commit -m "feat: bridgeがコンテストごとの設定と直近30分の負荷から台数を決める"
```

---

### Task 5: ワーカーが手放しの印を見て止まる

**Files:**
- Modify: `judge/runner/pool.py`
- Test: `judge/tests/test_pool.py`

**Interfaces:**
- Produces:
  - `RELEASE_TAG = 'JudgeRelease'`、`TAGS = HOLD_TAGS + (RELEASE_TAG,)`（`from_environment`はこれを読む）
  - `IdleStop.due()`は、burstなら忙しくても60秒に1回タグを読む。`self.reason`に`'idle_stop'`か`'release_stop'`を入れる
  - `IdleStop.stop()`は`self.reason`をログに出す
  - 手放しの条件：`JudgeRelease`が空でなく時刻として読め、ワーカーの起動（`IdleStop`を作った壁時計の時刻）以降で、今が`JudgeMaintenanceHoldUntil`以降

- [ ] **Step 1: 失敗する試験を書く**

```python
def test_release_stops_a_busy_host(self):
    stopper = self.stopper()
    self.tags = dict(JudgeHoldUntil=iso(self.clock.wall + 3600), JudgeMaintenanceHoldUntil=None, JudgeRelease=iso(self.clock.wall + 5))
    self.assertTrue(stopper.due())
    self.assertEqual(stopper.reason, 'release_stop')

def test_release_waits_for_the_maintenance_hold(self):
    # JudgeMaintenanceHoldUntil = wall+120 → False; 120秒と CHECK_SECONDS 進めて → True

def test_release_before_the_worker_started_is_ignored(self):
    # JudgeRelease = iso(started - 60) → False（忙しい台のまま）

def test_empty_release_keeps_the_host_quietly(self):
    # JudgeRelease = '' → False、失敗のログなし

def test_metadata_is_read_once_a_minute_while_busy(self):
    # 今の test_recent_work_keeps_the_host_without_reading_metadata を置き換える。
    # 忙しい間も1回読み、CHECK_SECONDS − 1 秒後の2回目では読まない（reads == 1）。手放しがなければ False

def test_stop_logs_the_reason(self):
    # 手放しで止まると 'release_stop'、暇で止まると 'idle_stop'
```

`self.tags`の初期値は`dict.fromkeys(pool.TAGS)`に変える。

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `python3 -m unittest discover -s judge/tests -p test_pool.py -v`
Expected: FAIL

- [ ] **Step 3: `pool.py`を実装する**

`due()`は、`now < next_check`なら`False`を返す。そうでなければ`next_check`を進めてタグを読み、手放しの条件を先に、暇の条件（今の`IDLE_SECONDS`と保持期限＋`GRACE_SECONDS`）を後に確かめる。読めなかったときの扱いと、1時間に1回の失敗のログは今のままにする。空の`JudgeRelease`は`None`と同じに扱い、失敗にしない。`worker.py`は変えない（`due()`は採点の合間にしか呼ばれない）。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `python3 -m unittest discover -s judge/tests -v`
Expected: PASS（`judge/tests`の全試験）

- [ ] **Step 5: コミットする**

```bash
git add judge/runner/pool.py judge/tests/test_pool.py
git commit -m "feat: 手放しの印が付いたburstが採点の合間に止まる"
```

---

### Task 6: Discordの`/capacity`

**Files:**
- Create: `api/internal/httpapi/discord_capacity.go`、`api/internal/httpapi/discord_capacity_test.go`
- Modify: `api/internal/httpapi/discord.go`（オプションの入れ子、`capacity`の振り分け、`Capacity`欄）、`routes.go`、`handler.go`（`handlerDependencies.Capacity`）、`config.go`（`private.Capacity = &capacity.Store{Pool: pool}`）、`api/internal/moderation/bursts.go`（`quoteTitle`→`QuoteTitle`）、`scripts/discord-commands.mjs`、`scripts/discord-commands.test.mjs`
- Test: `api/internal/httpapi/discord_test.go`（`newDiscordTest`に`Capacity`を渡す）

**Interfaces:**
- Consumes: Task 1の`capacity.ParseContest`、`Plan.String`、Task 2の`Store.Set/Clear/List`と誤り、`moderation.QuoteTitle`
- Produces:
  - `type discordOption struct{ Name string; Type int; Value json.RawMessage; Options []discordOption }`（`discordInteraction.Data.Options`の要素）
  - `discordHandler.Capacity *capacity.Store`（nilなら`/capacity`は「知らない操作です。」）
  - `func discordWhen(t time.Time) string` — JSTで`fmt.Sprintf("%d/%d %d:%02d", 月, 日, 時, 分)`

返事の文言（そのまま使う。`%s`のコンテスト名は`QuoteTitle`、期間は`discordWhen(開始)〜discordWhen(終了)`）：

| 場面 | 返事 |
| --- | --- |
| `set`の成功 | `%s（%s〜%s）を「%s」にしました（前は%s）。` に続けて、期間が開いていれば`1分以内に反映します。`、`max`が1なら`台は増やしません。`、それ以外は`%s から台を増やします。`（`PlanWindow`の`Opens`）。`status.Known`でなければ最後に`台の数が分からないため、上限は確かめていません。` 「前は」は`設定なし`か`「5台で一定」` |
| URLやIDが読めない | `コンテストのURLかIDを指定してください。` |
| `ErrNotFound` | `コンテストが見つかりません。` |
| `ErrHidden` | `隠したコンテストには設定できません。` |
| `ErrEnded` | `終わったコンテストには設定できません。` |
| `ErrInvalid` | `min は max 以下にしてください。` |
| `TooManyError` | `いまの台は%d台までです。` |
| `clear`、設定なし | `%s には設定がありません。` |
| `clear`の成功 | `%s の設定を消しました（前は「%s」）。` に続けて、`AutoOn`なら`参加登録 %d人なので、自動で最初の3時間を%d台にします。`、`AutoFew`なら`参加登録が%d人未満なので、台を増やしません。`、`AutoCapped`なら`8時間の制限に当たるので、台を増やしません。` |
| `list`の各行 | `- %s %s〜%s　参加登録 %d人　%s`。設定は`Plan.String()`、`設定なし（自動：%d台、最初の3時間）`、`設定なし（参加登録が%d人未満なので増やさない）`、`設定なし（8時間の制限で増やさない）`のどれか。`Target > 0`なら末尾に`（いま%d台）` |
| `list`の残り | `ほか %d 件` |
| `list`の最後 | `いま採点できる台: %d台 / 全%d台（目標 %d台）`、`Known`でなければ`台の数は分かりません。` |
| `list`が空 | `終わっていないコンテストはありません。`（最後の行は付ける） |
| DBの失敗 | 今の`discordFailure` |

- [ ] **Step 1: 失敗する試験を書く**

試験のコンテストは`2099-12-29T15:00:00Z`開始、`2100-01-02T15:00:00Z`終了の「年越し」など、遠い未来の固定の日時にする（返事の文言を完全一致で確かめるため）。`judge_pool_status`には`pool_hosts 5`などを入れる。

```go
func TestCapacitySetReplies(t *testing.T)
	// /capacity set contest:https://www.share-oj.net/contests/<id> max:5 min:2
	//   → "`年越し`（12/30 0:00〜1/3 0:00）を「5台→最小2台」にしました（前は設定なし）。12/29 23:30 から台を増やします。"
	// もう一度 max:5 → "…を「5台で一定」にしました（前は「5台→最小2台」）。12/29 23:30 から台を増やします。"
	// 返事は discordNew で、Flags 0、AllowedMentions.Parse は空
func TestCapacitySetWithOneHostSaysNoHostsStart(t *testing.T)
	// max:1 → "…を「1台で一定」にしました（前は設定なし）。台は増やしません。"
func TestCapacitySetRefusals(t *testing.T)
	// 上の表の6つの誤り。max:6 → "いまの台は5台までです。"
func TestCapacityClearReplies(t *testing.T)
	// 設定なし → "`年越し` には設定がありません。"
	// 設定 {5,0} のあと、参加登録0人 → "`年越し` の設定を消しました（前は「5台で一定」）。参加登録が5人未満なので、台を増やしません。"
func TestCapacityListReplies(t *testing.T)
	// 2件と最後の行を完全一致で確かめる
func TestCapacityListFitsOneMessage(t *testing.T)
	// 題名が200文字で、`と@everyoneを含むコンテストを12件 → utf8.RuneCountInString(content) <= 2000、"ほか" を含む、
	//   "@everyone" はコードの書式の中にだけある、AllowedMentions.Parse は空
func TestCapacityNeedsTheOperatorAndTheStore(t *testing.T)
	// 運営者でないユーザー → "権限がありません。"（一時的なメッセージ）; Capacity が nil → "知らない操作です。"
```

`scripts/discord-commands.test.mjs`の期待する本文に、次の`capacity`を足し、ログを`'Registered /ban, /unban, /capacity'`にする。

```js
{ name: 'capacity', description: '採点台の台数を決める', options: [
  { type: 1, name: 'set', description: 'コンテストの台数を設定する', options: [
    { type: 3, name: 'contest', description: 'コンテストのURLかID', required: true },
    { type: 4, name: 'max', description: '台数。min があれば始めの台数', required: true, min_value: 1, max_value: 7 },
    { type: 4, name: 'min', description: '負荷が下がったときの最小の台数', required: false, min_value: 1, max_value: 7 }] },
  { type: 1, name: 'clear', description: '設定を消して自動に戻す', options: [
    { type: 3, name: 'contest', description: 'コンテストのURLかID', required: true }] },
  { type: 1, name: 'list', description: '終わっていないコンテストの設定を見る' }] }
```

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && TEST_DATABASE_URL=... go test ./internal/httpapi/ -run "Capacity|Discord" && cd .. && bun test scripts/discord-commands.test.mjs'`
Expected: FAIL

- [ ] **Step 3: 実装する**

`dispatch`の`discordCommand`に`case "capacity":`を足し、`in.Data.Options[0]`（`Type == 1`）の名前で`set`、`clear`、`list`に分ける。サブコマンドのオプションは`Options[0].Options`から読む。一覧は行を足すごとに長さを測り、2,000文字を超える前に止めて、残りを「ほか N 件」に数える。`scripts/discord-commands.mjs`の冒頭の説明を`/ban、/unban、/capacity`に直す。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `nix develop 'path:.' --command sh -c 'cd api && go vet ./... && TEST_DATABASE_URL=... go test ./internal/httpapi/ ./internal/moderation/ && cd .. && bun test scripts/'`
Expected: PASS

- [ ] **Step 5: コミットする**

```bash
git add api/internal/httpapi api/internal/moderation/bursts.go scripts/discord-commands.mjs scripts/discord-commands.test.mjs
git commit -m "feat: Discordの/capacityでコンテストごとの台数を設定する"
```

---

### Task 7: `infra/judge`のタグの権限と設定

**Files:**
- Modify: `infra/judge/bridge.tf`、`infra/judge/providers.tf`、`infra/judge/variables.tf`、`infra/judge/terraform.tfvars.example`、`infra/judge/tests/judge.tftest.hcl`

**Interfaces:**
- Produces: 変数`contest_default_hosts`（number、既定3、1以上7以下の整数）、bridgeの環境変数`JUDGE_CONTEST_DEFAULT_HOSTS`

- [ ] **Step 1: 失敗する試験を書く**

`judge.tftest.hcl`の`pool_hosts`で、`ec2:CreateTags`の`aws:TagKeys`の期待を`["JudgeHoldUntil", "JudgePlanHoldUntil", "JudgeRelease"]`に変え、`JUDGE_CONTEST_DEFAULT_HOSTS == "3"`を足す。`reject_zero_contest_default_hosts`（0）、`reject_contest_default_hosts_above_the_pool`（`burst_worker_count = 2`で`contest_default_hosts = 4`）を足し、`expect_failures`で確かめる。

- [ ] **Step 2: 試験が失敗することを確かめる**

Run: `nix develop 'path:.' --command sh -c 'terraform -chdir=infra/judge init -backend=false -input=false -lockfile=readonly && terraform -chdir=infra/judge test'`
Expected: FAIL

- [ ] **Step 3: 実装する**

プールより多い台数は、`aws_lambda_function.bridge`の`lifecycle { precondition { condition = var.contest_default_hosts <= var.burst_worker_count + 1 } }`で断る。`ignore_tags`に`JudgePlanHoldUntil`と`JudgeRelease`を足す。IAMの説明のコメントを「台を起動し、保持期限と手放しの印を付ける。止めない、消さない、名前を変えない」に直す。

- [ ] **Step 4: 試験が通ることを確かめる**

Run: `nix develop 'path:.' --command sh -c 'terraform -chdir=infra/judge validate && terraform -chdir=infra/judge test'`
Expected: PASS

- [ ] **Step 5: コミットする**

```bash
git add infra/judge
git commit -m "feat: bridgeに手放しの印を付ける権限と自動の台数の設定を渡す"
```

---

### Task 8: 文書

**Files:**
- Create: `docs/adr/0052-choose-contest-capacity-from-discord.md`
- Modify: `docs/adr/README.md`（一覧）、`docs/adr/0012-run-judge-on-ec2-pool.md`（状態の行に「台数の制御はADR 0052で一部変更」）、`docs/judge/ec2-pool.md`（台数の制御、`JudgeRelease`、ログの表に`capacity_target`、`capacity_release`、`capacity_load_unavailable`、`release_stop`）、`docs/moderation.md`（`/capacity`の使い方とコマンドの登録し直し）、`docs/superpowers/specs/2026-12-03-contest-capacity-from-discord-design.md`（状態を「実装済み（未配布）」に）

- [ ] **Step 1: ADR 0052を書く**

既存のADRの形（状態、決定日、一部変更、範囲、背景、決定、採用しなかった案、影響）で書く。決定は設計書の「利用者と決めたこと」と「設計」から、採用しなかった案は設計書の「やらないこと」と、保持期限を毎分延ばす案（bridgeが止まると台が止まる）、DBの表で手放しを伝える案（台がDBに届かない）を書く。費用は設計書の表を写す。

- [ ] **Step 2: 運用の文書を直す**

`docs/judge/ec2-pool.md`の「台数の制御」の節を、自動の規則の3台、設定、手放しに合わせて書き直す。`docs/moderation.md`に、`/capacity set`、`clear`、`list`の例と、コマンドを登録し直す手順（`DISCORD_APPLICATION_ID=… DISCORD_GUILD_ID=… DISCORD_BOT_TOKEN=… bun scripts/discord-commands.mjs`）を足す。

- [ ] **Step 3: リンクを確かめる**

Run: `grep -o '](\.\./[^)]*)' docs/adr/0052-choose-contest-capacity-from-discord.md | sed 's/](\(.*\))/\1/' | (cd docs/adr && xargs -I{} test -e {} && echo ok)`
Expected: `ok`（リンク切れがあれば`test`が失敗する）

- [ ] **Step 4: コミットする**

```bash
git add docs
git commit -m "docs: コンテストごとの台数の設定をADRと運用の文書に記録する"
```

---

### Task 9: 配布

配布はどれも外から見える操作である。各手順の前に利用者に確かめる。

- [ ] **Step 1: すべての試験を通す**

Run:
```bash
nix develop 'path:.' --command sh -c 'cd api && go vet ./... && TEST_DATABASE_URL=... go test ./...'
python3 -m unittest discover -s judge/tests -v
nix develop 'path:.' --command bun test scripts/
nix develop 'path:.' --command terraform -chdir=infra/judge test
graphify update .
```
Expected: どれもPASS

- [ ] **Step 2: mainへpushし、APIとマイグレーションを配る**

月曜と木曜の22:00〜23:00 JSTは、注目の問題の試験が時刻で落ちてDeploy devが止まるので、その時間を避ける。Deploy devの完了を`gh run watch`で待つ。

- [ ] **Step 3: 同じコミットのbridgeを`infra/judge`で配る**

`make -C api package-judge`で作り、`docs/judge/ec2-pool.md`の手順で`infra/judge`をapplyする。applyのあと1分以内に、bridgeのログに`capacity_target`が出て、`judge_pool_status`の新しい列が埋まることを確かめる。

- [ ] **Step 4: ワーカーを`judge/rollout.py rolling`で配る**

`docs/judge/deployment-checks.md`の3条件を確かめ、満たせば`rolling`、満たさなければ`run`。`bridge_package`は手順3と同じもの。完了の条件は`state.json`の`status: passed`と`step: complete`。`switch-watch-failed`、`interrupted`、`unchanged`の扱いはAGENTS.mdのとおりに報告する。コンテストの期間（`nextContestWindowAt`）を避ける。

- [ ] **Step 5: コマンドを登録し直す**

DiscordのInteractions Endpoint URLが未登録なら、`docs/moderation.md`の手順で先に登録する。コマンドの登録は、ボットのトークンを持つ利用者が実行する。`/capacity list`が返ることを確かめる。

---

### Task 10: 本番で確かめ、年越しコンテストに設定する

設計書の「確かめること」のとおりに行う。結果は設計書の末尾に「実装で変えたこと」と合わせて記録する。

- [ ] **Step 1: 2026-12-18までに、手放しを1台で確かめる**

コンテストの期間でない時間に、burstを1台起動して`judge/smoke-api.py`の提出を流しながら、`aws ec2 create-tags`で`JudgeRelease`を付ける。採点中の提出が最後まで採点されてから`release_stop`が出て止まること、JEとDLQのメッセージが0件であることを確かめる。印を付けてすぐ空に戻したときと、`JudgeMaintenanceHoldUntil`の間に付けたときは止まらないことも確かめる。テスト用の利用者が残れば`judge/smoke-api.py --cleanup`で片付ける。

- [ ] **Step 2: 2026-12-19のコンテストに`/capacity set max:5 min:3`を設定し、確かめる**

20:30 JSTにburstが4台起動し、21:00に採点できる台が5台であること。21:30から1分に1台まで手放し、3台より下がらないこと。手放した台が採点の合間に止まり、JEとDLQのメッセージが0件で、提出の待ちが最長60秒以内であること。開催中に`max:4 min:3`へ変え、1分以内に`capacity_target`が変わること。

- [ ] **Step 3: 2026-12-21のコンテストは設定せずに確かめる**

参加登録が5人以上ならburstが2台だけ起動し、終了の15分後まで動くこと。5人未満なら起動しないこと。`/capacity list`の書き方。

- [ ] **Step 4: 年越しコンテストに設定する**

値は利用者が決める。設定のあと`/capacity list`で期間と設定を確かめる。
