package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"judge/api/internal/contests"
	"judge/api/internal/moderation"
)

// The contract files hold what clients rely on: every route with whether it needs a sign-in, and the public
// OpenAPI document. A change to either shows up as a diff in the pull request. Rewrite them on purpose with
// go test ./internal/httpapi -run Contract -update
var updateContracts = flag.Bool("update", false, "rewrite the contract files in testdata/contract")

// checkContract compares got with testdata/contract/name, or writes it there under -update.
func checkContract(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "contract", name)
	if *updateContracts {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; write it with go test ./internal/httpapi -run Contract -update", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s changed:\n%s\nIf the change is meant, rewrite it with go test ./internal/httpapi -run Contract -update", path, lineDiff(string(want), string(got)))
	}
}

// lineDiff lists the lines only one side has, which is enough to see what a contract change is.
func lineDiff(want, got string) string {
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	var out []string
	for _, line := range wantLines {
		if !slices.Contains(gotLines, line) {
			out = append(out, "- "+line)
		}
	}
	for _, line := range gotLines {
		if !slices.Contains(wantLines, line) {
			out = append(out, "+ "+line)
		}
	}
	if len(out) == 0 {
		return "(the same lines in another order)"
	}
	if len(out) > 40 {
		out = append(out[:40], fmt.Sprintf("… and %d more lines", len(out)-40))
	}
	return strings.Join(out, "\n")
}

type recordedRoute struct {
	pattern string
	handler http.Handler
}

type routeRecorder struct{ routes []recordedRoute }

func (r *routeRecorder) Handle(pattern string, handler http.Handler) {
	r.routes = append(r.routes, recordedRoute{pattern, handler})
}

func (r *routeRecorder) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	r.Handle(pattern, http.HandlerFunc(handler))
}

type rejectingVerifier struct{}

func (rejectingVerifier) Verify(context.Context, string) (string, error) {
	return "", errors.New("contract test")
}

// contractDependencies turns on every route that depends on configuration, so the list is complete.
func contractDependencies() handlerDependencies {
	return handlerDependencies{
		Contests:         &contests.Store{},
		Moderation:       &moderation.Store{},
		Verifier:         rejectingVerifier{},
		LocalFiles:       http.NotFoundHandler(),
		DiscordPublicKey: make(ed25519.PublicKey, ed25519.PublicKeySize),
		DiscordGuild:     "guild",
		DiscordUser:      "user",
	}
}

// signIn reports whether a request without a token is refused for want of one.
func signIn(t *testing.T, route recordedRoute) (required bool) {
	method, path, _ := strings.Cut(route.pattern, " ")
	if path == "" {
		method, path = "GET", method
	}
	w := httptest.NewRecorder()
	func() {
		// A public handler without a database may panic; that only says it did not ask for a sign-in.
		defer func() { _ = recover() }()
		route.handler.ServeHTTP(w, httptest.NewRequest(method, strings.TrimSuffix(path, "{$}"), nil))
	}()
	return w.Code == http.StatusUnauthorized && strings.Contains(w.Body.String(), "authentication_required")
}

func TestRouteContract(t *testing.T) {
	recorder := &routeRecorder{}
	registerAll(recorder, AuthConfig{}, contractDependencies())
	lines := make([]string, 0, len(recorder.routes))
	seen := map[string]bool{}
	for _, route := range recorder.routes {
		if seen[route.pattern] {
			t.Errorf("%s is registered twice", route.pattern)
		}
		seen[route.pattern] = true
		access := "public"
		if signIn(t, route) {
			access = "sign-in"
		}
		lines = append(lines, route.pattern+"\t"+access)
	}
	slices.Sort(lines)
	checkContract(t, "routes.txt", []byte(strings.Join(lines, "\n")+"\n"))
}

func TestOpenAPIContract(t *testing.T) {
	mux := newMux(AuthConfig{}, handlerDependencies{Contests: &contests.Store{}})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/openapi.json", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/openapi.json: %d", w.Code)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, w.Body.Bytes(), "", "  "); err != nil {
		t.Fatal(err)
	}
	out.WriteByte('\n')
	checkContract(t, "openapi.json", out.Bytes())
}
