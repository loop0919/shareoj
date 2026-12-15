package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func example(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "problem")
	if err := initProblem(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPushLifecycle(t *testing.T) {
	dir := example(t)
	t.Setenv("SHAREOJ_CONFIG_DIR", t.TempDir())
	t.Setenv("SHAREOJ_ACCESS_TOKEN", "test-token")
	ctx := context.Background()
	var saved problem
	var pending testFile
	var uploaded string
	requests, uploads, puts := 0, 0, 0
	failUpload, raceSave, lostResponse := false, false, false
	// The API refuses a JSON body without application/json (D03), so every request with a body must carry it.
	requireJSON := func(r *http.Request) {
		if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
			t.Errorf("%s %s: Content-Type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/object" {
			if r.Header.Get("Authorization") != "" {
				t.Error("access token leaked to storage")
			}
			if failUpload {
				w.WriteHeader(503)
				return
			}
			data, _ := io.ReadAll(r.Body)
			uploaded = string(data)
			sum := sha256.Sum256(data)
			if len(data) != pending.Size || fmt.Sprintf("%x", sum) != pending.SHA256 || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
				t.Error("upload/checksum mismatch")
			}
			w.WriteHeader(200)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing API token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/test-files"):
			uploads++
			requireJSON(r)
			if err := json.NewDecoder(r.Body).Decode(&pending); err != nil {
				t.Error(err)
			}
			pending.ID = "00000000-0000-4000-8000-000000000001"
			checksum, _ := hex.DecodeString(pending.SHA256)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": pending.ID, "url": "http://" + r.Host + "/object", "headers": map[string]string{"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(checksum)}})
		case strings.HasSuffix(r.URL.Path, "/complete"):
			_ = json.NewEncoder(w).Encode(pending)
		case r.Method == "GET":
			if saved.ID == "" {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":"problem_not_found"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(saved)
		case r.Method == "PUT":
			puts++
			requireJSON(r)
			var input problem
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if input.Version != saved.Version || raceSave {
				w.WriteHeader(409)
				fmt.Fprint(w, `{"error":"version_conflict"}`)
				return
			}
			saved = problem{ID: strings.TrimPrefix(r.URL.Path, "/my/problems/"), Version: input.Version + 1, Draft: input.Draft}
			if lostResponse {
				w.WriteHeader(503)
				fmt.Fprint(w, `{"error":"database_unavailable"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(saved)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	client, err := newClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.http = server.Client()
	s, err := push(ctx, dir, client, -1)
	if err != nil || s.Version != 1 || !problemID.MatchString(s.ID) {
		t.Fatalf("create: %+v %v", s, err)
	}
	var cases []testCase
	_ = json.Unmarshal(saved.Draft["testCases"], &cases)
	if len(cases) != 1 || cases[0].Input != "3 5\n" || !cases[0].IsSample {
		t.Fatalf("sample not preserved: %+v", cases)
	}
	var generators map[string]program
	_ = json.Unmarshal(saved.Draft["generators"], &generators)
	if len(generators) != 3 || generators["input"].Source == "" {
		t.Fatal("missing generators")
	}
	var editorial string
	if err := json.Unmarshal(saved.Draft["editorial"], &editorial); err != nil || editorial != "## 解説\n\n<!-- ここに解説を記載 -->\n" {
		t.Fatalf("initial editorial: %q %v", editorial, err)
	}
	write(t, filepath.Join(dir, "problem.toml"), strings.Replace(template, "editorial = \"editorial.md\"\n", "", 1))
	saved.Draft.set("editorial", "web editorial")
	// CRLF files reach the server with LF line endings only.
	large := strings.Repeat("12345\r\n", 12000)
	write(t, filepath.Join(dir, "tests/sample1.in"), large)
	s, err = push(ctx, dir, client, -1)
	if err != nil || s.Version != 2 || uploads != 1 || uploaded != strings.ReplaceAll(large, "\r\n", "\n") {
		t.Fatalf("large upload: %+v %v uploads=%d", s, err, uploads)
	}
	_ = json.Unmarshal(saved.Draft["testCases"], &cases)
	if cases[0].Input != "" || cases[0].InputFile == nil || string(saved.Draft["editorial"]) != `"web editorial"` {
		t.Fatal("file reference or omitted field was lost")
	}
	// Upload failures must not advance the draft or the local version.
	failUpload = true
	beforePuts := puts
	if _, err := push(ctx, dir, client, -1); err == nil {
		t.Fatal("upload failure succeeded")
	}
	var local state
	_ = readJSON(filepath.Join(dir, stateName), &local)
	if puts != beforePuts || local.Version != 2 {
		t.Fatal("failed upload advanced draft")
	}
	failUpload = false
	// Omitting tests must preserve the remote references without re-uploading.
	write(t, filepath.Join(dir, "problem.toml"), strings.Split(template, "[tests]")[0])
	previousCases := string(saved.Draft["testCases"])
	s, err = push(ctx, dir, client, -1)
	if err != nil || s.Version != 3 || string(saved.Draft["testCases"]) != previousCases {
		t.Fatalf("preserve tests: %v", err)
	}
	saved.Version++
	if _, err := push(ctx, dir, client, -1); err == nil || !strings.Contains(err.Error(), "remote 4") {
		t.Fatalf("missing conflict: %v", err)
	}
	s, err = push(ctx, dir, client, 4)
	if err != nil || s.Version != 5 {
		t.Fatalf("reviewed update: %v", err)
	}
	raceSave = true
	if _, err := push(ctx, dir, client, -1); err == nil {
		t.Fatal("save race succeeded")
	}
	_ = readJSON(filepath.Join(dir, stateName), &local)
	if local.Version != 5 {
		t.Fatal("409 advanced local state")
	}
	before := requests
	write(t, filepath.Join(dir, "input.cpp"), "\x00")
	if _, err := push(ctx, dir, client, -1); err == nil || requests != before {
		t.Fatal("invalid local data reached server")
	}
	// If the first save succeeds remotely but its response fails, retry the same ID.
	dir = example(t)
	saved, raceSave, lostResponse = problem{}, false, true
	if _, err := push(ctx, dir, client, -1); err == nil {
		t.Fatal("lost response reported success")
	}
	if err := readJSON(filepath.Join(dir, stateName), &local); err != nil {
		t.Fatal(err)
	}
	if local.Version != 0 || local.ID != saved.ID {
		t.Fatal("lost response discarded identity")
	}
	lostResponse = false
	beforePuts = puts
	if _, err := push(ctx, dir, client, -1); err == nil || puts != beforePuts {
		t.Fatal("ambiguous save was repeated")
	}
	s, err = push(ctx, dir, client, 1)
	if err != nil || s.ID != local.ID || s.Version != 2 {
		t.Fatalf("recovery: %+v %v", s, err)
	}
	// Five 64 KiB sides exceed the 256 KiB inline budget; exact boundaries stay inline.
	for _, name := range []string{"sample1.in", "sample1.out", "second.in", "second.out", "third.in"} {
		write(t, filepath.Join(dir, "tests", name), strings.Repeat("a", 64<<10-1)+"\n")
	}
	write(t, filepath.Join(dir, "tests/third.out"), "")
	beforeUploads := uploads
	if _, err := push(ctx, dir, client, -1); err != nil {
		t.Fatal(err)
	}
	if uploads != beforeUploads+1 {
		t.Fatalf("inline budget: got %d uploads", uploads-beforeUploads)
	}
}

// @ADR-0054
func TestPushMergeRules(t *testing.T) {
	dir := example(t)
	t.Setenv("SHAREOJ_CONFIG_DIR", t.TempDir())
	t.Setenv("SHAREOJ_ACCESS_TOKEN", "author")
	ctx := context.Background()
	var remote problem
	puts := 0
	server := fakeDrafts(t, &remote, &puts)
	client, err := newClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.http = server.Client()
	mustPush := func() {
		t.Helper()
		if _, err := push(ctx, dir, client, -1); err != nil {
			t.Fatal(err)
		}
	}
	generatorsOf := func() map[string]program {
		t.Helper()
		var generators map[string]program
		if err := json.Unmarshal(remote.Draft["generators"], &generators); err != nil {
			t.Fatal(err)
		}
		return generators
	}
	mustPush()
	for _, tc := range []struct{ option, want string }{
		{"ignore_case = true\n", "true"},
		{"", "true"},
		{"ignore_case = false\n", "false"},
	} {
		write(t, filepath.Join(dir, "problem.toml"), tc.option+template)
		mustPush()
		if got := string(remote.Draft["ignoreCase"]); got != tc.want {
			t.Fatalf("push %q: ignoreCase=%s, want %s", tc.option, got, tc.want)
		}
	}
	before := generatorsOf()
	// Generators are replaced per role, so omitted roles keep the remote programs.
	inputOnly := strings.Replace(template, "[generators.output]\nsource = \"output.cpp\"\nruntime = \"cpp23-gcc\"\n\n", "", 1)
	inputOnly = strings.Replace(inputOnly, "[generators.validation]\nsource = \"validate.cpp\"\nruntime = \"cpp23-gcc\"\n\n", "", 1)
	if strings.Contains(inputOnly, "[generators.output]") || strings.Contains(inputOnly, "[generators.validation]") {
		t.Fatal("template no longer matches the generator blocks this test removes")
	}
	write(t, filepath.Join(dir, "problem.toml"), inputOnly)
	write(t, filepath.Join(dir, "input.cpp"), "// new input\n")
	mustPush()
	before["input"] = program{Runtime: "cpp23-gcc", Source: "// new input\n"}
	if !reflect.DeepEqual(generatorsOf(), before) {
		t.Fatalf("per-role generators: %s", remote.Draft["generators"])
	}
	// A null remote value counts as no generators, so only the local roles remain.
	remote.Draft["generators"] = json.RawMessage("null")
	mustPush()
	if !reflect.DeepEqual(generatorsOf(), map[string]program{"input": before["input"]}) {
		t.Fatalf("null generators: %s", remote.Draft["generators"])
	}
	// A checker replaces a remote interactor, since a draft has one kind of judge.
	remote.Draft.set("interactor", program{Runtime: "python3", Source: "print(1)\n", Protocol: "legacy"})
	write(t, filepath.Join(dir, "checker.cpp"), "// checker\n")
	write(t, filepath.Join(dir, "problem.toml"), template+"\n[checker]\nsource = \"checker.cpp\"\nruntime = \"cpp23-gcc\"\nprotocol = \"testlib\"\n")
	mustPush()
	if _, ok := remote.Draft["interactor"]; ok || string(remote.Draft["checker"]) != `{"runtime":"cpp23-gcc","source":"// checker\n","protocol":"testlib"}` {
		t.Fatalf("checker: %s interactor: %s", remote.Draft["checker"], remote.Draft["interactor"])
	}
	// An interactor replaces a remote checker in the same way.
	interactor := `{"runtime":"python3","source":"print(2)\n","protocol":"legacy"}`
	write(t, filepath.Join(dir, "interactor.py"), "print(2)\n")
	write(t, filepath.Join(dir, "problem.toml"), template+"\n[interactor]\nsource = \"interactor.py\"\nruntime = \"python3\"\nprotocol = \"legacy\"\n")
	mustPush()
	if _, ok := remote.Draft["checker"]; ok || string(remote.Draft["interactor"]) != interactor {
		t.Fatalf("interactor: %s checker: %s", remote.Draft["interactor"], remote.Draft["checker"])
	}
	// A run_twice judge replaces a remote checker and interactor, and is replaced by either of them.
	runTwice := `{"runtime":"python3","source":"print(3)\n"}`
	remote.Draft.set("checker", program{Runtime: "python3", Source: "print(4)\n"})
	write(t, filepath.Join(dir, "run_twice.py"), "print(3)\n")
	write(t, filepath.Join(dir, "problem.toml"), template+"\n[run_twice]\nsource = \"run_twice.py\"\nruntime = \"python3\"\n")
	mustPush()
	_, hasChecker := remote.Draft["checker"]
	_, hasInteractor := remote.Draft["interactor"]
	if hasChecker || hasInteractor || string(remote.Draft["runTwice"]) != runTwice {
		t.Fatalf("run_twice: %s checker: %s interactor: %s", remote.Draft["runTwice"], remote.Draft["checker"], remote.Draft["interactor"])
	}
	// Omitting all three keeps the remote run_twice judge.
	write(t, filepath.Join(dir, "problem.toml"), template)
	mustPush()
	if string(remote.Draft["runTwice"]) != runTwice {
		t.Fatalf("omitted run_twice: %s", remote.Draft["runTwice"])
	}
	write(t, filepath.Join(dir, "problem.toml"), template+"\n[checker]\nsource = \"checker.cpp\"\nruntime = \"cpp23-gcc\"\nprotocol = \"testlib\"\n")
	mustPush()
	if _, ok := remote.Draft["runTwice"]; ok || remote.Draft["checker"] == nil {
		t.Fatalf("checker over run_twice: %s %s", remote.Draft["checker"], remote.Draft["runTwice"])
	}
	remote.Draft.set("runTwice", program{Runtime: "python3", Source: "print(3)\n"})
	write(t, filepath.Join(dir, "problem.toml"), template+"\n[interactor]\nsource = \"interactor.py\"\nruntime = \"python3\"\nprotocol = \"legacy\"\n")
	mustPush()
	if _, ok := remote.Draft["runTwice"]; ok || string(remote.Draft["interactor"]) != interactor {
		t.Fatalf("interactor over run_twice: %s %s", remote.Draft["interactor"], remote.Draft["runTwice"])
	}
	write(t, filepath.Join(dir, "problem.toml"), "ignore_case = true\n"+template)
	if _, err := push(ctx, dir, client, -1); err == nil || !strings.Contains(err.Error(), "judge code") {
		t.Fatalf("ignore_case with remote interactor: %v", err)
	}
	// An error judge replaces every remote program judge, is kept when nothing is specified, and is replaced by any of them.
	errorJudge := `{"mode":"either","epsilon":"1e-6"}`
	remote.Draft.set("checker", program{Runtime: "python3", Source: "print(4)\n"})
	remote.Draft.set("runTwice", program{Runtime: "python3", Source: "print(3)\n"})
	write(t, filepath.Join(dir, "problem.toml"), template+"\n[error_judge]\nmode = \"either\"\nepsilon = \"1e-6\"\n")
	mustPush()
	for _, key := range []string{"checker", "interactor", "runTwice"} {
		if _, ok := remote.Draft[key]; ok {
			t.Fatalf("error_judge kept remote %s", key)
		}
	}
	if string(remote.Draft["errorJudge"]) != errorJudge {
		t.Fatalf("error_judge: %s", remote.Draft["errorJudge"])
	}
	write(t, filepath.Join(dir, "problem.toml"), template)
	mustPush()
	if string(remote.Draft["errorJudge"]) != errorJudge {
		t.Fatalf("omitted error_judge: %s", remote.Draft["errorJudge"])
	}
	for _, block := range []string{
		"\n[checker]\nsource = \"checker.cpp\"\nruntime = \"cpp23-gcc\"\nprotocol = \"testlib\"\n",
		"\n[interactor]\nsource = \"interactor.py\"\nruntime = \"python3\"\nprotocol = \"legacy\"\n",
		"\n[run_twice]\nsource = \"run_twice.py\"\nruntime = \"python3\"\n",
	} {
		remote.Draft.set("ignoreCase", true)
		remote.Draft["errorJudge"] = json.RawMessage(errorJudge)
		write(t, filepath.Join(dir, "problem.toml"), template+block)
		mustPush()
		if remote.Draft["ignoreCase"] != nil {
			t.Fatal("judge code kept ignoreCase")
		}
		if _, ok := remote.Draft["errorJudge"]; ok {
			t.Fatalf("errorJudge kept over %s", block)
		}
	}
	remote.Draft.set("interactor", program{Runtime: "python3", Source: "print(2)\n", Protocol: "legacy"})
	delete(remote.Draft, "checker")
	delete(remote.Draft, "runTwice")
	// Fields that problem.toml omits, including ones it cannot express, keep their remote values.
	remote.Draft.set("difficulty", 3)
	remote.Draft.set("tags", []string{"graph"})
	write(t, filepath.Join(dir, "problem.toml"), template)
	mustPush()
	if string(remote.Draft["difficulty"]) != "3" || string(remote.Draft["tags"]) != `["graph"]` || string(remote.Draft["interactor"]) != interactor {
		t.Fatalf("omitted fields: difficulty %s tags %s interactor %s", remote.Draft["difficulty"], remote.Draft["tags"], remote.Draft["interactor"])
	}
	// Omitting every generator keeps the remote ones, even a null value.
	noGenerators := strings.Replace(inputOnly, "[generators.input]\nsource = \"input.cpp\"\nruntime = \"cpp23-gcc\"\n\n", "", 1)
	if strings.Contains(noGenerators, "[generators.") {
		t.Fatal("template no longer matches the generator blocks this test removes")
	}
	write(t, filepath.Join(dir, "problem.toml"), noGenerators)
	previous := string(remote.Draft["generators"])
	mustPush()
	if string(remote.Draft["generators"]) != previous {
		t.Fatalf("omitted generators: %s, want %s", remote.Draft["generators"], previous)
	}
	remote.Draft["generators"] = json.RawMessage("null")
	mustPush()
	if string(remote.Draft["generators"]) != "null" {
		t.Fatalf("omitted generators with a null remote value: %s", remote.Draft["generators"])
	}
}

func TestLoadedCasesUseLFAndEndWithNewline(t *testing.T) {
	dir := example(t)
	write(t, filepath.Join(dir, "tests/sample1.in"), "3 5")
	write(t, filepath.Join(dir, "tests/sample1.out"), "8\r\n\r\n")
	write(t, filepath.Join(dir, "tests/empty.in"), "")
	write(t, filepath.Join(dir, "tests/empty.out"), "")
	d, err := loadProblem(dir)
	if err != nil {
		t.Fatal(err)
	}
	var cases []testCase
	_ = json.Unmarshal(d["testCases"], &cases)
	if len(cases) != 2 || cases[0].Input != "" || cases[0].Output != "" || cases[1].Input != "3 5\n" || cases[1].Output != "8\n\n" {
		t.Fatalf("cases: %+v", cases)
	}
}

func TestProblemValidationAndRime(t *testing.T) {
	dir := example(t)
	if err := initProblem(dir); err == nil {
		t.Fatal("init overwrote existing directory")
	}
	if err := os.Rename(filepath.Join(dir, "tests/sample1.out"), filepath.Join(dir, "tests/sample1.diff")); err != nil {
		t.Fatal(err)
	}
	rimeConfig := strings.Replace(template, `".out"`, `".diff"`, 1)
	write(t, filepath.Join(dir, "problem.toml"), rimeConfig)
	if _, err := loadProblem(dir); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{"\n[unknown]\nx = 1\n", "\n[generators.typo]\nsource = 'input.cpp'\nruntime = 'cpp17'\n"} {
		write(t, filepath.Join(dir, "problem.toml"), rimeConfig+extra)
		if _, err := loadProblem(dir); err == nil {
			t.Fatal("unknown key accepted")
		}
	}
	checkerBlock := "\n[checker]\nsource = 'input.cpp'\nruntime = 'cpp23-gcc'\n"
	interactorBlock := "\n[interactor]\nsource = 'input.cpp'\nruntime = 'cpp23-gcc'\n"
	runTwiceBlock := "\n[run_twice]\nsource = 'input.cpp'\nruntime = 'cpp23-gcc'\n"
	errorJudgeBlock := "\n[error_judge]\nmode = 'either'\nepsilon = '1e-6'\n"
	for _, blocks := range []string{checkerBlock + interactorBlock, checkerBlock + runTwiceBlock, interactorBlock + runTwiceBlock, checkerBlock + interactorBlock + runTwiceBlock,
		checkerBlock + errorJudgeBlock, interactorBlock + errorJudgeBlock, runTwiceBlock + errorJudgeBlock, checkerBlock + interactorBlock + runTwiceBlock + errorJudgeBlock} {
		write(t, filepath.Join(dir, "problem.toml"), rimeConfig+blocks)
		if _, err := loadProblem(dir); err == nil || err.Error() != "choose one of checker, interactor, run_twice or error_judge" {
			t.Fatalf("two judge kinds: %v", err)
		}
	}
	write(t, filepath.Join(dir, "problem.toml"), rimeConfig+errorJudgeBlock)
	if d, err := loadProblem(dir); err != nil || string(d["errorJudge"]) != `{"mode":"either","epsilon":"1e-6"}` || d["checker"] != nil {
		t.Fatalf("error_judge: %v %s", err, d["errorJudge"])
	}
	write(t, filepath.Join(dir, "problem.toml"), rimeConfig+"\n[error_judge]\nmode = 'absolute'\nepsilon = '1e-12'\nmargin_percent = '0.5'\n")
	if d, err := loadProblem(dir); err != nil || string(d["errorJudge"]) != `{"mode":"absolute","epsilon":"1e-12","marginPercent":"0.5"}` {
		t.Fatalf("error_judge margin: %v %s", err, d["errorJudge"])
	}
	for _, margin := range []string{"099", "000"} {
		write(t, filepath.Join(dir, "problem.toml"), rimeConfig+"\n[error_judge]\nmode = 'either'\nepsilon = '1e-6'\nmargin_percent = '"+margin+"'\n")
		if d, err := loadProblem(dir); err != nil || string(d["errorJudge"]) != `{"mode":"either","epsilon":"1e-6","marginPercent":"`+margin+`"}` {
			t.Fatalf("error_judge margin %s: %v %s", margin, err, d["errorJudge"])
		}
	}
	for _, bad := range []struct{ body, key string }{
		{"mode = 'both'\nepsilon = '1e-6'\n", "mode"},
		{"epsilon = '1e-6'\n", "mode"},
		{"mode = 'either'\nepsilon = '1e-13'\n", "epsilon"},
		{"mode = 'either'\nepsilon = '1e-0'\n", "epsilon"},
		{"mode = 'either'\n", "epsilon"},
		{"mode = 'either'\nepsilon = '1e-6'\nmargin_percent = '101'\n", "margin_percent"},
		{"mode = 'either'\nepsilon = '1e-6'\nmargin_percent = '1.1234567'\n", "margin_percent"},
		{"mode = 'either'\nepsilon = '1e-6'\nmargin_percent = '-1'\n", "margin_percent"},
		{"mode = 'either'\nepsilon = '1e-6'\nmargin_percent = ''\n", "margin_percent"},
	} {
		write(t, filepath.Join(dir, "problem.toml"), rimeConfig+"\n[error_judge]\n"+bad.body)
		if _, err := loadProblem(dir); err == nil || !strings.Contains(err.Error(), bad.key) {
			t.Fatalf("error_judge %q: %v", bad.body, err)
		}
	}
	write(t, filepath.Join(dir, "problem.toml"), rimeConfig+runTwiceBlock)
	if d, err := loadProblem(dir); err != nil || d["runTwice"] == nil || d["checker"] != nil || d["interactor"] != nil {
		t.Fatalf("run_twice: %v %s", err, d["runTwice"])
	}
	write(t, filepath.Join(dir, "problem.toml"), strings.Replace(rimeConfig, `statement = "statement.md"`, `statement = "../outside.md"`, 1))
	write(t, filepath.Join(filepath.Dir(dir), "outside.md"), "private")
	if _, err := loadProblem(dir); err == nil {
		t.Fatal("path traversal accepted")
	}
	if runtime.GOOS != "windows" {
		write(t, filepath.Join(dir, "problem.toml"), rimeConfig)
		if err := os.Remove(filepath.Join(dir, "statement.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../outside.md", filepath.Join(dir, "statement.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := loadProblem(dir); err == nil {
			t.Fatal("symlink escape accepted")
		}
	}
}

func TestLoginRefreshAndRedirect(t *testing.T) {
	t.Setenv("SHAREOJ_CONFIG_DIR", t.TempDir())
	t.Setenv("SHAREOJ_ACCESS_TOKEN", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/auth/") && r.Header.Get("Authorization") != "" {
			t.Error("token sent to auth endpoint")
		}
		switch r.URL.Path {
		case "/auth/login":
			fmt.Fprint(w, `{"challenge_name":"SOFTWARE_TOKEN_MFA","session":"session","challenge_parameters":{"USER_ID_FOR_SRP":"canonical"}}`)
		case "/auth/challenge":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "canonical" || body["session"] != "session" || body["responses"].(map[string]any)["SOFTWARE_TOKEN_MFA_CODE"] != "secret" {
				t.Error("invalid MFA request")
			}
			fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`)
		case "/auth/refresh":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["refresh_token"] != "refresh" {
				t.Error("invalid refresh token")
			}
			fmt.Fprint(w, `{"access_token":"renewed","refresh_token":"rotated","expires_in":3600}`)
		case "/redirect":
			http.Redirect(w, r, "/leak?secret=never-print", 302)
		default:
			t.Error("unexpected request or followed redirect")
		}
	}))
	defer server.Close()
	client, _ := newClient(server.URL)
	var prompts []string
	err := client.login(context.Background(), "email", func(label string, secret bool) (string, error) {
		prompts = append(prompts, label)
		return "secret", nil
	})
	if err != nil || !reflect.DeepEqual(prompts, []string{"Password", "SOFTWARE_TOKEN_MFA_CODE"}) {
		t.Fatalf("login: %v %v", prompts, err)
	}
	info, _ := os.Stat(client.credential)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("credentials permissions")
	}
	if err := atomicJSON(client.credential, tokens{"old", "refresh", time.Now().Unix() - 1}); err != nil {
		t.Fatal(err)
	}
	client.token = ""
	if err := client.authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	var stored tokens
	_ = readJSON(client.credential, &stored)
	if stored.Refresh != "rotated" || client.token != "renewed" {
		t.Fatal("refresh rotation not saved")
	}
	err = client.request(context.Background(), "GET", server.URL+"/redirect", nil, map[string]string{"Authorization": "Bearer token"}, nil)
	var status *httpError
	if !errors.As(err, &status) || status.status != 302 || strings.Contains(err.Error(), "never-print") {
		t.Fatalf("redirect handling: %v", err)
	}
	for _, target := range []string{"http://example.com", "https://user:password@example.com", "https://example.com/#fragment"} {
		if validateURL(target) == nil {
			t.Errorf("unsafe URL accepted: %s", target)
		}
	}
}

