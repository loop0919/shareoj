package httpapi

import (
	"slices"
	"testing"

	"judge/api/internal/contests"
)

// @ADR-0023
func TestContestWatchPostgres(t *testing.T) {
	f := newTeamTest(t, "alice", "tess", "bob", "carol")
	const (
		cid   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		first = "a0000000-0000-4000-8000-000000000002"
		pid   = "a0000000-0000-4000-8000-000000000001"
		path  = "/my/contests/" + cid + "/watch"
	)
	f.problem(first)
	f.problem(pid)
	f.create(cid, pid, map[string]any{
		"problems":      []map[string]any{{"id": first, "points": 100}, {"id": pid, "points": 200}},
		"freezeMinutes": 30, "onsiteDivision": true, "onsitePassphrase": "onsite_code",
	})
	f.exec(`INSERT INTO problem_testers(problem_id,owner_id) VALUES($1,'tess')`, pid)
	f.join(cid, "bob", map[string]any{"onsitePassphrase": "onsite_code"})
	f.join(cid, "carol", nil)
	f.request("GET", path, "", nil, 401)
	f.request("GET", path, "bob", nil, 404)
	check := func(viewer, query string, want ...contests.WatchSubmission) {
		t.Helper()
		var got []contests.WatchSubmission
		f.decode(f.request("GET", path+query, viewer, nil, 200), &got)
		if got == nil || !slices.Equal(got, want) {
			t.Fatalf("watch: got %v, want %v", got, want)
		}
	}
	check("alice", "")
	f.schedule(cid, "running")
	run := func(owner string, minute int, job, status string, result any) {
		t.Helper()
		f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at)
 SELECT $1,$2,$3,1,'Team','cpp17','code',$4,$5,$6,id,starts_at+make_interval(mins=>$7) FROM contests WHERE id=$8`,
			newSubmissionID(), owner, pid, job, status, result, minute, cid)
	}
	run("bob", -1, "{}", "DONE", acceptedResult)
	run("bob", 0, "{}", "DONE", acceptedResult)
	run("carol", 20, "{}", "RUNNING", nil)
	bob := contests.WatchSubmission{ProblemIndex: 1, Author: "bob", Verdict: "AC"}
	carol := contests.WatchSubmission{ProblemIndex: 1, Author: "carol", Verdict: "WJ"}
	check("alice", "", carol, bob)
	f.exec(`UPDATE contests SET ends_at=starts_at+interval '1 hour' WHERE id=$1`, cid)
	run("alice", 21, "{}", "DONE", acceptedResult)
	run("bob", 22, `{"easyTest":true}`, "DONE", acceptedResult)
	run("bob", 30, "{}", "DONE", `{"verdict":"TLE"}`)
	run("carol", 60, "{}", "DONE", acceptedResult)
	f.request("GET", path, "carol", nil, 404)
	check("tess", "?live=1", carol, bob)
	check("alice", "?scope=onsite", bob)
	f.exec(`UPDATE contests SET revealed_at=now() WHERE id=$1`, cid)
	check("alice", "", contests.WatchSubmission{ProblemIndex: 1, Author: "bob", Verdict: "TLE"}, carol, bob)
}
