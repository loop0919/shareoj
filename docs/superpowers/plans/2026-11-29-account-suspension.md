# アカウントの停止と公開の急増の通知 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 運営者がDiscordのコマンドでアカウントを停止・取り消しでき、公開の急増がDiscordに届き、ユーザーIDの変更が1日3回までになる。

**Architecture:** 停止は、退会と同じ匿名の形（`deleted_`のユーザーIDと`deleted_at`）に、停止の記録（`account_suspensions`）を足して表す。問題と記事は今ある「非公開」の状態にし、コンテストだけ新しい列`hidden_at`で隠す。処理は`api/internal/moderation`の1か所に置き、Discordの受け口と運営者用のAPIの両方がそれを呼ぶ。公開の急増はbridgeの1分ごとの定期処理がDBから数え、通知Lambdaを直接呼んでDiscordへ送る。

**Tech Stack:** Go 1.26（pgx、標準の`crypto/ed25519`、すでに入っている`aws-sdk-go-v2/service/lambda`）、PostgreSQL 17、Nuxt 4、Playwright、Terraform、Python 3.13（通知Lambda）、Bun（`scripts/`）。ライブラリは足さない。

**Spec:** [docs/superpowers/specs/2026-11-29-account-suspension-design.md](../specs/2026-11-29-account-suspension-design.md)。各タスクの前に、対応する節を読む。

## Global Constraints

- **公開リポジトリ**: 検出のしきい値、DiscordのIDと公開鍵、AWSのIDを、コード・試験・文書・コミットメッセージに書かない。試験では作り物の値を使う。
- **コミット**: タスクごとにコミットする。メッセージは`prefix: 対応内容`の形（日本語）で、末尾に`Co-Authored-By: Claude Fable 5.2 <noreply@anthropic.com>`を付ける。コードを変えたら`graphify update .`を実行する。
- **マイグレーション**: `api/internal/database/053_account_suspensions.sql`の1本にまとめる。タスク1で作り、タスク3と8が追記する。本番に当たる前なので追記してよい。`database.go`に`//go:embed`と`migrations()`の行を足す（`TestMigrationsFollowFileNumbers`が番号を確かめる）。
- **マイグレーションは今のmainのコードと両立させる**: Deploy devは、APIのコードを入れ替えてからマイグレーションを当てる。新しいコードは認証のたびに`account_suspensions`を読むので、表がない間はログイン中の要求がすべて失敗する。これを避けるため、マイグレーションだけを先に配布する（タスク13）。マイグレーションに入れてよいのは、表の追加、NULLを許す列の追加、今のコードでも結果が変わらない関数の置き換えだけ。
- **エラーコード**（APIの応答は`{"error":"<code>"}`）:
  - `401 account_suspended`: 停止したアカウントの、認証付きの要求すべて。
  - `429 handle_change_limit`: `Retry-After`（秒）を付ける。
  - 運営者用のAPI: `404 not_found`（運営者でない）、`404 target_not_found`、`409 target_is_operator`、`404 suspension_not_found`、`409 handle_taken`。
- **ユーザーIDの変更**: 枠は3、1回ぶんが戻るのは28800秒（8時間）。
- **置き換えるユーザーID**: 退会と同じ`deleted_`と16進数11桁（`profiles.DeletedHandle`）。
- **通知の抑制**: 同じアカウント、サイト全体とも1時間に1回。
- **画面と通知の文言**:
  - Web（停止）: 「このアカウントは停止されています。」に続けて「お問い合わせは<a href="/privacy#article-12">問い合わせ窓口</a>へお願いします。」
  - Web（変更回数）: 「ユーザーIDは1日に3回まで変更できます。あと◯時間◯分で変更できます。」分は秒を切り上げ、0時間のときは「あと◯分で」、0分のときは「あと◯時間で」。`Retry-After`がなければ「ユーザーIDは1日に3回まで変更できます。時間をおいてもう一度お試しください。」
  - Discord: タスク6の表のとおり。
- **日時の表示**: Discordでは`2006-01-02 15:04 JST`の形（UTC+9）。
- **試験のコマンド**:
  - API: `cd api && TEST_DATABASE_URL='postgresql://openoj:openoj-local@127.0.0.1:15432/openoj?sslmode=disable' go test ./internal/<pkg>/ -run <Test> -v`（DBは`make db-up`）。`internal/httpapi`の全体は`scripts/parallel-test.sh ./internal/httpapi 4`。最後に`go vet ./...`と`golangci-lint run`。
  - Web: リポジトリの根で`nix develop .`に入り、`cd web && bun run build`のあと`bun run test tests/<file>.spec.ts --output=<スクラッチ>/pw --reporter=line`。`--output`は必ず付ける。型は`bun run typecheck`。pushの前に`bun run package:lambda && bun run test:lambda`。
  - 通知Lambda: `python3 -m unittest discover -s judge/tests -v`。
  - Terraform: `terraform -chdir=infra/<dir> init -backend=false -input=false -lockfile=readonly && terraform -chdir=infra/<dir> validate && terraform -chdir=infra/<dir> test`、`terraform fmt -check -recursive infra`。`infra/judge`は先に`api/.build/{judge-bridge,judge-notify}.zip`を`touch`する。

## Review Focus

仕様が書いていないが、使う人が踏みそうな入力と状況。各行の試験は、右のタスクに入れてある。

1. **停止の瞬間に本人の要求が走っている**: 認証を通ったあとの公開が、停止のコミットのあとに確定する。もう一度`/ban`を打てば、確認なしで停止をかけ直し、番号は同じまま残りの公開物も非公開になること。（タスク1、タスク6、タスク7）
2. **対象の書き方のゆれ**: 大文字、前後の空白、先頭の`@`、URLの末尾の`/`や`?query`や`#fragment`、別のホストのURL、コンテストの問題ページ（`/contests/{id}/{label}`）、`deleted_…`そのもの、でたらめな文字列。落ちずに、持ち主か「見つかりません」を返すこと。（タスク1）
3. **取り消すとき元のユーザーIDが取られている**: 何も変えずに、その旨を返すこと。（タスク1）
4. **Discordからの形の崩れた要求**: 署名は正しいがJSONでない、`member`がない（DMからの実行）、知らないコマンド、知らない`custom_id`、大きすぎる本文。落ちずに断ること。（タスク6）
5. **通知に載る題名**: バッククォート、改行、`@everyone`、URL、空、極端に長い題名。Discordで書式もメンションもリンクも効かないこと。（タスク8）

---

### Task 1: 停止の記録と、停止・取り消しの処理

**Files:**
- Create: `api/internal/database/053_account_suspensions.sql`
- Modify: `api/internal/database/database.go`（embedと`migrations()`）
- Create: `api/internal/moderation/store.go`、`api/internal/moderation/target.go`
- Test: `api/internal/moderation/store_test.go`、`api/internal/moderation/target_test.go`
- Modify: `api/internal/profiles/store.go`（`ErrSuspended`、`Get`）
- Modify: `api/internal/httpapi/authentication.go:77-82`
- Test: `api/internal/httpapi/suspension_test.go`

**Interfaces:**
- Consumes: `profiles.DeletedHandle`、`accounts`の退会が使う置き換えの形（`api/internal/accounts/store.go:124-131`）。
- Produces:

```go
package moderation

type Store struct {
	Pool      *pgxpool.Pool
	Operators map[string]bool
}

var (
	ErrNotFound    = errors.New("moderation: not found")       // 対象も番号も
	ErrOperator    = errors.New("moderation: target is an operator")
	ErrHandleTaken = errors.New("moderation: original handle is taken")
)

type Target struct {
	Owner       string    `json:"owner"`
	Handle      string    `json:"handle"`     // 元のユーザーID。退会済みは ""
	Deleted     bool      `json:"deleted"`    // 停止の前から退会済み
	Operator    bool      `json:"operator"`
	CreatedAt   time.Time `json:"createdAt"`
	Problems    int       `json:"problems"`   // 停止すると非公開になる数
	Posts       int       `json:"posts"`
	Contests    int       `json:"contests"`
	Submissions int       `json:"submissions"`
	Suspension  int64     `json:"suspension"` // 停止中の番号。なければ 0
}

type Outcome struct {
	Number   int64  `json:"number"`
	Owner    string `json:"owner"`
	Handle   string `json:"handle"`  // 元のユーザーID。退会済みは ""
	Already  bool   `json:"already"` // すでにその状態だった
	Problems int    `json:"problems"`
	Posts    int    `json:"posts"`
	Contests int    `json:"contests"`
}

func ParseTarget(raw string) (kind, value string, ok bool) // kind: "handle" "problem" "post" "contest"
func (s *Store) Resolve(ctx context.Context, target string) (Target, error)
func (s *Store) Suspend(ctx context.Context, owner string) (Outcome, error)
func (s *Store) Lift(ctx context.Context, number int64) (Outcome, error)
func (s *Store) Active(ctx context.Context) ([]Outcome, error) // 番号の降順
```

