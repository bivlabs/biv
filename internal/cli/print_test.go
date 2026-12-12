package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/printturn"
)

type entryPeer struct {
	args    []string
	control io.WriteCloser
	events  *bufio.Reader
}

func entryTestPeer(t *testing.T, ctx context.Context, exe, core, mode string) entryPeer {
	t.Helper()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPrintEntryPeer$", "-test.timeout=40s")
	cmd.Dir = filepath.Join(core, "internal/server/rpc")
	cmd.Env = append(os.Environ(), "BIV_TEST_PRINT_ENTRY="+mode, "TMPDIR=/tmp")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(out)
	t.Cleanup(func() {
		in.Close()
		rest, readErr := io.ReadAll(reader)
		if err := cmd.Wait(); err != nil || readErr != nil {
			t.Errorf("peer: %v %v\n%s%s", err, readErr, rest, stderr.Bytes())
		}
	})
	line, err := reader.ReadBytes('\n')
	var endpoint [2]string
	if err != nil || json.Unmarshal(line, &endpoint) != nil {
		t.Fatal("peer startup:", err, string(line))
	}
	return entryPeer{[]string{"--core-socket", endpoint[0], "--capability-file", endpoint[1]}, in, reader}
}

type entryOutput struct {
	text string
	err  error
}

func (s entryPeer) invoke(ctx context.Context, in string, entry func(context.Context, []string, Streams) error, args ...string) entryOutput {
	var output bytes.Buffer
	if entry == nil {
		entry = Run
	}
	err := entry(ctx, append(append([]string{}, s.args...), args...), Streams{In: strings.NewReader(in), Out: &output, Err: io.Discard})
	return entryOutput{output.String(), err}
}

func (r entryOutput) receipt(t *testing.T, want p.RunOutcome) p.TurnReceipt {
	t.Helper()
	var v p.TurnReceipt
	if err := json.Unmarshal([]byte(r.text), &v); err != nil || v.Outcome != want || ExitCode(r.err) != p.ReceiptExit(want) {
		t.Fatalf("outcome %s, got %s; code %d; err %v; output %q", want, v.Outcome, ExitCode(r.err), r.err, r.text)
	}
	return v
}

func TestPrintPromptUsesScreenTurn(t *testing.T) {
	core, err := filepath.Abs("../../core")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "peer")
	buildCtx, stop := context.WithTimeout(t.Context(), 3*time.Minute)
	defer stop()
	build := exec.CommandContext(buildCtx, filepath.Join(runtime.GOROOT(), "bin", "go"), "test", "-c", "-race", "-mod=readonly", "-o", exe, "./internal/server/rpc")
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	build.Dir = core
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build offline peer: %v\n%s", err, data)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", ws)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(ws, ".config"))
	t.Chdir(ws)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 40*time.Second)
	t.Cleanup(cancel)
	t.Run("admission", func(t *testing.T) {
		s := entryTestPeer(t, ctx, exe, core, "admission")
		for _, o := range []p.RunOutcome{p.RunSignInRequired, p.RunLimit} {
			r := s.invoke(ctx, "", nil, "-p", "--json", string(o)).receipt(t, o)
			if r.Turn != "" || r.Thread == "" || r.Cut != 0 {
				t.Fatal(r)
			}
			if o == p.RunLimit && (r.Route == nil || r.Route.Why != "both_stopped" || r.Route.ResetAt == nil || r.Report == "" ||
				!slices.Equal(r.Route.Choices, []string{"wait_for_reset", "change_plan"})) {
				t.Fatal(r.Route, r.Report)
			}
		}
	})
	for _, mode := range []string{"lost-start", "lost-receipt"} {
		t.Run(mode, func(t *testing.T) {
			s := entryTestPeer(t, ctx, exe, core, mode)
			r := s.invoke(ctx, "", nil, "-p", "--json", "disconnected")
			var f *printError
			if !errors.As(r.err, &f) || ExitCode(r.err) != 1 || r.text != "" {
				t.Fatal(r)
			}
			id, err := s.events.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			rec := s.invoke(ctx, "", nil, "-p", "--json", "--resume", strings.TrimSpace(id)).receipt(t, p.RunDone)
			if string(rec.Turn) != strings.TrimSpace(id) {
				t.Fatal(rec)
			}
		})
	}
	t.Run("shipping", func(t *testing.T) {
		s := entryTestPeer(t, ctx, exe, core, "shipping")
		testShippingPrint(t, ctx, ws, s)
		testPictureAndStreamPrint(t, ctx, ws, s)
	})
}

