package httpapi

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"judge/api/internal/contests"
	"judge/api/internal/notifications"
	"judge/api/internal/problems"
)

// hiddenRoute is a request under a contest, sent while the contest is hidden and again once it is shown. pattern is
// the route as routes.go registers it. code is the 404 code while hidden; without one the route answers an empty list
// instead. shown is the status once the contest is shown, and has, when set, a part of that response's body.
type hiddenRoute struct {
	pattern, method, path, owner string
	body                         any
	code                         string
	shown                        int
	has                          string
}

// contestRoutePattern matches the registrations in routes.go of the routes under one contest.
var contestRoutePattern = regexp.MustCompile(`"((?:GET|PUT|POST|DELETE) /(?:my/)?contests/\{id\}[^"]*)"`)

// A hidden contest is gone for everyone, its setters and participants included: no list shows it, every route under it
// answers as for a contest that does not exist, and clearing hidden_at brings back the same responses as before.
func TestHiddenContestIsGone(t *testing.T) {
	f := newTeamTest(t, "alice", "bob", "carol", "dave", "erin", "frank")
	const (
		live    = "f4000000-0000-4000-8000-000000000001"
		past    = "f4000000-0000-4000-8000-000000000002"
		soon    = "f4000000-0000-4000-8000-000000000003"
		p1      = "f4000000-0000-4000-8000-000000000011"
		p2      = "f4000000-0000-4000-8000-000000000012"
		p3      = "f4000000-0000-4000-8000-000000000013"
		post    = "f4000000-0000-4000-8000-000000000021"
		missing = "f4000000-0000-4000-8000-0000000000ff"
	)
	for _, p := range []string{p1, p2, p3} {
		f.problem(p)
	}
	// live is running with teams and the onsite division, past has ended, and soon starts within the hour.
	f.create(live, p1, map[string]any{"teamMode": true, "onsiteDivision": true, "onsitePassphrase": "Venue_2026"})
	f.create(past, p2, nil)
	f.create(soon, p3, nil)
	var invitation struct {
		Token string `json:"token"`
	}
	f.decode(f.request("POST", "/my/contests/"+live+"/setter-invitation", "alice", nil, 200), &invitation)
	for _, setter := range []string{"carol", "frank"} {
		f.request("POST", "/my/setter-invitations/"+invitation.Token, setter, nil, 200)
	}
	bobs := f.join(live, "bob", create("Bobs")).Team.ID
	f.join(live, "dave", nil)
	f.join(past, "bob", nil)
	f.join(soon, "bob", nil)
	f.schedule(live, "running")
	f.schedule(past, "ended")
	run := func(contest, problem string, ago time.Duration) string {
		t.Helper()
		id := newSubmissionID()
		f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at,finished_at)
 VALUES($1,'bob',$2,1,'Team','cpp17','int main(){}','{"privateDraft":false}'::jsonb,'DONE','{"verdict":"AC","passed":1,"total":1,"timeMs":10}'::jsonb,$3,$4,$4)`, id, problem, contest, time.Now().Add(-ago))
		return id
	}
	liveRun, pastRun := run(live, p1, 10*time.Minute), run(past, p2, 90*time.Minute)
	f.request("POST", "/my/contests/"+live+"/clarifications", "bob", map[string]any{"problemId": p1, "question": "入力の上限は？"}, 204)
	var asked offsetResponse[contests.Clarification]
	f.decode(f.request("GET", "/my/contests/"+live+"/clarifications", "carol", nil, 200), &asked)
	if len(asked.Items) != 1 {
		t.Fatalf("clarifications: %+v", asked)
	}
	question := asked.Items[0].ID
	// The first request releases past, whose problem dave's post then explains.
	f.request("GET", "/contests", "", nil, 200)
	f.exec(`INSERT INTO blog_posts(id,owner_id,title,markdown,published_title,published_markdown,published_version,published_at,problem_ids,published_problem_ids)
 VALUES($1,'dave','解説','本文','解説','本文',1,now(),ARRAY[$2::uuid],ARRAY[$2::uuid])`, post, p2)

	ids := func(path, owner string) []string {
		t.Helper()
		var page struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		f.decode(f.request("GET", path, owner, nil, 200), &page)
		got := []string{}
		for _, item := range page.Items {
			if item.ID == live || item.ID == past || item.ID == soon {
				got = append(got, item.ID)
			}
		}
		slices.Sort(got)
		return got
	}
	lists := []struct {
		path, owner string
		shown       []string
	}{
		{"/contests", "", []string{live, past, soon}},
		{"/contests/running", "", []string{live}},
		{"/contests/upcoming", "", []string{soon}},
		{"/my/contests", "bob", []string{}},
		{"/my/contests", "carol", []string{live}},
		{"/my/contest-schedule", "bob", []string{live, soon}},
		{"/my/contest-schedule", "carol", []string{}},
	}
	// The problem page of past's released problem links to the contest and lists its submissions.
	problemPage := func() (*problems.ProblemContest, []string) {
		t.Helper()
		var p problems.PublicProblem
		f.decode(f.request("GET", "/problems/"+p2, "", nil, 200), &p)
		var page struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		f.decode(f.request("GET", "/problems/"+p2+"/submissions", "", nil, 200), &page)
		runs := []string{}
		for _, item := range page.Items {
			runs = append(runs, item.ID)
		}
		return p.Contest, runs
	}
	// carol hears of bob's question as a setter of live.
	notified := func() bool {
		t.Helper()
		var bell struct {
			Notifications []notifications.Notification `json:"notifications"`
		}
		f.decode(f.request("GET", "/my/notifications", "carol", nil, 200), &bell)
		return slices.ContainsFunc(bell.Notifications, func(n notifications.Notification) bool { return n.ContestID == live })
	}
	submit := func(contest string) string {
		t.Helper()
		w := f.do(f.newRequest("POST", "/my/submissions", "bob", map[string]any{"problemId": p1, "contestId": contest, "runtime": "cpp17", "source": "int main(){}"}))
		return strings.TrimSpace(w.Body.String()) + " " + http.StatusText(w.Code)
	}
	shownState := func() {
		t.Helper()
		for _, l := range lists {
			if got := ids(l.path, l.owner); !slices.Equal(got, l.shown) {
				t.Errorf("shown: %s (%s) lists %v, want %v", l.path, l.owner, got, l.shown)
			}
		}
		if contest, runs := problemPage(); contest == nil || contest.ID != past || !slices.Contains(runs, pastRun) {
			t.Errorf("shown: problem page links to %+v and lists %v", contest, runs)
		}
		if !notified() {
			t.Error("shown: carol's notifications leave live out")
		}
	}
	shownState()

	c, my, pc := "/contests/"+live, "/my/contests/"+live, "/contests/"+past
	saved := map[string]any{"title": "Teams", "description": "", "startsAt": time.Now().Add(time.Hour), "endsAt": time.Now().Add(2 * time.Hour), "version": 1,
		"problems": []map[string]any{{"id": p1, "points": 100}}}
	draft := map[string]any{"version": 0, "draft": map[string]any{"title": "Teams"}}
	routes := []hiddenRoute{
		{"GET /contests/{id}", "GET", c, "", nil, "contest_not_found", 200, `"id":"` + live + `"`},
		{"GET /contests/{id}/problems/{problem}", "GET", c + "/problems/" + p1, "", nil, "contest_not_found", 200, `"markdown":"statement"`},
		{"GET /contests/{id}/standings", "GET", c + "/standings", "", nil, "contest_not_found", 200, "Bobs"},
		{"GET /contests/{id}/submissions", "GET", pc + "/submissions", "", nil, "contest_not_found", 200, pastRun},
		{"GET /contests/{id}/submissions/{submission}", "GET", pc + "/submissions/" + pastRun, "", nil, "contest_not_found", 200, pastRun},
		{"GET /contests/{id}/problems/{problem}/submissions", "GET", pc + "/problems/" + p2 + "/submissions", "", nil, "contest_not_found", 200, pastRun},
		{"GET /contests/{id}/editorials", "GET", pc + "/editorials", "", nil, "", 200, post},
		{"GET /my/contests/{id}", "GET", my, "bob", nil, "contest_not_found", 200, `"participating":true`},
		{"GET /my/contests/{id}/problems/{problem}", "GET", my + "/problems/" + p1, "bob", nil, "contest_not_found", 200, `"markdown":"statement"`},
		{"GET /my/contests/{id}/problems/{problem}/submissions", "GET", my + "/problems/" + p1 + "/submissions?mine=1", "bob", nil, "contest_not_found", 200, liveRun},
		{"GET /my/contests/{id}/submissions", "GET", my + "/submissions", "bob", nil, "contest_not_found", 200, liveRun},
		{"GET /my/contests/{id}/submissions/{submission}", "GET", my + "/submissions/" + liveRun, "bob", nil, "contest_not_found", 200, liveRun},
		{"GET /my/contests/{id}/standings", "GET", my + "/standings?live=1", "carol", nil, "contest_not_found", 200, "Bobs"},
		{"GET /my/contests/{id}/watch", "GET", my + "/watch", "carol", nil, "contest_not_found", 200, `"verdict":"AC"`},
		{"POST /my/contests/{id}/participation", "POST", my + "/participation", "erin", nil, "contest_not_found", 200, `"participating":true`},
		{"DELETE /my/contests/{id}/participation", "DELETE", my + "/participation", "bob", nil, "contest_not_found", 409, "contest_participation_locked"},
		{"GET /my/contests/{id}/clarifications", "GET", my + "/clarifications", "bob", nil, "contest_not_found", 200, question},
		{"POST /my/contests/{id}/clarifications", "POST", my + "/clarifications", "bob", map[string]any{"problemId": p1, "question": "出力の形式は？"}, "contest_not_found", 204, ""},
		{"PUT /my/contests/{id}/clarifications/{clarification}", "PUT", my + "/clarifications/" + question, "carol", map[string]any{"answer": "10^5 です", "version": 1}, "contest_not_found", 204, ""},
		{"GET /my/contests/{id}/team", "GET", my + "/team", "bob", nil, "team_not_found", 200, "Bobs"},
		{"PUT /my/contests/{id}/team/code", "PUT", my + "/team/code", "bob", nil, "team_not_found", 200, `"code":"`},
		{"PUT /my/contests/{id}/team/name", "PUT", my + "/team/name", "bob", map[string]any{"name": "Bobs2"}, "team_not_found", 200, "Bobs2"},
		{"DELETE /my/contests/{id}/team/members/{handle}", "DELETE", my + "/team/members/bob", "bob", nil, "team_not_found", 409, ""},
		{"GET /my/contests/{id}/participants", "GET", my + "/participants", "carol", nil, "contest_not_found", 200, "dave"},
		{"PUT /my/contests/{id}/participants/{handle}/onsite", "PUT", my + "/participants/dave/onsite", "carol", map[string]any{"onsite": true}, "contest_not_found", 200, "dave"},
		{"PUT /my/contests/{id}/teams/{team}/onsite", "PUT", my + "/teams/" + bobs + "/onsite", "carol", map[string]any{"onsite": true}, "contest_not_found", 200, "Bobs"},
		{"PUT /my/contests/{id}/teams/{team}/name", "PUT", my + "/teams/" + bobs + "/name", "carol", map[string]any{"name": "Bobs3"}, "contest_not_found", 200, "Bobs3"},
		{"GET /my/contests/{id}/onsite", "GET", my + "/onsite", "carol", nil, "contest_not_found", 200, "Venue_2026"},
		{"PUT /my/contests/{id}/onsite", "PUT", my + "/onsite", "carol", map[string]any{"passphrase": "Venue_2027"}, "contest_not_found", 200, "Venue_2027"},
		// The link carol renews below is still the one that alice handed out.
		{"GET /my/setter-invitations/{token}", "GET", "/my/setter-invitations/" + invitation.Token, "erin", nil, "contest_not_found", 200, `"published":true`},
		{"POST /my/contests/{id}/setter-invitation", "POST", my + "/setter-invitation", "carol", nil, "contest_not_found", 200, invitation.Token},
		{"PUT /my/contests/{id}/setter-invitation", "PUT", my + "/setter-invitation", "carol", nil, "contest_not_found", 200, `"token"`},
		{"DELETE /my/contests/{id}/setters/{handle}", "DELETE", my + "/setters/frank", "frank", nil, "setter_not_found", 204, ""},
		{"POST /my/contests/{id}/reveal", "POST", my + "/reveal", "carol", nil, "contest_not_found", 409, "contest_conflict"},
		{"PUT /my/contests/{id}", "PUT", my, "carol", saved, "contest_not_found", 409, "contest_conflict"},
		// A contest has no draft beside it, so the draft routes find none; saving one under its id stays refused.
		{"GET /my/contests/{id}/draft", "GET", my + "/draft", "carol", nil, "contest_not_found", 404, "contest_not_found"},
		{"PUT /my/contests/{id}/draft", "PUT", my + "/draft", "carol", draft, "contest_not_found", 409, "contest_conflict"},
		{"DELETE /my/contests/{id}/draft", "DELETE", my + "/draft?version=1", "alice", nil, "contest_not_found", 409, "contest_conflict"},
		{"PUT /my/contests/{id}/publication", "PUT", my + "/publication", "carol", map[string]any{"version": 1}, "contest_not_found", 404, "contest_not_found"},
		// The routes that reach a contest from a submission or a problem.
		{"GET /submissions/{submission}", "GET", "/submissions/" + pastRun, "", nil, "submission_not_found", 200, pastRun},
		{"GET /my/submissions/{submission}/public", "GET", "/my/submissions/" + pastRun + "/public", "erin", nil, "submission_not_found", 200, pastRun},
		{"PUT /my/favorites/{id}", "PUT", "/my/favorites/" + p1, "bob", map[string]any{"favorited": true}, "problem_not_found", 200, `"favorited":true`},
	}
	source, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	registered, listed := []string{}, []string{}
	for _, m := range contestRoutePattern.FindAllStringSubmatch(string(source), -1) {
		registered = append(registered, m[1])
	}
	for _, r := range routes {
		if contestRoutePattern.MatchString(`"` + r.pattern + `"`) {
			listed = append(listed, r.pattern)
		}
	}
	slices.Sort(registered)
	slices.Sort(listed)
	if len(registered) != 38 || !slices.Equal(slices.Compact(listed), registered) {
		t.Fatalf("routes under a contest: routes.go registers %d %v, the table lists %v", len(registered), registered, listed)
	}

	f.exec(`UPDATE contests SET hidden_at=clock_timestamp() WHERE owner_id='alice'`)
	for _, l := range lists {
		if got := ids(l.path, l.owner); len(got) != 0 {
			t.Errorf("hidden: %s (%s) lists %v", l.path, l.owner, got)
		}
	}
	if contest, runs := problemPage(); contest != nil || slices.Contains(runs, pastRun) {
		t.Errorf("hidden: problem page links to %+v and lists %v", contest, runs)
	}
	if notified() {
		t.Error("hidden: carol's notifications name live")
	}
	if got, none := submit(live), submit(missing); got != none {
		t.Errorf("hidden: a submission to live gets %s, to no contest %s", got, none)
	}
	for _, r := range routes {
		w := f.do(f.newRequest(r.method, r.path, r.owner, r.body))
		status, want := 404, `{"error":"`+r.code+`"}`
		if r.code == "" {
			status, want = 200, `{"items":[]}`
		}
		if got := strings.TrimSpace(w.Body.String()); w.Code != status || got != want {
			t.Errorf("hidden: %s %s (%s): got %d %s, want %d %s", r.method, r.path, r.owner, w.Code, got, status, want)
		}
	}

	f.exec(`UPDATE contests SET hidden_at=NULL WHERE owner_id='alice'`)
	shownState()
	if got := submit(live); !strings.HasSuffix(got, " Accepted") {
		t.Errorf("shown: a submission to live gets %s", got)
	}
	for _, r := range routes {
		w := f.do(f.newRequest(r.method, r.path, r.owner, r.body))
		if got := w.Body.String(); w.Code != r.shown || !strings.Contains(got, r.has) {
			t.Errorf("shown: %s %s (%s): got %d %s, want %d with %s", r.method, r.path, r.owner, w.Code, strings.TrimSpace(got), r.shown, r.has)
		}
	}
}