func TestPositionalArguments(t *testing.T) {
	t.Setenv("SHAREOJ_CONFIG_DIR", t.TempDir())
	t.Setenv("SHAREOJ_API_URL", "")
	t.Setenv("SHAREOJ_ACCESS_TOKEN", "")
	client, err := newClient(defaultAPI)
	if err != nil {
		t.Fatal(err)
	}
	write(t, client.credential, "{}")
	directory := "expected one directory for init/check/preview/samples/push"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"login", "foo"}, "login takes no positional arguments"},
		{[]string{"login", "foo", "--google"}, "login takes no positional arguments"},
		{[]string{"login", "--site", "x", "foo"}, "login takes no positional arguments"},
		{[]string{"logout", "foo"}, "logout takes no positional arguments"},
		{[]string{"init"}, directory},
		{[]string{"check", "a", "b"}, directory},
		{[]string{"preview", "a", "b"}, directory},
		{[]string{"check", "a", "--", "-b"}, directory},
		{[]string{"push"}, directory},
		{[]string{"push", "a", "--expect-version", "-2"}, "invalid --expect-version"},
		{[]string{"pull", "id"}, "expected pull <problem-id> <directory>"},
	} {
		if err := run(context.Background(), tc.args, io.Discard); err == nil || err.Error() != tc.want {
			t.Errorf("%v: got %v, want %q", tc.args, err, tc.want)
		}
	}
	// A rejected logout keeps the saved credentials.
	if _, err := os.Stat(client.credential); err != nil {
		t.Fatalf("credentials removed: %v", err)
	}
}

