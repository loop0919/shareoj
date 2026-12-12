package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"judge/api/internal/contests"
	"judge/api/internal/images"
	"judge/api/internal/notifications"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/submissions"
	"judge/api/internal/testdb"
	"judge/api/internal/testfiles"
)

func TestDraftTestCaseLimits(t *testing.T) {
	draft := problems.Draft{TimeLimitMS: "2000", MemoryLimitMB: "512"}
	file := &problems.TestFile{ID: "11111111-1111-4111-8111-111111111111", Size: 16 << 20, SHA256: strings.Repeat("a", 64)}
	atSetLimit := make([]problems.TestCase, 16)
	for i := range atSetLimit {
		atSetLimit[i] = problems.TestCase{InputFile: file, OutputFile: file}
	}
	for _, tc := range []struct {
		name  string
		cases []problems.TestCase
		valid bool
	}{
		{"legacy", nil, true},
		{"empty input and output", []problems.TestCase{{}}, true},
		{"at case limit", make([]problems.TestCase, 100), true},
		{"over case limit", make([]problems.TestCase, 101), false},
		{"byte limit", []problems.TestCase{{Input: strings.Repeat("あ", 22000)}}, false},
		{"16 MiB file", []problems.TestCase{{InputFile: &problems.TestFile{ID: "11111111-1111-4111-8111-111111111111", Size: 16 << 20, SHA256: strings.Repeat("a", 64)}}}, true},
		{"over 16 MiB file", []problems.TestCase{{InputFile: &problems.TestFile{ID: "11111111-1111-4111-8111-111111111111", Size: 16<<20 + 1, SHA256: strings.Repeat("a", 64)}}}, false},
		{"file and inline data", []problems.TestCase{{Input: "x", InputFile: &problems.TestFile{ID: "11111111-1111-4111-8111-111111111111", Size: 1, SHA256: strings.Repeat("a", 64)}}}, false},
		{"at test set limit", atSetLimit, true},
		{"over test set limit", append(atSetLimit, problems.TestCase{Input: "x"}), false},
		{"NUL", []problems.TestCase{{Output: "\x00"}}, false},
		{"named case", []problems.TestCase{{Name: "最大値のケース"}}, true},
		{"long name", []problems.TestCase{{Name: strings.Repeat("あ", 65)}}, false},
		{"duplicate name", []problems.TestCase{{Name: "sample"}, {Name: " sample "}}, false},
		{"blank name", []problems.TestCase{{Name: "   "}}, false},
		{"control in name", []problems.TestCase{{Name: "a\nb"}}, false},
		{"total limit", []problems.TestCase{{Input: strings.Repeat("x", 65536), Output: strings.Repeat("x", 65536)}, {Input: strings.Repeat("x", 65536), Output: strings.Repeat("x", 65536)}, {Input: "x"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft.TestCases = tc.cases
			if validDraft(draft) != tc.valid {
				t.Fatal("unexpected validation result")
			}
		})
	}
}

func TestDraftMemoryLimit(t *testing.T) {
	for memory, valid := range map[string]bool{"0": false, "1": true, "63": true, "64": true, "512": true, "513": false, "1024": false, "invalid": false} {
		draft := problems.Draft{TimeLimitMS: "2000", MemoryLimitMB: memory}
		if actual := validDraft(draft); actual != valid {
			t.Errorf("memory %s: got valid=%v, want %v", memory, actual, valid)
		}
	}
}

func TestDraftEditorialLimit(t *testing.T) {
	draft := problems.Draft{TimeLimitMS: "2000", MemoryLimitMB: "512", Editorial: strings.Repeat("あ", 100000)}
	if !validDraft(draft) {
		t.Fatal("editorial at character limit should be valid")
	}
	draft.Editorial += "あ"
	if validDraft(draft) {
		t.Fatal("editorial over character limit should be invalid")
	}
	draft.Editorial = "解説\x00"
	if validDraft(draft) {
		t.Fatal("editorial containing NUL should be invalid")
	}
}

func TestDraftCaseLimitIndependentOfTL(t *testing.T) {
	for _, tl := range []int{100, 1000, 2000, 2300, 5000} {
		for _, extra := range []int{0, 1} {
			count := 100 + extra
			t.Run(fmt.Sprintf("%dms/%dcases", tl, count), func(t *testing.T) {
				draft := problems.Draft{TimeLimitMS: fmt.Sprint(tl), MemoryLimitMB: "512", TestCases: make([]problems.TestCase, count)}
				if validDraft(draft) != (extra == 0) {
					t.Fatal("unexpected case limit validation")
				}
			})
		}
	}
}

// @ADR-0032
// @ADR-0054
func TestSubmissionsPostgres(t *testing.T) {
	dsn := testdb.URL(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	schema := fmt.Sprintf("test_submissions_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`) }()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	store, err := problems.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Pool().Exec(ctx, `INSERT INTO user_profiles(owner_id,handle) VALUES ('alice','alice'),('bob','bob')`); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-1111-4111-8111-111111111111"
	_, err = store.Save(ctx, "alice", id, 0, problems.Draft{Title: "A+B", Markdown: "Add", TimeLimitMS: "2000", MemoryLimitMB: "512", TestCases: []problems.TestCase{{Input: "1 2", Output: "3", IsSample: true}}})
	if err != nil {
		t.Fatal(err)
	}
	published, err := store.Publish(ctx, "alice", id, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	f := newSigningFixture(t)
	queue := &submissions.Store{Pool: store.Pool()}
	image := "sha256:" + strings.Repeat("a", 64)
	if configured := os.Getenv("TEST_JUDGE_CPP_IMAGE"); configured != "" {
		data, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format={{.Id}}", configured).Output()
		if err != nil {
			t.Fatal(err)
		}
		image = strings.TrimSpace(string(data))
	}
	h := newHandler(AuthConfig{}, handlerDependencies{Store: store, Contests: &contests.Store{Pool: store.Pool()}, Images: &images.Store{Pool: store.Pool()}, Notifications: &notifications.Store{Pool: store.Pool()}, Profiles: profiles.New(store.Pool()), Submissions: queue, JudgeImage: image, JudgeRuntime: "cpp17-local", Verifier: newCognitoVerifier(f.server.URL, "client")})
	request := func(method, path, owner, body string, want int) string {
		t.Helper()
		// These fixture scenarios represent independent judging sessions.
		if method == "POST" && path == "/my/submissions" {
			if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET created_at=clock_timestamp()-interval '61 seconds' WHERE created_at>clock_timestamp()-interval '60 seconds'`); err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if owner != "" {
			r.Header.Set("Authorization", "Bearer "+f.token(t, owner, nil))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("private response cacheable")
		}
		return w.Body.String()
	}
	t.Run("account rate limit", func(t *testing.T) {
		body := `{"problemId":"` + id + `","runtime":"cpp17","source":"source"}`
		token := f.token(t, "alice", nil)
		codes := make(chan int, 8)
		for i := 0; i < 8; i++ {
			go func() {
				r := httptest.NewRequest("POST", "/my/submissions", strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code == 429 && (w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "submission_rate_limited")) {
					codes <- 0
					return
				}
				codes <- w.Code
			}()
		}
		accepted, limited := 0, 0
		for i := 0; i < 8; i++ {
			switch code := <-codes; code {
			case 202:
				accepted++
			case 429:
				limited++
			default:
				t.Fatalf("unexpected status: %d", code)
			}
		}
		if accepted != 2 || limited != 6 {
			t.Fatalf("accepted=%d limited=%d", accepted, limited)
		}
		if _, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "bob", ID: newSubmissionID(), ProblemID: id, Source: "source", Image: image, Runtime: "cpp17-local"}); err != nil {
			t.Fatal(err)
		}
		// Only one slot expires: accept one more, filling the normal quota again.
		if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET created_at=clock_timestamp()-interval '61 seconds' WHERE id=(SELECT id FROM submissions WHERE owner_id='alice' ORDER BY created_at LIMIT 1)`); err != nil {
			t.Fatal(err)
		}
		if _, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: id, Source: "source", Image: image, Runtime: "cpp17-local"}); err != nil {
			t.Fatal(err)
		}
		var limitedErr *submissions.RateLimitError
		authoring := func(i int) error {
			_, err := queue.CreateGeneration(ctx, submissions.GenerationInput{RunInput: submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: id, Source: "source", Runtime: "cpp17-local"}, ProblemVersion: published.Version, Job: submissions.Job{Generate: i%2 == 0, Validate: i%2 == 1}})
			return err
		}
		// A full normal quota leaves all three authoring slots, shared by generation and validation.
		for i := 0; i < 4; i++ {
			err := authoring(i)
			if i < 3 && err != nil {
				t.Fatal(i, err)
			}
			if i == 3 && !errors.As(err, &limitedErr) {
				t.Fatalf("authoring quota: %v", err)
			}
		}
		// Full normal and authoring quotas leave all three sample slots available.
		for i := 0; i < 4; i++ {
			_, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: id, Source: "source", Image: image, Runtime: "cpp17-local", EasyTest: true})
			if i < 3 && err != nil {
				t.Fatal(err)
			}
			if i == 3 && !errors.As(err, &limitedErr) {
				t.Fatalf("sample quota: %v", err)
			}
		}
		// All quotas last 60 seconds: still full at 50 seconds, open again at 61.
		if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET created_at=clock_timestamp()-interval '50 seconds' WHERE owner_id='alice'`); err != nil {
			t.Fatal(err)
		}
		if _, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: id, Source: "source", Image: image, Runtime: "cpp17-local"}); !errors.As(err, &limitedErr) || limitedErr.RetryAfter < 1 || limitedErr.RetryAfter > 10 {
			t.Fatalf("normal quota: %v", err)
		}
		if err := authoring(0); !errors.As(err, &limitedErr) || limitedErr.RetryAfter < 1 || limitedErr.RetryAfter > 10 {
			t.Fatalf("authoring quota: %v", err)
		}
		if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET created_at=clock_timestamp()-interval '61 seconds' WHERE owner_id='alice'`); err != nil {
			t.Fatal(err)
		}
		// Authoring runs never take the slots of submissions or sample runs.
		for i := 0; i < 3; i++ {
			if err := authoring(i); err != nil {
				t.Fatal(i, err)
			}
		}
		for _, easyTest := range []bool{true, false} {
			if _, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: id, Source: "source", Image: image, Runtime: "cpp17-local", EasyTest: easyTest}); err != nil {
				t.Fatal(easyTest, err)
			}
		}
		if _, err := store.Pool().Exec(ctx, `DELETE FROM submissions`); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := store.Pool().Exec(ctx, `UPDATE problem_drafts SET draft=jsonb_set(draft,'{testCases,0,isSample}','false'),published_draft=jsonb_set(published_draft,'{testCases,0,isSample}','false') WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	// Easy Test uses explicit flags regardless of names, preserves order, and never enters submission history.
	const easyProblem = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	_, err = store.Save(ctx, "alice", easyProblem, 0, problems.Draft{Title: "Easy", TimeLimitMS: "2000", MemoryLimitMB: "512", TestCases: []problems.TestCase{
		{Name: "example.txt", IsSample: true, Input: "2", Output: "2"}, {Name: "sampleX1"}, {Name: "hidden"}, {Name: "sample_1", IsSample: true, Input: "1", Output: "1"}, {Name: "sample_unchecked"}, {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	easyBody := `{"problemId":"` + easyProblem + `","runtime":"cpp17","source":"source","easyTest":true}`
	request("POST", "/my/submissions", "bob", easyBody, 409)
	request("POST", "/my/submissions", "alice", strings.TrimSuffix(easyBody, "}")+`,"generation":{"mode":"input","start":1,"count":1}}`, 400)
	request("POST", "/my/submissions", "alice", strings.Replace(easyBody, easyProblem, id, 1), 409)
	var easy submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", easyBody, 202)), &easy); err != nil || !easy.EasyTest {
		t.Fatalf("easy test: %+v %v", easy, err)
	}
	var rawJob []byte
	if err := store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, easy.ID).Scan(&rawJob); err != nil {
		t.Fatal(err)
	}
	var easyJob submissions.Job
	if err := json.Unmarshal(rawJob, &easyJob); err != nil || !easyJob.EasyTest || len(easyJob.Cases) != 2 || easyJob.Cases[0].Name != "example.txt" || easyJob.Cases[1].Name != "sample_1" {
		t.Fatalf("wrong sample selection: %s %v", rawJob, err)
	}
	if got := request("GET", "/my/submissions", "alice", "", 200); strings.Contains(got, easy.ID) {
		t.Fatal("easy test in submission history")
	}
	request("GET", "/my/submissions/"+easy.ID, "alice", "", 200)
	request("GET", "/my/submissions/"+easy.ID, "bob", "", 404)
	// Remove this queued test so the existing worker assertions below retain their ordering.
	if _, err := store.Pool().Exec(ctx, `DELETE FROM submissions WHERE id=$1`, easy.ID); err != nil {
		t.Fatal(err)
	}
	body := `{"problemId":"` + id + `","runtime":"cpp17-local","source":"// 日本語😀\n#include <cstdio>\nint main(){puts(\"3\");}"}`
	request("POST", "/my/submissions", "", body, 401)
	request("POST", "/my/submissions", "alice", strings.Replace(body, "cpp17-local", "python", 1), 400)
	request("POST", "/my/submissions", "alice", strings.TrimSuffix(body, "}")+`,"owner_id":"bob"}`, 400)
	request("POST", "/my/submissions", "alice", strings.Replace(body, "// 日本語😀", strings.Repeat("/", 128<<10), 1), 400)
	// encoding/json escapes every "<" to six bytes; the largest source must still reach validation.
	escaped, _ := json.Marshal(map[string]string{"problemId": id, "runtime": "python", "source": strings.Repeat("<", 128<<10)})
	request("POST", "/my/submissions", "alice", string(escaped), 400)
	var item submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", body, 202)), &item); err != nil {
		t.Fatal(err)
	}
	request("GET", "/my/submissions/"+item.ID, "bob", "", 404)
	if got := request("GET", "/my/submissions", "bob", "", 200); strings.Contains(got, item.ID) {
		t.Fatal("owner leaked")
	}
	if got := request("GET", "/my/submissions", "alice", "", 200); strings.Contains(got, "int main") {
		t.Fatal("list leaked source")
	}
	for _, path := range []string{"/my/submissions", "/problems/" + id + "/submissions"} {
		var list struct {
			Items []submissions.Submission `json:"items"`
		}
		raw := request("GET", path, "alice", "", 200)
		if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list.Items) != 1 {
			t.Fatalf("submission list: %s %v", raw, err)
		}
		if list.Items[0].SourceBytes != len(item.Source) || list.Items[0].Source != "" || !strings.Contains(raw, `"sourceBytes":`) {
			t.Fatalf("list must expose UTF-8 byte size without source: %s", raw)
		}
	}
	// Conditions work inside what the viewer sees: a draft run stays out of the guest's list when its submitter or its
	// verdict is named, and shows to its submitter. A judged copy of the run makes the verdict condition meaningful.
	judged := newSubmissionID()
	if _, err := store.Pool().Exec(ctx, `INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,result)
 SELECT $1,owner_id,problem_id,problem_version,problem_title,runtime,source,job||'{"privateDraft":true}','DONE','{"verdict":"AC","passed":1,"total":1}' FROM submissions WHERE id=$2`, judged, item.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path, owner, query string
		visible            bool
	}{
		{"/problems/" + id + "/submissions", "", "user=alice", false},
		{"/problems/" + id + "/submissions", "", "verdict=AC", false},
		{"/my/problems/" + id + "/submissions", "bob", "user=alice&verdict=AC", false},
		{"/my/problems/" + id + "/submissions", "alice", "user=alice&verdict=AC", true},
	} {
		if got := request("GET", c.path+"?"+c.query, c.owner, "", 200); strings.Contains(got, judged) != c.visible {
			t.Fatalf("%s?%s as %q: %s", c.path, c.query, c.owner, got)
		}
	}
	if _, err := store.Pool().Exec(ctx, `DELETE FROM submissions WHERE id=$1`, judged); err != nil {
		t.Fatal(err)
	}
	// The same UI language selects a pinned cloud runtime, never the local worker.
	localHandler := h
	dispatches := 0
	h = newHandler(AuthConfig{}, handlerDependencies{Store: store, Contests: &contests.Store{Pool: store.Pool()}, Images: &images.Store{Pool: store.Pool()}, Notifications: &notifications.Store{Pool: store.Pool()}, Profiles: profiles.New(store.Pool()), Submissions: queue, JudgeImage: image, JudgeRuntime: "cpp17-isolate", Verifier: newCognitoVerifier(f.server.URL, "client"), DispatchJudge: func(ctx context.Context) error {
		dispatches++
		var count int
		if err := store.Pool().QueryRow(ctx, `SELECT count(*) FROM submissions WHERE runtime='cpp17-isolate' AND status='QUEUED'`).Scan(&count); err != nil || count != 1 {
			t.Fatalf("wake-up before durable commit: %d %v", count, err)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Second {
			t.Fatal("unbounded dispatch")
		}
		return fmt.Errorf("simulated dispatch outage")
	}})
	request("POST", "/my/submissions", "alice", body, 400)
	var cloud submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", strings.Replace(body, "cpp17-local", "cpp17", 1), 202)), &cloud); err != nil || cloud.Runtime != "cpp17-isolate" {
		t.Fatalf("cloud runtime not pinned: %+v %v", cloud, err)
	}
	request("POST", "/my/submissions", "alice", strings.Replace(body, "cpp17-local", "c23-gcc-isolate", 1), 400)
	if dispatches != 1 {
		t.Fatalf("dispatches=%d; accepted submission must wake once, rejected ones never", dispatches)
	}
	h = newHandler(AuthConfig{}, handlerDependencies{Store: store, Contests: &contests.Store{Pool: store.Pool()}, Images: &images.Store{Pool: store.Pool()}, Notifications: &notifications.Store{Pool: store.Pool()}, Profiles: profiles.New(store.Pool()), Submissions: queue, JudgeImage: image, JudgeRuntime: "cpp17-isolate", JudgeEnabledRuntimes: "cpp17,c23-gcc", Verifier: newCognitoVerifier(f.server.URL, "client")})
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", strings.Replace(body, "cpp17-local", "c23-gcc", 1), 202)), &cloud); err != nil || cloud.Runtime != "c23-gcc-isolate" {
		t.Fatalf("C runtime not pinned: %+v %v", cloud, err)
	}
	request("POST", "/my/submissions", "alice", strings.Replace(body, "cpp17-local", "java24", 1), 400)
	// Published memory limits must survive both normal and sample cloud submissions.
	if _, err := store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=jsonb_set(published_draft,'{testCases,0,isSample}','true') WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for _, memory := range []int{0, 513, 1, 64, 315, 512} {
		if _, err := store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=jsonb_set(published_draft,'{memoryLimitMb}',to_jsonb($2::text)) WHERE id=$1`, id, fmt.Sprint(memory)); err != nil {
			t.Fatal(err)
		}
		for _, sample := range []bool{false, true} {
			input := fmt.Sprintf(`{"problemId":%q,"runtime":"c23-gcc","source":"int main(){}","easyTest":%t}`, id, sample)
			if memory < 1 || memory > 512 {
				request("POST", "/my/submissions", "alice", input, 409)
				continue
			}
			var accepted submissions.Submission
			if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", input, 202)), &accepted); err != nil {
				t.Fatal(err)
			}
			var pinnedMemory int
			if err := store.Pool().QueryRow(ctx, `SELECT (job->>'memoryLimitMb')::int FROM submissions WHERE id=$1`, accepted.ID).Scan(&pinnedMemory); err != nil || pinnedMemory != memory {
				t.Fatalf("memory limit was not pinned: got %d, want %d: %v", pinnedMemory, memory, err)
			}
		}
	}
	if _, err := store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=jsonb_set(published_draft,'{testCases,0,isSample}','false') WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	h = localHandler
	// Saved changes update future judging without changing accepted submissions or exposing hidden tests.
	changed := published.Draft
	changed.TestCases = []problems.TestCase{{Input: "secret-input", Output: "999"}}
	updated, err := store.Save(ctx, "alice", id, published.Version, changed)
	if err != nil {
		t.Fatal(err)
	}
	public, err := store.PublicGet(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	publicJSON, _ := json.Marshal(public)
	if strings.Contains(string(publicJSON), "testCases") || strings.Contains(string(publicJSON), "secret-input") {
		t.Fatal("public API leaked tests")
	}
	claimed, job, err := queue.Claim(ctx)
	if err != nil || claimed.ID != item.ID || job.Cases[0].Output != "3\n" || job.TimeLimitMS != 2000 {
		t.Fatalf("claim: %+v %+v %v", claimed, job, err)
	}
	if _, _, err = queue.Claim(ctx); err != pgx.ErrNoRows {
		t.Fatal("job claimed twice", err)
	}
	result := submissions.Result{Verdict: "AC", Passed: 1, Total: 1}
	if os.Getenv("TEST_JUDGE_CPP_IMAGE") != "" {
		result = submissions.Judge(ctx, claimed.Source, job)
		if result.Verdict != "AC" {
			t.Fatalf("real C++ submission: %+v", result)
		}
	}
	if err := queue.Finish(ctx, item.ID, result); err != nil {
		t.Fatal(err)
	}
	if err := queue.Finish(ctx, item.ID, submissions.Result{Verdict: "WA"}); err != nil {
		t.Fatal(err)
	}
	got := request("GET", "/my/submissions/"+item.ID, "alice", "", 200)
	// The author sees each case's verdict, never the job's test data.
	if !strings.Contains(got, `"verdict":"AC"`) || strings.Contains(got, `"input"`) {
		t.Fatal(got)
	}
	// Saving is sufficient for subsequent submissions to use the new cases.
	var before submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", body, 202)), &before); err != nil {
		t.Fatal(err)
	}
	_, savedJob, err := queue.Claim(ctx)
	if err != nil || savedJob.Cases[0].Output != "999\n" {
		t.Fatalf("saved tests not used: %+v %v", savedJob, err)
	}
	if _, err := store.Publish(ctx, "alice", id, updated.Version, true); err != nil {
		t.Fatal(err)
	}
	request("POST", "/my/submissions", "alice", body, 202)
	_, newJob, err := queue.Claim(ctx)
	if err != nil || newJob.Cases[0].Output != "999\n" {
		t.Fatalf("published tests not used: %+v %v", newJob, err)
	}
	current, err := store.Get(ctx, "alice", id)
	if err != nil {
		t.Fatal(err)
	}

	// A published set over the case limit cannot enqueue a job.
	for _, tc := range []struct{ tl, count, status int }{{100, 101, 409}, {5000, 100, 202}} {
		data, err := json.Marshal(problems.Draft{Title: "Budget", TimeLimitMS: fmt.Sprint(tc.tl), MemoryLimitMB: "512", TestCases: make([]problems.TestCase, tc.count)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=$2 WHERE id=$1`, id, data); err != nil {
			t.Fatal(err)
		}
		request("POST", "/my/submissions", "alice", body, tc.status)
	}
	current.Draft.TestCases = nil
	saved, err := store.Save(ctx, "alice", id, current.Version, current.Draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(ctx, "alice", id, saved.Version, true); err != nil {
		t.Fatal(err)
	}
	request("POST", "/my/submissions", "alice", body, 409)

	// Generation works without published tests and remains scoped to the draft owner.
	generation := strings.TrimSuffix(body, "}") + `,"generation":{"mode":"input","start":7,"count":2}}`
	request("POST", "/my/submissions", "bob", generation, 404)
	for _, invalid := range []string{
		strings.Replace(generation, `"count":2`, `"count":0`, 1),
		strings.Replace(generation, `"start":7`, `"start":2147483647`, 1),
		strings.Replace(generation, `"mode":"input"`, `"mode":"output"`, 1),
	} {
		request("POST", "/my/submissions", "alice", invalid, 400)
	}
	var generated submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", generation, 202)), &generated); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, generated.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var generationJob submissions.Job
	if json.Unmarshal(raw, &generationJob) != nil || !generationJob.Generate || len(generationJob.Cases) != 2 || generationJob.Cases[0].Input != "7\n" || generationJob.Cases[1].Input != "8\n" {
		t.Fatalf("generation job: %s", raw)
	}
	if got := request("GET", "/my/submissions", "alice", "", 200); strings.Contains(got, generated.ID) {
		t.Fatal("generation appeared in submission history")
	}
	request("GET", "/my/submissions/"+generated.ID, "bob", "", 404)
	current, err = store.Get(ctx, "alice", id)
	if err != nil {
		t.Fatal(err)
	}
	current.Draft.TestCases = []problems.TestCase{{Input: " 1  2\n", Output: "secret"}}
	if _, err = store.Save(ctx, "alice", id, current.Version, current.Draft); err != nil {
		t.Fatal(err)
	}
	generation = strings.Replace(generation, `"mode":"input","start":7,"count":2`, `"mode":"output","start":1,"count":1`, 1)
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", generation, 202)), &generated); err != nil {
		t.Fatal(err)
	}
	if err := store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, generated.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &generationJob) != nil || generationJob.Cases[0].Input != " 1  2\n" || generationJob.Cases[0].Output != "" {
		t.Fatalf("output generation job: %s", raw)
	}

	validation := strings.Replace(generation, `"mode":"output"`, `"mode":"validation"`, 1)
	request("POST", "/my/submissions", "bob", validation, 404)
	request("POST", "/my/submissions", "alice", strings.Replace(validation, `"start":1`, `"start":2`, 1), 400)
	var validated submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", validation, 202)), &validated); err != nil {
		t.Fatal(err)
	}
	var validationRaw []byte
	if err := store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, validated.ID).Scan(&validationRaw); err != nil {
		t.Fatal(err)
	}
	var validationJob submissions.Job
	if json.Unmarshal(validationRaw, &validationJob) != nil || !validationJob.Validate || validationJob.Generate || len(validationJob.Cases) != 1 || validationJob.Cases[0].Input != " 1  2\n" || validationJob.Cases[0].Output != "" || validationJob.Cases[0].OutputFile != nil {
		t.Fatalf("validation job: %s", validationRaw)
	}
	if strings.Contains(request("GET", "/my/submissions", "alice", "", 200), validated.ID) {
		t.Fatal("validation appeared in submission history")
	}
	if generationJob.GenerationBaseBytes != int64(len(" 1  2\n")) {
		t.Fatalf("replaced output still counted: %+v", generationJob)
	}
	if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET status='RUNNING' WHERE id=$1`, generated.ID); err != nil {
		t.Fatal(err)
	}
	file := problems.TestFile{ID: "44444444-4444-4444-8444-444444444444", Size: 16 << 20, SHA256: strings.Repeat("a", 64), Key: testfiles.GenerationPrefix("bob", id) + "44444444-4444-4444-8444-444444444444", Version: "generated-version"}
	generatedResult := submissions.Result{Verdict: "AC", Passed: 1, Total: 1, Cases: []submissions.CaseResult{{Verdict: "AC", OutputFile: &file}}}
	if err = queue.Finish(ctx, generated.ID, generatedResult); err == nil {
		t.Fatal("cross-owner generated file registered")
	}
	file.Key = testfiles.GenerationPrefix("alice", id) + file.ID
	// A result cannot bypass the complete set budget even if the worker is wrong.
	if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET job=jsonb_set(job,'{generationBaseBytes}',to_jsonb($2::bigint)) WHERE id=$1`, generated.ID, int64(submissions.GenerationOutputLimit)-(16<<20)+1); err != nil {
		t.Fatal(err)
	}
	if err = queue.Finish(ctx, generated.ID, generatedResult); err == nil {
		t.Fatal("over-budget generated file registered")
	}
	if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET job=jsonb_set(job,'{generationBaseBytes}',to_jsonb($2::bigint)) WHERE id=$1`, generated.ID, int64(submissions.GenerationOutputLimit)-(16<<20)); err != nil {
		t.Fatal(err)
	}
	if err = queue.Finish(ctx, generated.ID, generatedResult); err != nil {
		t.Fatal(err)
	}
	if err = queue.Finish(ctx, generated.ID, generatedResult); err != nil {
		t.Fatal("duplicate result not ignored", err)
	}
	got = request("GET", "/my/submissions/"+generated.ID, "alice", "", 200)
	if strings.Contains(got, "generated-version") || strings.Contains(got, "test-files/") || !strings.Contains(got, `"size":16777216`) {
		t.Fatal("invalid generated reference response", got)
	}
	var pinned string
	var ready bool
	if err = store.Pool().QueryRow(ctx, `SELECT upload_version_id,ready FROM test_files WHERE id=$1 AND owner_id='alice'`, file.ID).Scan(&pinned, &ready); err != nil || pinned != "generated-version" || ready {
		t.Fatal("generated file skipped validation", pinned, ready, err)
	}

	// Unpublished problems are judgeable only by their owner, with immutable inputs.
	const privateID = "55555555-5555-4555-8555-555555555555"
	privateDraft := problems.Draft{Title: "Private", Markdown: "Private statement", TimeLimitMS: "1000", MemoryLimitMB: "512", TestCases: []problems.TestCase{{Input: "private-input", Output: "private-output"}}}
	privateProblem, err := store.Save(ctx, "alice", privateID, 0, privateDraft)
	if err != nil {
		t.Fatal(err)
	}
	privateBody := strings.Replace(body, id, privateID, 1)
	request("GET", "/problems/"+privateID, "", "", 404)
	request("GET", "/my/problems/"+privateID, "bob", "", 404)
	request("GET", "/my/problems/"+privateID, "alice", "", 200)
	request("POST", "/my/submissions", "", privateBody, 401)
	request("POST", "/my/submissions", "bob", privateBody, 409)
	var privateItem submissions.Submission
	if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", privateBody, 202)), &privateItem); err != nil {
		t.Fatal(err)
	}
	if privateItem.ProblemVersion != privateProblem.Version {
		t.Fatal("draft version not pinned")
	}
	privateDraft.TestCases[0].Output = "changed"
	if _, err := store.Save(ctx, "alice", privateID, privateProblem.Version, privateDraft); err != nil {
		t.Fatal(err)
	}
	var privateRaw []byte
	if err := store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, privateItem.ID).Scan(&privateRaw); err != nil {
		t.Fatal(err)
	}
	var privateJob submissions.Job
	if json.Unmarshal(privateRaw, &privateJob) != nil || privateJob.Cases[0].Output != "private-output\n" || privateJob.TimeLimitMS != 1000 {
		t.Fatalf("private snapshot: %s", privateRaw)
	}
	currentPrivate, err := store.Get(ctx, "alice", privateID)
	if err != nil {
		t.Fatal(err)
	}
	currentPrivate.Draft.TestCases = nil
	if _, err := store.Save(ctx, "alice", privateID, currentPrivate.Version, currentPrivate.Draft); err != nil {
		t.Fatal(err)
	}
	request("POST", "/my/submissions", "alice", privateBody, 409)

	// Checker source and language are pinned with the selected problem version.
	const checkerID = "77777777-7777-4777-8777-777777777777"
	checkerDraft := problems.Draft{Title: "Checker", Markdown: "Construct", TimeLimitMS: "1000", MemoryLimitMB: "512", Checker: &problems.Generator{Runtime: "cpp17", Source: "checker-original"}, TestCases: []problems.TestCase{{Input: "10", Output: ""}}}
	cp, err := store.Save(ctx, "alice", checkerID, 0, checkerDraft)
	if err != nil {
		t.Fatal(err)
	}
	checkerBody := strings.Replace(body, id, checkerID, 1)
	var cs submissions.Submission
	if err = json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", checkerBody, 202)), &cs); err != nil {
		t.Fatal(err)
	}
	checkerDraft.Checker = &problems.Generator{Runtime: "python314", Source: "assert True"}
	cp, err = store.Save(ctx, "alice", checkerID, cp.Version, checkerDraft)
	if err != nil {
		t.Fatal(err)
	}
	var checkerRaw []byte
	if err = store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, cs.ID).Scan(&checkerRaw); err != nil {
		t.Fatal(err)
	}
	var pinnedChecker submissions.Job
	if json.Unmarshal(checkerRaw, &pinnedChecker) != nil || pinnedChecker.Checker == nil || pinnedChecker.Checker.Source != "checker-original" || pinnedChecker.Checker.Runtime != "cpp17" {
		t.Fatalf("checker changed: %s", checkerRaw)
	}
	request("POST", "/my/submissions", "alice", checkerBody, 409) // Python is not published locally.
	request("PUT", "/my/problems/"+checkerID+"/publication", "alice", fmt.Sprintf(`{"version":%d,"publish":true}`, cp.Version), 400)
	h = newHandler(AuthConfig{}, handlerDependencies{Store: store, Contests: &contests.Store{Pool: store.Pool()}, Images: &images.Store{Pool: store.Pool()}, Notifications: &notifications.Store{Pool: store.Pool()}, Submissions: queue, JudgeImage: image, JudgeRuntime: "cpp17-isolate", JudgeEnabledRuntimes: "cpp17,python314", Verifier: newCognitoVerifier(f.server.URL, "client")})
	checkerBody = strings.Replace(checkerBody, "cpp17-local", "cpp17", 1)
	request("POST", "/my/submissions", "alice", checkerBody, 202)
	cp, err = store.Publish(ctx, "alice", checkerID, cp.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	checkerDraft.Checker = &problems.Generator{Runtime: "python314", Source: "assert 1 == 1"}
	if _, err = store.Save(ctx, "alice", checkerID, cp.Version, checkerDraft); err != nil {
		t.Fatal(err)
	}
	publicChecker := request("GET", "/problems/"+checkerID, "", "", 200)
	if !strings.Contains(publicChecker, `"specialJudge":true`) || strings.Contains(publicChecker, "assert") {
		t.Fatal(publicChecker)
	}
	for _, submitter := range []string{"alice", "bob"} {
		if err = json.Unmarshal([]byte(request("POST", "/my/submissions", submitter, checkerBody, 202)), &cs); err != nil {
			t.Fatal(err)
		}
		if err = store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, cs.ID).Scan(&checkerRaw); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(checkerRaw), "assert 1 == 1") {
			t.Fatal("saved checker not pinned")
		}
		if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET status='DONE',result='{"verdict":"WA","passed":0,"total":1,"checkerLog":"private-checker-diagnostic"}' WHERE id=$1`, cs.ID); err != nil {
			t.Fatal(err)
		}
		detail := request("GET", "/my/submissions/"+cs.ID, submitter, "", 200)
		if strings.Contains(detail, "private-checker-diagnostic") != (submitter == "alice") {
			t.Fatal("checker diagnostic authorization", detail)
		}
		if strings.Contains(request("GET", "/my/submissions", submitter, "", 200), "private-checker-diagnostic") {
			t.Fatal("checker diagnostic leaked through list")
		}
	}

	const interactiveID = "88888888-8888-4888-8888-888888888888"
	draft := problems.Draft{Title: "Interactive", Markdown: "Protocol", TimeLimitMS: "1000", MemoryLimitMB: "512", Interactor: &problems.Generator{Runtime: "python314", Source: "private-interactor"}, TestCases: []problems.TestCase{{Input: "secret", Output: ""}}}
	ip, err := store.Save(ctx, "alice", interactiveID, 0, draft)
	if err != nil {
		t.Fatal(err)
	}
	ibody := strings.Replace(checkerBody, checkerID, interactiveID, 1)
	// Draft submissions pin the same interactor and cases before subsequent edits.
	var isub submissions.Submission
	if err = json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", ibody, 202)), &isub); err != nil {
		t.Fatal(err)
	}
	draft.Interactor.Source = "edited-interactor"
	ip, err = store.Save(ctx, "alice", interactiveID, ip.Version, draft)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, isub.ID).Scan(&checkerRaw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(checkerRaw), "private-interactor") || strings.Contains(string(checkerRaw), "edited-interactor") {
		t.Fatal(string(checkerRaw))
	}
	ip, err = store.Publish(ctx, "alice", interactiveID, ip.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	draft.Interactor = &problems.Generator{Runtime: "python314", Source: "saved-interactor"}
	if _, err = store.Save(ctx, "alice", interactiveID, ip.Version, draft); err != nil {
		t.Fatal(err)
	}
	detail := request("GET", "/problems/"+interactiveID, "", "", 200)
	if !strings.Contains(detail, `"interactive":true`) || strings.Contains(detail, "interactor") {
		t.Fatal(detail)
	}
	for _, owner := range []string{"alice", "bob"} {
		if err = json.Unmarshal([]byte(request("POST", "/my/submissions", owner, ibody, 202)), &isub); err != nil {
			t.Fatal(err)
		}
		if err = store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, isub.ID).Scan(&checkerRaw); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(checkerRaw), "saved-interactor") {
			t.Fatal("saved interactor not pinned")
		}
		if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET status='DONE',result='{"verdict":"AC","passed":1,"total":1,"checkerLog":"private-dialogue"}' WHERE id=$1`, isub.ID); err != nil {
			t.Fatal(err)
		}
		detail = request("GET", "/my/submissions/"+isub.ID, owner, "", 200)
		if strings.Contains(detail, "private-dialogue") != (owner == "alice") {
			t.Fatal("dialogue authorization", detail)
		}
		if strings.Contains(request("GET", "/my/submissions", owner, "", 200), "private-dialogue") {
			t.Fatal("dialogue leaked through list")
		}
		if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET job=jsonb_set(job,'{easyTest}','true') WHERE id=$1`, isub.ID); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(request("GET", "/my/submissions/"+isub.ID, owner, "", 200), "private-dialogue") {
			t.Fatal("sample dialogue unavailable to submitter")
		}
	}
	if _, err = queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: "99999999-9999-4999-8999-999999999999", ProblemID: interactiveID, Source: "source", Image: image, Runtime: "cpp17-local", CheckerRuntimes: []string{"python314"}}); !errors.Is(err, submissions.ErrNotReady) {
		t.Fatal("local worker accepted interactive job", err)
	}
	t.Run("testlib protocol is pinned with judge source", func(t *testing.T) {
		h = newHandler(AuthConfig{}, handlerDependencies{Store: store, Contests: &contests.Store{Pool: store.Pool()}, Images: &images.Store{Pool: store.Pool()}, Notifications: &notifications.Store{Pool: store.Pool()}, Submissions: queue, JudgeImage: image, JudgeRuntime: "cpp17-isolate", JudgeEnabledRuntimes: "cpp23-gcc", Verifier: newCognitoVerifier(f.server.URL, "client")})
		for index, field := range []string{"checker", "interactor"} {
			pid := fmt.Sprintf("aaaaaaaa-aaaa-4aaa-8aaa-%012d", index)
			code := &problems.Generator{Runtime: "cpp23-gcc", Source: "testlib-original", Protocol: "testlib"}
			difficulty := 3
			d := problems.Draft{Difficulty: &difficulty, Title: "Protocol snapshot", Markdown: "Check", Editorial: "Explain", TimeLimitMS: "1000", MemoryLimitMB: "512", TestCases: []problems.TestCase{{Input: "3", Output: "3"}}}
			if field == "checker" {
				d.Checker = code
			} else {
				d.Interactor = code
			}
			payload, _ := json.Marshal(map[string]any{"version": 0, "draft": d})
			request("PUT", "/my/problems/"+pid, "alice", string(payload), 200)
			var published problems.Problem
			if err := json.Unmarshal([]byte(request("PUT", "/my/problems/"+pid+"/publication", "alice", `{"version":1,"publish":true}`, 200)), &published); err != nil {
				t.Fatal(err)
			}
			var submission submissions.Submission
			body := fmt.Sprintf(`{"problemId":%q,"runtime":"cpp23-gcc","source":"int main(){}"}`, pid)
			if err := json.Unmarshal([]byte(request("POST", "/my/submissions", "bob", body, 202)), &submission); err != nil {
				t.Fatal(err)
			}
			code.Protocol, code.Source = "legacy", "edited-legacy"
			payload, _ = json.Marshal(map[string]any{"version": published.Version, "draft": d})
			request("PUT", "/my/problems/"+pid, "alice", string(payload), 200)
			var raw []byte
			if err := store.Pool().QueryRow(ctx, `SELECT job->$2 FROM submissions WHERE id=$1`, submission.ID, field).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var pinned problems.Generator
			if json.Unmarshal(raw, &pinned) != nil || pinned.Protocol != "testlib" || pinned.Source != "testlib-original" {
				t.Fatalf("judge protocol snapshot changed: %s", raw)
			}
		}
	})
	t.Run("run twice judge code is pinned and shown like an interactor", func(t *testing.T) {
		const runTwiceID = "88888888-8888-4888-8888-888888888889"
		rdraft := problems.Draft{Title: "Run twice", Markdown: "Two steps", TimeLimitMS: "1000", MemoryLimitMB: "512", RunTwice: &problems.Generator{Runtime: "cpp23-gcc", Protocol: "testlib", Source: "private-run-twice"}, TestCases: []problems.TestCase{{Input: "secret", Output: ""}}}
		rp, err := store.Save(ctx, "alice", runTwiceID, 0, rdraft)
		if err != nil {
			t.Fatal(err)
		}
		rbody := fmt.Sprintf(`{"problemId":%q,"runtime":"cpp23-gcc","source":"int main(){}"}`, runTwiceID)
		var rsub submissions.Submission
		if err = json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", rbody, 202)), &rsub); err != nil {
			t.Fatal(err)
		}
		rdraft.RunTwice.Source = "edited-run-twice"
		if rp, err = store.Save(ctx, "alice", runTwiceID, rp.Version, rdraft); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err = store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, rsub.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"private-run-twice"`) || !strings.Contains(string(raw), `"runTwice": {`) || strings.Contains(string(raw), "edited-run-twice") || !strings.Contains(string(raw), `"cases"`) {
			t.Fatal(string(raw))
		}
		if _, err = store.Publish(ctx, "alice", runTwiceID, rp.Version, true); err != nil {
			t.Fatal(err)
		}
		for _, owner := range []string{"alice", "bob"} {
			if err = json.Unmarshal([]byte(request("POST", "/my/submissions", owner, rbody, 202)), &rsub); err != nil {
				t.Fatal(err)
			}
			if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET status='DONE',result='{"verdict":"AC","passed":1,"total":1,"checkerLog":"private-two-step-log"}' WHERE id=$1`, rsub.ID); err != nil {
				t.Fatal(err)
			}
			detail := request("GET", "/my/submissions/"+rsub.ID, owner, "", 200)
			if strings.Contains(detail, "private-two-step-log") != (owner == "alice") {
				t.Fatal("run twice log authorization", detail)
			}
			if _, err = store.Pool().Exec(ctx, `UPDATE submissions SET job=jsonb_set(job,'{easyTest}','true') WHERE id=$1`, rsub.ID); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(request("GET", "/my/submissions/"+rsub.ID, owner, "", 200), "private-two-step-log") {
				t.Fatal("sample log unavailable to submitter")
			}
		}
		if _, err = queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: "99999999-9999-4999-8999-999999999990", ProblemID: runTwiceID, Source: "source", Image: image, Runtime: "cpp17-local", CheckerRuntimes: []string{"cpp23-gcc"}}); !errors.Is(err, submissions.ErrNotReady) {
			t.Fatal("local worker accepted run twice job", err)
		}
		if _, err = queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: runTwiceID, Source: "source", Image: image, Runtime: "cpp17-isolate", CheckerRuntimes: []string{"cpp23-gcc"}}); err != nil {
			t.Fatal("valid run twice draft refused", err)
		}
		for name, patch := range map[string]string{
			"blank source":        `{"runTwice":{"runtime":"python314","source":" \n"}}`,
			"unpublished runtime": `{"runTwice":{"runtime":"java24","source":"x"}}`,
			"with checker":        `{"checker":{"runtime":"python314","source":"x"}}`,
			"with interactor":     `{"interactor":{"runtime":"python314","source":"x"}}`,
		} {
			if _, err = store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=published_draft||$2::jsonb WHERE id=$1`, runTwiceID, patch); err != nil {
				t.Fatal(err)
			}
			if _, err = queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: runTwiceID, Source: "source", Image: image, Runtime: "cpp17-isolate", CheckerRuntimes: []string{"cpp23-gcc"}}); !errors.Is(err, submissions.ErrNotReady) {
				t.Fatalf("%s accepted: %v", name, err)
			}
			if _, err = store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=(published_draft||'{"runTwice":{"runtime":"python314","source":"ok"}}'::jsonb)-'checker'-'interactor' WHERE id=$1`, runTwiceID); err != nil {
				t.Fatal(err)
			}
		}
		t.Run("rejudge keeps the run twice code", func(t *testing.T) {
			if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET status='DONE',job=jsonb_set(job,'{easyTest}','false'),result='{"verdict":"AC","passed":1,"total":1}' WHERE id=$1`, rsub.ID); err != nil {
				t.Fatal(err)
			}
			n, err := queue.Rejudge(ctx, submissions.RejudgeInput{Actor: "alice", ProblemID: runTwiceID, SubmissionIDs: []string{rsub.ID}, Image: image, Runtimes: submissions.IsolateRuntimeIDs(), CheckerRuntimes: []string{"python314"}})
			if err != nil || n != 1 {
				t.Fatal("rejudge", n, err)
			}
			var source string
			if err = store.Pool().QueryRow(ctx, `SELECT COALESCE(job->'runTwice'->>'source','') FROM submissions WHERE id=$1`, rsub.ID).Scan(&source); err != nil || source != "ok" {
				t.Fatalf("rejudged job lost its run twice code: %q %v", source, err)
			}
		})
		t.Run("finish keeps sample logs only for sample checks", func(t *testing.T) {
			start := func(easy bool) (string, string) {
				id := newSubmissionID()
				if _, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: id, ProblemID: runTwiceID, Source: "source", Image: image, Runtime: "cpp17-isolate", CheckerRuntimes: []string{"python314"}}); err != nil {
					t.Fatal(err)
				}
				var attempt string
				if err := store.Pool().QueryRow(ctx, `UPDATE submissions SET job=jsonb_set(job,'{easyTest}',to_jsonb($2::boolean)) WHERE id=$1 RETURNING judge_attempt::text`, id, easy).Scan(&attempt); err != nil {
					t.Fatal(err)
				}
				return id, attempt
			}
			caseName := ""
			log := &submissions.TextPreview{Text: "dialogue"}
			id, attempt := start(true)
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "AC", Passed: 1, Total: 1, RunTwice: true, Cases: []submissions.CaseResult{{Name: caseName, Verdict: "AC", CheckerLog: log}}}); err != nil {
				t.Fatal("sample check log rejected", err)
			}
			var kept string
			if err := store.Pool().QueryRow(ctx, `SELECT COALESCE(result->'cases'->0->'checkerLog'->>'text','')||'/'||COALESCE(result->>'interactive','')||'/'||COALESCE(result->>'runTwice','') FROM submissions WHERE id=$1`, id).Scan(&kept); err != nil || kept != "dialogue/true/" {
				t.Fatal("log or interactive flag not stored, or the worker's mark stored", kept, err)
			}
			details := &submissions.SampleDetails{}
			id, attempt = start(true)
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "AC", Passed: 1, Total: 1, RunTwice: true, Cases: []submissions.CaseResult{{Name: caseName, Verdict: "AC", SampleDetails: details}}}); !errors.Is(err, testfiles.ErrInvalid) {
				t.Fatal("sample details accepted for run twice", err)
			}
			id, attempt = start(false)
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "AC", Passed: 1, Total: 1, RunTwice: true, Cases: []submissions.CaseResult{{Name: caseName, Verdict: "AC", CheckerLog: log}}}); !errors.Is(err, testfiles.ErrInvalid) {
				t.Fatal("log accepted outside a sample check", err)
			}
			// A worker without run-twice judges the job as a plain problem and does not mark its result.
			for _, verdict := range []string{"AC", "WA", "CE"} {
				r := submissions.Result{Verdict: verdict, Total: 1}
				if verdict != "CE" {
					one, memory := 1.0, int64(1)
					r.Cases = []submissions.CaseResult{{Name: caseName, Verdict: verdict, CPUTimeMS: &one, WallTimeMS: &one, MemoryBytes: &memory}}
					if verdict == "AC" {
						r.Passed = 1
					}
				}
				if err := queue.FinishAttempt(ctx, id, attempt, r); !errors.Is(err, submissions.ErrUnmarkedRunTwice) {
					t.Fatal("unmarked result for a run twice job", verdict, err)
				}
			}
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "JE"}); err != nil {
				t.Fatal("unmarked judge error rejected", err)
			}
		})
	})
	t.Run("error judge settings are pinned and the job stays a plain comparison", func(t *testing.T) {
		const errorID = "88888888-8888-4888-8888-88888888888a"
		margin := "5"
		edraft := problems.Draft{IgnoreCase: true, Title: "Error judge", Markdown: "Real numbers", TimeLimitMS: "1000", MemoryLimitMB: "512", ErrorJudge: &problems.ErrorJudge{Mode: "relative", Epsilon: "1e-6", MarginPercent: &margin}, TestCases: []problems.TestCase{{Input: "1", Output: "0.5"}}}
		ep, err := store.Save(ctx, "alice", errorID, 0, edraft)
		if err != nil {
			t.Fatal(err)
		}
		ebody := fmt.Sprintf(`{"problemId":%q,"runtime":"cpp23-gcc","source":"int main(){}"}`, errorID)
		var esub submissions.Submission
		if err = json.Unmarshal([]byte(request("POST", "/my/submissions", "alice", ebody, 202)), &esub); err != nil {
			t.Fatal(err)
		}
		edraft.IgnoreCase = false
		edraft.ErrorJudge.Epsilon = "1e-2"
		if ep, err = store.Save(ctx, "alice", errorID, ep.Version, edraft); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err = store.Pool().QueryRow(ctx, `SELECT job FROM submissions WHERE id=$1`, esub.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var pinned submissions.Job
		if err = json.Unmarshal(raw, &pinned); err != nil || !pinned.IgnoreCase || pinned.ErrorJudge == nil || pinned.ErrorJudge.Mode != "relative" || pinned.ErrorJudge.Epsilon != "1e-6" ||
			pinned.ErrorJudge.MarginPercent == nil || *pinned.ErrorJudge.MarginPercent != "5" || len(pinned.Cases) != 1 {
			t.Fatalf("error judge snapshot: %s %v", raw, err)
		}
		if _, err = store.Publish(ctx, "alice", errorID, ep.Version, true); err != nil {
			t.Fatal(err)
		}
		// The submission rate limit counts the owner's recent submissions, which these checks would exceed.
		relax := func() {
			if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET created_at=created_at-interval '1 hour' WHERE owner_id='alice' AND created_at>clock_timestamp()-interval '30 minutes'`); err != nil {
				t.Fatal(err)
			}
		}
		create := func(runtime string) error {
			relax()
			_, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: newSubmissionID(), ProblemID: errorID, Source: "source", Image: image, Runtime: runtime, CheckerRuntimes: []string{"cpp23-gcc"}})
			return err
		}
		for _, runtime := range []string{"cpp17-local", "cpp23-gcc-local", "python314-local"} {
			if err = create(runtime); !errors.Is(err, submissions.ErrNotReady) {
				t.Fatal("local worker accepted error judge job", runtime, err)
			}
		}
		if err = create("cpp17-isolate"); err != nil {
			t.Fatal("valid error judge draft refused", err)
		}
		clear := `UPDATE problem_drafts SET published_draft=published_draft-'checker'-'interactor'-'runTwice' WHERE id=$1`
		// A draft with two judge modes is never accepted, from either side.
		for name, patch := range map[string]string{
			"error judge with checker":    `{"checker":{"runtime":"cpp23-gcc","source":"x"}}`,
			"error judge with interactor": `{"interactor":{"runtime":"cpp23-gcc","source":"x"}}`,
			"error judge with run twice":  `{"runTwice":{"runtime":"cpp23-gcc","source":"x"}}`,
		} {
			if _, err = store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=published_draft||$2::jsonb WHERE id=$1`, errorID, patch); err != nil {
				t.Fatal(err)
			}
			if err = create("cpp17-isolate"); !errors.Is(err, submissions.ErrNotReady) {
				t.Fatalf("%s accepted: %v", name, err)
			}
			if _, err = store.Pool().Exec(ctx, clear, errorID); err != nil {
				t.Fatal(err)
			}
		}
		t.Run("rejudge keeps the settings", func(t *testing.T) {
			if _, err := store.Pool().Exec(ctx, `UPDATE problem_drafts SET published_draft=jsonb_set(published_draft,'{errorJudge,epsilon}','"1e-9"') WHERE id=$1`, errorID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Pool().Exec(ctx, `UPDATE submissions SET status='DONE',result='{"verdict":"AC","passed":1,"total":1}' WHERE id=$1`, esub.ID); err != nil {
				t.Fatal(err)
			}
			n, err := queue.Rejudge(ctx, submissions.RejudgeInput{Actor: "alice", ProblemID: errorID, SubmissionIDs: []string{esub.ID}, Image: image, Runtimes: submissions.IsolateRuntimeIDs(), CheckerRuntimes: []string{"cpp23-gcc"}})
			if err != nil || n != 1 {
				t.Fatal("rejudge", n, err)
			}
			var epsilon string
			var ignoreCase bool
			if err = store.Pool().QueryRow(ctx, `SELECT COALESCE(job->'errorJudge'->>'epsilon',''),COALESCE((job->>'ignoreCase')::bool,false) FROM submissions WHERE id=$1`, esub.ID).Scan(&epsilon, &ignoreCase); err != nil || epsilon != "1e-9" || ignoreCase {
				t.Fatalf("rejudged job lost its error judge settings: %q %v", epsilon, err)
			}
		})
		t.Run("finish needs the worker's mark and keeps sample details", func(t *testing.T) {
			start := func(problemID string, easy bool) (string, string) {
				relax()
				id := newSubmissionID()
				if _, err := queue.CreateRun(ctx, submissions.RunInput{Owner: "alice", ID: id, ProblemID: problemID, Source: "source", Image: image, Runtime: "cpp17-isolate", CheckerRuntimes: []string{"cpp23-gcc"}}); err != nil {
					t.Fatal(err)
				}
				var attempt string
				if err := store.Pool().QueryRow(ctx, `UPDATE submissions SET job=jsonb_set(job,'{easyTest}',to_jsonb($2::boolean)) WHERE id=$1 RETURNING judge_attempt::text`, id, easy).Scan(&attempt); err != nil {
					t.Fatal(err)
				}
				return id, attempt
			}
			caseName := ""
			id, attempt := start(errorID, true)
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "AC", Passed: 1, Total: 1, ErrorJudge: true, Cases: []submissions.CaseResult{{Name: caseName, Verdict: "AC", SampleDetails: &submissions.SampleDetails{}}}}); err != nil {
				t.Fatal("sample details rejected for error judge", err)
			}
			var kept string
			if err := store.Pool().QueryRow(ctx, `SELECT (result->'cases'->0->'sampleDetails' IS NOT NULL)::text||'/'||COALESCE(result->>'interactive','')||'/'||COALESCE(result->>'errorJudge','') FROM submissions WHERE id=$1`, id).Scan(&kept); err != nil || kept != "true//" {
				t.Fatal("details not stored as a plain comparison, or the worker's mark stored", kept, err)
			}
			id, attempt = start(errorID, true)
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "AC", Passed: 1, Total: 1, ErrorJudge: true, Cases: []submissions.CaseResult{{Name: caseName, Verdict: "AC", CheckerLog: &submissions.TextPreview{Text: "log"}}}}); !errors.Is(err, testfiles.ErrInvalid) {
				t.Fatal("checker log accepted for error judge", err)
			}
			// A worker without error judge compares exactly and does not mark its result.
			for _, verdict := range []string{"AC", "WA", "CE"} {
				r := submissions.Result{Verdict: verdict, Total: 1}
				if verdict != "CE" {
					one, memory := 1.0, int64(1)
					r.Cases = []submissions.CaseResult{{Name: caseName, Verdict: verdict, CPUTimeMS: &one, WallTimeMS: &one, MemoryBytes: &memory}}
					if verdict == "AC" {
						r.Passed = 1
					}
				}
				if err := queue.FinishAttempt(ctx, id, attempt, r); !errors.Is(err, submissions.ErrUnmarkedErrorJudge) {
					t.Fatal("unmarked result for an error judge job", verdict, err)
				}
			}
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "JE"}); err != nil {
				t.Fatal("unmarked judge error rejected", err)
			}
			// The mark on a plain job's result is invalid.
			const plainID = "88888888-8888-4888-8888-88888888888b"
			if _, err := store.Save(ctx, "alice", plainID, 0, problems.Draft{Title: "Plain", Markdown: "Exact", TimeLimitMS: "1000", MemoryLimitMB: "512", TestCases: []problems.TestCase{{Input: "1", Output: "1"}}}); err != nil {
				t.Fatal(err)
			}
			id, attempt = start(plainID, false)
			if err := queue.FinishAttempt(ctx, id, attempt, submissions.Result{Verdict: "AC", Passed: 1, Total: 1, ErrorJudge: true}); !errors.Is(err, testfiles.ErrInvalid) {
				t.Fatal("marked result for a plain job", err)
			}
		})
	})
	t.Run("generation rejects a draft edited after job construction", func(t *testing.T) {
		const owner = "generation-version"
		if _, err := store.Pool().Exec(ctx, `INSERT INTO user_profiles(owner_id,handle) VALUES($1,'generation_version')`, owner); err != nil {
			t.Fatal(err)
		}
		pid := newSubmissionID()
		draft := problems.Draft{Title: "Versioned generation", TimeLimitMS: "1000", MemoryLimitMB: "512", TestCases: []problems.TestCase{{Input: "old"}}}
		before, err := store.Save(ctx, owner, pid, 0, draft)
		if err != nil {
			t.Fatal(err)
		}
		draft.TestCases[0].Input = "new"
		after, err := store.Save(ctx, owner, pid, before.Version, draft)
		if err != nil {
			t.Fatal(err)
		}
		in := submissions.GenerationInput{
			RunInput:       submissions.RunInput{Owner: owner, ID: newSubmissionID(), ProblemID: pid, Source: "source", Runtime: "cpp17-local"},
			ProblemVersion: before.Version,
			Job:            submissions.Job{Generate: true, Cases: before.Draft.TestCases},
		}
		if _, err = queue.CreateGeneration(ctx, in); !errors.Is(err, problems.ErrConflict) {
			t.Fatalf("stale job accepted: %v", err)
		}
		var count int
		if err = store.Pool().QueryRow(ctx, `SELECT count(*) FROM submissions WHERE id=$1`, in.ID).Scan(&count); err != nil || count != 0 {
			t.Fatalf("stale job persisted: %d %v", count, err)
		}
		in.ProblemVersion, in.Job.Cases = after.Version, after.Draft.TestCases
		got, err := queue.CreateGeneration(ctx, in)
		if err != nil || got.ProblemVersion != after.Version {
			t.Fatalf("current job rejected: %+v %v", got, err)
		}
	})
}

