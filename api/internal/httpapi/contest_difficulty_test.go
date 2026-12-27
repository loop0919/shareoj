package httpapi

import (
	"slices"
	"testing"

	"judge/api/internal/problems"
)

// @ADR-0064
func TestContestDifficultyPostgres(t *testing.T) {
	f := newTeamTest(t, "alice", "bob", "carol")
	const (
		pid  = "d1000000-0000-4000-8000-000000000001"
		cid  = "d2000000-0000-4000-8000-000000000001"
		vote = "/my/difficulty-votes/" + pid
		path = "/contests/" + cid + "/problems/" + pid
	)
	f.problem(pid)
	f.create(cid, pid, nil)
	own := func(method, owner string, level int) {
		t.Helper()
		var got problems.DifficultyVote
		var body any
		if method == "PUT" {
			body = map[string]int{"difficulty": level}
		}
		f.decode(f.request(method, vote, owner, body, 200), &got)
		if got.Average != nil || got.Count != 0 || !slices.Equal(got.Distribution, make([]int64, 10)) {
			t.Fatalf("%s returned totals before the end: %+v", method, got)
		}
		if (level == 0) != (got.Difficulty == nil) || got.Difficulty != nil && *got.Difficulty != level {
			t.Fatalf("%s %s: want own level %d, got %+v", owner, method, level, got)
		}
	}
	f.fail("PUT", vote, "bob", map[string]int{"difficulty": 6}, 404, "problem_not_found")
	own("PUT", "alice", 3)
	f.schedule(cid, "running")
	own("PUT", "bob", 9)
	own("PUT", "bob", 7)
	own("GET", "carol", 0)
	own("GET", "alice", 3)
	own("DELETE", "bob", 0)
	own("PUT", "carol", 5)
	for _, viewer := range []string{"", "alice", "bob"} {
		url := path
		if viewer != "" {
			url = "/my" + path
		}
		var p problems.PublicProblem
		f.decode(f.request("GET", url, viewer, nil, 200), &p)
		if p.DifficultyAverage != nil || p.DifficultyVoteCount != 0 || len(p.DifficultyDistribution) != 0 {
			t.Fatalf("contest problem returned totals to %q", viewer)
		}
	}
	f.exec("UPDATE contests SET hidden_at=now() WHERE id=$1", cid)
	f.fail("GET", vote, "alice", nil, 404, "problem_not_found")
	f.fail("DELETE", vote, "carol", nil, 404, "problem_not_found")
	f.exec("UPDATE contests SET hidden_at=NULL WHERE id=$1", cid)
	f.schedule(cid, "ended")
	want := []int64{0, 0, 1, 0, 1, 0, 0, 0, 0, 0}
	for _, url := range []string{path, "/problems/" + pid} {
		var p problems.PublicProblem
		f.decode(f.request("GET", url, "", nil, 200), &p)
		if p.DifficultyAverage == nil || *p.DifficultyAverage != 4 || p.DifficultyVoteCount != 2 || !slices.Equal(p.DifficultyDistribution, want) {
			t.Fatalf("%s: unexpected results %+v", url, p)
		}
	}
	var got problems.DifficultyVote
	f.decode(f.request("GET", vote, "carol", nil, 200), &got)
	if got.Difficulty == nil || *got.Difficulty != 5 || got.Count != 2 || got.Average == nil || *got.Average != 4 || !slices.Equal(got.Distribution, want) {
		t.Fatalf("after the end: %+v", got)
	}
}
