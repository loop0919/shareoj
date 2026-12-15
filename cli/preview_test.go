package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewCommand(t *testing.T) {
	t.Setenv("SHAREOJ_API_URL", "invalid")
	dir := example(t)
	t.Chdir(dir)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	for _, args := range [][]string{{"preview", "--no-browser"}, {"preview", dir, "--no-browser"}} {
		var out strings.Builder
		if err := run(ctx, args, &out); err != nil || !strings.HasPrefix(out.String(), "Preview: http://127.0.0.1:") {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
	}
	if _, err := os.Stat(stateName); !os.IsNotExist(err) {
		t.Fatal("preview created draft state")
	}
	write(t, "problem.toml", "statement = '../outside.md'")
	if err := run(ctx, []string{"preview", "--no-browser"}, io.Discard); err == nil || !strings.Contains(err.Error(), "inside") {
		t.Fatalf("accepted a path outside the problem: %v", err)
	}
}

const previewOrigin = "http://127.0.0.1:12345/session/"

func previewRequest(t *testing.T, dir string) func(path, tag string) *httptest.ResponseRecorder {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	handler := previewHandler(root, "127.0.0.1:12345", "/session/")
	return func(path, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, previewOrigin+path, nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
}

func TestPreviewReloadsJustTheConfiguredMarkdown(t *testing.T) {
	dir := t.TempDir()
	get := previewRequest(t, dir)
	config := filepath.Join(dir, "problem.toml")
	write(t, config, "title = '問題'\nstatement = 'q.md'\n[tests]\ndirectory = 'unfinished'")
	write(t, filepath.Join(dir, "q.md"), "初稿")
	first := get("data", "")
	var page previewPage
	if err := json.Unmarshal(first.Body.Bytes(), &page); err != nil || page.Title != "問題" || page.Statement != "初稿" || page.Editorial != nil {
		t.Fatalf("%s: %v", first.Body, err)
	}
	tag := first.Header().Get("ETag")
	if same := get("data", tag); tag == "" || same.Code != 304 || same.Body.Len() != 0 {
		t.Fatal("unchanged draft did not return 304")
	}

	write(t, config, "statement = 'q.md'\neditorial = 'solution.md'")
	if w := get("data", tag); w.Code != 422 || !strings.Contains(w.Body.String(), "solution.md") {
		t.Fatalf("missing editorial: %d %s", w.Code, w.Body)
	}
	write(t, filepath.Join(dir, "q.md"), "修正")
	write(t, filepath.Join(dir, "solution.md"), "解説")
	w := get("data", tag)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Statement != "修正" || page.Editorial == nil || *page.Editorial != "解説" {
		t.Fatalf("reload: %s %v", w.Body, err)
	}
}

func TestPreviewServesOnlyReferencedImages(t *testing.T) {
	dir := example(t)
	get := previewRequest(t, dir)
	figure := pngBytes(t, 4, 4)
	path := filepath.Join(dir, "my fig.png")
	write(t, path, string(figure))
	write(t, filepath.Join(dir, "editorial.md"), "![図](<my fig.png>)")
	first := get("data", "")
	var page previewPage
	if err := json.Unmarshal(first.Body.Bytes(), &page); err != nil || page.Editorial == nil {
		t.Fatal(first.Body)
	}
	match := imageRef.FindStringSubmatch(*page.Editorial)
	if match == nil || !strings.HasPrefix(match[1], "image/") {
		t.Fatal(*page.Editorial)
	}
	ref := match[1]
	if w := get(ref, ""); w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), figure) {
		t.Fatal("missing image")
	}
	write(t, path, string(pngBytes(t, 32, 32)))
	if w := get("data", first.Header().Get("ETag")); w.Code != 200 || strings.Contains(w.Body.String(), ref) {
		t.Fatal("image did not refresh")
	}
	for _, name := range []string{ref, "problem.toml", "statement.md", "my%20fig.png", "tests/sample1.in", "../data"} {
		if w := get(name, ""); w.Code != 404 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestPreviewEmbedsRendererAndFonts(t *testing.T) {
	get := previewRequest(t, t.TempDir())
	for path, want := range map[string]string{
		"": "preview.js", "preview.js": "renderProblemMarkdown", "markdown.js": "renderProblemMarkdown", "markdown.css": "data:font/woff2;base64,",
	} {
		w := get(path, "")
		var body io.Reader = w.Body
		if w.Header().Get("Content-Encoding") == "gzip" {
			reader, err := gzip.NewReader(body)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			body = reader
		}
		data, err := io.ReadAll(body)
		if err != nil || !bytes.Contains(data, []byte(want)) {
			t.Errorf("%s missing %s: %v", path, want, err)
		}
	}
}