func testShippingPrint(t *testing.T, ctx context.Context, ws string, s entryPeer) {
	t.Helper()
	for _, input := range []string{"", " \n", strings.Repeat("x", maxPrintInput+1)} {
		r := s.invoke(ctx, input, nil, "-p", "--json")
		if !errors.Is(r.err, errUsage) || ExitCode(r.err) != 2 || r.text != "" {
			t.Fatal(r)
		}
	}
	r := s.invoke(ctx, "ignored", nil, "-p", "equal")
	if r.err != nil || r.text != "fixture result" {
		t.Fatal(r)
	}
	original := s.invoke(ctx, "equal", nil, "-p", "--json").receipt(t, p.RunDone)
	if original.Usage == nil || original.Usage.Billing != "unmeasured" || original.Usage.HelperRuns != 0 {
		t.Fatal(original.Usage)
	}
	alias := filepath.Join(ws, "other")
	if err := os.Symlink(t.TempDir(), alias); err != nil {
		t.Fatal(err)
	}
	t.Chdir(alias)
	s.invoke(ctx, "", nil, "-p", "--json", "another folder").receipt(t, p.RunDone)
	t.Chdir(ws)
	branch := s.invoke(ctx, "", nil, "-p", "-c", "--json", "fork").receipt(t, p.RunDone)
	if original.Thread == branch.Thread || original.Turn == branch.Turn {
		t.Fatal(original, branch)
	}
	s.invoke(ctx, "", nil, "-p", "--json", "empty").receipt(t, p.RunEmpty)
	s.invoke(ctx, "", nil, "-p", "--json", "failed").receipt(t, p.RunFailed)
	if err := os.WriteFile(filepath.Join(ws, ".zshrc"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	s.invoke(ctx, "", nil, "-p", "--json", "owner").receipt(t, p.RunNeedsOwner)
	h := s.invoke(ctx, "", nil, "-p", "--json", "hold").receipt(t, p.RunNeedsAnswer)
	if h.Hold == nil || h.Hold.ID == "" {
		t.Fatal(h)
	}
	busy := s.invoke(ctx, "", nil, "-p", "-c", "--json", "busy")
	var b *printturn.Busy
	if !errors.As(busy.err, &b) || b.Turn != h.Turn || busy.text != "" {
		t.Fatal(busy)
	}
	registered := registeredPeer(t, ws, s)
	answer := registered.invoke(ctx, "", nil, "answer", string(h.Turn), "--question", h.Hold.ID, "--text", "choice")
	if answer.err != nil {
		t.Fatal(answer.err)
	}
	s.invoke(ctx, "", nil, "-p", "--json", "unrelated").receipt(t, p.RunDone)
	first := s.invoke(ctx, "", nil, "-p", "--resume", "--json").receipt(t, p.RunDone)
	next := registered.invoke(ctx, "", nil, "-p", "--resume", "--json", string(h.Turn)).receipt(t, p.RunDone)
	if first.Turn != h.Turn || !reflect.DeepEqual(first, next) {
		t.Fatal(first, next)
	}
	ready := func(want string) p.TurnID {
		t.Helper()
		line, err := s.events.ReadString('\n')
		parts := strings.Fields(line)
		if err != nil || len(parts) != 2 || parts[0] != want {
			t.Fatal(line, err)
		}
		return p.TurnID(parts[1])
	}
	launch := func(ctx context.Context, name string) <-chan entryOutput {
		done := make(chan entryOutput, 1)
		go func() { done <- s.invoke(ctx, "", RunWithInterrupt, "-p", "--json", name) }()
		return done
	}
	sibling := launch(ctx, "sibling")
	siblingID := ready("sibling")
	signalled, interrupt := context.WithCancel(ctx)
	defer interrupt()
	own := launch(signalled, "interrupt")
	ownID := ready("interrupt")
	interrupt()
	if r := (<-own).receipt(t, p.RunCancelled); r.Turn != ownID {
		t.Fatal(r)
	}
	held := s.invoke(ctx, "", nil, "-p", "--json", "interrupt-after-answer").receipt(t, p.RunNeedsAnswer)
	if held.Hold == nil {
		t.Fatal(held)
	}
	if r := registered.invoke(ctx, "", nil, "answer", string(held.Turn), "--question", held.Hold.ID, "--text", "continue"); r.err != nil {
		t.Fatal(r.err)
	}
	resumeCtx, interruptResume := context.WithCancel(ctx)
	defer interruptResume()
	resumed := make(chan entryOutput, 1)
	go func() {
		resumed <- s.invoke(resumeCtx, "", RunWithInterrupt, "-p", "--resume", "--json", string(held.Turn))
	}()
	if id := ready("interrupt-after-answer"); id != held.Turn {
		t.Fatal(id, held.Turn)
	}
	interruptResume()
	if r := (<-resumed).receipt(t, p.RunCancelled); r.Turn != held.Turn {
		t.Fatal(r)
	}
	if _, err := fmt.Fprintln(s.control, "release"); err != nil {
		t.Fatal(err)
	}
	if r := (<-sibling).receipt(t, p.RunDone); r.Turn != siblingID {
		t.Fatal(r)
	}
}

func registeredPeer(t *testing.T, home string, s entryPeer) entryPeer {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("BIV_TEST_CORE", "1")
	t.Setenv("BIV_TEST_CORE_EXE", exe)
	paths, err := defaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	reg := activation.Registration{Version: 1, Directory: filepath.Dir(s.args[1]), Executable: exe,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), RPCCapabilityFile: s.args[3], CapabilityFile: filepath.Join(home, "unused-http")}
	if err := activation.WriteRegistration(paths.registration, reg); err != nil {
		t.Fatal(err)
	}
	s.args = nil
	return s
}
