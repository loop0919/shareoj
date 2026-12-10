package httpapi

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"judge/api/internal/accounts"
	"judge/api/internal/contests"
	"judge/api/internal/moderation"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/submissions"
)

// A suspended account's tokens are refused on every authenticated route until the suspension is lifted, as a deleted
// account's are for good.
// @ADR-0016 @ADR-0049
func TestSuspendedAccountIsRefused(t *testing.T) {
	f := newFeaturedTest(t)
	ctx := context.Background()
	store := &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{}}
	published := f.draft("bob", 3)
	f.request("PUT", "/my/problems/"+published.ID+"/publication", "bob", map[string]any{"version": published.Version, "publish": true}, 200)
	fixed := func(path string) func() string { return func() string { return path } }
	routes := []struct {
		method string
		path   func() string
		body   any
		ok     int
	}{
		{"GET", fixed("/my/profile"), nil, 200},
		{"GET", fixed("/my/problems"), nil, 200},
		{"PUT", func() string { return "/my/problems/" + newSubmissionID() }, map[string]any{"version": 0, "draft": problems.Draft{Title: "停止の試験", Markdown: "本文", TimeLimitMS: "1000", MemoryLimitMB: "256"}}, 200},
		{"POST", fixed("/my/submissions"), map[string]any{"problemId": published.ID, "runtime": "cpp17", "source": "int main(){}"}, 202},
	}
	// check sends every route as owner, who is refused with the code, or served when the code is "".
	check := func(owner, code string) {
		t.Helper()
		for _, r := range routes {
			if code == "" {
				f.request(r.method, r.path(), owner, r.body, r.ok)
				continue
			}
			path := r.path()
			if body := strings.TrimSpace(f.request(r.method, path, owner, r.body, 401)); body != `{"error":"`+code+`"}` {
				t.Fatalf("%s %s (%s): %s, want %s", r.method, path, owner, body, code)
			}
		}
	}
	suspension, err := store.Suspend(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	check("alice", "account_suspended")
	check("bob", "")
	if _, err = store.Lift(ctx, suspension.Number); err != nil {
		t.Fatal(err)
	}
	check("alice", "")
	f.exec(`UPDATE user_profiles SET handle='deleted_0123456789a',deleted_at=now() WHERE owner_id='carol'`)
	check("carol", "account_deleted")
}