// The periodic release leaves a hidden contest's problems unpublished, and publishes them once it is shown again.
func TestHiddenContestDoesNotRelease(t *testing.T) {
	f := newTeamTest(t, "alice")
	const (
		cid = "f5000000-0000-4000-8000-000000000001"
		pid = "f5000000-0000-4000-8000-000000000011"
	)
	f.problem(pid)
	f.create(cid, pid, nil)
	f.schedule(cid, "ended")
	f.exec(`UPDATE contests SET hidden_at=clock_timestamp() WHERE id=$1`, cid)
	store := &contests.Store{Pool: f.store.Pool()}
	released := func() (bool, bool) {
		t.Helper()
		var contest, published bool
		if err := f.store.Pool().QueryRow(context.Background(), `SELECT c.released,d.published_draft IS NOT NULL FROM contests c, problem_drafts d WHERE c.id=$1 AND d.id=$2`, cid, pid).Scan(&contest, &published); err != nil {
			t.Fatal(err)
		}
		return contest, published
	}
	if err := store.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if contest, published := released(); contest || published {
		t.Fatalf("hidden: released %v, problem published %v", contest, published)
	}
	f.exec(`UPDATE contests SET hidden_at=NULL WHERE id=$1`, cid)
	if err := store.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if contest, published := released(); !contest || !published {
		t.Fatalf("shown: released %v, problem published %v", contest, published)
	}
}

