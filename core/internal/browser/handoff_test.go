package browser

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type handoffDriver struct {
	driver
	redirect bool
}

func (d handoffDriver) call(ctx context.Context, session, method string, params, out any) error {
	switch method {
	case "Runtime.evaluate":
		if d.redirect {
			return json.Unmarshal([]byte(`{"result":{"value":{"url":"https://new.test/account?private#state"}}}`), out)
		}
	case "Accessibility.getFullAXTree":
		return json.Unmarshal([]byte(`{"nodes":[{"nodeId":"root","childIds":["field"]},{"nodeId":"field","parentId":"root","backendDOMNodeId":10,"role":{"value":"textbox"},"name":{"value":"secret-value"},"value":{"value":"secret-value"}}]}`), out)
	case "DOM.describeNode":
		return json.Unmarshal([]byte(`{"node":{"localName":"input","attributes":["type","password"]}}`), out)
	}
	return d.driver.call(ctx, session, method, params, out)
}

func TestBrowserHandoff(t *testing.T) {
	for _, tc := range []struct {
		name       string
		continued  bool
		exitOnWait int
	}{{"Continue", true, 1}, {"Cancel", false, 1}, {"ManualQuit", true, 2}, {"StillRunning", true, 0}} {
		t.Run(tc.name, func(t *testing.T) {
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
			pipe := m.launch
			m.launch = func(ctx context.Context, path string, args []string) (driver, error) {
				d, err := pipe(ctx, path, args)
				return handoffDriver{d, len(*drivers) > 1}, err
			}
			req := OpenRequest{URL: "https://one.test/login", Visible: true, Masked: true, Workspace: "ws", RunID: "r"}
			ctx := t.Context()
			if _, err := m.Open(ctx, req); err != nil {
				t.Fatal(err)
			}
			old := m.pages[pageKey("ws", "r")]
			oldSnap, err := m.Snapshot(ctx, "ws", "r", SnapshotRequest{})
			if err != nil || oldSnap.Refs != 1 {
				t.Fatalf("before: %+v %v", oldSnap, err)
			}
			current := "https://one.test/auth?state=private"
			(*drivers)[0].url = current
			done := make(chan struct{})
			questions, waits, terms := 0, 0, 0
			dir := filepath.Join(root, "biv")
			unlocked := make(chan struct{})
			unlock := old.unlock
			old.unlock = func() error { err := unlock(); close(unlocked); return err }
			m.owner = ownerWindows{
				start: func(cmd *exec.Cmd) (ownerProcess, error) {
					if cmd.Path != exe || cmd.Args[len(cmd.Args)-1] != current ||
						!slices.Contains(cmd.Args, "--user-data-dir="+dir) || !slices.Contains(cmd.Args, mockKeychain) || slices.Contains(cmd.Args, "--enable-automation") ||
						slices.ContainsFunc(cmd.Args, func(a string) bool {
							return strings.HasPrefix(a, "--headless") || strings.HasPrefix(a, "--remote-debugging")
						}) {
						t.Fatalf("unexpected owner command: %v", cmd.Args)
					}
					select {
					case <-old.loopDone:
					default:
						t.Fatal("automation still active")
					}
					return ownerProcess{42, done}, nil
				},
				terminate: func(ctx context.Context, pid int) error {
					terms++
					if _, ok := ctx.Deadline(); !ok || pid != 42 || questions != 1 {
						t.Fatal("invalid quit request")
					}
					return nil
				},
				wait: func(ctx context.Context, p ownerProcess) bool {
					waits++
					if _, ok := ctx.Deadline(); !ok || p.pid != 42 {
						t.Fatal("unbounded or wrong process wait")
					}
					if waits == tc.exitOnWait {
						close(done)
						return true
					}
					return false
				},
			}
			got, err := m.Handoff(ctx, "ws", "r", "Read the account page.", func(ctx context.Context, prompt string) (bool, error) {
				questions++
				if _, ok := ctx.Deadline(); ok {
					t.Fatal("question has action deadline")
				}
				if questions == 1 && prompt != ownerPrompt+"\n\nRead the account page." || questions == 2 && !strings.Contains(prompt, "Cmd+Q") {
					t.Fatal(prompt)
				}
				if old.idle.Stop() {
					t.Fatal("idle timer remained armed")
				}
				if err := m.Forget(); err == nil {
					t.Fatal("profile unlocked during question")
				}
				if _, err := m.Snapshot(ctx, "ws", "r", SnapshotRequest{}); !errors.Is(err, ErrNoPage) {
					t.Fatalf("page available during question: %v", err)
				}
				return tc.continued, nil
			})
			if terms != 1 || questions != waits || waits != 1 && tc.exitOnWait == 1 || waits != 2 && tc.exitOnWait != 1 {
				t.Fatalf("quit=%d questions=%d waits=%d", terms, questions, waits)
			}
			if tc.exitOnWait == 0 {
				if err == nil || !strings.Contains(err.Error(), "still open") || len(*drivers) != 1 || m.Forget() == nil {
					t.Fatalf("failed quit: %v", err)
				}
				close(done)
				wait, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				select {
				case <-unlocked:
				case <-wait.Done():
					t.Fatal(wait.Err())
				}
				if err := m.Forget(); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err != nil || len(*drivers) != 2 || got.Snapshot.URL != "https://new.test/account" || got.Snapshot.Generation <= oldSnap.Generation ||
				got.Snapshot.Refs != 1 || strings.Contains(got.Snapshot.Tree, "secret-value") || !strings.Contains(got.Snapshot.Tree, "[hidden]") ||
				strings.Contains(got.Notice, "cancelled") == tc.continued {
				t.Fatalf("handoff: %+v, %v", got, err)
			}
			next := m.pages[pageKey("ws", "r")]
			if _, err := next.resolve("s1e1"); !errors.Is(err, ErrStaleRef) {
				t.Fatalf("old ref: %v", err)
			}
			if !slices.Contains((*drivers)[1].args, "--user-data-dir="+dir) || !slices.Contains((*drivers)[1].methods, "Fetch.enable") ||
				next.publicRequest(next.session, next.mainFrame, "POST", "https://new.test/account") {
				t.Fatal("lost profile or granted new site on resume")
			}
		})
	}
}
