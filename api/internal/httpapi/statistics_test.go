package httpapi

import (
	"strings"
	"testing"

	"judge/api/internal/profiles"
)

func statisticsFixture(t *testing.T) teamTest {
	f := newTeamTest(t, "alice", "bob", "carol", "dave", "erin")
	f.exec(`INSERT INTO problem_drafts(id,owner_id,draft,version,published_draft,published_version,published_at)
 SELECT gen_random_uuid(),'alice',d,1,d,1,'2024-01-01' FROM generate_series(1,3) n,
 LATERAL(SELECT jsonb_build_object('title','P'||n,'difficulty',n) d)x`)
	f.exec(`INSERT INTO problem_testers(problem_id,owner_id,created_at) SELECT id,'erin','2024-01-01' FROM problem_drafts WHERE draft->>'title'='P1'`)
	return f
}

func statsFor(t *testing.T, f teamTest, handle string) profiles.Statistics {
	t.Helper()
	stats, err := profiles.New(f.store.Pool()).Statistics(f.ctx, handle, "")
	if err != nil {
		t.Fatal(err)
	}
	return stats
}

// @ADR-0058 @ADR-0059
func TestStatisticsPostgres(t *testing.T) {
	f := statisticsFixture(t)
	f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,created_at)
 SELECT gen_random_uuid(),u,id,1,p,lang,'',job::jsonb,'DONE',result::jsonb,at::timestamptz FROM problem_drafts JOIN (VALUES
 ('bob','P1','cpp17-isolate','{"privateDraft":false}','{"verdict":"AC"}','2024-12-31 14:59Z'),
 ('bob','P1','cpp23-clang','{"privateDraft":false}','{"verdict":"AC"}','2024-12-31 15:00Z'),
 ('bob','P1','python314-local','{"privateDraft":false}','{"verdict":"AC"}','2024-12-31 15:01Z'),
 ('bob','P2','cpp17','{"privateDraft":false}','{"verdict":"WA","scoring":{"score":50,"maxScore":100}}','2025-01-02 10:00Z'),
 ('bob','P3','cpp17','{"privateDraft":false,"easyTest":true}','{"verdict":"AC"}','2025-01-02 11:00Z'),
 ('bob','P3','cpp17','{"privateDraft":true}','{"verdict":"AC"}','2025-01-02 12:00Z'),
 ('carol','P2','cpp17','{"privateDraft":false}','{"verdict":"AC"}','2025-01-01 12:00Z'),
 ('erin','P1','cpp17','{"privateDraft":false}','{"verdict":"AC"}','2025-01-01 12:00Z'),
 ('alice','P2','cpp17','{"privateDraft":false}','{"verdict":"AC"}','2025-01-01 12:00Z')
 )x(u,p,lang,job,result,at) ON draft->>'title'=p`)
	s := statsFor(t, f, "bob")
	if s.Values["solved"] != 1 || s.Values["languages"] != 2 || s.Values["longest"] != 2 || s.Values["activeDays"] != 3 || s.Values["attempted"] != 2 || s.Ranks["solved"] != 1 || len(s.Activity) != 3 || s.Activity[1].Submitted != 2 || s.Activity[1].First != 0 || s.Activity[1].Accepted != 1 {
		t.Fatalf("%+v", s)
	}
	f.exec(`INSERT INTO problem_difficulty_votes(problem_id,owner_id,difficulty) SELECT id,u,5 FROM problem_drafts CROSS JOIN unnest(ARRAY['bob','carol','dave']) u`)
	f.exec(`INSERT INTO problem_favorites(problem_id,owner_id) SELECT id,u FROM problem_drafts CROSS JOIN unnest(ARRAY['alice','bob']) u`)
	a := statsFor(t, f, "alice")
	if a.Values["received"] != 5 || a.Values["favorites"] != 3 || a.Values["solvers"] != 2 || a.Values["people"] != 2 || a.Difficulty == nil || a.Difficulty.Absolute != 3 || a.Difficulty.Count != 3 {
		t.Fatalf("%+v", a)
	}
	for _, period := range []string{"2025-01", "2025"} {
		var r profiles.Ranking
		f.decode(f.request("GET", "/rankings?metric=solved&period="+period, "", nil, 200), &r)
		if r.Total != 1 || r.Items[0].Handle != "carol" {
			t.Fatalf("%+v", r)
		}
	}
	f.request("GET", "/rankings?metric=longest&period=2025", "", nil, 400)
	f.request("GET", "/rankings?metric=solved&period=2025-13", "", nil, 400)
	f.request("GET", "/rankings?metric=bogus", "", nil, 400)
	f.request("PUT", "/my/visibility", "bob", map[string]bool{"public": true, "activity": false, "named": false}, 200)
	hidden := f.request("GET", "/users/bob/statistics", "", nil, 200)
	if strings.Contains(hidden, `"activity"`) || strings.Contains(hidden, "2024-12-31") {
		t.Fatal(hidden)
	}
	board := f.request("GET", "/rankings?metric=solved", "", nil, 200)
	if strings.Contains(board, "bob") || !strings.Contains(board, `"handle":""`) || strings.Count(board, `"rank":1`) != 2 {
		t.Fatal(board)
	}
	// Rejudging the same partial score as AC adds a solve for Bob and one more solver for P2.
	f.exec(`UPDATE submissions SET result=jsonb_set(result,'{verdict}','"AC"') WHERE owner_id='bob' AND problem_title='P2'`)
	var mine profiles.Statistics
	f.decode(f.request("GET", "/my/statistics", "bob", nil, 200), &mine)
	if mine.Values["solved"] != 2 || mine.Values["highest"] != 2 || mine.Values["longest"] != 3 || len(mine.Activity) != 3 || mine.Activity[2].First != 1 || mine.Activity[2].Accepted != 1 {
		t.Fatal(mine)
	}
	if got := statsFor(t, f, "alice"); got.Values["solvers"] != 3 || got.Values["people"] != 2 {
		t.Fatal(got)
	}
	f.exec(`UPDATE submissions SET result='{"verdict":"WA"}' WHERE owner_id='bob'`)
	if got := statsFor(t, f, "bob"); got.Values["solved"] != 0 || got.Ranks["solved"] != 0 {
		t.Fatal(got)
	}
}

// @ADR-0058
func TestFeaturedStatisticsPostgres(t *testing.T) {
	f := statisticsFixture(t)
	f.exec(`INSERT INTO featured_slots(scheduled_at,slot,kind,problem_id,difficulty,reveal_at)
 SELECT at,'easy','revival',id,2,at+interval '1 day' FROM problem_drafts CROSS JOIN generate_series('2025-01-01'::timestamptz,'2025-01-09','4 days') at
 WHERE draft->>'title'='P1'`)
	f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,created_at)
 SELECT gen_random_uuid(),'bob',problem_id,1,'P1','cpp17','','{"privateDraft":false}','DONE','{"verdict":"AC"}',scheduled_at FROM featured_slots ORDER BY scheduled_at LIMIT 2`)
	var result profiles.Ranking
	f.decode(f.request("GET", "/rankings?metric=rounds&period=2025-01", "", nil, 200), &result)
	if len(result.Items) != 3 || result.Items[2].Rank != 3 || result.Items[2].Value != 2 {
		t.Fatal(result)
	}
	for _, id := range []string{"alice", "erin", "bob"} {
		s := statsFor(t, f, id)
		if len(s.Rounds) != 3 || s.Values["roundLongest"] != s.Values["rounds"] {
			t.Fatal(s)
		}
		if id == "bob" {
			if s.Values["roundCurrent"] != 0 || s.Values["easy"] != 2 || s.Rounds[0].Easy.Result != "ac" {
				t.Fatal(s)
			}
		} else if s.Values["roundCurrent"] != 3 || s.Values["easy"] != 0 || s.Rounds[0].Easy.Result != "staff" {
			t.Fatal(s)
		}
	}
}

