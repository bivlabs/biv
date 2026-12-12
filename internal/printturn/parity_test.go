package printturn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func printPeer(t *testing.T, mode string) (context.Context, conn.Config, string) {
	t.Helper()
	buildCtx, stopBuild := context.WithTimeout(t.Context(), 3*time.Minute)
	defer stopBuild()
	dir := t.TempDir()
	exe := filepath.Join(dir, "peer")
	build := exec.CommandContext(buildCtx, filepath.Join(runtime.GOROOT(), "bin", "go"), "test", "-mod=readonly", "-c", "-o", exe, "./internal/server/rpc")
	build.Dir = "../../core"
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build offline test peer: %v\n%s", err, b)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 20*time.Second)
	t.Cleanup(cancel)
	peer := exec.CommandContext(ctx, exe, "-test.run=^TestPrintParityPeer$", "-test.timeout=18s")
	peer.Dir = "../../core/internal/server/rpc"
	peer.Env = append(os.Environ(), "TMPDIR=/tmp", "BIV_PRINT_PARITY_PEER="+mode)
	var stderr bytes.Buffer
	peer.Stderr = &stderr
	out, err := peer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(out)
	t.Cleanup(func() {
		rest, readErr := io.ReadAll(reader)
		if err := peer.Wait(); err != nil || readErr != nil {
			t.Errorf("service parity: %v (stdout: %v)\n%s%s", err, readErr, rest, stderr.Bytes())
		}
	})
	line, err := reader.ReadBytes('\n')
	var endpoint [2]string
	if err != nil || json.Unmarshal(line, &endpoint) != nil {
		t.Fatalf("test peer readiness: %v %s", err, line)
	}
	cfg := conn.Config{Socket: endpoint[0], Client: p.ClientInfo{Name: "Biv", Version: "1"}}
	return ctx, cfg, endpoint[1]
}

func TestFailedPrintTurnIsNotDone(t *testing.T) {
	ctx, cfg, token := printPeer(t, "failure")
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "existing"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Run(ctx, cfg, token, ws, "Record a result")
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != p.RunFailed || ExitCode(got.Outcome) != 1 || got.Reason != "bad_request" ||
		!slices.Equal(got.Changes, []string{"result"}) || got.Impact == "" || len(got.NextChoices) == 0 ||
		got.Cut == 0 || got.Progress == nil || got.Progress.Cut != "confirmed" || got.Progress.Sequence == 0 || got.Progress.Sequence >= got.Cut || !slices.Contains(got.Progress.CompletedSteps, "first") {
		t.Fatalf("failure receipt=%+v progress=%+v", got, got.Progress)
	}
	data, err := os.ReadFile(filepath.Join(ws, "result"))
	if err != nil || string(data) != "stored" {
		t.Fatal(string(data), err)
	}
}

func TestPrintAndScreenUseSameService(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	ctx, cfg, token := printPeer(t, "1")
	dir := t.TempDir()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const prompt = "What is six times seven?"
	c, err := conn.Open(ctx, cfg, token, p.AttachParams{})
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer c.Close()
		m, err := screen.Open(ctx, screen.Options{Connection: c, Workspace: workspace, DraftDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
		m.Update(tea.PasteMsg{Content: prompt})
		_, submit := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if submit == nil {
			t.Fatal("screen did not submit")
		}
		m.Update(submit())
		for ev := range c.Events() {
			if ev.Disconnected != nil {
				t.Fatal(ev.Disconnected)
			}
			if ev.Notification != nil && ev.Notification.Method == "turn/completed" {
				return
			}
		}
		t.Fatal("screen closed before completion")
	}()
	turn, err := Run(ctx, cfg, token, workspace, prompt)
	if err != nil || turn.Outcome != p.RunDone || turn.Report != "42" || turn.Cut == 0 {
		t.Fatalf("print did not follow its turn: %+v err=%v", turn, err)
	}
	latest, err := Resume(ctx, cfg, token, workspace, "", p.ResumeObserve)
	if err != nil || latest.Turn != turn.Turn || latest.Thread != turn.Thread || !latest.Replay ||
		latest.Cut == 0 || latest.Receipt == nil || latest.Receipt.Outcome != p.RunDone {
		t.Fatalf("latest observation: %+v, %v", latest, err)
	}
}
