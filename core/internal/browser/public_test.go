package browser

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type stopAtInput struct {
	driver
	err   error
	count int
}

func (d *stopAtInput) call(ctx context.Context, session, method string, params, out any) error {
	if method == "Input.dispatchMouseEvent" {
		d.count++
		return d.err
	}
	return d.driver.call(ctx, session, method, params, out)
}

func TestSiteConsentFollowsCurrentDocument(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := consent.OpenSQL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	site := SiteAccess{Store: store, Question: func(_ context.Context, c provider.ToolCall) (string, error) {
		var spec decisions.QuestionSpec
		if c.Name != "ask_user" || json.Unmarshal(c.Arguments, &spec) != nil {
			t.Fatal(c)
		}
		asked = append(asked, spec.Prompt)
		if len(asked) == 2 {
			return `{"choices":["deny"]}`, nil
		}
		return `{"choices":["allow"]}`, nil
	}}
	m, drivers := windowManager(t, filepath.Join(dir, "browser"))
	executable := filepath.Join(dir, "fixture-browser")
	if err := os.WriteFile(executable, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Configure(Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	m.allowLocal = true
	input := errors.New("fixture input")
	stop := &stopAtInput{err: input}
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		d, err := launch(ctx, exe, args)
		stop.driver = d
		return stop, err
	}
	req := OpenRequest{Workspace: "w", RunID: "r", URL: "https://ONE.test:443/page", Visible: true, Masked: true}
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	d := (*drivers)[0]
	wheel := ActRequest{Action: "scroll", DY: 10, Site: site}
	g := gate.Gate{Ports: gate.Ports{
		PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			return hooks.Outcome{Decision: hooks.Allow}, nil
		},
		Validate:       func(provider.ToolCall) error { return nil },
		WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
		Assess:         func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} },
		RecordActions:  func([]tools.Action, string, string) error { return nil },
		Run: func(ctx context.Context, _ provider.ToolCall) (string, error) {
			_, err := m.Act(ctx, "w", "r", wheel)
			return "", err
		},
	}}
	for _, tc := range []struct {
		url   string
		allow bool
	}{{req.URL, true}, {"https://one.test/other", true}, {"https://two.test/", false}, {"https://two.test/again", false}} {
		d.url = tc.url
		target, err := m.Impact(ctx, "w", "r", wheel)
		if err != nil {
			t.Fatal(err)
		}
		wheel.Checked = &target
		_, err = g.Invoke(ctx, gate.Policy{ApprovalPolicy: "guarded"}, provider.ToolCall{Name: "browser_act", Arguments: json.RawMessage(`{}`)})
		if tc.allow && !errors.Is(err, input) {
			t.Fatalf("did not reach input: %v", err)
		}
		if !tc.allow && err == nil {
			t.Fatal("acted on denied origin")
		}
	}
	if stop.count != 2 {
		t.Fatalf("dispatched %d inputs", stop.count)
	}
	if !slices.Equal(asked, []string{"Biv wants to click and type on https://one.test for you. Allow?", "Biv wants to click and type on https://two.test for you. Allow?"}) {
		t.Fatalf("questions: %v", asked)
	}
}

func TestSignedSiteRequestGate(t *testing.T) {
	p := Page{m: &Manager{allowLocal: true}, mode: "fresh", Masked: true, window: true, authorized: "https://one.test", session: "page", mainFrame: "main"}
	for _, tc := range []struct {
		frame, method, url string
		ok                 bool
	}{
		{"main", "POST", "https://one.test/api", true},
		{"sub", "PUT", "https://one.test/api", false},
		{"main", "POST", "https://two.test/api", false},
		{"main", "GET", "https://two.test/", true},
	} {
		if got := p.publicRequest("page", tc.frame, tc.method, tc.url); got != tc.ok {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}
