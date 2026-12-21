package httpapi

import (
	"strings"
	"testing"

	"judge/api/internal/submissions"
)

// @ADR-0060
func TestEditorialSubmissionEmbedPostgres(t *testing.T) {
	f := newTeamTest(t, "alice", "tess")
	const (
		problem = "a0000000-0000-4000-8000-000000000001"
		other   = "a0000000-0000-4000-8000-000000000002"
		id      = "11111111-1111-4111-8111-111111111111"
		path    = "/submissions/" + id
		embed   = path + "/embed"
		scoped  = embed + "?editorial=" + problem
		line    = "::submission 0WCfTognyye34UJm92NqYz 別解"
	)
	d := scoredDraft()
	d.Editorial = line
	f.save("alice", problem, d, 200)
	f.save("alice", other, d, 200)
	f.publish("alice", other, true, 200)
	f.exec(`INSERT INTO problem_testers(problem_id,owner_id) VALUES($1,'tess')`, problem)
	f.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result,finished_at)
 VALUES($1,'tess',$2,1,'draft title','cpp17','int main(){}','{"privateDraft":true}','DONE',
 '{"verdict":"AC","cases":[{"name":"secret","cpuTimeMs":30}],"checkerLog":"secret"}',now())`, id, problem)
	f.request("GET", scoped, "", nil, 404)
	f.request("GET", "/my/submissions/"+id+"/public", "alice", nil, 200)
	f.publish("alice", problem, true, 200)
	body := f.request("GET", scoped, "", nil, 200)
	var item submissions.Embed
	f.decode(body, &item)
	if item.Source != "int main(){}" || item.Runtime != "cpp17" || item.Verdict != "AC" || item.CPUTimeMS == nil || *item.CPUTimeMS != 30 || item.ProblemID != "" || strings.Contains(body, "secret") || strings.Contains(body, "draft title") {
		t.Fatal(body)
	}
	for _, url := range []string{path, embed, embed + "?editorial=" + other, "/problems/" + problem + "/submissions/" + id} {
		f.request("GET", url, "", nil, 404)
	}
	if strings.Contains(f.request("GET", "/problems/"+problem+"/submissions", "", nil, 200), id) {
		t.Fatal("draft listed")
	}
	for _, flag := range []string{"easyTest", "generate", "validate"} {
		f.exec(`UPDATE submissions SET job=jsonb_build_object('privateDraft',true,$2::text,true) WHERE id=$1`, id, flag)
		f.request("GET", scoped, "", nil, 404)
	}
	f.exec(`UPDATE submissions SET job='{"privateDraft":true}' WHERE id=$1`, id)
	f.exec(`INSERT INTO featured_slots(scheduled_at,slot,kind,problem_id,difficulty,reveal_at) VALUES(now(),'easy','new',$1,4,now()+interval '24 hours')`, problem)
	f.request("GET", scoped, "", nil, 404)
	f.exec(`DELETE FROM featured_slots WHERE problem_id=$1`, problem)
	for _, text := range []string{
		"解説のみ", "```md\n" + line + "\n```", "<!--\n" + line + "\n-->", "    " + line,
		"~~~~\n    ~~~~\n" + line + "\n~~~~", "$$\n" + line + "\n$$", "::submission " + id + "0",
	} {
		f.exec(`UPDATE problem_drafts SET published_draft=jsonb_set(published_draft,'{editorial}',to_jsonb($2::text)) WHERE id=$1`, problem, text)
		f.request("GET", scoped, "", nil, 404)
	}
	f.exec(`UPDATE submissions SET job='{"privateDraft":false}' WHERE id=$1`, id)
	f.decode(f.request("GET", embed, "", nil, 200), &item)
	if item.ProblemID != problem || item.ContestID != "" {
		t.Fatal(item)
	}
}

// @ADR-0060
func TestContestSubmissionEmbedPostgres(t *testing.T) {
	f := newTeamTest(t, "alice")
	const (
		problem = "a0000000-0000-4000-8000-000000000001"
		contest = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	)
	id := newSubmissionID()
	d := scoredDraft()
	d.Editorial = "::submission " + id
	f.save("alice", problem, d, 200)
	f.create(contest, problem, nil)
	f.exec(`INSERT INTO submissions(id,owner_id,problem_id,contest_id,problem_version,problem_title,runtime,source,job,status,result,created_at,finished_at)
 VALUES($1,'alice',$2,$3,1,'test','cpp17','test code','{"privateDraft":false}','DONE',$4::jsonb,now()-interval '3 hours',now())`, id, problem, contest, acceptedResult)
	path := "/submissions/" + id + "/embed"
	scoped := path + "?editorial=" + problem
	f.request("GET", scoped, "", nil, 404)
	f.schedule(contest, "running")
	f.request("GET", scoped, "", nil, 404)
	f.schedule(contest, "ended")
	var item submissions.Embed
	f.decode(f.request("GET", scoped, "", nil, 200), &item)
	if item.Source != "test code" || item.ContestID != "" || item.ProblemID != "" {
		t.Fatal(item)
	}
	f.request("GET", path, "", nil, 404)
	f.exec(`UPDATE submissions SET created_at=now()-interval '90 minutes' WHERE id=$1`, id)
	f.exec(`UPDATE contests SET freeze_minutes=45 WHERE id=$1`, contest)
	f.request("GET", scoped, "", nil, 404)
	f.exec(`UPDATE contests SET revealed_at=now() WHERE id=$1`, contest)
	f.decode(f.request("GET", path, "", nil, 200), &item)
	if item.ContestID != contest || item.ProblemID != problem {
		t.Fatal(item)
	}
}