// What a suspended account submitted leaves the public lists and details, while the standings keep its row under the
// placeholder handle and the solver count stays as it was.
func TestSuspendedSubmissionsAreHidden(t *testing.T) {
	f := newTeamTest(t, "alice", "bob", "carol", "dave")
	ctx := context.Background()
	store := &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{}}
	const (
		pub = "f3000000-0000-4000-8000-000000000001"
		cp  = "f3000000-0000-4000-8000-000000000002"
		cid = "f3000000-0000-4000-8000-000000000003"
	)
	level := 3
	f.save("bob", pub, problems.Draft{Difficulty: &level, Title: "Public", Markdown: "statement", Editorial: "editorial", TimeLimitMS: "1000", MemoryLimitMB: "256", TestCases: []problems.TestCase{{Input: "1", Output: "2", IsSample: true}}}, 200)
	f.publish("bob", pub, true, 200)
	f.problem(cp)
	f.create(cid, cp, nil)
	f.join(cid, "dave", nil)
	f.join(cid, "carol", nil)
	f.schedule(cid, "ended")
	run := func(owner, problem, contest string, minutes int, runtime string, size int) string {
		t.Helper()
		id := newSubmissionID()
		var contestID any
		if contest != "" {
			contestID = contest
		}
		at := time.Now().Add(-time.Duration(minutes) * time.Minute)
		f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at,finished_at)
 VALUES($1,$2,$3,1,'Suspended',$4,repeat('x',$5),'{"privateDraft":false}'::jsonb,'DONE','{"verdict":"AC","passed":1,"total":1,"timeMs":10}'::jsonb,$6,$7,$7)`, id, owner, problem, runtime, size, contestID, at)
		return id
	}
	// dave is the fastest and the shortest, so that a hidden run would head the sorted lists.
	daveRun, carolRun := run("dave", pub, "", 30, "cpp17", 10), run("carol", pub, "", 20, "cpp17", 20)
	daveContest, carolContest := run("dave", cp, cid, 100, "cpp17", 10), run("carol", cp, cid, 90, "cpp17", 20)
	ids := func(path string) []string {
		t.Helper()
		var list submissions.ContestSubmissionList
		f.decode(f.request("GET", path, "", nil, 200), &list)
		got := []string{}
		for _, item := range list.Items {
			got = append(got, item.ID)
		}
		slices.Sort(got)
		return got
	}
	total := func() int {
		t.Helper()
		var list submissions.CountedSubmissionList
		f.decode(f.request("GET", "/contests/"+cid+"/submissions", "", nil, 200), &list)
		return list.Total
	}
	solvers := func() int64 {
		t.Helper()
		var p problems.PublicProblem
		f.decode(f.request("GET", "/problems/"+pub, "", nil, 200), &p)
		return p.SolverCount
	}
	standings := func() map[string]contests.Standing {
		t.Helper()
		var rows []contests.Standing
		f.decode(f.request("GET", "/contests/"+cid+"/standings", "", nil, 200), &rows)
		if len(rows) != 2 {
			t.Fatalf("standings: %+v", rows)
		}
		byPoints := map[string]contests.Standing{}
		for _, r := range rows {
			byPoints[r.Handle] = r
		}
		return byPoints
	}
	lists := []string{"/problems/" + pub + "/submissions", "/problems/" + pub + "/submissions?sort=fastest", "/problems/" + pub + "/submissions?sort=shortest"}
	for _, path := range lists {
		if got := ids(path); !slices.Equal(got, sortedIDs(daveRun, carolRun)) {
			t.Fatalf("%s: %v", path, got)
		}
	}
	if total() != 2 || solvers() != 2 {
		t.Fatalf("before: total %d, solvers %d", total(), solvers())
	}
	before := standings()["dave"]
	if before.Points != 100 || before.Problems[cp].SubmissionID != daveContest {
		t.Fatalf("dave's row: %+v", before)
	}

	suspension, err := store.Suspend(ctx, "dave")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range lists {
		if got := ids(path); !slices.Equal(got, []string{carolRun}) {
			t.Fatalf("%s: %v, want only carol's run", path, got)
		}
	}
	f.fail("GET", "/submissions/"+daveRun, "", nil, 404, "submission_not_found")
	f.request("GET", "/submissions/"+carolRun, "", nil, 200)
	f.fail("GET", "/contests/"+cid+"/submissions/"+daveContest, "", nil, 404, "contest_not_found")
	f.request("GET", "/contests/"+cid+"/submissions/"+carolContest, "", nil, 200)
	if got := ids("/contests/" + cid + "/submissions"); !slices.Equal(got, []string{carolContest}) || total() != 1 {
		t.Fatalf("contest list: %v, total %d", got, total())
	}
	var row contests.Standing
	for handle, r := range standings() {
		if profiles.DeletedHandle.MatchString(handle) {
			row = r
		}
	}
	if row.Points != before.Points || row.TimeMS != before.TimeMS || row.Rank != before.Rank {
		t.Fatalf("dave's row: %+v, was %+v", row, before)
	}
	// The row's cell no longer links to the hidden run, while carol's still does.
	if got := row.Problems[cp].SubmissionID; got != "" {
		t.Fatalf("dave's cell links to %q", got)
	}
	if got := standings()["carol"].Problems[cp].SubmissionID; got != carolContest {
		t.Fatalf("carol's cell links to %q", got)
	}
	if solvers() != 2 {
		t.Fatalf("solvers %d, want 2", solvers())
	}

	if _, err = store.Lift(ctx, suspension.Number); err != nil {
		t.Fatal(err)
	}
	if got := ids("/problems/" + pub + "/submissions"); !slices.Equal(got, sortedIDs(daveRun, carolRun)) {
		t.Fatalf("after lifting: %v", got)
	}
	if total() != 2 {
		t.Fatalf("contest total after lifting: %d", total())
	}
}

func sortedIDs(list ...string) []string {
	slices.Sort(list)
	return list
}

// contestDraft is the body of a contest draft an hour ahead with the problems.
func contestDraft(title string, ids ...string) map[string]any {
	list := []map[string]any{}
	for _, id := range ids {
		list = append(list, map[string]any{"id": id, "points": 100})
	}
	start := time.Now().Add(time.Hour).Truncate(time.Minute)
	return map[string]any{"title": title, "description": "", "startsAt": start, "durationMinutes": 60, "penaltyMinutes": 5, "problems": list}
}

// coSetter makes setter a co-setter of the owner's contest or draft through its link.
func (f teamTest) coSetter(id, owner, setter string) {
	f.t.Helper()
	var link struct {
		Token string `json:"token"`
	}
	f.decode(f.request("POST", "/my/contests/"+id+"/setter-invitation", owner, nil, 200), &link)
	f.request("POST", "/my/setter-invitations/"+link.Token, setter, nil, 200)
}

// A contest that a co-setter publishes from a suspended account's draft is created hidden, as the account's other
// contests are, and lifting the suspension shows it with them.
func TestSuspendedOwnersDraftPublishesHidden(t *testing.T) {
	f := newTeamTest(t, "mallory", "bob")
	ctx := context.Background()
	store := &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{}}
	const (
		cid = "f3100000-0000-4000-8000-000000000001"
		pid = "f3100000-0000-4000-8000-000000000002"
	)
	level := 3
	f.save("bob", pid, problems.Draft{Difficulty: &level, Title: "Co-setter", Markdown: "statement", Editorial: "editorial", TimeLimitMS: "1000", MemoryLimitMB: "256", TestCases: []problems.TestCase{{Input: "1", Output: "2", IsSample: true}}}, 200)
	f.request("PUT", "/my/contests/"+cid+"/draft", "mallory", map[string]any{"version": 0, "draft": contestDraft("Hidden")}, 200)
	f.coSetter(cid, "mallory", "bob")
	f.request("PUT", "/my/contests/"+cid+"/draft", "bob", map[string]any{"version": 1, "draft": contestDraft("Hidden", pid)}, 200)
	suspension, err := store.Suspend(ctx, "mallory")
	if err != nil {
		t.Fatal(err)
	}
	listed := func() bool {
		t.Helper()
		var page struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		f.decode(f.request("GET", "/contests", "", nil, 200), &page)
		return slices.ContainsFunc(page.Items, func(c struct {
			ID string `json:"id"`
		}) bool {
			return c.ID == cid
		})
	}

	// The contest is created hidden, and from then on it answers its setters too as one that does not exist.
	f.request("PUT", "/my/contests/"+cid+"/publication", "bob", map[string]any{"version": 2}, 200)
	f.fail("GET", "/my/contests/"+cid, "bob", nil, 404, "contest_not_found")
	if n := f.count(`SELECT count(*) FROM contests WHERE id=$1 AND owner_id='mallory' AND hidden_at IS NOT NULL`, cid); n != 1 {
		t.Fatalf("hidden contests: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM contest_drafts WHERE id=$1`, cid); n != 0 {
		t.Fatal("draft left after publication")
	}
	if listed() {
		t.Fatal("GET /contests lists the hidden contest")
	}
	f.fail("GET", "/contests/"+cid, "", nil, 404, "contest_not_found")

	if _, err = store.Lift(ctx, suspension.Number); err != nil {
		t.Fatal(err)
	}
	if !listed() {
		t.Fatal("GET /contests leaves out the contest after the lift")
	}
	f.request("GET", "/contests/"+cid, "", nil, 200)
}

