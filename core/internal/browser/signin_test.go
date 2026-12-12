package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop/screen"
	"github.com/bivlabs/biv/core/protocol"
)

type signinScript struct {
	mu      sync.Mutex
	final   string
	secret  string
	decided map[string]string
}

type signinDriver struct {
	driver
	s *signinScript
}

func (d signinDriver) call(ctx context.Context, session, method string, params, out any) error {
	d.s.mu.Lock()
	final, secret := d.s.final, d.s.secret
	if p, ok := params.(map[string]any); ok && strings.HasPrefix(method, "Fetch.") {
		if id, ok := p["requestId"].(string); ok {
			d.s.decided[id] = method
		}
	}
	d.s.mu.Unlock()
	switch {
	case method == "Runtime.evaluate" && final != "":
		return json.Unmarshal([]byte(fmt.Sprintf(`{"result":{"value":{"url":%q}}}`, final)), out)
	case method == "Accessibility.getFullAXTree" && secret != "":
		return json.Unmarshal([]byte(fmt.Sprintf(`{"nodes":[{"nodeId":"root","childIds":["field"]},{"nodeId":"field","parentId":"root","backendDOMNodeId":10,"role":{"value":"textbox"},"name":{"value":%q},"value":{"value":%q}}]}`, secret, secret)), out)
	case method == "DOM.describeNode" && secret != "":
		return json.Unmarshal([]byte(`{"node":{"localName":"input","attributes":["type","password"]}}`), out)
	}
	return d.driver.call(ctx, session, method, params, out)
}

func signinManager(t *testing.T, s *signinScript) (*Manager, *[]*windowDriver, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "browser")
	m, drivers := windowManager(t, root)
	exe := filepath.Join(root, "fake-browser")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Configure(Config{Executable: exe}); err != nil {
		t.Fatal(err)
	}
	m.allowLocal = true
	s.decided = map[string]string{}
	launch := m.launch
	m.launch = func(ctx context.Context, path string, args []string) (driver, error) {
		d, err := launch(ctx, path, args)
		return signinDriver{d, s}, err
	}
	return m, drivers, root
}

func signinOwner(m *Manager, typed func(dir string)) *[]string {
	var dirs []string
	var done chan struct{}
	m.owner = ownerWindows{
		start: func(cmd *exec.Cmd) (ownerProcess, error) {
			for _, a := range cmd.Args {
				if dir, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
					dirs = append(dirs, dir)
					if typed != nil {
						typed(dir)
					}
				}
			}
			done = make(chan struct{})
			return ownerProcess{42, done}, nil
		},
		terminate: func(context.Context, int) error { close(done); return nil },
		wait: func(ctx context.Context, p ownerProcess) bool {
			select {
			case <-p.done:
				return true
			case <-ctx.Done():
				return false
			}
		},
	}
	return &dirs
}

func signinAnswer(continued bool, seen *[]string) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, _ string) (bool, error) {
		if n := screen.QuestionNotice(ctx); n != nil && seen != nil {
			*seen = append(*seen, n.Event+" "+n.Subject)
		}
		return continued, nil
	}
}

func signinOpen(ctx context.Context, m *Manager, run, url string, site SiteAccess) (PageInfo, error) {
	return m.Open(ctx, OpenRequest{URL: url, Visible: true, Masked: true, Workspace: "ws", RunID: run, Site: site})
}

func signinDataDir(d *windowDriver) string {
	for _, a := range d.args {
		if dir, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
			return dir
		}
	}
	return ""
}

func signinLast(drivers *[]*windowDriver) string { return signinDataDir((*drivers)[len(*drivers)-1]) }

func signinContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func signinFilesWith(t *testing.T, root, secret string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte(secret)) {
			found = append(found, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestSigninKeepThenUseOnlyThatSite(t *testing.T) {
	for _, tc := range []struct {
		name      string
		continued bool
	}{{"Continue", true}, {"Cancel", false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := signinContext(t)
			m, drivers, root := signinManager(t, &signinScript{})
			dirs := signinOwner(m, nil)
			origin, shared := "https://www.one.test", filepath.Join(root, "biv")
			profile := filepath.Join(root, "profiles", signinProfile(origin))
			kept := filepath.Join(profile, "data")
			if _, err := signinOpen(ctx, m, "r", origin+"/login", SiteAccess{}); err != nil || signinLast(drivers) != shared {
				t.Fatalf("first open: %v in %s", err, signinLast(drivers))
			}
			var seen []string
			var pending Profile
			got, err := m.KeepSite(ctx, "ws", "r", "one.test", "Keep it.", func(qctx context.Context, prompt string) (bool, error) {
				data, err := os.ReadFile(filepath.Join(profile, "profile.json"))
				if err != nil || json.Unmarshal(data, &pending) != nil {
					t.Errorf("no pending profile during the handoff: %v", err)
				}
				return signinAnswer(tc.continued, &seen)(qctx, prompt)
			})
			if err != nil {
				t.Fatal(err)
			}
			if !pending.Kept || pending.Ready || pending.Site != "one.test" || !slices.Equal(pending.Origins, []string{origin}) {
				t.Fatalf("pending profile: %+v", pending)
			}
			if !slices.Equal(*dirs, []string{kept}) || !slices.Equal(seen, []string{"handoff_waiting " + origin}) {
				t.Fatalf("sign-in window in %v, questions %v", *dirs, seen)
			}
			sites, err := m.KeptSites()
			if err != nil {
				t.Fatal(err)
			}
			if !tc.continued {
				if _, statErr := os.Stat(profile); got.Kept != nil || len(sites) != 0 || signinLast(drivers) != shared || !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("cancel kept %+v %v in %s: %v", got.Kept, sites, signinLast(drivers), statErr)
				}
				return
			}
			want := KeptSite{Site: "one.test", Origin: origin}
			if got.Kept == nil || *got.Kept != want || got.SessionOnly != "" || !slices.Equal(sites, []KeptSite{want}) || signinLast(drivers) != kept {
				t.Fatalf("keep: %+v %q %v in %s", got.Kept, got.SessionOnly, sites, signinLast(drivers))
			}
			m.closePage("ws", "r")
			for _, step := range []struct{ url, dir, kept string }{
				{origin + "/account", kept, origin},
				{"https://two.test/", shared, ""},
				{"https://one.test/", shared, ""},
				{origin + "/again", kept, origin},
			} {
				if _, err := signinOpen(ctx, m, "r", step.url, SiteAccess{}); err != nil {
					t.Fatal(step.url, err)
				}
				if p := m.pages[pageKey("ws", "r")]; signinLast(drivers) != step.dir || p.kept != step.kept {
					t.Fatalf("%s opened in %s, kept %q", step.url, signinLast(drivers), p.kept)
				}
			}
		})
	}
}

func TestSigninWindowNeverLeavesItsSite(t *testing.T) {
	ctx := signinContext(t)
	s := &signinScript{}
	m, _, _ := signinManager(t, s)
	signinOwner(m, nil)
	origin := "https://one.test"
	if _, err := signinOpen(ctx, m, "r", origin+"/login", SiteAccess{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.KeepSite(ctx, "ws", "r", "", "Keep it.", signinAnswer(true, nil)); err != nil {
		t.Fatal(err)
	}
	decide := func(id, url string) string {
		p := m.pages[pageKey("ws", "r")]
		p.ev.Lock()
		session, frame := p.session, p.mainFrame
		p.ev.Unlock()
		params := fmt.Sprintf(`{"requestId":%q,"frameId":%q,"resourceType":"Document","request":{"method":"GET","url":%q}}`, id, frame, url)
		if err := p.networkEvent(packet{SessionID: session, Method: "Fetch.requestPaused", Params: json.RawMessage(params)}); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.decided[id]
	}
	if got := decide("same", origin+"/next"); got != "Fetch.continueRequest" {
		t.Fatalf("same site: %s", got)
	}
	if got := decide("away", "https://two.test/"); got != "Fetch.failRequest" {
		t.Fatalf("kept window left its site: %s", got)
	}
	m.closePage("ws", "r")
	s.mu.Lock()
	s.final = "https://two.test/landing"
	s.mu.Unlock()
	if _, err := signinOpen(ctx, m, "r", origin+"/go", SiteAccess{}); err == nil {
		t.Fatal("a redirect off the kept site stayed in its window")
	}
	if _, err := signinOpen(ctx, m, "r", "https://three.test/", SiteAccess{}); err != nil {
		t.Fatalf("shared window refused a redirect: %v", err)
	}
	if got := decide("shared", "https://four.test/"); got != "Fetch.continueRequest" {
		t.Fatalf("shared window: %s", got)
	}
}

func TestSigninForgetLeavesNothing(t *testing.T) {
	ctx := signinContext(t)
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	secret := "pw-" + hex.EncodeToString(raw)
	m, drivers, root := signinManager(t, &signinScript{secret: secret})
	signinOwner(m, func(dir string) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Cookies"), []byte(secret), 0600); err != nil {
			t.Error(err)
		}
	})
	var notices []string
	site := SiteAccess{Notice: func(n protocol.ComputerNotice) error {
		notices = append(notices, n.Event+" "+n.Subject+" "+n.Outcome)
		return nil
	}}
	origin := "https://www.one.test"
	profile := filepath.Join(root, "profiles", signinProfile(origin))
	if _, err := signinOpen(ctx, m, "r", origin+"/login", site); err != nil {
		t.Fatal(err)
	}
	got, err := m.KeepSite(ctx, "ws", "r", "One.test", "Keep it.", signinAnswer(true, nil))
	if err != nil {
		t.Fatal(err)
	}
	result, _ := json.Marshal(got)
	sites, err := m.KeptSites()
	listed, _ := json.Marshal(sites)
	if err != nil || !strings.Contains(got.Snapshot.Tree, "[hidden]") || bytes.Contains(result, []byte(secret)) || bytes.Contains(listed, []byte(secret)) ||
		strings.Contains(strings.Join(notices, "\n"), secret) {
		t.Fatalf("secret escaped: %s %s %v (%v)", result, listed, notices, err)
	}
	if files := signinFilesWith(t, root, secret); !slices.Equal(files, []string{filepath.Join(profile, "data", "Cookies")}) {
		t.Fatalf("secret stored in %v", files)
	}
	if _, err := m.ForgetSite("ws", "other", "one.test"); err == nil {
		t.Fatal("forgot a sign-in while another task's window held it")
	}
	forgotten, err := m.ForgetSite("ws", "r", "One.test")
	if err != nil || !slices.Equal(forgotten, []KeptSite{{Site: "one.test", Origin: origin}}) {
		t.Fatalf("forget by name: %+v %v", forgotten, err)
	}
	if _, err := os.Stat(profile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("profile left behind: %v", err)
	}
	if files := signinFilesWith(t, root, secret); len(files) != 0 {
		t.Fatalf("secret left in %v", files)
	}
	if sites, err := m.KeptSites(); err != nil || len(sites) != 0 {
		t.Fatalf("still listed: %v %v", sites, err)
	}
	if _, err := signinOpen(ctx, m, "r", origin+"/", site); err != nil || signinLast(drivers) != filepath.Join(root, "biv") {
		t.Fatalf("after forget: %v in %s", err, signinLast(drivers))
	}
	if _, err := m.ForgetSite("ws", "r", "one.test"); !errors.Is(err, ErrNoSignin) {
		t.Fatalf("forgot twice: %v", err)
	}
}

