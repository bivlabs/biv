package browser

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testfixture/computerflow"
)

func TestComputerRecordingInputs(t *testing.T) {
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
	var trace computerflow.Trace
	site := SiteAccess{Store: store, CallID: "site", Question: trace.Ask, Notice: trace.Notice}
	m, _ := windowManager(t, filepath.Join(dir, "browser"))
	exe := filepath.Join(dir, "fake-browser")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Configure(Config{Executable: exe}); err != nil {
		t.Fatal(err)
	}
	m.allowLocal = true
	done := make(chan struct{})
	m.owner = ownerWindows{start: func(*exec.Cmd) (ownerProcess, error) { return ownerProcess{42, done}, nil }, terminate: func(context.Context, int) error { close(done); return nil }, wait: func(ctx context.Context, p ownerProcess) bool {
		select {
		case <-p.done:
			return true
		case <-ctx.Done():
			return false
		}
	}}
	req := OpenRequest{Workspace: "guide", RunID: "turn-computer", URL: "https://guide.test/login?private=hidden", Visible: true, Masked: true, Site: site}
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	wheel := ActRequest{Action: "scroll", DY: 10, Site: site}
	target, err := m.Impact(ctx, req.Workspace, req.RunID, wheel)
	if err != nil {
		t.Fatal(err)
	}
	wheel.Checked = &target
	if _, err := m.Act(ctx, req.Workspace, req.RunID, wheel); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Handoff(ctx, req.Workspace, req.RunID, "guide.test", HandoffQuestion("handoff", trace.Ask)); err != nil {
		t.Fatal(err)
	}
	trace.Check(t, "../server/rpc/testdata/computer-browser.jsonl")
}