- `profiles.ErrSuspended`。`profiles.Store.Get`は、停止中のアカウントに`ErrSuspended`を返す（`ErrDeleted`より先に判定する）。
- ユーザーIDを守るロック: `SELECT pg_advisory_xact_lock(hashtextextended($1, 709091003))`に`'handle:'||ユーザーID`を渡す。タスク5の`profiles.Store.Save`も同じ鍵を使う。定数`profiles.HandleLock`（SQL文）として`profiles`に置く。

マイグレーション（このタスクのぶん）:

```sql
CREATE TABLE account_suspensions (
    number bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id text NOT NULL REFERENCES user_profiles(owner_id),
    handle text,                                  -- 元のユーザーID。退会済みのアカウントでは NULL
    avatar text NOT NULL DEFAULT '',
    accounts jsonb NOT NULL DEFAULT '{}'::jsonb,
    suspended_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lifted_at timestamptz
);
CREATE UNIQUE INDEX account_suspensions_active ON account_suspensions(owner_id) WHERE lifted_at IS NULL;
CREATE UNIQUE INDEX account_suspensions_handle ON account_suspensions(handle) WHERE lifted_at IS NULL AND handle IS NOT NULL;
ALTER TABLE contests ADD COLUMN hidden_at timestamptz;
```

- [ ] **Step 1: `ParseTarget`の試験を書く**（`target_test.go`、DBなし）

| 入力 | kind, value |
| --- | --- |
| `alice`、` Alice `、`@alice` | `handle`, `alice` |
| `https://www.share-oj.net/users/alice`、`/users/alice/` | `handle`, `alice` |
| `https://www.share-oj.net/problems/<uuid>`、同じものに`?x=1#y` | `problem`, `<uuid>` |
| `https://example.com/blog/<uuid>` | `post`, `<uuid>`（ホストは見ない） |
| `https://www.share-oj.net/contests/<uuid>`、同じものに`/a` | `contest`, `<uuid>` |
| `https://www.share-oj.net/contests/<uuid>/problems/<uuid2>` | `problem`, `<uuid2>` |
| `deleted_0123456789a`、``、`https://www.share-oj.net/`、`/problems/not-a-uuid`、`a b` | `ok == false` |
| 経路に`submissions`か`my-submissions`の区切りを含むURL: `/problems/<uuid>/submissions/<uuid2>`、`/problems/<uuid>/submissions`、`/contests/<uuid>/submissions/<uuid2>`、`/contests/<uuid>/my-submissions/<uuid2>`、`/contests/<uuid>/problems/<uuid2>/submissions`、`/my/submissions/<uuid>`、`/submissions/<uuid>` | `ok == false` |

- [ ] **Step 2: 失敗を確かめる** — `go test ./internal/moderation/ -run TestParseTarget -v`、未定義で失敗。
- [ ] **Step 3: `ParseTarget`を`target.go`に実装する。** `/`を含めば`net/url`で読んで経路だけを見る。含まなければ、小文字にして`^[a-z][a-z0-9_]{2,19}$`に合うものをユーザーIDとする。
- [ ] **Step 4: 通ることを確かめる。**

- [ ] **Step 5: 停止と取り消しの試験を書く**（`store_test.go`、`TEST_DATABASE_URL`がなければ`t.Skip`。スキーマの作り方は`api/internal/httpapi/featured_test.go:33-95`と同じ）

種を入れる: `mallory`（アイコンと外部アカウントあり）に、公開中の問題P1、公開予約の問題P2、下書きの問題P3、定期便に応募した公開前の問題P4、公開中の記事B1、下書きの記事B2、自分のコンテストC1（開始前）とC2（終了・公開済みで、中の問題P5が公開中）。`alice`のコンテストC3に、`mallory`の問題P6（公開済み）。運営者`op`。

`TestSuspend`:
- `Suspend(mallory)`は`Number>=1`、`Handle=="mallory"`、`Already==false`、`Problems==2`（P1とP5）、`Posts==1`、`Contests==2`を返す。
- `user_profiles`: ユーザーIDが`profiles.DeletedHandle`に合い、`avatar==''`、`accounts=='{}'`、`deleted_at`あり。
- P1、P5: `published_draft IS NULL`。P2: `scheduled_at IS NULL`。P3: 変わらない。P4: `featured_applications`の行がない。`featured_previews`に`mallory`の問題がない。
- P6: `published_draft IS NOT NULL`のまま。
- B1: `published_title IS NULL`。B2と各下書きの本文: 変わらない。
- C1、C2: `hidden_at`あり。C3: `hidden_at IS NULL`。
- `account_suspensions`: `handle=='mallory'`、アイコンと外部アカウントが退避してある。
- `Suspend(op)`は`ErrOperator`。存在しない持ち主は`ErrNotFound`。

`TestSuspendAgain`（Review Focus 1）:
- 停止のあと、SQLで直接P3を公開状態にする。`Suspend(mallory)`は`Already==true`、同じ`Number`、`Problems==1`を返し、P3は非公開になる。`account_suspensions`の行は増えない。

`TestLift`:
- `Lift(number)`のあと: ユーザーID、アイコン、外部アカウントが元に戻り、`deleted_at IS NULL`。C1、C2は`hidden_at IS NULL`。P1、P5、B1は非公開のまま。P2の予約とP4の応募は戻らない。`lifted_at`あり。`Contests==2`。
- もう一度`Lift(number)`は`Already==true`で、何も変えない。
- 知らない番号は`ErrNotFound`。

`TestLiftHandleTaken`（Review Focus 3）:
- 停止のあと、SQLで`account_suspensions`の索引をすり抜けた形を作る（`bob`のユーザーIDを`mallory`にする）。`Lift`は`ErrHandleTaken`を返し、`lifted_at IS NULL`のまま、コンテストも隠れたまま。

`TestSuspendDeleted`:
- 退会済み（`deleted_at`あり、ユーザーIDが置き換え済み）で公開中の問題を持つアカウントを止める。`Handle==""`、問題は非公開、`account_suspensions.handle IS NULL`。`Lift`しても`deleted_at`とユーザーIDは変わらず、隠したコンテストだけが戻る。

`TestResolve`:
- `Resolve("mallory")`と`Resolve("https://x/problems/<P1>")`と`Resolve("https://x/contests/<C3>/problems/<P6>")`は同じ`Owner`。`Problems==2`、`Posts==1`、`Contests==2`、`Suspension==0`。
- `Resolve("https://x/contests/<C3>")`は`alice`。`Resolve("op")`は`Operator==true`。
- 停止のあとの`Resolve("mallory")`は`Suspension==number`、`Handle=="mallory"`。
- 退会済みの持ち主の問題のURLは`Deleted==true`、`Handle==""`。
- 知らないユーザーIDと、`ParseTarget`が受けない文字列は`ErrNotFound`。

- [ ] **Step 6: 失敗を確かめる。**
- [ ] **Step 7: マイグレーションと`Store`を実装する。**

`Suspend`は1つのトランザクションで、次の順に行う。デッドロック（`40P01`）は、退会（`accounts.Store.Delete`）と同じく、間を空けて5回までやり直す。

