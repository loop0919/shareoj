package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"judge/api/internal/moderation"
	"judge/api/internal/profiles"
)

// TestModerationAPI pins the operator's routes: what they answer the operator, that anyone else changes nothing, and
// the code of each refusal.
func TestModerationAPI(t *testing.T) {
	f, _ := newDiscordFixture(t)
	sign := newSigningFixture(t)
	h := newHandler(AuthConfig{}, handlerDependencies{
		Profiles:   profiles.New(f.store.Pool()),
		Verifier:   newCognitoVerifier(sign.server.URL, "client"),
		Operators:  map[string]bool{"op": true},
		Moderation: &moderation.Store{Pool: f.store.Pool(), Operators: map[string]bool{"op": true}},
	})
	send := func(method, path, owner, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if owner != "" {
			r.Header.Set("Authorization", "Bearer "+sign.token(t, owner, nil))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s (%s): %d want %d: %s", method, path, owner, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	fail := func(method, path, owner, body string, want int, code string) {
		t.Helper()
		if got := send(method, path, owner, body, want); got != `{"error":"`+code+`"}`+"\n" {
			t.Fatalf("%s %s (%s): %s want %s", method, path, owner, got, code)
		}
	}
	state := func() string {
		var s string
		err := f.store.Pool().QueryRow(context.Background(), `SELECT (SELECT count(*) FROM account_suspensions)||'/'||(SELECT count(*) FROM problem_drafts WHERE published_at IS NOT NULL)||'/'||(SELECT count(*) FROM user_profiles WHERE handle='mallory')`).Scan(&s)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	var in struct {
		Target     moderation.Target    `json:"target"`
		Suspension moderation.Outcome   `json:"suspension"`
		List       []moderation.Outcome `json:"suspensions"`
	}
	read := func(body string) {
		t.Helper()
		in.Target, in.Suspension, in.List = moderation.Target{}, moderation.Outcome{}, nil
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
	}

	// Anyone but an operator is refused before the store is touched, and nothing changes.
	before := state()
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/my/moderation/targets?target=mallory", ""},
		{"GET", "/my/moderation/suspensions", ""},
		{"POST", "/my/moderation/suspensions", `{"target":"mallory"}`},
		{"DELETE", "/my/moderation/suspensions/1", ""},
	} {
		fail(c.method, c.path, "alice", c.body, 404, "not_found")
		send(c.method, c.path, "", c.body, 401)
	}
	if state() != before {
		t.Fatalf("a refused call changed the database: %s -> %s", before, state())
	}

	// Look first.
	read(send("GET", "/my/moderation/targets?target=mallory", "op", "", 200))
	if tg := in.Target; tg.Owner != "mallory" || tg.Handle != "mallory" || tg.Operator || tg.Problems != 2 || tg.Posts != 1 || tg.Contests != 1 || tg.Submissions != 3 || tg.Suspension != 0 {
		t.Fatalf("target: %+v", tg)
	}
	read(send("GET", "/my/moderation/targets?target=operator", "op", "", 200))
	if !in.Target.Operator {
		t.Fatalf("operator target: %+v", in.Target)
	}
	read(send("GET", "/my/moderation/suspensions", "op", "", 200))
	if in.List == nil || len(in.List) != 0 {
		t.Fatalf("empty list: %+v", in.List)
	}
	if got := send("GET", "/my/moderation/suspensions", "op", "", 200); !strings.Contains(got, `"suspensions":[]`) {
		t.Fatalf("empty list body: %s", got)
	}

	// Suspend, twice.
	read(send("POST", "/my/moderation/suspensions", "op", `{"target":"@Mallory"}`, 200))
	first := in.Suspension
	if first.Number == 0 || first.Owner != "mallory" || first.Handle != "mallory" || first.Already || first.Problems != 2 || first.Posts != 1 || first.Contests != 1 {
		t.Fatalf("suspension: %+v", first)
	}
	read(send("GET", "/my/moderation/targets?target=mallory", "op", "", 200))
	if in.Target.Suspension != first.Number {
		t.Fatalf("target after suspension: %+v", in.Target)
	}
	read(send("POST", "/my/moderation/suspensions", "op", `{"target":"`+first.Handle+`"}`, 200))
	if second := in.Suspension; second.Number != first.Number || !second.Already {
		t.Fatalf("repeat: %+v", second)
	}
	read(send("GET", "/my/moderation/suspensions", "op", "", 200))
	if len(in.List) != 1 || in.List[0].Number != first.Number || in.List[0].Owner != "mallory" {
		t.Fatalf("list: %+v", in.List)
	}

	// Refusals.
	count := state()
	fail("GET", "/my/moderation/targets", "op", "", 404, "target_not_found")
	fail("GET", "/my/moderation/targets?target=", "op", "", 404, "target_not_found")
	fail("GET", "/my/moderation/targets?target=nobody-here", "op", "", 404, "target_not_found")
	fail("POST", "/my/moderation/suspensions", "op", `{"target":"nobody-here"}`, 404, "target_not_found")
	fail("POST", "/my/moderation/suspensions", "op", `{}`, 404, "target_not_found")
	fail("POST", "/my/moderation/suspensions", "op", `{"target":"operator"}`, 409, "target_is_operator")
	fail("POST", "/my/moderation/suspensions", "op", `{"target":`, 400, "invalid_request")
	fail("POST", "/my/moderation/suspensions", "op", `{"target":"bob","extra":1}`, 400, "invalid_request")
	fail("DELETE", "/my/moderation/suspensions/999", "op", "", 404, "suspension_not_found")
	fail("DELETE", "/my/moderation/suspensions/abc", "op", "", 404, "suspension_not_found")
	fail("DELETE", "/my/moderation/suspensions/0", "op", "", 404, "suspension_not_found")
	fail("DELETE", "/my/moderation/suspensions/-1", "op", "", 404, "suspension_not_found")
	if state() != count {
		t.Fatalf("a refusal changed the database: %s -> %s", count, state())
	}

	// A handle someone else took after the suspension keeps the lift from happening.
	f.exec(`UPDATE user_profiles SET handle='mallory' WHERE owner_id='bob'`)
	fail("DELETE", "/my/moderation/suspensions/"+jsonNumber(first.Number), "op", "", 409, "handle_taken")
	f.exec(`UPDATE user_profiles SET handle='bob' WHERE owner_id='bob'`)

	// Lift, twice.
	read(send("DELETE", "/my/moderation/suspensions/"+jsonNumber(first.Number), "op", "", 200))
	if l := in.Suspension; l.Number != first.Number || l.Owner != "mallory" || l.Already || l.Contests != 1 {
		t.Fatalf("lift: %+v", l)
	}
	read(send("DELETE", "/my/moderation/suspensions/"+jsonNumber(first.Number), "op", "", 200))
	if !in.Suspension.Already {
		t.Fatalf("second lift: %+v", in.Suspension)
	}
	read(send("GET", "/my/moderation/suspensions", "op", "", 200))
	if len(in.List) != 0 {
		t.Fatalf("list after lift: %+v", in.List)
	}

	// The routes are not part of the public documentation.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if strings.Contains(w.Body.String(), "moderation") {
		t.Fatal("moderation routes are documented")
	}
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
