package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/jackc/pgx/v5"

	"judge/api/internal/contests"
	"judge/api/internal/database"
	"judge/api/internal/images"
	"judge/api/internal/notifications"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/submissions"
	"judge/api/internal/testdb"
)

// TestFeatures runs the specifications in api/features. Each scenario gets its own schema. A step without a
// definition fails the run, and so does a definition that no step uses, so that the sentences and the code stay
// one vocabulary.
func TestFeatures(t *testing.T) {
	dsn := testdb.URL(t)
	signing := newSigningFixture(t)
	used := map[string]bool{}
	var patterns []*regexp.Regexp
	suite := godog.TestSuite{
		Name: "features",
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			w := &world{t: t, dsn: dsn, signing: signing}
			sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) { return ctx, w.open(ctx) })
			sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
				return ctx, w.close(ctx)
			})
			sc.StepContext().Before(func(ctx context.Context, st *godog.Step) (context.Context, error) {
				used[st.Text] = true
				return ctx, nil
			})
			patterns = w.steps(sc)
		},
		Options: &godog.Options{Format: "pretty", Paths: []string{"../../features"}, Strict: true, TestingT: t, NoColors: true},
	}
	if suite.Run() != 0 {
		t.Fatal("the features failed")
	}
	for _, pattern := range patterns {
		if !slices.ContainsFunc(sortedKeys(used), pattern.MatchString) {
			t.Errorf("no step uses the definition %q: remove it or write a scenario that needs it", pattern)
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// world is one scenario's state: its schema, the handler over it, and the names the sentences use.
type world struct {
	t        *testing.T
	dsn      string
	signing  signingFixture
	conn     *pgx.Conn
	schema   string
	store    *problems.Store
	serve    func(method, path, owner string, body any) (int, string)
	problems map[string]string // name in the sentences → problem id
	runs     map[string]string // name in the sentences → submission id
	drafts   map[string]*contests.DraftResult
	order    []string // problem names in the order the contest lists them
	contest  string
	version  int64
	input    contests.Input
	end      time.Time
	status   int
	body     string
	counter  int
}

func (w *world) open(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, w.dsn)
	if err != nil {
		return err
	}
	w.conn = conn
	w.schema = fmt.Sprintf("test_features_%d", time.Now().UnixNano())
	if _, err = conn.Exec(ctx, `CREATE SCHEMA `+w.schema); err != nil {
		return err
	}
	u, err := url.Parse(w.dsn)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("search_path", w.schema)
	u.RawQuery = q.Encode()
	if w.store, err = problems.Open(ctx, u.String()); err != nil {
		return err
	}
	if err = w.store.Migrate(ctx); err != nil {
		return err
	}
	w.useRuntimes("cpp17")
	w.problems = map[string]string{}
	w.runs = map[string]string{}
	w.drafts = map[string]*contests.DraftResult{}
	w.contest = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	return nil
}

func (w *world) useRuntimes(enabled string) {
	pool := w.store.Pool()
	h := newHandler(AuthConfig{}, handlerDependencies{Store: w.store, Contests: &contests.Store{Pool: pool}, Images: &images.Store{Pool: pool}, Notifications: &notifications.Store{Pool: pool}, Profiles: profiles.New(pool), Submissions: &submissions.Store{Pool: pool}, JudgeImage: "sha256:" + strings.Repeat("a", 64), JudgeRuntime: "cpp17-isolate", JudgeEnabledRuntimes: enabled, Operators: map[string]bool{"ops": true}, Verifier: newCognitoVerifier(w.signing.server.URL, "client")})
	w.serve = func(method, path, owner string, body any) (int, string) {
		raw := ""
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				panic(err)
			}
			raw = string(data)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if owner != "" {
			r.Header.Set("Authorization", "Bearer "+w.signing.token(w.t, owner, nil))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
}

func (w *world) close(ctx context.Context) error {
	var errs []error
	if w.store != nil {
		w.store.Close()
	}
	if w.conn != nil {
		_, err := w.conn.Exec(ctx, `DROP SCHEMA `+w.schema+` CASCADE`)
		errs = append(errs, err, w.conn.Close(ctx))
	}
	return errors.Join(errs...)
}

// request sends a request that the scenario expects to succeed with want.
func (w *world) request(method, path, owner string, body any, want int, out any) error {
	status, text := w.serve(method, path, owner, body)
	if status != want {
		return fmt.Errorf("%s %s as %q: got %d want %d: %s", method, path, owner, status, want, text)
	}
	if out != nil {
		return json.Unmarshal([]byte(text), out)
	}
	return nil
}

func (w *world) exec(ctx context.Context, query string, args ...any) error {
	_, err := w.store.Pool().Exec(ctx, query, args...)
	return err
}

var quoted = regexp.MustCompile(`"([^"]+)"`)

// names reads a list such as "bob", "carol".
func names(list string) []string {
	var out []string
	for _, m := range quoted.FindAllStringSubmatch(list, -1) {
		out = append(out, m[1])
	}
	return out
}

func (w *world) steps(sc *godog.ScenarioContext) []*regexp.Regexp {
	var patterns []*regexp.Regexp
	step := func(expr string, fn any) {
		pattern := regexp.MustCompile(expr)
		patterns = append(patterns, pattern)
		sc.Step(pattern, fn)
	}

	step(`^"([^"]+)" が実績を非公開にする$`, func(owner string) error {
		return w.request("PUT", "/my/visibility", owner, map[string]bool{"public": false, "activity": true, "named": true}, 200, nil)
	})
	step(`^"([^"]+)" の実績は本人だけが読める$`, func(owner string) error {
		if err := w.request("GET", "/users/"+owner+"/statistics", "", nil, 404, nil); err != nil {
			return err
		}
		var s profiles.Statistics
		if err := w.request("GET", "/my/statistics", owner, nil, 200, &s); err != nil {
			return err
		}
		if !s.HistoryVisible || s.Values["published"] != 1 {
			return fmt.Errorf("missing private activity: %+v", s)
		}
		return nil
	})
	step(`^作問数ランキングの先頭は匿名で1問である$`, func() error {
		var result profiles.Ranking
		if err := w.request("GET", "/rankings?metric=published", "", nil, 200, &result); err != nil {
			return err
		}
		if len(result.Items) != 1 || result.Items[0] != (profiles.RankEntry{Rank: 1, Value: 1}) {
			return fmt.Errorf("unexpected rankings: %+v", result)
		}
		return nil
	})
	step(`^提出に使える言語が "([^"]+)" だけである$`, w.useRuntimes)
	step(`^ジャッジが "([^"]+)" を実行できる$`, w.useRuntimes)

	step(`^"([^"]+)" が問題 "([^"]+)" に "([^"]+)" で提出すると "([^"]+)" で受け付ける$`, func(owner, name, runtime, want string) error {
		var run submissions.Submission
		input := submissions.CreateInput{ProblemID: w.problems[name], Runtime: runtime, Source: "fn main() {}"}
		if err := w.request("POST", "/my/submissions", owner, input, 202, &run); err != nil {
			return err
		}
		if run.Runtime != want+"-isolate" {
			return fmt.Errorf("accepted %s as %s, want %s-isolate", runtime, run.Runtime, want)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" に "([^"]+)" の判定コードを保存する$`, func(owner, name, runtime string) error {
		path := "/my/problems/" + w.problems[name]
		var p problems.Problem
		if err := w.request("GET", path, owner, nil, 200, &p); err != nil {
			return err
		}
		p.Draft.Checker = &problems.Generator{Runtime: runtime, Source: "int main(){}"}
		return w.request("PUT", path, owner, map[string]any{"version": p.Version, "draft": p.Draft}, 200, nil)
	})

	step(`^"([^"]+)" が問題 "([^"]+)" を開くと判定コードの言語は "([^"]+)" である$`, func(owner, name, runtime string) error {
		var p problems.Problem
		if err := w.request("GET", "/my/problems/"+w.problems[name], owner, nil, 200, &p); err != nil {
			return err
		}
		if p.Draft.Checker == nil || p.Draft.Checker.Runtime != runtime || p.Draft.Checker.Source != "int main(){}" {
			return fmt.Errorf("expected unchanged checker source on %s", runtime)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" の言語移行の失敗を知らせる$`, func(ctx context.Context, actor, name string) error {
		_, err := database.NotifyRuntimeReplacement(ctx, w.store.Pool(), actor, []string{w.problems[name]})
		return err
	})

	step(`^"([^"]+)" に問題 "([^"]+)" の言語移行の失敗の通知が届く$`, func(owner, name string) error {
		var result struct{ Notifications []notifications.Notification }
		if err := w.request("GET", "/my/notifications", owner, nil, 200, &result); err != nil {
			return err
		}
		for _, n := range result.Notifications {
			if n.Kind == "runtime_replacement" && n.ProblemID == w.problems[name] {
				return nil
			}
		}
		return fmt.Errorf("missing runtime notification for %s", name)
	})

	step(`^利用者 ((?:"[^"]+"(?:, )?)+) がいる$`, func(ctx context.Context, list string) error {
		for _, name := range names(list) {
			if err := w.exec(ctx, `INSERT INTO user_profiles(owner_id,handle) VALUES ($1,$1)`, name); err != nil {
				return err
			}
		}
		return nil
	})

	step(`^"([^"]+)" が問題 ((?:"[^"]+"(?:, )?)+) を作っている$`, func(ctx context.Context, owner, list string) error {
		difficulty := 3
		for _, name := range names(list) {
			w.counter++
			id := fmt.Sprintf("%08d-1111-4111-8111-111111111111", w.counter)
			draft := problems.Draft{Difficulty: &difficulty, Title: name, Markdown: "statement", Editorial: "editorial", TimeLimitMS: "1000", MemoryLimitMB: "256", TestCases: []problems.TestCase{{Input: "1", Output: "2", IsSample: true}, {Input: "3", Output: "4"}}}
			if _, err := w.store.Save(ctx, owner, id, 0, draft); err != nil {
				return err
			}
			w.problems[name] = id
		}
		return nil
	})

	editAndPublish := func(owner, name string, edit func(*problems.Draft)) error {
		path := "/my/problems/" + w.problems[name]
		var p problems.Problem
		if err := w.request("GET", path, owner, nil, 200, &p); err != nil {
			return err
		}
		edit(&p.Draft)
		if err := w.request("PUT", path, owner, map[string]any{"version": p.Version, "draft": p.Draft}, 200, &p); err != nil {
			return err
		}
		return w.request("PUT", path+"/publication", owner, map[string]any{"version": p.Version, "publish": true}, 200, nil)
	}

	step(`^"([^"]+)" が問題 "([^"]+)" の難易度に (\d+) を投票する$`, func(owner, name string, level int) error {
		return w.request("PUT", "/my/difficulty-votes/"+w.problems[name], owner, map[string]int{"difficulty": level}, 200, nil)
	})
	step(`^"([^"]+)" が問題 "([^"]+)" で確認できるのは自分の評価 (\d+) だけである$`, func(owner, name string, level int) error {
		var vote problems.DifficultyVote
		if err := w.request("GET", "/my/difficulty-votes/"+w.problems[name], owner, nil, 200, &vote); err != nil {
			return err
		}
		if vote.Difficulty == nil || *vote.Difficulty != level || vote.Average != nil || vote.Count != 0 || !slices.Equal(vote.Distribution, make([]int64, 10)) {
			return fmt.Errorf("%s の評価: %+v", owner, vote)
		}
		return nil
	})
	step(`^コンテストの問題 "([^"]+)" の難易度は (\d+) 票で平均 (\d+) である$`, func(name string, count int64, average int) error {
		var p contests.ContestProblem
		if err := w.request("GET", "/contests/"+w.contest+"/problems/"+w.problems[name], "", nil, 200, &p); err != nil {
			return err
		}
		if p.DifficultyVoteCount != count || p.DifficultyAverage == nil || *p.DifficultyAverage != float64(average) {
			return fmt.Errorf("難易度の票数 %d、平均 %v", p.DifficultyVoteCount, p.DifficultyAverage)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" をお気に入り(に追加する|から外す)$`, func(owner, name, action string) error {
		return w.request("PUT", "/my/favorites/"+w.problems[name], owner, map[string]bool{"favorited": action == "に追加する"}, 200, nil)
	})
	step(`^"([^"]+)" のお気に入り(?:には問題 "([^"]+)" だけがある|は空である)$`, func(owner, name string) error {
		var page offsetResponse[problems.FavoriteProblem]
		if err := w.request("GET", "/my/favorites", owner, nil, 200, &page); err != nil {
			return err
		}
		if name == "" && len(page.Items) == 0 || name != "" && len(page.Items) == 1 && page.Items[0].ID == w.problems[name] {
			return nil
		}
		return fmt.Errorf("%s のお気に入り: %+v", owner, page)
	})

	step(`^"([^"]+)" が公開前の問題 "([^"]+)" に提出 "([^"]+)" を出している$`, func(ctx context.Context, owner, problem, name string) error {
		run := newSubmissionID()
		w.runs[name] = run
		return w.exec(ctx, `INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,finished_at)
 VALUES($1,$2,$3,1,$4,'cpp17','code','{"privateDraft":true}','DONE',$5::jsonb,now())`, run, owner, w.problems[problem], problem, acceptedResult)
	})
	step(`^"([^"]+)" が問題 "([^"]+)" の解説に提出 "([^"]+)" を載せて公開する$`, func(owner, name, run string) error {
		return editAndPublish(owner, name, func(d *problems.Draft) { d.Editorial = "::submission " + w.runs[run] })
	})
	step(`^"([^"]+)" が問題 "([^"]+)" の解説から提出を外して保存する$`, func(owner, name string) error {
		path := "/my/problems/" + w.problems[name]
		var p problems.Problem
		if err := w.request("GET", path, owner, nil, 200, &p); err != nil {
			return err
		}
		p.Draft.Editorial = "解説"
		return w.request("PUT", path, owner, map[string]any{"version": p.Version, "draft": p.Draft}, 200, nil)
	})
	step(`^問題 "([^"]+)" の解説で提出 "([^"]+)" のコードを一般の読者が(読める|読めない)$`, func(problem, run, want string) error {
		path := "/submissions/" + w.runs[run] + "/embed?editorial=" + w.problems[problem]
		if want == "読めない" {
			return w.request("GET", path, "", nil, 404, nil)
		}
		var item submissions.Embed
		if err := w.request("GET", path, "", nil, 200, &item); err != nil {
			return err
		}
		if item.Source != "code" || item.Verdict != "AC" {
			return fmt.Errorf("unexpected submission: %+v", item)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" を集計コード方式で公開する$`, func(owner, name string) error {
		return editAndPublish(owner, name, func(d *problems.Draft) {
			*d = scoredDraft()
			d.Title = name
			d.Scoring.Mode = problems.ScoringAggregate
			d.Scoring.Aggregator = &problems.Generator{Runtime: "cpp17", Source: "int main(){}"}
		})
	})
	step(`^"([^"]+)" の問題 "([^"]+)" への提出が(AC|WA)で(\d+)点を取る$`, func(ctx context.Context, owner, name, verdict string, points int64) error {
		return w.exec(ctx, `INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,finished_at)
 VALUES(gen_random_uuid(),$1,$2,1,$3,'cpp17','code','{"privateDraft":false}','DONE',$4,now())`,
			owner, w.problems[name], name, scoredResult(verdict, 0, points*100))
	})
	step(`^問題 "([^"]+)" の提出を得点が高い順に見ると提出者は ((?:"[^"]+"(?:, )?)+) の順である$`, func(name, list string) error {
		var page submissions.ContestSubmissionList
		if err := w.request("GET", "/problems/"+w.problems[name]+"/submissions?sort=score", "", nil, 200, &page); err != nil {
			return err
		}
		var got []string
		for _, item := range page.Items {
			got = append(got, item.Author)
		}
		if want := names(list); !slices.Equal(got, want) {
			return fmt.Errorf("authors=%q, want %q", got, want)
		}
		return nil
	})
	step(`^問題 "([^"]+)" の正解者数は(\d+)人である$`, func(name string, want int) error {
		var p problems.PublicProblem
		if err := w.request("GET", "/problems/"+w.problems[name], "", nil, 200, &p); err != nil {
			return err
		}
		if p.SolverCount != int64(want) {
			return fmt.Errorf("solvers=%d, want %d", p.SolverCount, want)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" にタグ ((?:"[^"]+"(?:, )?)+) を付けて公開する$`, func(owner, name, list string) error {
		return editAndPublish(owner, name, func(d *problems.Draft) { d.Tags = names(list) })
	})

	step(`^公開された問題 "([^"]+)" のタグは ((?:"[^"]+"(?:, )?)+) である$`, func(name, list string) error {
		var p problems.PublicProblem
		if err := w.request("GET", "/problems/"+w.problems[name], "", nil, 200, &p); err != nil {
			return err
		}
		if want := names(list); !slices.Equal(p.Tags, want) {
			return fmt.Errorf("tags=%q, want %q", p.Tags, want)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" を双方向コミュニケーションで公開する$`, func(owner, name string) error {
		return editAndPublish(owner, name, func(d *problems.Draft) {
			d.Interactor = &problems.Generator{Runtime: "python314", Protocol: "communication", Source: "# private mediator"}
		})
	})
	step(`^問題 "([^"]+)" の公開情報に双方向コミュニケーションと各256 MiBの制限があり判定コードは含まれない$`, func(name string) error {
		status, body := w.serve("GET", "/problems/"+w.problems[name], "", nil)
		var p problems.PublicProblem
		if status != 200 || json.Unmarshal([]byte(body), &p) != nil || !p.Communication || !p.Interactive || p.MemoryLimitMB != "256" || strings.Contains(body, "private mediator") {
			return fmt.Errorf("communication problem: %d %s", status, body)
		}
		return nil
	})

	step(`^"([^"]+)" が問題 "([^"]+)" を(通常判定|誤差ジャッジ)で英字の大小を(区別する|区別しない)設定にして公開する$`, func(owner, name, mode, setting string) error {
		return editAndPublish(owner, name, func(d *problems.Draft) {
			d.IgnoreCase = setting == "区別しない"
			if mode == "誤差ジャッジ" {
				d.ErrorJudge = &problems.ErrorJudge{Mode: "either", Epsilon: "1e-6"}
			}
		})
	})

	step(`^問題 "([^"]+)" の公開情報では英字の大小を(区別する|区別しない)$`, func(name, setting string) error {
		var p problems.PublicProblem
		if err := w.request("GET", "/problems/"+w.problems[name], "", nil, 200, &p); err != nil {
			return err
		}
		if p.IgnoreCase != (setting == "区別しない") {
			return fmt.Errorf("ignoreCase=%t, want %s", p.IgnoreCase, setting)
		}
		return nil
	})

	step(`^"([^"]+)" が(凍結なし|凍結 \d+ 分)、長さ (\d+) 分のコンテストを次の配点で作っている:$`, func(owner, frozen string, length int, table *godog.Table) error {
		rows, err := records(table, "問題", "点")
		if err != nil {
			return err
		}
		var freeze *int
		if frozen != "凍結なし" {
			minutes, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(frozen, "凍結 "), " 分"))
			if err != nil {
				return err
			}
			freeze = &minutes
		}
		penalty := 5
		start := time.Now().Add(time.Hour)
		w.input = contests.Input{Title: "Frozen", StartsAt: start, EndsAt: start.Add(time.Duration(length) * time.Minute), PenaltyMinutes: &penalty, FreezeMinutes: contests.Minutes{Value: freeze}}
		w.order = nil
		for _, row := range rows {
			id, ok := w.problems[row["問題"]]
			if !ok {
				return fmt.Errorf("no problem %q", row["問題"])
			}
			points, err := strconv.Atoi(row["点"])
			if err != nil {
				return err
			}
			w.input.Problems = append(w.input.Problems, contests.Problem{ID: id, Points: points})
			w.order = append(w.order, row["問題"])
		}
		var saved contests.Contest
		if err := w.request("PUT", "/my/contests/"+w.contest, owner, w.input, 200, &saved); err != nil {
			return err
		}
		w.version = saved.Version
		return nil
	})

	step(`^"([^"]+)" がコンテストの凍結を (\d+) 分にする$`, func(owner string, freeze int) {
		in := w.input
		in.FreezeMinutes = contests.Minutes{Value: &freeze}
		in.Version = w.version
		w.status, w.body = w.serve("PUT", "/my/contests/"+w.contest, owner, in)
	})

	step(`^応答は (\d+) になる$`, func(want int) error {
		if w.status != want {
			return fmt.Errorf("got %d want %d: %s", w.status, want, w.body)
		}
		return nil
	})

	step(`^応答は (\d+) で、理由は "([^"]+)" になる$`, func(want int, code string) error {
		var body struct {
			Error string `json:"error"`
		}
		if w.status != want || json.Unmarshal([]byte(w.body), &body) != nil || body.Error != code {
			return fmt.Errorf("got %d %s, want %d with code %q", w.status, w.body, want, code)
		}
		return nil
	})

	step(`^((?:"[^"]+"(?:, )?)+) がコンテストに参加している$`, func(list string) error {
		for _, name := range names(list) {
			if err := w.request("POST", "/my/contests/"+w.contest+"/participation", name, nil, 200, nil); err != nil {
				return err
			}
		}
		return nil
	})

	step(`^コンテストは (\d+) 分前に始まり、(\d+) 分(後に終わる|前に終わった)$`, func(ctx context.Context, started, ends int, tense string) error {
		w.end = time.Now().Add(time.Duration(ends) * time.Minute).Truncate(time.Millisecond)
		if tense == "前に終わった" {
			w.end = time.Now().Add(-time.Duration(ends) * time.Minute).Truncate(time.Millisecond)
		}
		start := time.Now().Add(-time.Duration(started) * time.Minute)
		// Real contests are created before they start, and the conditions on runs must not read the contest's
		// created_at in place of the run's.
		return errors.Join(
			w.exec(ctx, `UPDATE contests SET starts_at=$2,ends_at=$3,created_at=$4 WHERE id=$1`, w.contest, start, w.end, start.Add(-time.Hour)),
			w.exec(ctx, `UPDATE problem_testers SET created_at=$1`, start.Add(-time.Hour)),
		)
	})

	step(`^コンテストの問題 "([^"]+)" の作問者は "([^"]+)" で、コンテストの作成者と問題のテスターは "([^"]+)" である$`, func(problem, writer, setter string) error {
		var p contests.ContestProblem
		if err := w.request("GET", "/contests/"+w.contest+"/problems/"+w.problems[problem], "", nil, 200, &p); err != nil {
			return err
		}
		if p.ProblemAuthor != writer || p.Author != setter || !slices.Equal(p.Authors, []string{setter}) || !slices.Equal(p.Testers, []string{setter}) {
			return fmt.Errorf("problemAuthor=%q author=%q authors=%v testers=%v", p.ProblemAuthor, p.Author, p.Authors, p.Testers)
		}
		return nil
	})

	step(`^次の提出がある:$`, func(ctx context.Context, table *godog.Table) error {
		rows, err := records(table, "提出者", "問題", "終了の何分前", "結果")
		if err != nil {
			return err
		}
		for _, row := range rows {
			problem, ok := w.problems[row["問題"]]
			if !ok {
				return fmt.Errorf("no problem %q", row["問題"])
			}
			before, err := strconv.Atoi(row["終了の何分前"])
			if err != nil {
				return err
			}
			status, result := "DONE", any(fmt.Sprintf(`{"verdict":%q,"passed":1,"total":2}`, row["結果"]))
			if row["結果"] == "判定待ち" {
				status, result = "QUEUED", nil
			}
			w.counter++
			created := w.end.Add(-time.Duration(before) * time.Minute)
			if err := w.exec(ctx, `INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at,finished_at)
 VALUES($1,$2,$3,1,'Secret','cpp17','code','{}'::jsonb,$4,$5::jsonb,$6,$7,$8)`,
				fmt.Sprintf("a0000000-0000-4000-8000-%012d", w.counter), row["提出者"], problem, status, result, w.contest, created, created.Add(time.Minute)); err != nil {
				return err
			}
		}
		return nil
	})

	step(`^"([^"]+)" が最新の順位表を求めると次のとおり:$`, func(viewer string, table *godog.Table) error {
		return w.standings("/my/contests/"+w.contest+"/standings?live=1", viewer, table)
	})

	step(`^ログインしていない人が見る順位表は次のとおり:$`, func(table *godog.Table) error {
		return w.standings("/contests/"+w.contest+"/standings?live=1", "", table)
	})

	step(`^"([^"]+)" が結果を公開する$`, func(owner string) {
		w.status, w.body = w.serve("POST", "/my/contests/"+w.contest+"/reveal", owner, nil)
	})

	step(`^"([^"]+)" が問題 "([^"]+)" のテスターになっている$`, func(tester, problem string) error {
		id, ok := w.problems[problem]
		if !ok {
			return fmt.Errorf("no problem %q", problem)
		}
		var owner string
		if err := w.store.Pool().QueryRow(context.Background(), `SELECT owner_id FROM problem_drafts WHERE id=$1`, id).Scan(&owner); err != nil {
			return err
		}
		var link struct {
			Token string `json:"token"`
		}
		if err := w.request("POST", "/my/problems/"+id+"/tester-invitation", owner, nil, 200, &link); err != nil {
			return err
		}
		return w.request("POST", "/my/tester-invitations/"+link.Token, tester, nil, 200, nil)
	})

	// A run whose cases are named: the names hint at the tests, so ADR 0043 withholds them while a contest runs.
	step(`^"([^"]+)" が問題 "([^"]+)" に出した(提出|サンプル検証) "([^"]+)" がある$`, func(ctx context.Context, owner, problem, kind, name string) error {
		id, ok := w.problems[problem]
		if !ok {
			return fmt.Errorf("no problem %q", problem)
		}
		job := `{}`
		if kind == "サンプル検証" {
			job = `{"easyTest":true}`
		}
		w.counter++
		run := fmt.Sprintf("b0000000-0000-4000-8000-%012d", w.counter)
		const result = `{"verdict":"WA","passed":1,"total":3,"cases":[{"name":"CASE_small","verdict":"AC","cpuTimeMs":5,"memoryBytes":1000},{"name":"CASE_max","verdict":"WA","cpuTimeMs":7,"memoryBytes":3000},{"name":"CASE_rest","verdict":"SKIPPED"}]}`
		created := w.end.Add(-20 * time.Minute)
		if err := w.exec(ctx, `INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at,finished_at)
 VALUES($1,$2,$3,1,'Secret','cpp17','code',$4::jsonb,'DONE',$5::jsonb,$6,$7,$7)`, run, owner, id, job, result, w.contest, created); err != nil {
			return err
		}
		w.runs[name] = run
		return nil
	})

	step(`^(?:"([^"]+)"|ログインしていない人) が(自分の提出|コンテストの提出) "([^"]+)" を見ると、(ケースごとの結果|結果ごとの件数だけ)が見える$`, func(viewer, where, name, want string) error {
		run, ok := w.runs[name]
		if !ok {
			return fmt.Errorf("no submission %q", name)
		}
		path := "/my/submissions/" + run
		switch {
		case where == "コンテストの提出" && viewer == "":
			path = "/contests/" + w.contest + "/submissions/" + run
		case where == "コンテストの提出":
			path = "/my/contests/" + w.contest + "/submissions/" + run
		}
		status, body := w.serve("GET", path, viewer, nil)
		if status != 200 {
			return fmt.Errorf("GET %s as %q: %d %s", path, viewer, status, body)
		}
		named := strings.Contains(body, "CASE_")
		counted := strings.Contains(body, `"caseVerdicts":{"AC":1,"SKIPPED":1,"WA":1}`)
		// The run's own verdict and its slowest case stay either way.
		if named == counted || !strings.Contains(body, `"cpuTimeMs":7`) {
			return fmt.Errorf("GET %s as %q gives neither the cases nor only the counts: %s", path, viewer, body)
		}
		if named != (want == "ケースごとの結果") {
			return fmt.Errorf("GET %s as %q: want %s: %s", path, viewer, want, body)
		}
		return nil
	})

	// A contest draft, given as rows of 項目 and 値. 開始 reads as "N 分後" or "N 分前", 問題 as "A=100, B=200";
	// an empty value or a missing row leaves the field out.
	step(`^"([^"]+)" がコンテストの下書き "([^"]+)" を次の内容で保存する:$`, func(owner, name string, table *godog.Table) error {
		rows, err := records(table, "項目", "値")
		if err != nil {
			return err
		}
		var draft contests.Draft
		for _, row := range rows {
			value := row["値"]
			if value == "" {
				continue
			}
			switch row["項目"] {
			case "タイトル":
				draft.Title = value
			case "開始":
				var minutes int
				var when string
				if _, err := fmt.Sscanf(value, "%d 分%s", &minutes, &when); err != nil || (when != "後" && when != "前") {
					return fmt.Errorf("開始 %q: write N 分後 or N 分前", value)
				}
				start := time.Now().Add(time.Duration(minutes) * time.Minute)
				if when == "前" {
					start = time.Now().Add(-time.Duration(minutes) * time.Minute)
				}
				draft.StartsAt = &start
			case "長さ", "ペナルティ":
				minutes, err := strconv.Atoi(strings.TrimSuffix(value, " 分"))
				if err != nil {
					return err
				}
				if row["項目"] == "長さ" {
					draft.DurationMinutes = &minutes
				} else {
					draft.PenaltyMinutes = &minutes
				}
			case "問題":
				for _, item := range strings.Split(value, ", ") {
					problem, points, ok := strings.Cut(item, "=")
					id, known := w.problems[problem]
					n, err := strconv.Atoi(points)
					if !ok || !known || err != nil {
						return fmt.Errorf("問題 %q: write A=100 with a problem the scenario made", item)
					}
					draft.Problems = append(draft.Problems, contests.DraftProblem{ID: id, Points: &n})
				}
			default:
				return fmt.Errorf("no draft field %q", row["項目"])
			}
		}
		saved, ok := w.drafts[name]
		if !ok {
			w.counter++
			saved = &contests.DraftResult{ID: fmt.Sprintf("dddddddd-dddd-4ddd-8ddd-%012d", w.counter)}
			w.drafts[name] = saved
		}
		w.status, w.body = w.serve("PUT", "/my/contests/"+saved.ID+"/draft", owner, map[string]any{"version": saved.Version, "draft": draft})
		if w.status == 200 {
			return json.Unmarshal([]byte(w.body), saved)
		}
		return nil
	})

	step(`^下書き "([^"]+)" の公開できない理由は (なし|(?:"[^"]+"(?:, )?)+) である$`, func(name, list string) error {
		saved, ok := w.drafts[name]
		if !ok {
			return fmt.Errorf("no draft %q", name)
		}
		want := names(list)
		got := slices.Clone(saved.Issues)
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			return fmt.Errorf("draft %q: issues %v, want %v", name, saved.Issues, want)
		}
		return nil
	})

	step(`^"([^"]+)" が下書き "([^"]+)" を公開する$`, func(owner, name string) error {
		saved, ok := w.drafts[name]
		if !ok {
			return fmt.Errorf("no draft %q", name)
		}
		w.status, w.body = w.serve("PUT", "/my/contests/"+saved.ID+"/publication", owner, map[string]any{"version": saved.Version})
		return nil
	})

	step(`^(?:"([^"]+)"|ログインしていない人) が下書き "([^"]+)" のコンテストを開くと (\d+) になる$`, func(viewer, name string, want int) error {
		saved, ok := w.drafts[name]
		if !ok {
			return fmt.Errorf("no draft %q", name)
		}
		path := "/contests/" + saved.ID
		if viewer != "" {
			path = "/my/contests/" + saved.ID
		}
		return w.request("GET", path, viewer, nil, want, nil)
	})

	step(`^公開したコンテストは、開始の (\d+) 分後に終わる$`, func(minutes int) error {
		var c contests.Contest
		if w.status != 200 || json.Unmarshal([]byte(w.body), &c) != nil {
			return fmt.Errorf("the last request did not publish a contest: %d %s", w.status, w.body)
		}
		if !c.EndsAt.Equal(c.StartsAt.Add(time.Duration(minutes) * time.Minute)) {
			return fmt.Errorf("the contest runs from %v to %v, want %d minutes", c.StartsAt, c.EndsAt, minutes)
		}
		return nil
	})

	return patterns
}

// standings compares the table a viewer gets with the expected one. A cell reads as the points, then 誤答n for wrong
// runs, 判定待ちn for pending ones and 凍結n for frozen ones, and is empty when there is nothing to show.
func (w *world) standings(path, viewer string, table *godog.Table) error {
	var rows []contests.Standing
	if err := w.request("GET", path, viewer, nil, 200, &rows); err != nil {
		return err
	}
	want := tableText(table)
	header := want[0]
	got := [][]string{header}
	for _, row := range rows {
		line := []string{row.Handle, strconv.Itoa(row.Points)}
		for _, column := range header[2:] {
			id, ok := w.problems[column]
			if !ok {
				return fmt.Errorf("no problem %q", column)
			}
			line = append(line, cellText(row.Problems[id]))
		}
		got = append(got, line)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		return fmt.Errorf("standings for %q:\n got %v\nwant %v", viewer, got, want)
	}
	return nil
}

func cellText(s *contests.Score) string {
	if s == nil {
		return ""
	}
	var parts []string
	if s.Points > 0 {
		parts = append(parts, strconv.Itoa(s.Points))
	}
	for _, part := range []struct {
		label string
		n     int
	}{{"誤答", s.Wrong}, {"判定待ち", s.Pending}, {"凍結", s.Frozen}} {
		if part.n > 0 {
			parts = append(parts, part.label+strconv.Itoa(part.n))
		}
	}
	return strings.Join(parts, " ")
}

func tableText(table *godog.Table) [][]string {
	var out [][]string
	for _, row := range table.Rows {
		var line []string
		for _, cell := range row.Cells {
			line = append(line, cell.Value)
		}
		out = append(out, line)
	}
	return out
}

// records reads a table whose header is exactly columns.
func records(table *godog.Table, columns ...string) ([]map[string]string, error) {
	text := tableText(table)
	if len(text) == 0 || !slices.Equal(text[0], columns) {
		return nil, fmt.Errorf("the table's columns must be %v", columns)
	}
	var out []map[string]string
	for _, line := range text[1:] {
		row := map[string]string{}
		for i, column := range columns {
			row[column] = line[i]
		}
		out = append(out, row)
	}
	return out, nil
}
