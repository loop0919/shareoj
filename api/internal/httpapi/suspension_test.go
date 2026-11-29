package httpapi

import (
	"context"
	"strings"
	"testing"

	"judge/api/internal/moderation"
	"judge/api/internal/problems"
)

// A suspended account's tokens are refused on every authenticated route until the suspension is lifted, as a deleted
// account's are for good.
func TestSuspendedAccountIsRefused(t *testing.T) {
	f := newFeaturedTest(t)
	ctx := context.Background()
	store := &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{}}
	published := f.draft("bob", 3)
	f.request("PUT", "/my/problems/"+published.ID+"/publication", "bob", map[string]any{"version": published.Version, "publish": true}, 200)
	fixed := func(path string) func() string { return func() string { return path } }
	routes := []struct {
		method string
		path   func() string
		body   any
		ok     int
	}{
		{"GET", fixed("/my/profile"), nil, 200},
		{"GET", fixed("/my/problems"), nil, 200},
		{"PUT", func() string { return "/my/problems/" + newSubmissionID() }, map[string]any{"version": 0, "draft": problems.Draft{Title: "停止の試験", Markdown: "本文", TimeLimitMS: "1000", MemoryLimitMB: "256"}}, 200},
		{"POST", fixed("/my/submissions"), map[string]any{"problemId": published.ID, "runtime": "cpp17", "source": "int main(){}"}, 202},
	}
	// check sends every route as owner, who is refused with the code, or served when the code is "".
	check := func(owner, code string) {
		t.Helper()
		for _, r := range routes {
			if code == "" {
				f.request(r.method, r.path(), owner, r.body, r.ok)
				continue
			}
			path := r.path()
			if body := strings.TrimSpace(f.request(r.method, path, owner, r.body, 401)); body != `{"error":"`+code+`"}` {
				t.Fatalf("%s %s (%s): %s, want %s", r.method, path, owner, body, code)
			}
		}
	}
	suspension, err := store.Suspend(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	check("alice", "account_suspended")
	check("bob", "")
	if _, err = store.Lift(ctx, suspension.Number); err != nil {
		t.Fatal(err)
	}
	check("alice", "")
	f.exec(`UPDATE user_profiles SET handle='deleted_0123456789a',deleted_at=now() WHERE owner_id='carol'`)
	check("carol", "account_deleted")
}
