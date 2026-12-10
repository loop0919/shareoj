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
	order    []string          // problem names in the order the contest lists them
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
	pool := w.store.Pool()
	h := newHandler(AuthConfig{}, handlerDependencies{Store: w.store, Contests: &contests.Store{Pool: pool}, Images: &images.Store{Pool: pool}, Notifications: &notifications.Store{Pool: pool}, Profiles: profiles.New(pool), Submissions: &submissions.Store{Pool: pool}, JudgeImage: "sha256:" + strings.Repeat("a", 64), JudgeRuntime: "cpp17-isolate", JudgeEnabledRuntimes: "cpp17", Operators: map[string]bool{"ops": true}, Verifier: newCognitoVerifier(w.signing.server.URL, "client")})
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
	w.problems = map[string]string{}
	w.contest = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	return nil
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

	step(`^"([^"]+)" が凍結 (\d+) 分、長さ (\d+) 分のコンテストを次の配点で作っている:$`, func(owner string, freeze, length int, table *godog.Table) error {
		rows, err := records(table, "問題", "点")
		if err != nil {
			return err
		}
		penalty := 5
		start := time.Now().Add(time.Hour)
		w.input = contests.Input{Title: "Frozen", StartsAt: start, EndsAt: start.Add(time.Duration(length) * time.Minute), PenaltyMinutes: &penalty, FreezeMinutes: contests.Minutes{Value: &freeze}}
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
