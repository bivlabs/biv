package browser

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewPagesServeOnlyThePageFolder(t *testing.T) {
	ws := t.TempDir()
	site := filepath.Join(ws, "site")
	files := map[string]string{
		"index.html": "<!doctype html><p>Todo</p>", "app.js": "list()", "assets/logo.svg": "<svg/>",
		".env": "SECRET=1", ".git/config": "[core]", "Tool.app/inside.txt": "bundle",
	}
	for name, data := range files {
		path := filepath.Join(site, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(site, "run.command"), []byte("echo no"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "outside.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(ws, "outside.txt"), filepath.Join(site, "link.txt")); err != nil {
		t.Fatal(err)
	}
	var pages previewPages
	address, err := pages.open(ws, filepath.Join(site, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(method, address, host string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(body)
	}
	base, ok := strings.CutSuffix(address, "index.html")
	if !ok || !strings.HasPrefix(address, "http://127.0.0.1:") {
		t.Fatal(address)
	}
	for _, name := range []string{"index.html", "app.js", "assets/logo.svg"} {
		if code, body := get(http.MethodGet, base+name, ""); code != http.StatusOK || body != files[name] {
			t.Errorf("%s: %d %q", name, code, body)
		}
	}
	for _, name := range []string{"", "assets", ".env", ".git/config", "Tool.app/inside.txt", "run.command", "link.txt", "../outside.txt", "%2e%2e/outside.txt", "missing.html"} {
		if code, _ := get(http.MethodGet, base+name, ""); code != http.StatusNotFound {
			t.Errorf("served %q: %d", name, code)
		}
	}
	port := strings.Split(strings.TrimPrefix(address, "http://127.0.0.1:"), "/")[0]
	token := strings.Split(strings.TrimPrefix(address, "http://127.0.0.1:"+port+"/"), "/")[0]
	if code, _ := get(http.MethodGet, address, "localhost:"+port); code != http.StatusOK {
		t.Errorf("the other loopback name: %d", code)
	}
	if code, _ := get(http.MethodGet, address, "attacker.example:"+port); code != http.StatusNotFound {
		t.Errorf("another host name: %d", code)
	}
	if code, _ := get(http.MethodGet, strings.Replace(address, token, "guessed", 1), ""); code != http.StatusNotFound {
		t.Errorf("a guessed folder: %d", code)
	}
	if code, _ := get(http.MethodPost, address, ""); code != http.StatusMethodNotAllowed {
		t.Errorf("a write: %d", code)
	}
	if again, err := pages.open(ws, filepath.Join(site, "app.js")); err != nil || again != base+"app.js" {
		t.Errorf("same folder, new address %q, %v", again, err)
	}
	if other, err := pages.open(ws, filepath.Join(ws, "outside.txt")); err != nil || strings.Contains(other, token) {
		t.Errorf("another folder shares the address %q, %v", other, err)
	}
	if err := pages.close(); err != nil {
		t.Fatal(err)
	}
	if res, err := client.Get(address); err == nil {
		res.Body.Close()
		t.Fatal("served after close")
	}
}