func TestCheckerDraftValidation(t *testing.T) {
	for _, tc := range []struct {
		runtime, source string
		valid           bool
	}{
		{"cpp17", "", true},
		{"python314", "assert True", true},
		{"java24", "class Main {}", true},
		{"sh", "exit 0", false},
		{"cpp17-isolate", "int main(){}", false},
		{"cpp17", "\x00", false},
		{"cpp17", strings.Repeat("あ", 22000), false},
		// Text prints its source, so a Text checker or interactor would accept anything.
		{"text", "x", false},
	} {
		draft := problems.Draft{TimeLimitMS: "1000", MemoryLimitMB: "512", Checker: &problems.Generator{Runtime: tc.runtime, Source: tc.source}}
		for _, interactive := range []bool{false, true} {
			if interactive {
				draft.Interactor, draft.Checker = draft.Checker, nil
			}
			if validDraft(draft) != tc.valid {
				t.Fatalf("runtime=%s interactive=%v valid=%v", tc.runtime, interactive, tc.valid)
			}
		}
	}
}

func TestTextIsNotAnAggregatorRuntime(t *testing.T) {
	groups := []problems.ScoringGroup{{Name: "g", Points: 100}}
	for runtime, valid := range map[string]bool{"python314": true, "text": false} {
		scoring := &problems.Scoring{Mode: "aggregate", Groups: groups, Aggregator: &problems.Generator{Runtime: runtime, Source: "x"}}
		if validDraft(problems.Draft{TimeLimitMS: "1000", MemoryLimitMB: "512", Scoring: scoring}) != valid {
			t.Fatalf("aggregator runtime=%s valid=%v", runtime, valid)
		}
	}
}