1. `user_profiles`の行を`FOR UPDATE`で読む。なければ`ErrNotFound`、運営者なら`ErrOperator`。
2. 停止中の記録があれば、その番号を使い`Already=true`。なければ、退会済みでないときに`profiles.HandleLock`を取り、記録を足して、プロフィールを退会と同じ形に置き換える（`version`を1つ上げる）。
3. 自分が持ち主のコンテストを隠す（`hidden_at IS NULL`のものだけ。数えるのは今回隠した数）。コンテスト、問題の順に触る。`contests.Store.Release`と同じ順である。
4. 自分の問題のうち、ほかの人が持ち主のコンテストに入っていないものを、`problems.Store.Publish(…, false)`と同じ列の変更で非公開にする（`api/internal/problems/publication.go:133`）。公開予約だけのものも同じ文で消える。数えるのは`published_draft`があったもの。
5. 自分の問題の`featured_applications`と`featured_previews`を消す。予定の枠は、次に読まれたとき`previewFeatured`が選び直す。
6. 自分の記事を、`posts.Store`の非公開と同じ列の変更で非公開にする（`api/internal/posts/store.go:120`）。

`Lift`は、記録を`FOR UPDATE`で読み、`lifted_at`があれば`Already=true`で終える。`handle`があれば`profiles.HandleLock`を取ってプロフィールを戻す（一意制約の違反は`ErrHandleTaken`にして、全体を取り消す）。続けて、持ち主のコンテストの`hidden_at`を消す。

- [ ] **Step 8: 通ることを確かめる。**

- [ ] **Step 9: 認証の試験を書く**（`suspension_test.go`、`newFeaturedTest`と`signingFixture`を使う）

`TestSuspendedAccountIsRefused`: `moderation.Store.Suspend(alice)`のあと、`alice`のトークンで`GET /my/profile`、`GET /my/problems`、`PUT /my/problems/{id}`、`POST /my/submissions`がどれも`401`で本文が`{"error":"account_suspended"}`。`bob`は`200`。`Lift`のあと`alice`は`200`。退会済みのアカウントは今までどおり`account_deleted`。

- [ ] **Step 10: 失敗を確かめ、`profiles.ErrSuspended`と`authentication.go`の分岐を実装し、通ることを確かめる。** `Get`の文に、停止中の記録があるかの`EXISTS`を足す。
- [ ] **Step 11: `go vet ./...`、`scripts/parallel-test.sh ./internal/httpapi 4`、コミット**（`feat: アカウントの停止と取り消しの処理を足す`）。

### Task 2: 停止したアカウントの提出を、公開の一覧と詳細から外す

**Files:**
- Modify: `api/internal/submissions/problem.go:26-40`（`problemSubmissionVisible`）、`api/internal/submissions/contest.go:86-94`（`contestPublic`）
- Test: `api/internal/httpapi/suspension_test.go`

**Interfaces:**
- Consumes: 表`account_suspensions`。
- Produces: 定数`submissions.submitterActive`。

```go
// submitterActive leaves out what a suspended account submitted. The array is evaluated once per query.
const submitterActive = ` AND submissions.owner_id<>ALL(ARRAY(SELECT s.owner_id FROM account_suspensions s WHERE s.lifted_at IS NULL))`
```

`problemSubmissionVisible`と`contestPublic`の末尾に足す。`contestOwn`、`Store.List`、`Store.Get`（本人の提出）、順位表、解いた人数の集計（`publicSolverCount`）、定期便の順位表は変えない。

- [ ] **Step 1: 試験を書く。** `TestSuspendedSubmissionsAreHidden`: `bob`の公開問題に`alice`と`carol`がACを提出し、`alice`と`carol`が参加した終了済みのコンテストにも提出がある。`alice`を止めたあと、未ログインで:
  - `GET /problems/{id}/submissions`と、`sort=fastest`、`sort=shortest`を付けたものに、`alice`の提出のIDがなく、`carol`のものはある。
  - `GET /submissions/{aliceの提出}`と`GET /contests/{id}/submissions/{aliceの提出}`は`404`。
  - `GET /contests/{id}/submissions`の`total`が1つ減る。
  - `GET /contests/{id}/standings`に`alice`の行が残り、`handle`が`profiles.DeletedHandle`に合い、得点は変わらない。
  - `GET /problems/{id}`の解いた人数は変わらない。
  - `Lift`のあと、`alice`の提出がまた一覧に出る。
- [ ] **Step 2: 失敗を確かめる。**
- [ ] **Step 3: 2つの定数に`submitterActive`を足す。**
- [ ] **Step 4: 通ることを確かめる。** 提出の一覧の既存の試験（`submissions_test.go`、`submission_conditions`の試験）も通す。
- [ ] **Step 5: コミット**（`feat: 停止したアカウントの提出を公開の一覧から外す`）。

### Task 3: コンテストを隠す

**Files:**
- Modify: `api/internal/database/053_account_suspensions.sql`（関数の置き換えを追記）
- Modify: `api/internal/contests/store.go`（`Hidden`、`List` :158、`Release` :432）、`schedule.go:17-35`、`setters.go:88`、`entrants.go:15-33`
- Modify: `api/internal/httpapi/contests.go:35`（`contestID`）
- Modify: `api/internal/submissions/contest.go:89`、`api/internal/submissions/store.go:303`（`CreateRun`）
- Modify: `api/internal/posts/store.go:202`（`ContestEditorials`）、`api/internal/notifications/store.go:37`、`api/internal/problems/publication.go:180`（`publicGetQuery`）、`api/internal/problems/favorites.go:26`
- Modify: `api/cmd/judge-bridge/bridge.go:58-60`、`capacity.go:233-237`
- Test: `api/internal/httpapi/hidden_contest_test.go`、`api/cmd/judge-bridge`の既存の試験に1件

**Interfaces:**
- Consumes: 列`contests.hidden_at`（タスク1）。
- Produces: `func (s *Store) Hidden(ctx context.Context, id string) (bool, error)`（`contests`パッケージ。行がなければ`false`）。

入口をまとめる方法: `contestHandler.contestID`が`Hidden`を引き、隠れていれば、その経路の`notFound`のコードで`404`を返す。`/contests/{id}/…`と`/my/contests/{id}/…`のほとんどがここを通る。通らない経路と一覧は、次の表のとおり個別に条件を足す。

| 場所 | 足すもの |
| --- | --- |
| `contests.Store.List`、`ParticipationSchedule`、`UpcomingContests`、`RunningContests` | `hidden_at IS NULL` |
| `lockSetters`（`contests`を読む側だけ）、`Venue`、`RotatePassphrase` | 隠れていれば見つからない扱い |
| `contestPublic`の`EXISTS`（`VisibleGet`、`ContestGet`） | `c.hidden_at IS NULL` |
| `CreateRun`のコンテストの読み取り | 隠れていればコンテストがない扱い |
| `ContestEditorials` | 隠れていれば空の一覧 |
| `contests.Store.Release` | `hidden_at IS NULL`（問題を公開しない） |
| `notifications`の一覧の`contests`の結合 | 隠したコンテストの通知を出さない |
| `publicGetQuery`の`contests`の結合 | 問題ページからコンテストへのリンクを出さない |
| `favorites.go:26` | 隠したコンテストでは、開始後のお気に入りを認めない |
| bridgeの`bridge.go:58-60`、`capacity.go:233-237` | `hidden_at IS NULL`（隠したコンテストのために台数を増やさない） |
| SQL関数`contest_submission_public` | `AND c.hidden_at IS NULL` |
| SQL関数`content_image_access` | `contests`と`contest_problems`から読む3つの行に`c.hidden_at IS NULL` |
| `contests`の`save`の`INSERT`（共同作成者による下書きの公開） | 持ち主が停止中なら`hidden_at`を入れて作る。取り消すと、ほかのコンテストと一緒に戻る |
| `accounts/store.go`の`handOver`（退会での引き継ぎ） | 停止中の共同作成者を選ばない。ほかにいなければ、共同作成者がいないときと同じ |

隠したコンテストも数え続けるもの（変えない）: `drafts.go:358`、`:454`、`:484`と`save`の主キー（IDの予約）、`contest_setter`、`can_manage_problem`、`accounts/store.go`の退会の判定、`publication.go:127`（終了前のコンテストに入った問題は公開できないまま。仕様で受け入れている）。

- [ ] **Step 1: 試験を書く**（`hidden_contest_test.go`）

`alice`のコンテスト（開始済み、問題1問、参加者`bob`、共同作成者`carol`、質問と提出あり）を、SQLで`hidden_at`を入れて隠す。

