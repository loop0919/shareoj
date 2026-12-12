package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"judge/api/internal/submissions"
)

// @ADR-0055
func TestRetiredCPP17IsHiddenAndReadAsReplacement(t *testing.T) {
	p := submissionHandler{Service: submissions.Service{
		Config: submissions.Config{
			JudgeImage: "sha256:" + strings.Repeat("a", 64), JudgeRuntime: "cpp17-isolate",
			JudgeEnabledRuntimes: "c23-gcc,c23-clang,python314,pypy311,codon020,rust2024,cpp23-gcc,cpp23-clang",
		},
		Submissions: &submissions.Store{},
	}}
	catalog := p.AvailableRuntimes()
	if len(catalog) != 8 {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
	for _, runtime := range catalog {
		if runtime.ID == "cpp17" || runtime.ID == "java24" {
			t.Fatalf("unpublished runtime: %+v", runtime)
		}
	}
	rec := httptest.NewRecorder()
	p.runtimes(rec, httptest.NewRequest("GET", "/runtimes", nil))
	var catalogResult runtimesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &catalogResult); err != nil || catalogResult.Replacements["cpp17"] != "cpp23-gcc" {
		t.Fatal(rec.Body.String())
	}
	for _, runtime := range []string{"java24", "cpp17-local"} {
		r := httptest.NewRequest("POST", "/my/submissions", strings.NewReader(`{"problemId":"11111111-1111-4111-8111-111111111111","runtime":"`+runtime+`","source":"int main(){}"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.submission(w, r, "alice")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_submission") {
			t.Fatalf("%s accepted: %d %s", runtime, w.Code, w.Body.String())
		}
	}
}

func TestRuntimeCatalogFollowsAdmissionConfiguration(t *testing.T) {
	p := submissionHandler{Service: submissions.Service{Config: submissions.Config{JudgeImage: "sha256:" + strings.Repeat("a", 64), JudgeRuntime: "cpp17-isolate"}}}
	for _, enabled := range []string{"", "cpp17,c23-gcc", "none"} {
		p.JudgeEnabledRuntimes = enabled
		r := httptest.NewRecorder()
		p.runtimes(r, httptest.NewRequest("GET", "/runtimes", nil))
		if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(r)
		}
		var response struct {
			Items       []submissions.Runtime
			Maintenance bool
			Languages   []submissions.Language
		}
		if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil || response.Maintenance != (enabled == "none") || (enabled == "none" && len(response.Items) != 0) {
			t.Fatal(r.Body.String())
		}
		// languages lists the catalogue without the retired runtimes, the same in every configuration, even in maintenance.
		var cppRuntimes []string
		for _, language := range response.Languages {
			if language.Key == "cpp" {
				for _, runtime := range language.Runtimes {
					cppRuntimes = append(cppRuntimes, runtime.ID)
				}
			}
		}
		if strings.Join(cppRuntimes, ",") != "cpp23-gcc,cpp23-clang" {
			t.Fatalf("%q: cpp runtimes %v", enabled, cppRuntimes)
		}
		// Only items follow the admission configuration; languages does not.
		items := map[string]bool{}
		for _, runtime := range response.Items {
			items[runtime.ID] = true
		}
		if items["java24"] {
			t.Fatal("unverified runtime published")
		}
		if items["c23-gcc"] != (enabled == "cpp17,c23-gcc") {
			t.Fatal(r.Body.String())
		}
	}
	p.JudgeImage = ""
	if len(p.AvailableRuntimes()) != 0 {
		t.Fatal("disabled judge advertised runtimes")
	}
}

func TestMaintenanceRejectsAllJudgeRequestsBeforeCreatingJobs(t *testing.T) {
	p := submissionHandler{Service: submissions.Service{Config: submissions.Config{JudgeEnabledRuntimes: "none"}, Submissions: &submissions.Store{}}}
	// admission --pause also clears the digest. Maintenance must take priority.
	for _, body := range []string{
		`{"source":"normal"}`, `{"contestId":"contest"}`, `{"easyTest":true}`,
		`{"generation":{"mode":"input"}}`, `{"generation":{"mode":"output"}}`, `{"generation":{"mode":"validation"}}`,
	} {
		w := httptest.NewRecorder()
		p.submission(w, httptest.NewRequest("POST", "/my/submissions", strings.NewReader(body)), "alice")
		if w.Code != 503 || !strings.Contains(w.Body.String(), "judge_maintenance") {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	// An unavailable configuration is not announced as planned maintenance.
	p.JudgeEnabledRuntimes = ""
	w := httptest.NewRecorder()
	p.runtimes(w, httptest.NewRequest("GET", "/runtimes", nil))
	if strings.Contains(w.Body.String(), `"maintenance":true`) {
		t.Fatal(w.Body.String())
	}
}

// @ADR-0055
func TestKizuSubmissionCatalog(t *testing.T) {
	p := submissionHandler{Service: submissions.Service{Config: submissions.Config{
		JudgeImage: "sha256:" + strings.Repeat("a", 64), JudgeRuntime: "cpp17-isolate",
	}}}
	for _, tc := range []struct {
		enabled, item, replacement string
		compatibility              bool
	}{
		{"kizu025", "kizu025", "", false},
		{"kizu025,kizu035", "kizu035", "kizu035", true},
		{"kizu035", "kizu035", "kizu035", false},
		{"none", "", "", false},
	} {
		p.JudgeEnabledRuntimes = tc.enabled
		rec := httptest.NewRecorder()
		p.runtimes(rec, httptest.NewRequest("GET", "/runtimes", nil))
		var got runtimesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if (tc.item == "" && len(got.Items) != 0) || (tc.item != "" && (len(got.Items) != 1 || got.Items[0].ID != tc.item)) ||
			got.Replacements["kizu025"] != tc.replacement || (tc.compatibility && (len(got.Compatibility) != 1 || got.Compatibility[0].ID != "kizu025")) ||
			(!tc.compatibility && len(got.Compatibility) != 0) {
			t.Errorf("%s: items=%v compatibility=%v replacements=%v", tc.enabled, got.Items, got.Compatibility, got.Replacements)
		}
	}
}
