package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// GET /stats counts the public problems as GET /problems does, and the submissions people sent as the list of one's
// own submissions shows them: sample checks and the jobs that generate or validate tests are not submissions.
func TestStatsPostgres(t *testing.T) {
	f := newFeaturedTest(t)
	submit := func(owner, problem, contest, job string) {
		t.Helper()
		f.exec(`INSERT INTO submissions(id,owner_id,problem_id,contest_id,problem_version,problem_title,runtime,source,job,status)
          VALUES($1,$2,$3,NULLIF($4,'')::uuid,1,'Stats','cpp17','source',$5,'DONE')`, newSubmissionID(), owner, problem, contest, job)
	}
	read := func() statsResponse {
		t.Helper()
		var got statsResponse
		if err := json.Unmarshal([]byte(f.request("GET", "/stats", "", nil, 200)), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	// A draft in a running contest stays private until the contest ends; the other problem is public.
	draft := f.draft("alice", 3)
	public := f.draft("alice", 3)
	f.request("PUT", "/my/problems/"+public.ID+"/publication", "alice", map[string]any{"version": public.Version, "publish": true}, 200)
	const contest = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	f.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES($1,'alice','c','d',now()-interval '1 hour',now()+interval '1 hour')`, contest)
	f.exec(`INSERT INTO contest_problems(contest_id,problem_id,position,points,draft,problem_version) SELECT $1,id,0,100,draft,version FROM problem_drafts WHERE id=$2`, contest, draft.ID)

	submit("bob", public.ID, "", `{}`)
	submit("alice", draft.ID, "", `{"privateDraft":true}`)
	submit("carol", draft.ID, contest, `{}`)
	submit("bob", public.ID, "", `{"easyTest":true}`)
	submit("alice", draft.ID, "", `{"generate":true}`)
	submit("alice", draft.ID, "", `{"validate":true}`)
	if got := read(); got != (statsResponse{Problems: 1, Submissions: 3}) {
		t.Fatalf("stats: %+v", got)
	}

	// The counts are kept for a while, so a burst of reads does not count the submissions again.
	submit("bob", public.ID, "", `{}`)
	if got := read(); got != (statsResponse{Problems: 1, Submissions: 3}) {
		t.Fatalf("stats within the cache period: %+v", got)
	}
}

func TestStatsWithoutDatabase(t *testing.T) {
	h := newHandler(AuthConfig{}, handlerDependencies{Verifier: staticVerifier{}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/stats", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"error":"database_unavailable"`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestStatsCache(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	c := &statsCache{ttl: 5 * time.Minute, now: func() time.Time { return now }}
	loads := 0
	result := statsResponse{Problems: 1, Submissions: 10}
	var failure error
	load := func(context.Context) (statsResponse, error) {
		loads++
		return result, failure
	}
	get := func(want statsResponse, wantLoads int) {
		t.Helper()
		got, err := c.get(context.Background(), load)
		if err != nil || got != want || loads != wantLoads {
			t.Fatalf("got %+v %v after %d loads, want %+v after %d", got, err, loads, want, wantLoads)
		}
	}

	get(statsResponse{Problems: 1, Submissions: 10}, 1)
	result.Submissions = 11
	now = now.Add(5*time.Minute - time.Second)
	get(statsResponse{Problems: 1, Submissions: 10}, 1)
	now = now.Add(time.Second)
	get(statsResponse{Problems: 1, Submissions: 11}, 2)

	// A failed count is not kept: the next read counts again.
	now = now.Add(5 * time.Minute)
	failure = errors.New("database down")
	if _, err := c.get(context.Background(), load); err == nil || loads != 3 {
		t.Fatalf("failure: %v after %d loads", err, loads)
	}
	failure = nil
	result.Submissions = 12
	get(statsResponse{Problems: 1, Submissions: 12}, 4)
}