`TestHiddenContestIsGone`:
- 未ログイン: `GET /contests`、`/contests/running`、`/contests/upcoming`に出ない。`GET /contests/{id}`、`/contests/{id}/problems/{problem}`、`/contests/{id}/standings`、`/contests/{id}/submissions`、`/contests/{id}/submissions/{submission}`、`/contests/{id}/problems/{problem}/submissions`は`404`。`/contests/{id}/editorials`は空の一覧。`GET /submissions/{コンテスト内の提出}`は`404`。
- `bob`と`carol`: `GET /my/contests`と`/my/contest-schedule`に出ない。`/my/contests/{id}`以下の経路（参加、取り消し、質問の一覧と投稿、チーム、参加者の一覧、会場、共同作成者の招待、結果の公開、保存）は`404`。`POST /my/submissions`にそのコンテストのIDを付けると、コンテストがないときと同じ応答。
- 経路は、`routes.go`の`/contests/{id}`と`/my/contests/{id}`で始まる登録をすべて表に並べる。表にない登録が`routes.go`に増えたら試験が落ちるよう、`routes.go`を読んで件数を突き合わせる。
- `hidden_at`を消すと、どれも元の応答に戻る。

`TestHiddenContestDoesNotRelease`: 終了時刻を過ぎた隠したコンテストに`Release`を呼んでも、問題は`published_draft IS NULL`、`released==false`。`hidden_at`を消して`Release`を呼ぶと公開される。

`TestHiddenContestImages`: コンテストの説明と問題文が参照する画像が、隠したあと未ログインで`404`になる。

- [ ] **Step 2: 失敗を確かめる。**
- [ ] **Step 3: `Hidden`と`contestID`、表の各所、マイグレーションへの追記を実装する。** 関数は`CREATE OR REPLACE`で、今の定義（`034_contest_freeze.sql:22-26`、`032_contest_setters.sql:67-93`）に条件だけを足す。
- [ ] **Step 4: 通ることを確かめる。** `go test ./cmd/judge-bridge/ -v`、`scripts/parallel-test.sh ./internal/httpapi 4`。
- [ ] **Step 5: コミット**（`feat: コンテストを隠せるようにする`）。

### Task 4: 漏れの確認

**Files:**
- Test: `api/internal/httpapi/suspension_leak_test.go`

**Interfaces:**
- Consumes: `moderation.Store.Suspend`、`/openapi.json`（`TestPublicDocumentation`と同じ読み方、`docs_test.go:15-80`）。

- [ ] **Step 1: 試験を書く。** `TestSuspensionLeavesNoPublicTrace`:
  - `mallory`に、目印の文字列を入れた公開物を持たせる: ユーザーID`mallory`、アイコン、問題（題名`LEAK-PROBLEM`、本文`LEAK-BODY`、タグ`leaktag`）、記事（`LEAK-POST`）、コンテスト（`LEAK-CONTEST`）、`bob`の問題への提出。
  - `Suspend`の前に、下の経路の一覧のうち少なくとも1つの応答に各目印が出ることを確かめる（試験が空振りしていない証拠）。
  - `Suspend`のあと、`/openapi.json`の`paths`にあるGETの経路をすべて叩く。経路の変数は表で埋める（`{id}`は経路の先頭で問題・記事・コンテストのIDを選ぶ、`{handle}`は`mallory`、`{problem}`、`{submission}`、`{label}`など）。表にない変数や経路が出たら`t.Fatalf`で落とす。
  - どの応答の本文にも、`mallory`、アイコンのデータ、`LEAK-`で始まる文字列、`leaktag`、各ID（問題、記事、コンテスト、提出）が出ない。
  - 例外として確かめるもの: `bob`のコンテストの順位表に`mallory`の行が置き換えた名前で残る。`alice`のコンテストに入っている`mallory`の問題は読めて、作者が置き換えた名前になる。
- [ ] **Step 2: 走らせる。** タスク1〜3が正しければ通る。落ちた経路は、その経路を持つタスクの取りこぼしなので、そこを直して該当タスクの試験に1件足す。
- [ ] **Step 3: コミット**（`test: 停止したアカウントが公開のAPIに残らないことを確かめる`）。

### Task 5: ユーザーIDの予約と、変更回数の制限

**Files:**
- Create: `api/internal/database/handle_quota.go`
- Modify: `api/internal/profiles/store.go:68-88`（`Save`）、`api/internal/httpapi/profile.go:92-102`
- Test: `api/internal/httpapi/profile_test.go`（`TestProfilesPostgres`に足す）

**Interfaces:**
- Consumes: `consumeRegistrationSlot(ctx, tx, subject, burst, seconds)`（`api/internal/database/registration_quota.go:56`。表`registration_quotas`は題材のハッシュと`full_at`だけを持つので、そのまま使う）、`profiles.HandleLock`（タスク1）。
- Produces:

```go
type HandleChangeError struct{ RetryAfter int }
func (e *HandleChangeError) Error() string
// ConsumeHandleChange allows a burst of 3 changes, recovering one every 8 hours.
func ConsumeHandleChange(ctx context.Context, tx pgx.Tx, owner string) error
```

`Save`の新しい流れ（`version != 0`）: トランザクションを開き、自分の行を`FOR UPDATE`で読む。ユーザーIDが変わるときだけ、`HandleLock`を取り、停止中の記録に同じユーザーIDがあれば`ErrHandleTaken`、なければ`ConsumeHandleChange`。そのあと今の`UPDATE`を行う。版の不一致と一意制約の違反は、今のエラーのまま返す（トランザクションごと取り消されるので、枠は減らない）。`version == 0`（最初の登録）は、`HandleLock`と予約の確認だけを足し、枠は使わない。

- [ ] **Step 1: 試験を書く。**
  - `handle changes are limited`: `alice`がユーザーIDを3回変えると`200`。4回目は`429`、本文`{"error":"handle_change_limit"}`、`Retry-After`が1以上28800以下。`registration_quotas`の`full_at`を8時間戻すと、1回だけ通る（時間の動かし方は`creation_quota_test.go:101`と同じ）。
  - `unchanged handle is free`: アイコンだけの保存、外部アカウントだけの保存、同じユーザーIDを大文字で送る保存を10回しても`200`。
  - `failed saves are free`: 使用中のユーザーID（`409 handle_taken`）と古い版（`409 profile_conflict`）を5回ずつ送っても、そのあと3回変えられる。
  - `first registration is free`: 新しいアカウントの登録のあと、3回変えられる。
  - `suspension does not spend the quota`: `mallory`を止めて取り消したあと、`mallory`は3回変えられる。
  - `suspended handle is reserved`: `mallory`を止めたあと、`bob`が`mallory`に変えようとすると`409 handle_taken`で、枠は減らない。新しいアカウントが`mallory`で登録しようとしても`409 handle_taken`。`Lift`のあと、`mallory`は元のユーザーIDで`GET /my/profile`できる。
  - `reservation holds under a race`: `Suspend(mallory)`と、`bob`の`mallory`への変更を、並べて50回くり返す。終わったとき、`bob`のユーザーIDが`mallory`で、かつ停止の記録の`handle`も`mallory`、という状態が1度もない。
- [ ] **Step 2: 失敗を確かめる。**
- [ ] **Step 3: `handle_quota.go`、`Save`、`profile.go`の対応（`*database.HandleChangeError`を`429`と`Retry-After`に）を実装する。**
- [ ] **Step 4: 通ることを確かめる。** `go test ./internal/httpapi/ -run 'TestProfile' -race -v`。
- [ ] **Step 5: コミット**（`feat: ユーザーIDの変更を1日3回までにする`）。

### Task 6: Discordの受け口と、コマンドの登録

**Files:**
- Create: `api/internal/httpapi/discord.go`
- Modify: `api/internal/httpapi/routes.go`（`handlerDependencies`と登録）、`api/internal/httpapi/config.go:72-77`付近
- Test: `api/internal/httpapi/discord_test.go`
- Create: `scripts/discord-commands.mjs`
- Modify: `infra/api/variables.tf`、`infra/api/main.tf:88-101`、`infra/api/tests/api.tftest.hcl`、`.github/workflows/deploy-dev.yml:42-49`