func TestConflictingJudgeModes(t *testing.T) {
	code := &problems.Generator{Runtime: "python314", Source: "print(1)"}
	if validDraft(problems.Draft{TimeLimitMS: "1000", MemoryLimitMB: "512", Checker: code, Interactor: code}) {
		t.Fatal("accepted two judge modes")
	}
}

// Partial scoring is on now that every judge host scores (ADR 0025); membership still needs scoring, and JSON null is
// the same as an absent key.
func TestPartialScoringDraftsFollowTheStructure(t *testing.T) {
	scoring := &problems.Scoring{Mode: "groups", Groups: []problems.ScoringGroup{{Name: "小課題1", Points: 100}}}
	if !validDraft(problems.Draft{TimeLimitMS: "1000", MemoryLimitMB: "512", Scoring: scoring, TestCases: []problems.TestCase{{Groups: []string{"小課題1"}}}}) {
		t.Fatal("scoring rejected")
	}
	if validDraft(problems.Draft{TimeLimitMS: "1000", MemoryLimitMB: "512", TestCases: []problems.TestCase{{Groups: []string{"小課題1"}}}}) {
		t.Fatal("membership without scoring accepted")
	}
	var d problems.Draft
	if err := json.Unmarshal([]byte(`{"timeLimitMs":"1000","memoryLimitMb":"512","scoring":null,"testCases":[{"input":"1","output":"1","groups":null}]}`), &d); err != nil || !validDraft(d) {
		t.Fatal("null rejected", err)
	}
}

func TestJudgeProtocolsAreExplicitAndBoundToSupportedRuntimes(t *testing.T) {
	for _, tc := range []struct {
		runtime, protocol string
		valid             bool
	}{
		{"cpp23-gcc", "testlib", true},
		{"cpp23-clang", "testlib", true},
		{"cpp17", "", true},
		{"python314", "legacy", true},
		{"python314", "testlib", false},
		{"cpp23-gcc", "guess", false},
	} {
		code := &problems.Generator{Runtime: tc.runtime, Protocol: tc.protocol, Source: "code"}
		for _, interactive := range []bool{false, true} {
			d := problems.Draft{TimeLimitMS: "1000", MemoryLimitMB: "512", Checker: code}
			if interactive {
				d.Checker, d.Interactor = nil, code
			}
			if validDraft(d) != tc.valid {
				t.Fatalf("%+v interactive=%v", tc, interactive)
			}
		}
	}
}