// @ADR-0058
func TestStatisticsFrozenTeamPostgres(t *testing.T) {
	f := statisticsFixture(t)
	f.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at,released,team_mode,freeze_minutes)
 VALUES(gen_random_uuid(),'alice','Team event','',now()-interval '3 hours',now()-interval '1 hour',true,true,30)`)
	f.exec(`INSERT INTO contest_problems(contest_id,problem_id,position,points,draft,problem_version)
 SELECT c.id,d.id,0,100,d.draft,1 FROM contests c CROSS JOIN problem_drafts d WHERE d.draft->>'title'='P1'`)
	f.exec(`INSERT INTO contest_teams(id,contest_id,name,name_key,join_code) SELECT gen_random_uuid(),id,'Team','team','12345678' FROM contests`)
	f.exec(`INSERT INTO contest_participants(contest_id,owner_id,team_id)
 SELECT contest_id,u,CASE WHEN u<>'dave' THEN id END FROM contest_teams CROSS JOIN unnest(ARRAY['bob','carol','dave']) u`)
	f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,contest_id,created_at)
 SELECT gen_random_uuid(),'bob',problem_id,1,'P1','cpp17','','{}','DONE','{"verdict":"AC"}',contest_id,now()-interval '70 minutes' FROM contest_problems`)
	if s := statsFor(t, f, "bob"); len(s.Contests) != 0 || s.Values["solved"] != 0 {
		t.Fatal(s)
	}
	f.exec(`UPDATE contests SET revealed_at=now()`)
	for _, owner := range []string{"bob", "carol"} {
		s := statsFor(t, f, owner)
		if len(s.Contests) != 1 || s.Contests[0].Rank != 1 || s.Contests[0].Participants != 2 || s.Contests[0].Score != "100" || s.Values["complete"] != 1 || (s.Values["solved"] == 1) != (owner == "bob") {
			t.Fatal(s)
		}
	}
}