**Interfaces:**
- Consumes: `moderation.Store`（タスク1）。
- Produces:
  - `handlerDependencies`に`Moderation *moderation.Store`、`DiscordPublicKey ed25519.PublicKey`、`DiscordGuild string`、`DiscordUser string`。
  - 環境変数`DISCORD_PUBLIC_KEY`（16進数64文字）、`DISCORD_GUILD_ID`、`DISCORD_USER_ID`。Terraformの変数`discord_public_key`、`discord_guild_id`、`discord_user_id`（どれも文字列、初期値`""`）。GitHubの変数`DISCORD_PUBLIC_KEY`、`DISCORD_GUILD_ID`、`DISCORD_USER_ID`。
  - 経路`POST /discord/interactions`。3つの値がそろい、`Moderation`があるときだけ登録する。公開の仕様書には載せない（`public(...)`を使わない。`TestPublicDocumentation`の件数は変わらない）。

要求の扱い:
- 本文は16 KiBまで。`X-Signature-Ed25519`（16進数）と`X-Signature-Timestamp`を読み、`timestamp + 本文`を`ed25519.Verify`で確かめる。合わなければ`401`で本文なし。
- `type 1`には`{"type":1}`。
- `guild_id`が`DiscordGuild`で、かつ`member.user.id`が`DiscordUser`のときだけ先へ進む。違えば`{"type":4,"data":{"content":"権限がありません。","flags":64}}`。
- 応答にはいつも`"allowed_mentions":{"parse":[]}`を付ける。

| 要求 | 応答 |
| --- | --- |
| `/ban target:…`、対象あり | `type 4`。文言は下。ボタン2つ（`style 4`「停止する」`custom_id: "suspend:<owner>"`、`style 2`「やめる」`custom_id: "cancel"`） |
| `/ban`、対象なし | `type 4`「対象が見つかりません。」 |
| `/ban`、運営者 | `type 4`「運営者は停止できません。」 |
| `/ban`、停止中 | 確認なしで`Suspend`をかけ直し、`type 4`。今回非公開にしたものがなければ「`alice` はすでに停止しています（#12）。取り消すには `/unban number:12`」、あれば「`alice` はすでに停止しています（#12）。追加で問題 1、記事 0、コンテスト 0 を非公開にしました。取り消すには `/unban number:12`」 |
| ボタン`suspend:<owner>` | `type 7`、ボタンなし。「#12 `alice` を停止しました。問題 20、記事 0、コンテスト 1 を非公開にしました。取り消すには `/unban number:12`」。停止中なら、上の停止中の2つの文言 |
| ボタン`cancel` | `type 7`、ボタンなし。「やめました。」 |
| `/unban number:12` | `type 4`「#12 `alice` の停止を取り消しました。コンテスト 1 を戻しました。問題と記事は非公開のままです。」 |
| `/unban`、取り消し済み | `type 4`「#12 はすでに取り消しています。」 |
| `/unban`、知らない番号 | `type 4`「#12 は見つかりません。」 |
| `/unban`、`ErrHandleTaken` | `type 4`「#12 を取り消せません。元のユーザーID `alice` がほかの人に使われています。」 |
| 処理の失敗 | `type 4`（ボタンからは`type 7`）「失敗しました。もう一度実行してください。」 |
| 知らないコマンド、知らない`custom_id` | `type 4`「知らない操作です。」`flags 64` |

確認の文言（`/ban`、対象あり）:

```
`alice` を停止しますか？
登録: 2026-11-29 12:34 JST
公開中: 問題 20、記事 0、コンテスト 1
提出: 35
```

ユーザーIDは、どの文言でもバッククォートで囲む（`a__b__c`も書いたとおりに表示する）。退会済みの対象では、名前の位置を囲まない「退会したユーザー」にする（確認、結果、取り消しのどれも）。

ボタンを押せるのは`DiscordUser`だけなので、「打った本人だけ」は上の確認で満たされる。

- [ ] **Step 1: 試験を書く**（`discord_test.go`。試験の中で`ed25519.GenerateKey`して署名する。DBが要るものは`newFeaturedTest`の作り方）
  - `ping`: 正しい署名の`{"type":1}`に`200 {"type":1}`。
  - `bad signature`: 署名なし、16進数でない、別の鍵、本文を1バイト変えたもの、がどれも`401`。
  - `not configured`: 公開鍵が空なら、経路が`404`。
  - `denied`: 別の`guild_id`、別のユーザー、`member`がなく`user`だけの要求（DM）が「権限がありません。」で、DBは変わらない。
  - `ban flow`: `/ban target:mallory`の応答が上の確認の文言とボタンを持つ。`suspend:<owner>`を送ると結果の文言になり、`mallory`が停止している。もう一度`/ban target:mallory`で「すでに停止しています」。その間にSQLで問題を公開すると、次の`/ban`は「追加で問題 1、…」になり、その問題が非公開になる。古い確認のボタンも同じ2つの文言を`type 7`で返す。
  - `ban by url`、`ban deleted account`、`operator`、`not found`: 表のとおり。`not found`には提出のURL（タスク1の表）を含める。
  - `handle as code`: ユーザーID`a__b__c`が、確認、結果、停止中、取り消し、`ErrHandleTaken`の文言でバッククォートの中に出る。
  - `unban flow`: 表の4通り。
  - `malformed`（Review Focus 4）: 正しい署名で、JSONでない本文、`data`のない`type 2`、`options`のない`/ban`、知らないコマンド、知らない`custom_id`、`suspend:`に続く持ち主が存在しない、17 KiBの本文。どれも`500`にならず、DBは変わらない。
- [ ] **Step 2: 失敗を確かめる。**
- [ ] **Step 3: `discord.go`と、`routes.go`・`config.go`の配線を実装する。** `config.go`は、公開鍵が16進数64文字でなければ未設定として扱う。
- [ ] **Step 4: 通ることを確かめる。**
- [ ] **Step 5: `scripts/discord-commands.mjs`を書く。** `node:`の組み込みだけを使う。環境変数`DISCORD_APPLICATION_ID`、`DISCORD_GUILD_ID`、`DISCORD_BOT_TOKEN`を読み、`PUT https://discord.com/api/v10/applications/{application}/guilds/{guild}/commands`へ次を送る。トークンを出力しない。成功したら登録したコマンド名を出す。

```json
[
  {"name": "ban", "description": "アカウントを停止する", "options": [
    {"type": 3, "name": "target", "description": "ユーザーIDか、公開物のURL", "required": true}]},
  {"name": "unban", "description": "停止を取り消す", "options": [
    {"type": 4, "name": "number", "description": "停止の番号", "required": true, "min_value": 1}]}
]
```

  試験は`scripts/discord-commands.test.mjs`（`bun test`）で、送る本文と、環境変数が欠けたときに何も送らず終了コード1になることを確かめる。
- [ ] **Step 6: Terraformと`deploy-dev.yml`を直す。** `api.tftest.hcl`の`api_contract`に、3つの環境変数が渡ることの確認を足す。`deploy-dev.yml`には`TF_VAR_discord_public_key: ${{ vars.DISCORD_PUBLIC_KEY }}`の形で3行足す。
- [ ] **Step 7: `terraform`の検証（Global Constraintsのコマンド、`infra/api`）と`go vet ./...`を通し、コミット**（`feat: Discordのコマンドでアカウントを停止できるようにする`）。

### Task 7: 運営者用のAPIと、ターミナルのスクリプト

**Files:**
- Create: `api/internal/httpapi/moderation.go`
- Modify: `api/internal/httpapi/routes.go`
- Test: `api/internal/httpapi/moderation_test.go`
- Create: `scripts/moderation.mjs`、`scripts/moderation.test.mjs`

**Interfaces:**
- Consumes: `moderation.Store`、`handlerDependencies.Operators`。
- Produces（どれも`private(...)`、プロフィール必須）:

| 経路 | 応答 |
| --- | --- |
| `GET /my/moderation/targets?target=…` | `200 {"target": Target}` |
| `GET /my/moderation/suspensions` | `200 {"suspensions": []Outcome}` |
| `POST /my/moderation/suspensions` 本文`{"target":"…"}` | `200 {"suspension": Outcome}` |
| `DELETE /my/moderation/suspensions/{number}` | `200 {"suspension": Outcome}` |