// The usage line names every command, and a name outside it is refused. version answers only when it stands alone.
func TestCommandNames(t *testing.T) {
	var out strings.Builder
	if err := run(context.Background(), nil, &out); err != nil {
		t.Fatal(err)
	}
	want := "Usage: shareoj <guide|init|check|preview|samples|pull|push|login|logout|version|completions> [options] [arguments]\n"
	if !strings.HasPrefix(out.String(), want) {
		t.Fatalf("usage: %s", &out)
	}
	for _, args := range [][]string{{"nope"}, {"version", "x"}, {"--version", "x"}} {
		if err := run(context.Background(), args, io.Discard); err == nil || err.Error() != "unknown command: "+args[0] {
			t.Errorf("%v: got %v", args, err)
		}
	}
}

// Options may follow the arguments, so a repeated push changes only its last words.
func TestOptionsAfterArguments(t *testing.T) {
	t.Setenv("SHAREOJ_CONFIG_DIR", t.TempDir())
	t.Setenv("SHAREOJ_API_URL", "")
	t.Setenv("SHAREOJ_ACCESS_TOKEN", "author")
	ctx := context.Background()
	var remote problem
	puts := 0
	server := fakeDrafts(t, &remote, &puts)
	dir := example(t)
	if err := run(ctx, []string{"push", dir, "--api", server.URL}, io.Discard); err != nil || remote.Version != 1 {
		t.Fatalf("create: %v version=%d", err, remote.Version)
	}
	// A web edit moved the remote version, which the author reviewed.
	remote.Version = 4
	if err := run(ctx, []string{"push", dir, "--api", server.URL, "--expect-version", "4"}, io.Discard); err != nil || remote.Version != 5 {
		t.Fatalf("reviewed push: %v version=%d", err, remote.Version)
	}
	pulled := filepath.Join(t.TempDir(), "pulled")
	if err := run(ctx, []string{"pull", remote.ID, pulled, "--api", server.URL}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var s state
	if err := readJSON(filepath.Join(pulled, stateName), &s); err != nil || !reflect.DeepEqual(s, state{API: server.URL, ID: remote.ID, Version: 5}) {
		t.Fatalf("pulled state: %+v %v", s, err)
	}
	// After --, a directory may start with a dash.
	t.Chdir(t.TempDir())
	if err := run(ctx, []string{"init", "--", "-p"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"check", "--", "-p"}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestInitUsesProblemTemplate(t *testing.T) {
	var want markdownText
	if err := readJSON("problem-template.json", &want); err != nil || want.Statement == "" || want.Editorial == "" {
		t.Fatalf("template: %+v %v", want, err)
	}
	dir := example(t)
	// The statement also shows the sample case that init writes, so that a new problem passes check without a warning.
	sample := "\n<!-- sample-begin: sample1 -->\n## サンプル 1\n### 入力\n```text\n3 5\n```\n### 出力\n```text\n8\n```\n<!-- sample-end: sample1 -->\n"
	for name, text := range map[string]string{"statement.md": want.Statement + sample, "editorial.md": want.Editorial} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != text {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

// @ADR-0055
func TestPushReportsReplacedRuntimes(t *testing.T) {
	dir := example(t)
	t.Setenv("SHAREOJ_CONFIG_DIR", t.TempDir())
	t.Setenv("SHAREOJ_ACCESS_TOKEN", "author")
	config := strings.ReplaceAll(template, "cpp23-gcc", "cpp17")
	write(t, filepath.Join(dir, "problem.toml"), config)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "PUT" {
			w.WriteHeader(404)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"version":1,"replacedRuntimes":[{"code":"input","from":"cpp17","to":"cpp23-gcc"}]}`, strings.TrimPrefix(r.URL.Path, "/my/problems/"))
	}))
	defer server.Close()
	var out strings.Builder
	if err := run(context.Background(), []string{"push", dir, "--api", server.URL}, &out); err != nil || !strings.Contains(out.String(), "note: input runtime cpp17 was saved as cpp23-gcc") {
		t.Fatal(err, out.String())
	}
	if b, err := os.ReadFile(filepath.Join(dir, "problem.toml")); err != nil || string(b) != config {
		t.Fatal(err)
	}
}
