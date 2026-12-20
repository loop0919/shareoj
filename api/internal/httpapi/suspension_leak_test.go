package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"judge/api/internal/contests"
	"judge/api/internal/folders"
	"judge/api/internal/images"
	"judge/api/internal/moderation"
	"judge/api/internal/notifications"
	"judge/api/internal/posts"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/submissions"
	"judge/api/internal/tags"
)

// leakSweep is one request of the sweep: a documented route with its path variables filled in, and a query.
type leakSweep struct {
	pattern string
	vars    map[string]string
	query   string
}

func (s leakSweep) path(t *testing.T) string {
	t.Helper()
	path := s.pattern
	for name, value := range s.vars {
		if !strings.Contains(path, "{"+name+"}") {
			t.Fatalf("%s has no variable %s", s.pattern, name)
		}
		path = strings.ReplaceAll(path, "{"+name+"}", value)
	}
	if strings.Contains(path, "{") {
		t.Fatalf("%s: no value for a path variable, extend the table in TestSuspensionLeavesNoPublicTrace", s.pattern)
	}
	return path + s.query
}

// Once an account is suspended, no public GET route answers with anything that identifies it: its handle, avatar,
// problems, posts, contests or submissions. Standings and a problem inside someone else's contest keep their row, under
// the placeholder handle.
// @ADR-0049
func TestSuspensionLeavesNoPublicTrace(t *testing.T) {
	f := newTeamTest(t, "alice", "bob", "carol", "mallory")
	ctx := context.Background()
	pool := f.store.Pool()
	store := &moderation.Store{Pool: pool, Operators: map[string]bool{}}
	// newTeamTest leaves out the tag list, which is public too.
	f.handler = newHandler(AuthConfig{}, handlerDependencies{Store: f.store, Contests: &contests.Store{Pool: pool}, Folders: folders.New(pool), Images: &images.Store{Pool: pool}, Posts: posts.New(pool), Tags: &tags.Store{Pool: pool}, Notifications: &notifications.Store{Pool: pool}, Profiles: profiles.New(pool), Submissions: &submissions.Store{Pool: pool}, JudgeImage: "sha256:" + strings.Repeat("a", 64), JudgeRuntime: "cpp17-isolate", JudgeEnabledRuntimes: "cpp17", Verifier: newCognitoVerifier(f.sign.server.URL, "client")})
	const (
		lp      = "f7000000-0000-4000-8000-000000000001" // mallory's published problem
		pb      = "f7000000-0000-4000-8000-000000000002" // bob's published problem
		post    = "f7000000-0000-4000-8000-000000000011" // mallory's post
		bobPost = "f7000000-0000-4000-8000-000000000012"
		image   = "f7000000-0000-4000-8000-000000000021"
		cm      = "f7000000-0000-4000-8000-0000000000c1" // mallory's contest
		cb      = "f7000000-0000-4000-8000-0000000000c2" // bob's contest that mallory took part in
		ca      = "f7000000-0000-4000-8000-0000000000c3" // alice's contest with mallory's problem
		pm      = "f7000000-0000-4000-8000-0000000000d1" // problem of cm
		pcb     = "f7000000-0000-4000-8000-0000000000d2" // problem of cb
		pk      = "f7000000-0000-4000-8000-0000000000d3" // problem of ca, owned by mallory
		subLP   = "f7000000-0000-4000-8000-0000000000e1" // mallory's run on bob's problem
		subBob  = "f7000000-0000-4000-8000-0000000000e2"
		subCB   = "f7000000-0000-4000-8000-0000000000e3" // mallory's run in cb
		subBobC = "f7000000-0000-4000-8000-0000000000e4"
		avatar  = "LEAKAVATAR0123456789"
	)
	difficulty := 3
	draft := problems.Draft{Difficulty: &difficulty, Title: "LEAK-PROBLEM", Markdown: "LEAK-BODY ![](/api/images/" + image + ")", Editorial: "LEAK-EDITORIAL", Tags: []string{"leaktag"}, TimeLimitMS: "1000", MemoryLimitMB: "256", TestCases: []problems.TestCase{{Input: "1", Output: "2", IsSample: true}}}
	f.exec(`UPDATE user_profiles SET avatar='data:image/png;base64,'||$1::text, accounts='{"x":"mallory_x"}' WHERE owner_id='mallory'`, avatar)
	f.exec(`INSERT INTO content_images(id,owner_id,digest,media_type,data,size) VALUES($1,'mallory',convert_to($2::text,'UTF8'),'image/png','x',1)`, image, image)
	f.save("mallory", lp, draft, 200)
	f.publish("mallory", lp, true, 200)
	bobs := problems.Draft{Difficulty: &difficulty, Title: "Bobs", Markdown: "statement", Editorial: "editorial", TimeLimitMS: "1000", MemoryLimitMB: "256", TestCases: []problems.TestCase{{Input: "1", Output: "2", IsSample: true}}}
	f.save("bob", pb, bobs, 200)
	f.publish("bob", pb, true, 200)
	f.exec(`INSERT INTO blog_posts(id,owner_id,title,markdown,published_title,published_markdown,published_version,published_at,tags,published_tags,problem_ids,published_problem_ids)
 VALUES($1,'mallory','LEAK-POST','LEAK-POST body','LEAK-POST','LEAK-POST body',1,now(),'{leaktag}','{leaktag}',ARRAY[$2::uuid],ARRAY[$2::uuid]),
 ($3,'bob','Bobs post','body','Bobs post','body',1,now(),'{keeptag}','{keeptag}',ARRAY[$4::uuid],ARRAY[$4::uuid])`, post, lp, bobPost, pb)

	// Three contests that ended: mallory's own, bob's with mallory taking part, and alice's with a problem of mallory's.
	contest := func(id, problem, title, owner string, joiners ...string) {
		t.Helper()
		f.problem(problem)
		f.create(id, problem, nil)
		for _, joiner := range joiners {
			f.join(id, joiner, nil)
		}
		f.schedule(id, "ended")
		f.exec(`UPDATE contests SET title=$2,owner_id=$3 WHERE id=$1`, id, title, owner)
	}
	contest(cm, pm, "LEAK-CONTEST", "mallory", "bob")
	contest(cb, pcb, "Bobs contest", "bob", "carol", "mallory")
	contest(ca, pk, "Alices contest", "alice", "bob")
	f.exec(`UPDATE contest_problems SET draft=draft||'{"title":"LEAK-CONTEST-PROBLEM","markdown":"LEAK-BODY"}'::jsonb WHERE problem_id=$1`, pm)
	f.exec(`UPDATE contest_problems SET draft=draft||'{"title":"KEPT-PROBLEM"}'::jsonb WHERE problem_id=$1`, pk)
	f.exec(`UPDATE problem_drafts SET owner_id='mallory' WHERE id=ANY($1::uuid[])`, []string{pm, pk})
	run := func(id, owner, problem, contestID, source string, ago time.Duration) {
		t.Helper()
		var c any
		if contestID != "" {
			c = contestID
		}
		at := time.Now().Add(-ago)
		f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at,finished_at)
 VALUES($1,$2,$3,1,'Run','cpp17',$4,'{"privateDraft":false}'::jsonb,'DONE','{"verdict":"AC","passed":1,"total":1,"timeMs":10}'::jsonb,$5,$6,$6)`, id, owner, problem, source, c, at)
	}
	run(subLP, "mallory", pb, "", "LEAK-SOURCE", 30*time.Minute)
	run(subBob, "bob", pb, "", "int main(){}", 20*time.Minute)
	run(subCB, "mallory", pcb, cb, "LEAK-SOURCE", 100*time.Minute)
	run(subBobC, "carol", pcb, cb, "int main(){}", 90*time.Minute)
	// A past 定期便 round whose hard slot is mallory's problem, with runs of mallory's and bob's inside its window.
	round := time.Now().UTC().Add(-25 * time.Hour).Truncate(time.Second)
	f.exec(`INSERT INTO featured_slots(scheduled_at,slot,kind,problem_id,difficulty,reveal_at) VALUES($1,'easy','revival',$2,4,$1::timestamptz+interval '24 hours'),($1,'hard','new',$3,9,$1::timestamptz+interval '24 hours')`, round, pb, lp)
	for i, r := range []struct{ owner, problem string }{{"mallory", pb}, {"mallory", lp}, {"bob", pb}} {
		run(fmt.Sprintf("f7000000-0000-4000-8000-0000000000f%d", i), r.owner, r.problem, "", "int main(){}", 24*time.Hour)
	}
	// The first request releases the ended contests' problems.
	f.request("GET", "/contests", "", nil, 200)

	// The substitution table. A route or a variable missing here fails the test, so that a route added later is swept.
	v := func(pairs ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i < len(pairs); i += 2 {
			m[pairs[i]] = pairs[i+1]
		}
		return m
	}
	none := map[string]string{}
	sweeps := []leakSweep{
		{"/health", none, ""}, {"/runtimes", none, ""}, {"/tags", none, ""}, {"/stats", none, ""},
		{"/featured", none, ""}, {"/featured/schedule", none, ""},
		{"/featured/standings", none, "?at=" + round.Format(time.RFC3339)},
		{"/users", none, "?handles=mallory,alice,bob"},
		{"/users", none, "?handles=mallory"},
		{"/users/{handle}/statistics", v("handle", "mallory"), ""},
		{"/users/{handle}/statistics", v("handle", "bob"), ""},
		{"/rankings", none, "?metric=solved"},
		{"/rankings", none, "?metric=published"},
		{"/users/{handle}", v("handle", "mallory"), ""}, {"/users/{handle}", v("handle", "bob"), ""},
		{"/contests", none, ""}, {"/contests/upcoming", none, ""}, {"/contests/running", none, ""},
		{"/problems", none, ""}, {"/problems", none, "?tag=leaktag"}, {"/problems", none, "?author=mallory"},
		{"/problems", none, "?contest=only"}, {"/problems", none, "?sort=solvers-desc"},
		{"/posts", none, ""}, {"/posts", none, "?tag=leaktag"}, {"/posts", none, "?author=mallory"},
		{"/images/{id}", v("id", image), ""},
	}
	for _, id := range []string{lp, pb, pm, pcb, pk} {
		sweeps = append(sweeps,
			leakSweep{"/problems/{id}", v("id", id), ""},
			leakSweep{"/problems/{id}/editorials", v("id", id), ""},
			leakSweep{"/problems/{id}/samples", v("id", id), ""},
			leakSweep{"/problems/{id}/submissions", v("id", id), ""},
			leakSweep{"/problems/{id}/submissions", v("id", id), "?user=mallory"},
			leakSweep{"/problems/{id}/submissions", v("id", id), "?sort=fastest"})
	}
	for _, id := range []string{post, bobPost} {
		sweeps = append(sweeps, leakSweep{"/posts/{id}", v("id", id), ""})
	}
	for _, sub := range []string{subLP, subBob} {
		sweeps = append(sweeps, leakSweep{"/problems/{id}/submissions/{submission}", v("id", pb, "submission", sub), ""})
	}
	for _, sub := range []string{subLP, subBob, subCB, subBobC} {
		sweeps = append(sweeps, leakSweep{"/submissions/{submission}", v("submission", sub), ""},
			leakSweep{"/submissions/{submission}/embed", v("submission", sub), ""})
	}
	for _, c := range []struct{ id, problem string }{{cm, pm}, {cb, pcb}, {ca, pk}} {
		sweeps = append(sweeps,
			leakSweep{"/contests/{id}", v("id", c.id), ""},
			leakSweep{"/contests/{id}/problems/{problem}", v("id", c.id, "problem", c.problem), ""},
			leakSweep{"/contests/{id}/problems/{problem}/submissions", v("id", c.id, "problem", c.problem), ""},
			leakSweep{"/contests/{id}/standings", v("id", c.id), ""},
			leakSweep{"/contests/{id}/standings", v("id", c.id), "?onsite=1"},
			leakSweep{"/contests/{id}/submissions", v("id", c.id), ""},
			leakSweep{"/contests/{id}/submissions", v("id", c.id), "?user=mallory"},
			leakSweep{"/contests/{id}/editorials", v("id", c.id), ""})
	}
	for _, sub := range []string{subCB, subBobC} {
		sweeps = append(sweeps, leakSweep{"/contests/{id}/submissions/{submission}", v("id", cb, "submission", sub), ""})
	}

	// The table covers exactly the documented GET routes that need no account.
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	f.decode(f.request("GET", "/openapi.json", "", nil, 200), &doc)
	covered := map[string]bool{}
	for _, s := range sweeps {
		covered[s.pattern] = true
		if _, ok := doc.Paths[s.pattern]["get"]; !ok {
			t.Fatalf("%s is not a documented GET route", s.pattern)
		}
	}
	for path, methods := range doc.Paths {
		if _, ok := methods["get"]; ok && !covered[path] && !strings.HasPrefix(path, "/my/") {
			t.Fatalf("GET %s is documented but not swept: extend the table in TestSuspensionLeavesNoPublicTrace", path)
		}
	}

	markers := []struct {
		name   string
		needle string
	}{
		{"handle", "mallory"}, {"avatar", strings.ToLower(avatar)}, {"LEAK-", "leak-"}, {"tag", "leaktag"},
		{"problem id", lp}, {"post id", post}, {"contest id", cm}, {"image id", image},
		{"submission id", subLP}, {"contest submission id", subCB},
	}
	// sweep requests every route and returns the markers each path's body shows, and the statuses.
	sweep := func() (map[string][]string, map[string]int) {
		t.Helper()
		found, status := map[string][]string{}, map[string]int{}
		for _, s := range sweeps {
			path := s.path(t)
			w := f.do(f.newRequest("GET", path, "", nil))
			status[path] = w.Code
			body := strings.ToLower(w.Body.String())
			for _, m := range markers {
				if strings.Contains(body, m.needle) {
					found[path] = append(found[path], m.name)
				}
			}
		}
		return found, status
	}

	found, before := sweep()
	for _, s := range sweeps {
		if path := s.path(t); before[path] != 200 {
			t.Fatalf("before suspension: GET %s answers %d, so the fixture is wrong", path, before[path])
		}
	}
	for _, m := range markers {
		if !slices.ContainsFunc(sweeps, func(s leakSweep) bool { return slices.Contains(found[s.path(t)], m.name) }) {
			t.Fatalf("before suspension: no response shows the %s marker %q", m.name, m.needle)
		}
	}

	if _, err := store.Suspend(ctx, "mallory"); err != nil {
		t.Fatal(err)
	}
	var statuses map[string]int
	found, statuses = sweep()
	for path, names := range found {
		if len(names) > 0 {
			t.Errorf("after suspension: GET %s (%d) still shows %v", path, statuses[path], names)
		}
	}
	// A route that lost its content answers as for a missing one, never with a server error.
	for path, code := range statuses {
		if code >= 500 {
			t.Errorf("after suspension: GET %s answers %d", path, code)
		}
	}

	// The standings keep mallory's row under the placeholder handle.
	var rows []struct {
		Handle string `json:"handle"`
	}
	f.decode(f.request("GET", "/contests/"+cb+"/standings", "", nil, 200), &rows)
	if len(rows) != 2 || !slices.ContainsFunc(rows, func(r struct {
		Handle string `json:"handle"`
	}) bool {
		return profiles.DeletedHandle.MatchString(r.Handle)
	}) {
		t.Errorf("bob's contest standings: %+v", rows)
	}
	// A problem of mallory's inside alice's contest stays readable, with the placeholder as its author.
	var kept struct {
		Title  string `json:"title"`
		Author string `json:"author"`
	}
	f.decode(f.request("GET", "/contests/"+ca+"/problems/"+pk, "", nil, 200), &kept)
	var keptPublic struct {
		Title  string `json:"title"`
		Author string `json:"author"`
	}
	f.decode(f.request("GET", "/problems/"+pk, "", nil, 200), &keptPublic)
	if kept.Title != "KEPT-PROBLEM" || kept.Author != "alice" || keptPublic.Title != "KEPT-PROBLEM" || !profiles.DeletedHandle.MatchString(keptPublic.Author) {
		t.Errorf("kept problem: contest %+v, public %+v", kept, keptPublic)
	}
}