エラーはGlobal Constraintsのコード。運営者でない呼び出しは、どの経路も`404 not_found`。

- [ ] **Step 1: 試験を書く。** `TestModerationAPI`: 運営者`op`で、下見、停止、一覧、取り消しが通り、`Outcome`の中身がタスク1の試験と同じ。`alice`（運営者でない）と未ログインは、4つの経路とも`404`または`401`で、DBは変わらない。対象なし、運営者が対象、知らない番号、数字でない番号、本文が壊れている、のそれぞれのコード。
- [ ] **Step 2: 失敗を確かめ、実装し、通ることを確かめる。**
- [ ] **Step 3: `scripts/moderation.mjs`を書く。** 使い方は`bun scripts/moderation.mjs show <対象> | ban <対象> | unban <番号> | list`。APIのURLは`SHAREOJ_API_URL`、なければ`https://api.share-oj.net`。トークンは`SHAREOJ_ACCESS_TOKEN`、なければ作問CLIの保存先（`$SHAREOJ_CONFIG_DIR`か`os`の設定ディレクトリの`shareoj/<APIのURLのSHA-256の16進数>.json`の`access_token`。`expires_at`が60秒以上先のときだけ使う）。どちらもなければ「`shareoj login`を実行してください。」と出して終了コード1。`ban`は、下見を表示してから`y`の入力を待つ（`--yes`で省く）。停止中の対象には、待たずに`POST`し、「mallory はすでに停止しています（#7）。取り消すには unban 7」（今回非公開にしたものがあれば、番号のあとに「追加で問題 1、記事 0、コンテスト 0 を非公開にしました。」）と出す。トークンを出力しない。
- [ ] **Step 4: `scripts/moderation.test.mjs`を書いて通す。** 作り物のHTTPサーバーに向けて、4つの命令が正しい経路・メソッド・`Authorization`を送ること、保存先のファイルからトークンを読むこと、期限切れのファイルを使わないこと。
- [ ] **Step 5: コミット**（`feat: 運営者用の停止のAPIとスクリプトを足す`）。

### Task 8: 公開の急増を見つける

**Files:**
- Modify: `api/internal/database/053_account_suspensions.sql`（表を追記）
- Create: `api/internal/moderation/bursts.go`
- Test: `api/internal/moderation/bursts_test.go`

**Interfaces:**
- Produces:

```go
type BurstConfig struct {
	AccountCount  int
	AccountWindow time.Duration
	SiteCount     int
	SiteWindow    time.Duration
}

type Published struct{ Kind, ID, Title string } // Kind: "problem" "post" "contest"
type Count struct {
	Handle string // "" は退会済み
	Total  int
}
type Burst struct {
	Site         bool
	Owner        string
	Handle       string // "" は退会済み
	RegisteredAt time.Time
	Window       time.Duration
	Problems     int
	Posts        int
	Contests     int
	Items        []Published // 新しい順に5件まで。Site では空
	Top          []Count     // Site だけ。多い順に3件まで
}

// Bursts は条件を超えたものを返し、返したものを知らせた記録に残す。1時間以内に知らせたものは返さない。
func (s *Store) Bursts(ctx context.Context, cfg BurstConfig) ([]Burst, error)
// Message は Discord に送る本文を作る。siteURL は末尾に / を付けない。
func (b Burst) Message(siteURL string) string
// Unmark は知らせた記録を消し、次の Bursts がまた返すようにする。送れなかったときに使う。
func (s *Store) Unmark(ctx context.Context, b Burst) error
```

追記する表:

```sql
CREATE TABLE publication_alerts (
    subject text PRIMARY KEY CHECK (subject <> ''),  -- 持ち主のID、または 'site'
    alerted_at timestamptz NOT NULL
);
```

数え方: 問題は`published_draft IS NOT NULL`で`published_at`が窓の中にあり、どのコンテストにも入っていないもの。記事は`published_title IS NOT NULL`で`published_at`が窓の中。コンテストは`hidden_at IS NULL`で`created_at`が窓の中。`AccountCount`か`AccountWindow`が0ならアカウントごとの検出をしない。サイト全体も同じ。

本文の形（アカウント）:

```
公開の急増
ユーザーID: `alice`（登録 2026-11-29 12:34 JST）
直近10分: 問題 5、記事 0、コンテスト 1
- `題名` <https://www.share-oj.net/problems/…>
停止するには: `/ban target:https://www.share-oj.net/problems/…`
```

最後の行の`target`には、いつもいちばん新しい公開物のURLを入れ、コマンド全体をバッククォートで囲む。URLは持ち主をたどるので、ユーザーIDを変えられても同じアカウントに届く。URLは種類ごとに`/problems/{id}`、`/blog/{id}`、`/contests/{id}`。ユーザーIDはバッククォートで囲み、退会済みなら囲まない「ユーザーID: 退会したユーザー」とする。

本文の形（サイト全体）:

```
公開の急増（サイト全体）
直近60分: 問題 12、記事 2、コンテスト 3
多いアカウント: `alice` 6、`bob` 5、退会したユーザー 4
```

題名は、制御文字と改行を空白に、バッククォートを`'`に置き換え、80文字で切り、空なら「（題名なし）」として、バッククォートで囲む。

- [ ] **Step 1: 試験を書く。**
  - `TestBursts`（DBあり）: 試験用の設定は「3件/10分」「6件/60分」。`alice`が5分以内に問題2と記事1を公開すると、アカウントの`Burst`が1件（`Problems==2`、`Posts==1`、`Items`3件が新しい順）。2件なら0件。11分前の公開は数えない。
  - 同じ状態でもう一度呼ぶと0件。`publication_alerts.alerted_at`を61分前に戻すと、また1件。
  - コンテストの終了で公開された問題8問（`contest_problems`に行がある）は数えない。
  - 公開予約で公開された問題（`published_at`が窓の中）は数える。
  - 隠したコンテストと、停止済みのアカウントの公開物は数えない。
  - 3人が2件ずつ公開すると、アカウントの`Burst`はなく、サイトの`Burst`が1件（`Top`が多い順）。
  - 設定が0なら、どちらも返さず、DBに書かない。
  - 退会済みの持ち主（`deleted_at`があり、ユーザーIDが置き換え済み）は`Handle==""`で、本文の`/ban`の行がいちばん新しい公開物のURLを持つ。
  - 知らせた記録を途中で書けなかったら、それまでに記録した`Burst`をエラーと一緒に返す。`Unmark`した`Burst`は、次の呼び出しでまた返る。
  - `TestBurstMessage`（DBなし、Review Focus 5）: 上の2つの形と一字一句合うこと。退会済みの形。ユーザーID`a__b__c`が、アカウントの通知とサイト全体の通知の両方でバッククォートの中に出ること。題名が``a`b``、`@everyone`、`https://evil.example`、改行入り、空、200文字のとき、本文の題名の部分がバッククォートで囲まれ、中にバッククォートと改行がなく、80文字以内であること。`Items`が7件あっても5行しか出ないこと。
- [ ] **Step 2: 失敗を確かめ、実装し、通ることを確かめる。** 知らせた記録は、`creation_quota.go`と同じく`INSERT … ON CONFLICT DO UPDATE … WHERE … RETURNING`の1文で、取れたときだけ`Burst`に入れる。
- [ ] **Step 3: コミット**（`feat: 公開の急増を見つける`）。

### Task 9: bridgeから通知Lambdaを呼ぶ

**Files:**
- Create: `api/cmd/judge-bridge/publications.go`
- Modify: `api/cmd/judge-bridge/bridge.go:19-28`、`:99-101`、`api/cmd/judge-bridge/main.go:31-39`
- Test: `api/cmd/judge-bridge/publications_test.go`
- Modify: `judge/notify.py:61-74`、`judge/tests/test_telemetry.py`（`NotificationTests`）
- Modify: `infra/judge/bridge.tf:12-32`、`:61-76`、`infra/judge/observability.tf:1-19`、`infra/judge/tests/judge.tftest.hcl`