// The images in a hidden contest's description and problem statement are no longer served to anyone signed out, and
// still count as used, so their uploader cannot delete them while the contest is hidden.
func TestHiddenContestImages(t *testing.T) {
	f := newTeamTest(t, "alice")
	const (
		cid         = "f6000000-0000-4000-8000-000000000001"
		pid         = "f6000000-0000-4000-8000-000000000011"
		description = "f6000000-0000-4000-8000-000000000021"
		statement   = "f6000000-0000-4000-8000-000000000022"
	)
	f.problem(pid)
	f.create(cid, pid, nil)
	f.schedule(cid, "running")
	for _, image := range []string{description, statement} {
		f.exec(`INSERT INTO content_images(id,owner_id,digest,media_type,data,size) VALUES($1,'alice',convert_to($2,'UTF8'),'image/png','x',1)`, image, image)
	}
	f.exec(`UPDATE contests SET description='![](/api/images/'||$2::text||')' WHERE id=$1`, cid, description)
	f.exec(`UPDATE contest_problems SET draft=jsonb_set(draft,'{markdown}',to_jsonb('![](/api/images/'||$2::text||')')) WHERE contest_id=$1`, cid, statement)
	served := func(want int) {
		t.Helper()
		for _, image := range []string{description, statement} {
			f.request("GET", "/images/"+image, "", nil, want)
		}
	}
	served(200)
	f.exec(`UPDATE contests SET hidden_at=clock_timestamp() WHERE id=$1`, cid)
	served(404)
	for _, image := range []string{description, statement} {
		f.fail("DELETE", "/my/images/"+image, "alice", nil, 409, "image_in_use")
	}
	f.exec(`UPDATE contests SET hidden_at=NULL WHERE id=$1`, cid)
	served(200)
}
