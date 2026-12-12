package browser

import (
	"context"
	"encoding/base64"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPreviewUsesOneVisibleTabAndTypedOfflineBytes(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), []byte("fake window driver"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	page := Preview{URL: "http://localhost:8080/test"}
	if err := m.Preview(ctx, "ws", "run", page); err != nil {
		t.Fatal(err)
	}
	for _, mime := range []string{"image/png", "application/pdf", "text/plain;charset=utf-8"} {
		data := []byte("<script>not a page</script>")
		if err := m.Preview(ctx, "ws", "run", Preview{MediaType: mime, Data: data}); err != nil {
			t.Fatal(err)
		}
		if len(*launches) != 1 || (*launches)[0].url != "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data) {
			t.Fatalf("wrong preview navigation for %s", mime)
		}
	}
	for _, bad := range []Preview{{URL: "file:///unsafe.command"}, {URL: "http://example.org:80/"}, {MediaType: "text/html"}} {
		if err := m.Preview(ctx, "ws", "run", bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestWorkspacePreviewOriginAndStorage(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	a, b := t.TempDir(), t.TempDir()
	for _, ws := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(ws, "index.html"), []byte("<!doctype html>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	type location struct{ url, origin, storage string }
	open := func(ws string) location {
		t.Helper()
		if err := m.Preview(t.Context(), ws, "r", Preview{Page: filepath.Join(ws, "index.html")}); err != nil {
			t.Fatal(err)
		}
		driver := (*launches)[len(*launches)-1]
		u, err := url.Parse(driver.url)
		if err != nil {
			t.Fatal(err)
		}
		for _, arg := range driver.args {
			if dir, ok := strings.CutPrefix(arg, "--user-data-dir="); ok {
				return location{u.String(), u.Scheme + "://" + u.Host, dir}
			}
		}
		t.Fatal("no storage")
		return location{}
	}
	first := open(a)
	if err := os.WriteFile(filepath.Join(first.storage, "seed"), []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	second := open(b)
	if first.origin == second.origin || first.storage == second.storage {
		t.Fatal(first, second)
	}
	if _, err := os.Stat(filepath.Join(second.storage, "seed")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	again := open(a)
	data, err := os.ReadFile(filepath.Join(again.storage, "seed"))
	if first != again || err != nil || string(data) != "one" {
		t.Fatal(first, again, string(data), err)
	}
}

func TestCheckedDevWindowsPartitionReusedPort(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	const address = "http://127.0.0.1:4123/app?q=1"
	open := func(ws string, check bool) string {
		t.Helper()
		if check {
			info, err := m.Open(t.Context(), OpenRequest{Workspace: ws, RunID: "r", Visible: true, Loop: true, Dev: true, URL: address})
			if err != nil || info.URL != address {
				t.Fatal(info, err)
			}
		} else if err := m.Preview(t.Context(), ws, "r", Preview{URL: address}); err != nil {
			t.Fatal(err)
		}
		d := (*launches)[len(*launches)-1]
		virtual := d.url
		p := m.pages[pageKey(ws, "r")]
		if p.app.source(virtual) != address || virtual == address {
			t.Fatal(virtual)
		}
		m.closePage(ws, "r")
		return virtual
	}
	a, b := t.TempDir(), t.TempDir()
	check := open(a, true)
	other := open(b, false)
	again := open(a, false)
	if check != again || check == other {
		t.Fatal(check, other, again)
	}
}

func TestCheckedPreviewRefusesLostStorage(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	launch := m.launch
	m.launch = func(ctx context.Context, path string, args []string) (driver, error) {
		d, err := launch(ctx, path, args)
		if err != nil {
			return nil, err
		}
		return resourceDriver{d.(*windowDriver)}, nil
	}
	q := OpenRequest{Workspace: t.TempDir(), RunID: "r", Loop: true, Visible: true, Dev: true, URL: "http://localhost:8000/result"}
	info, err := m.Open(t.Context(), q)
	if err != nil || info.StateLocator == "" || info.DocumentSHA256 == "" {
		t.Fatal(info, err)
	}
	m.closePage(q.Workspace, q.RunID)
	target := Preview{URL: q.URL, Version: info.DocumentSHA256, Data: []byte("resource"), StateLocator: info.StateLocator, CheckOwner: func(context.Context) error { return nil }}
	if err := m.Preview(t.Context(), q.Workspace, q.RunID, target); err != nil {
		t.Fatal(err)
	}
	m.closePage(q.Workspace, q.RunID)
	if err := m.Forget(); err != nil {
		t.Fatal(err)
	}
	if err := m.Preview(t.Context(), q.Workspace, q.RunID, target); !errors.Is(err, ErrPreviewState) || len(*launches) != 2 {
		t.Fatal(err, len(*launches))
	}
}

func TestPreviewOpensAWorkspacePageFromItsFolder(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), []byte("fake window driver"), 0700); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(t.TempDir(), "index.html")
	if err := os.WriteFile(page, []byte("<!doctype html><p>Todo</p>"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := m.Preview(ctx, "ws", "run", Preview{Page: page}); err != nil {
		t.Fatal(err)
	}
	if len(*launches) != 1 {
		t.Fatalf("%d windows", len(*launches))
	}
	address := (*launches)[0].url
	if !strings.HasPrefix(address, "http://127.0.0.1:") || !strings.HasSuffix(address, "/index.html") {
		t.Fatalf("page opened at %q", address)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || string(body) != "<!doctype html><p>Todo</p>" {
		t.Fatalf("served %d %q, %v", res.StatusCode, body, err)
	}
	for _, bad := range []Preview{{Page: page, URL: "http://localhost:8080/"}, {Page: page, MediaType: "text/html"}} {
		if err := m.Preview(ctx, "ws", "run", bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestPreviewCodeHasNoSystemOpener(t *testing.T) {
	for _, dir := range []string{".", "../service", "../server/rpc", "../tools"} {
		files, err := filepath.Glob(filepath.Join(dir, "preview*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal(dir, err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				if imp.Path.Value == `"os/exec"` || imp.Path.Value == `"C"` ||
					strings.Contains(imp.Path.Value, "oscommand") || strings.Contains(imp.Path.Value, "/authflow") {
					t.Errorf("%s imports %s", path, imp.Path.Value)
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					switch id.Name {
					case "StartProcess", "Exec", "ForkExec", "OpenBrowserURL", "OpenURL", "OpenFileWithDefaultApp", "LSOpenCFURLRef", "OpenDefault", "showInBrowser", "ShowInBrowser", "LaunchServices", "ShellExecute":
						t.Errorf("%s uses system opener %s", path, id.Name)
					}
				}
				return true
			})
		}
	}
}