func TestSigninHandoffInSharedWindowLastsOneSession(t *testing.T) {
	ctx := signinContext(t)
	m, _, root := signinManager(t, &signinScript{})
	dirs := signinOwner(m, nil)
	origin := "https://one.test"
	if _, err := signinOpen(ctx, m, "r", origin+"/login", SiteAccess{}); err != nil {
		t.Fatal(err)
	}
	for _, continued := range []bool{true, false} {
		got, err := m.Handoff(ctx, "ws", "r", "Sign in.", signinAnswer(continued, nil))
		if want := map[bool]string{true: origin}[continued]; err != nil || got.SessionOnly != want {
			t.Fatalf("continued=%t: %q %v", continued, got.SessionOnly, err)
		}
	}
	if _, err := m.KeepSite(ctx, "ws", "r", "", "Keep it.", signinAnswer(true, nil)); err != nil {
		t.Fatal(err)
	}
	got, err := m.Handoff(ctx, "ws", "r", "Sign in again.", signinAnswer(true, nil))
	kept := filepath.Join(root, "profiles", signinProfile(origin), "data")
	if err != nil || got.SessionOnly != "" || (*dirs)[len(*dirs)-1] != kept {
		t.Fatalf("signing in again: %q %v in %v", got.SessionOnly, err, *dirs)
	}
}

func TestClearSharedKeepsKeptSites(t *testing.T) {
	root := t.TempDir()
	files := map[string]bool{
		"biv/Default/Cookies":                   false,
		"biv/Local State":                       false,
		"biv/workspace-0a1b/Default/Cookies":    true,
		"profiles/site-0a1b2c3d4e5f6a7b/data/C": true,
		"profiles/site-0a1b2c3d4e5f6a7b/p.json": true,
	}
	for name := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := New(root)
	t.Cleanup(func() { _ = m.Close() })
	if err := m.ClearShared(); err != nil {
		t.Fatal(err)
	}
	for name, stays := range files {
		if _, err := os.Stat(filepath.Join(root, name)); (err == nil) != stays {
			t.Fatalf("%s: stays=%t, %v", name, stays, err)
		}
	}
	if err := New(filepath.Join(root, "absent")).ClearShared(); err != nil {
		t.Fatal(err)
	}
}