**Interfaces:**
- Consumes: `moderation.Store.Bursts`、`moderation.Burst.Message`（タスク8）。
- Produces:
  - bridgeの中の型`type alerter interface{ Alert(ctx context.Context, content string) error }`。本物は`aws-sdk-go-v2/service/lambda`の`Invoke`を`InvocationType: Event`で呼び、本文は`{"kind":"message","content":"…"}`。
  - `bridge`の欄`alerts alerter`、`bursts moderation.BurstConfig`、`siteURL string`と、`func (b bridge) watchPublications(ctx context.Context)`。
  - 環境変数（bridge）: `PUBLICATION_ALERT_FUNCTION`、`PUBLICATION_ALERT_ACCOUNT_COUNT`、`PUBLICATION_ALERT_ACCOUNT_MINUTES`、`PUBLICATION_ALERT_SITE_COUNT`、`PUBLICATION_ALERT_SITE_MINUTES`、`PUBLIC_SITE_URL`。
  - Terraformの変数（`infra/judge/observability.tf`の先頭、今の通知の変数の並び）: `publication_alert_account_count`、`publication_alert_account_minutes`、`publication_alert_site_count`、`publication_alert_site_minutes`（数、初期値0、0以上の整数）、`public_site_url`（文字列、初期値`""`）。
  - 通知Lambdaが受けるイベント: `{"kind":"message","content":"…"}`。送る本文は`[<ENVIRONMENT>] <content>`を1900文字で切ったもので、`allowed_mentions`は`{"parse":[]}`。

`watchPublications`は、1分ごとの定期実行のときだけ呼ぶ（`bridge.go:99`の`capacity.run`と同じ条件。提出ごとの起動では呼ばない）。関数名が空か、設定がどちらも0なら何もしない。1回の実行には10秒の期限を設ける。`Bursts`がエラーと一緒に返した`Burst`も送る。`Alert`が失敗した`Burst`は`Unmark`し（期限を過ぎていても動くよう、別の短い期限で）、次の回に送り直す。失敗は`observe("publication_watch_failed", …)`で記録するだけにして（`stage`は`query`、`alert`、`unmark`）、`dispatch`の結果を変えない。`event`を`failure`にしない（`PlatformErrors`の警報に数えさせないため。`infra/judge/observability.tf:72-73`）。

- [ ] **Step 1: bridgeの試験を書く**（`publications_test.go`、`migratedDB`と、`Alert`の呼び出しを覚える作り物の`alerter`）
  - 条件を超えた状態で、定期実行のイベントを`handle`に渡すと、`Alert`が1回呼ばれ、内容が`Burst.Message`と同じ。
  - 提出ごとの起動（`{}`）では呼ばれない。
  - 関数名が空、または設定が0なら呼ばれず、DBにも書かない。
  - `Alert`が失敗しても`handle`はエラーを返さず、ログに`publication_watch_failed`が出て、`failure`の行は出ない（`captureLogs`、`logEvents`）。
  - `Alert`が失敗した急増は、次の回に同じ本文で送られ、その次の回には送られない。`Unmark`も失敗すると`stage`が`unmark`の行がもう1つ出る。
  - 記録の途中で失敗しても、それまでに記録した急増は送られる。
  - 返らない`Alert`は期限で打ち切られ、失敗が記録され、次の回に送られる。
- [ ] **Step 2: 失敗を確かめ、実装し、通ることを確かめる。** `main.go`は数を`strconv.Atoi`で読み、読めない値は0として扱う。
- [ ] **Step 3: 通知Lambdaの試験を書く**（`NotificationTests`に足す）
  - `handler({'kind':'message','content':'公開の急増\n…'}, None)`が`send`を1回呼び、`content`が`[dev] 公開の急増\n…`で、`allowed_mentions`が`{'parse': []}`。
  - 3000文字の`content`は1900文字に切られる。
  - `kind`が違う、`content`がない、文字列でないイベントは、`send`を呼ばずに`RuntimeError`。
  - 今までのSNSのイベントは、今までどおり動く。
- [ ] **Step 4: 失敗を確かめ、`notify.py`を直し、通ることを確かめる。** ウェブフックの取り出しは、2つの経路で共有する。
- [ ] **Step 5: Terraformを直す。** bridgeのロールに`{ Effect = "Allow", Action = ["lambda:InvokeFunction"], Resource = aws_lambda_function.notify.arn }`を足す。環境変数は`PUBLICATION_ALERT_FUNCTION = aws_lambda_function.notify.function_name`と、変数から5つ。`judge.tftest.hcl`の`pool_hosts`（bridgeのポリシーと環境変数を確かめている実行）に、このポリシーと6つの環境変数の確認を足す。負の数と小数を断る`expect_failures`の実行を1つ足す。
- [ ] **Step 6: `terraform`の検証（`infra/judge`）、`go test ./cmd/judge-bridge/`、`python3 -m unittest discover -s judge/tests -v`を通し、コミット**（`feat: 公開の急増をDiscordに知らせる`）。

### Task 10: Web — 停止したアカウントの表示

**Files:**
- Modify: `web/shared/utils/error-codes.ts:3-64`（`forwardedCodes`に`account_suspended`）
- Modify: `web/server/utils/private-api.ts:32-48`、`web/server/api/auth/[action].ts:20-27`、`web/server/routes/auth/google/callback.get.ts:42-43`
- Modify: `web/app/composables/useAccount.ts:12-17`、`web/app/pages/login.vue:41-51`
- Modify: `web/tests/fixtures/public-api.mjs:194-207`
- Test: `web/tests/suspension.spec.ts`

**Interfaces:**
- Consumes: APIの`401 account_suspended`（タスク1）。
- Produces: `GET /api/auth/me`の応答に`suspended: true`（停止のときだけ）。ログインページのクエリ`suspended=1`。

流れ:
- `privateAPI`: 上流が`401`で`account_suspended`なら、更新トークンでのやり直しをせず、`clearPrivateSession(event)`を呼び、`401`と`data: { code: 'account_suspended' }`で投げる。
- `GET /api/auth/me`: その場合`{ user: null, suspended: true }`を返す。
- `refreshAccount`: `suspended`なら`/login?suspended=1`へ移る。
- `login.vue`: クエリに`suspended=1`があるとき、またはパスワードでのログインが`account_suspended`で失敗したとき、Global Constraintsの文言を`role="alert"`で出す（今の`socialError`の表示の隣、`login.vue:51`）。
- Googleの戻り先: 失敗の理由が`account_suspended`なら`/login?suspended=1`へ、それ以外は今までどおり`/login?socialError=failed`へ。

- [ ] **Step 1: 作り物のAPIを足す。** `public-api.mjs`で、ユーザー名`suspended@example.com`のログインは`access_token: 'suspended-access'`を返し、`Bearer suspended-access`の`/auth/me`と`/my/*`は`401 {"error":"account_suspended"}`を返す。更新トークン`suspended-refresh`での更新は`suspended-access`を返す。
- [ ] **Step 2: 試験を書く**（`suspension.spec.ts`）
  - パスワードで`suspended@example.com`としてログインすると、`/login`のまま、alertに「このアカウントは停止されています。」があり、「問い合わせ窓口」のリンク先が`/privacy#article-12`。`openoj_access`と`openoj_refresh`のクッキーがない。
  - 間違ったパスワードでは、今までどおり「ログインできませんでした。入力内容と接続を確認して、もう一度お試しください。」
  - クッキー`openoj_access=suspended-access; openoj_refresh=suspended-refresh`を持って`/problems`を開くと、`/login?suspended=1`へ移り、同じalertが出て、クッキーが消える。作り物のAPIの`/auth/refresh`が呼ばれていない（`/fixture/hits`）。
  - BFFへ直接`GET /api/my/problems`を同じクッキーで送ると、`401`で`data.code`が`account_suspended`。
- [ ] **Step 3: 失敗を確かめ、実装し、`bun run typecheck`と試験を通す。** `tests/session.spec.ts`と`tests/account/account-settings.spec.ts`も通す。
- [ ] **Step 4: `bun run package:lambda && bun run test:lambda`を通し、コミット**（`feat: 停止したアカウントにその旨を表示する`）。

### Task 11: Web — ユーザーIDの変更回数の文言

**Files:**
- Modify: `web/shared/utils/error-codes.ts:67-72`（`retryAfterCodes`に`handle_change_limit`）、`web/app/utils/profile.ts:3-15`
- Modify: `web/tests/fixtures/public-api.mjs:207`
- Test: `web/tests/settings.spec.ts`、`web/tests/handle-change-limit.spec.ts`

