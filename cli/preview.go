package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed preview
var previewFiles embed.FS

type previewPage struct {
	Title     string  `json:"title"`
	Statement string  `json:"statement"`
	Editorial *string `json:"editorial"`
	images    map[string]string
}

// Read just the files needed for preview. Tests and programs can still be unfinished.
func readPreview(root *os.Root) (previewPage, error) {
	config, err := readConfig(root)
	if err != nil {
		return previewPage{}, err
	}
	page := previewPage{Title: config.Title, images: make(map[string]string)}
	read := func(name string) (string, error) {
		source, err := readMarkdown(root, name)
		if err != nil {
			return "", err
		}
		return rewriteImages(source, func(path string) (string, error) {
			// Give only referenced files a URL. A saved image changes the URL
			// without reading every image on each poll.
			info, err := root.Stat(filepath.FromSlash(path))
			if err != nil || !info.Mode().IsRegular() {
				return "", nil
			}
			key := fmt.Sprintf("%s:%d:%d", path, info.Size(), info.ModTime().UnixNano())
			url := fmt.Sprintf("image/%x", sha256.Sum256([]byte(key)))
			page.images[url] = path
			return url, nil
		})
	}
	page.Statement, err = read(config.Statement)
	if err != nil {
		return previewPage{}, err
	}
	if config.Editorial != nil {
		text, err := read(*config.Editorial)
		if err != nil {
			return previewPage{}, err
		}
		page.Editorial = &text
	}
	return page, nil
}

func previewHandler(root *os.Root, host, prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src data:; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		path, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok || r.Host != host || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		switch path {
		case "", "preview.js", "markdown.js", "markdown.css":
			if path == "" {
				path = "index.html"
			}
			w.Header().Set("Content-Type", map[string]string{
				".html": "text/html; charset=utf-8",
				".js":   "text/javascript",
				".css":  "text/css",
			}[filepath.Ext(path)])
			if strings.HasPrefix(path, "markdown.") {
				path += ".gz"
				w.Header().Set("Content-Encoding", "gzip")
			}
			data, err := previewFiles.ReadFile("preview/" + path)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
			return
		}
		page, err := readPreview(root)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if path == "data" {
			data, _ := json.Marshal(page)
			tag := fmt.Sprintf(`"%x"`, sha256.Sum256(data))
			w.Header().Set("ETag", tag)
			if r.Header.Get("If-None-Match") == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			return
		}
		if name, ok := page.images[path]; ok {
			if data, err := readImage(root, name); err == nil {
				w.Header().Set("Content-Type", http.DetectContentType(data))
				_, _ = w.Write(data)
				return
			}
		}
		http.NotFound(w, r)
	})
}

func preview(ctx context.Context, directory string, out io.Writer, noBrowser bool) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if _, err := readPreview(root); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	host, prefix := listener.Addr().String(), "/"+rand.Text()+"/"
	server := &http.Server{
		Handler:           previewHandler(root, host, prefix),
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second,
	}
	defer func() { _ = server.Close() }()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	url := "http://" + host + prefix
	_, _ = fmt.Fprintf(out, "Preview: %s\nSave to refresh. Press Ctrl+C to stop.\n", url)
	if !noBrowser {
		if err := openBrowser(url); err != nil {
			_, _ = fmt.Fprintln(out, "Could not open a browser automatically; open the URL above.")
		}
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}