// Deleting an account hands its contests and drafts to the first co-setter who is not suspended; with none, it goes
// as for an owner without co-setters.
func TestSuspendedSetterInheritsNothing(t *testing.T) {
	f := newTeamTest(t, "olive", "cora", "carl")
	ctx := context.Background()
	store := &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{}}
	const (
		cid   = "f3200000-0000-4000-8000-000000000001"
		alone = "f3200000-0000-4000-8000-000000000002"
		both  = "f3200000-0000-4000-8000-000000000003"
		pid   = "f3200000-0000-4000-8000-000000000004"
	)
	level := 3
	// cora's problem, so that olive, the owner, is not its author, who would wait for the contest anyway.
	f.save("cora", pid, problems.Draft{Difficulty: &level, Title: "Heir", Markdown: "statement", Editorial: "editorial", TimeLimitMS: "1000", MemoryLimitMB: "256", TestCases: []problems.TestCase{{Input: "1", Output: "2", IsSample: true}}}, 200)
	f.request("PUT", "/my/contests/"+cid+"/draft", "olive", map[string]any{"version": 0, "draft": contestDraft("Contest")}, 200)
	f.coSetter(cid, "olive", "cora")
	f.request("PUT", "/my/contests/"+cid+"/draft", "cora", map[string]any{"version": 1, "draft": contestDraft("Contest", pid)}, 200)
	f.request("PUT", "/my/contests/"+cid+"/publication", "olive", map[string]any{"version": 2}, 200)
	f.request("PUT", "/my/contests/"+alone+"/draft", "olive", map[string]any{"version": 0, "draft": contestDraft("Alone")}, 200)
	f.coSetter(alone, "olive", "cora")
	f.request("PUT", "/my/contests/"+both+"/draft", "olive", map[string]any{"version": 0, "draft": contestDraft("Both")}, 200)
	f.coSetter(both, "olive", "cora")
	f.coSetter(both, "olive", "carl")
	if _, err := store.Suspend(ctx, "cora"); err != nil {
		t.Fatal(err)
	}
	deleteAccount := func() error {
		return (&accounts.Store{Pool: f.store.Pool()}).Delete(ctx, "olive", "olive", func(context.Context) error { return nil })
	}

	// The contest's only co-setter is suspended, so the contest keeps its owner, who waits for it to end.
	if err := deleteAccount(); !errors.Is(err, accounts.ErrActiveContest) {
		t.Fatal("deletion with a suspended co-setter", err)
	}
	f.schedule(cid, "ended")
	if err := deleteAccount(); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{
		`SELECT count(*) FROM contests WHERE id='` + cid + `' AND owner_id='olive'`:                                    1,
		`SELECT count(*) FROM contest_drafts WHERE id='` + alone + `'`:                                                 0,
		`SELECT count(*) FROM contest_drafts WHERE id='` + both + `' AND owner_id='carl'`:                              1,
		`SELECT count(*) FROM contest_setters WHERE contest_id='` + both + `' AND owner_id='cora' AND left_at IS NULL`: 1,
	} {
		if got := f.count(query); got != want {
			t.Errorf("%s: %d, want %d", query, got, want)
		}
	}
}