**Interfaces:**
- Consumes: APIの`429 handle_change_limit`と`Retry-After`（タスク5）。
- Produces: `profileError`が、`handle_change_limit`にGlobal Constraintsの文言を返す。時間の整形は`web/app/utils/profile.ts`の中の関数`handleChangeWait(seconds: number): string`。

- [ ] **Step 1: 試験を書く。**
  - `handle-change-limit.spec.ts`（`creation-quota.spec.ts`と同じ2段）: 作り物のAPIが、ユーザーID`limited`への`PUT /my/profile`に`429`、`Retry-After: 9000`を返す。BFFへの要求が`429`、`retry-after: 9000`、`data: { code: 'handle_change_limit', retryAfter: 9000 }`になる。その応答を`page.route`で再生し、設定画面で保存すると、alertが「ユーザーIDは1日に3回まで変更できます。あと2時間30分で変更できます。」。
  - `settings.spec.ts`に、`retryAfter`が`59`（あと1分で）、`3600`（あと1時間で）、`3601`（あと1時間1分で）、なし（時間をおいて）の4件。
- [ ] **Step 2: 失敗を確かめ、実装し、`bun run typecheck`と試験を通す。**
- [ ] **Step 3: コミット**（`feat: ユーザーIDの変更回数の上限を設定画面で知らせる`）。

### Task 12: 文書

**Files:**
- Create: `docs/adr/0049-suspend-accounts-from-discord.md`、`docs/moderation.md`
- Modify: `docs/adr/README.md`（索引）、`api/README.md`（プロフィールの節 :418-429付近と、エラーコードの説明）、`docs/judge/observability.md`（通知の種類）、`infra/README.md`（変数）
- Modify: 設計書の「状態」

- [ ] **Step 1: ADR 0049を書く。** ほかのADRと同じ見出し（状態、決定日、範囲、背景、決定、代替案、影響）。決定に入れるもの: 退会と同じ形を使う理由、問題と記事は非公開・コンテストは隠す、取り消しで戻るものと戻らないもの、Cognitoを変えない理由、Discordの受け口の守り、通知をbridgeから通知Lambdaへ直接送る理由、ユーザーIDの変更回数。代替案: 公開の判定に「持ち主が停止中」を足す案、Cognitoで無効にする案、常駐するボット、SNSを通す案。一部変更するADR（0016の「削除済みのトークンを拒否する」に停止を足す）を冒頭に書く。
- [ ] **Step 2: `docs/moderation.md`を書く。** 読み手は運営者。短く、箇条書きと表で書く。
  - 使い方: `/ban`、`/unban`、`bun scripts/moderation.mjs`。停止で起きること、取り消しで戻るもの。
  - 初回設定: Discordのアプリを作る、公開鍵とIDをGitHubの変数に入れる、APIを配布する、受け口のURL（`https://api.share-oj.net/discord/interactions`）を登録する、サーバーに入れる（`applications.commands`）、`scripts/discord-commands.mjs`でコマンドを登録する。
  - 通知: 条件の設定の変数名、止めている間は検出も止まること、届かないときに見る場所（`docs/judge/observability.md`の節へのリンク）。
  - 値（ID、鍵、しきい値）は書かない。
- [ ] **Step 3: `api/README.md`などを直す。** `account_suspended`、`handle_change_limit`、運営者用のAPI、停止中のユーザーIDは取れないこと。
- [ ] **Step 4: 設計書の「状態」を「実装した（決定はADR 0049）」にする。**
- [ ] **Step 5: コミット**（`docs: アカウントの停止の決定と手順を書く`）。

### Task 13: 配布と本番の確認

利用者の操作と承認が要る。各ステップの前に、実行してよいかを利用者に確かめる。

配布の順序:

1. マイグレーション`053_account_suspensions.sql`を、それに合わせた試験の変更だけを添えて、コードより先に配布する。新しいAPIは認証のたびに停止の記録を読むので、表が先に要る。
2. 停止の変更を含むコードから`make -C api package-judge`で作ったbridgeと通知Lambdaを、`infra/judge`で配布する。どちらもマイグレーションのほかは何も前提にしない。公開の急増のしきい値は0のままでよい。
3. 残りをmainへ取り込む。pushすると、`infra/api`、API、Webの順に配布される。
4. Discordのアプリに受け口のURLを登録し、コマンドを登録する。アプリの公開鍵とIDは、3より前にGitHubの変数へ入れておく。3の配布で受け口が置かれる。

bridgeは終了したコンテストの問題を公開するので、最初の停止より前に、隠したコンテストを知っている必要がある。停止ができるようになるのは3からなので、2を3より先に済ませる。
コマンドが使えない間も、3のあとは運営者用のAPIから停止できる。

- [ ] **Step 1: ふだんの公開の頻度を調べる。** 公開のAPI（`GET /problems`、`/posts`、`/contests`の公開日時）から、過去の「1アカウントの10分あたり」「全体の1時間あたり」の最大を出し、利用者に見せる。しきい値は利用者が決め、`infra/judge`のtfvarsに入れる。しきい値が決まるまでは0のままで配布してよい。
- [ ] **Step 2: 利用者がDiscordのアプリを作り、GitHubの変数`DISCORD_PUBLIC_KEY`、`DISCORD_GUILD_ID`、`DISCORD_USER_ID`を入れる**（`docs/moderation.md`）。Step 5のpushより前に入れておく。
- [ ] **Step 3: マイグレーションだけを先に配布する（順序の1）。** mainから切ったブランチに、このブランチから次を持ってきてコミットする: `api/internal/database/053_account_suspensions.sql`、`api/internal/database/database.go`、mainの試験が新しいマイグレーションで通るための試験の変更（少なくとも`api/internal/httpapi/profile_test.go`の移行をやり直す節で、`publication_alerts`と`account_suspensions`を落とす2つ。マイグレーションの試験`api/internal/database/account_suspensions_test.go`も持ってきてよい）。手元で`scripts/parallel-test.sh ./internal/httpapi 4`（`go test ./...`を含む）が通ることを確かめてから、mainへ取り込んでpushする。Deploy devのマイグレーションの段が成功し、サイトがふだんどおり動くことを確かめる。
- [ ] **Step 4: `infra/judge`を配布する（順序の2）。** このブランチで`make -C api package-judge`を実行し、`terraform plan`を取り、変わるのがbridgeのコード・環境変数・ポリシーと通知Lambdaのコードだけであることを確かめてから`apply`する。`request_lane`は稼働中のレーンに合わせる。ワーカーは変えないので、`judge/rollout.py`は使わない。
- [ ] **Step 5: 残りをmainへ取り込んでpushする（順序の3）。** Deploy devが、`infra/api`、API、Webの順に配布する。CIが通ったことを確かめる。
- [ ] **Step 6: 受け口のURLをDiscordに登録し、`scripts/discord-commands.mjs`でコマンドを登録する（順序の4）。** Discordの保存が通れば、署名の確認が動いている。
- [ ] **Step 7: 本番で確かめる。**
  - 試験用のアカウントで問題を1問公開する。`/ban target:<そのユーザーID>`で確認の表示を見て、「停止する」を押す。
  - 未ログインのブラウザで、ユーザーページが404、問題一覧と問題のURLに出ない、提出が見えないことを確かめる。試験用のアカウントでログインすると、停止の文言が出る。
  - `/unban number:<番号>`のあと、ログインでき、ユーザーIDとアイコンが戻り、問題は非公開のままであることを確かめる。
  - 数分後に終了するコンテストを持つ試験用のアカウントを停止し、終了時刻を過ぎても問題が公開されないことを確かめる。取り消し、次の定期処理で問題が公開されることを確かめる。
  - `bun scripts/moderation.mjs list`が動く。
  - しきい値を一時的に下げるか、試験用のアカウントで続けて公開して、通知がDiscordに届くことを確かめる。確かめたら戻す。
  - 試験用のアカウントのユーザーIDを4回変え、4回目に文言が出ることを確かめる。
- [ ] **Step 8: 結果を利用者に報告する。** 確かめられなかった項目は、そのとおり書く。
