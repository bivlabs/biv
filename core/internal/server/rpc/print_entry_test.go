package rpc

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestPrintEntryPeer(t *testing.T) {
	mode := os.Getenv("BIV_TEST_PRINT_ENTRY")
	if mode != "shipping" && mode != "admission" && mode != "lost-start" && mode != "lost-receipt" {
		t.Skip("CLI test peer")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	release := make(chan struct{})
	var e *core.Engine
	var rounds sync.Map
	backend := checklistBackend{respond: func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		r, _, err := e.Status(core.RunID(in.RunID))
		if err != nil {
			return provider.Turn{}, err
		}
		_, seen := rounds.LoadOrStore(r.ID, true)
		switch r.Request.Prompt {
		case "hold", "interrupt-after-answer":
			if !seen {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "question", Name: "ask_user", Arguments: []byte(`{"title":"Choice","prompt":"Choice?","required":true,"options":[]}`)}}}, nil
			}
			if r.Request.Prompt == "interrupt-after-answer" {
				fmt.Fprintln(os.Stdout, r.Request.Prompt, r.ID)
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}
		case "owner":
			if !seen {
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"save","for_whom":"reader","done_when":["saved"],"files_estimate":1}`)},
					{ID: "write", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"after"}`)},
				}}, nil
			}
		case "picture":
			var sums []string
			for _, m := range in.Messages {
				for _, ref := range m.Images {
					sums = append(sums, fmt.Sprintf("%s:%x", m.Role, sha256.Sum256(in.ImageData[ref.ID])))
				}
			}
			return provider.Turn{Text: strings.Join(sums, ",")}, nil
		case "failed":
			return provider.Turn{}, &provider.HTTPError{Status: 400, ModelNamed: true}
		case "empty":
			return provider.Turn{}, nil
		case "sibling", "interrupt":
			fmt.Fprintln(os.Stdout, r.Request.Prompt, r.ID)
			select {
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			case <-release:
			}
		}
		return provider.Turn{Text: "fixture result"}, nil
	}}
	auth := newScreens(t)
	f, engine, threads := durableServer(t, auth, core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	e = engine
	if _, err := e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	keys := setupDecisionKeys(t, f, "entry")
	uploads, err := service.NewUploads(ctx, threads, storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterUpload(f.server, uploads); err != nil {
		t.Fatal(err)
	}
	if mode == "admission" {
		f.server.methods["turn/start"] = method(func(_ context.Context, _ control.Principal, q p.TurnStartParams) (p.TurnResult, error) {
			if q.Text == "limit" {
				reset := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
				return p.TurnResult{}, &core.PlanLimitStopError{Slot: "default", Until: &reset, Routes: []core.PlanRouteLeft{
					{Role: "primary", Provider: "openai", ResetAt: &reset}, {Role: "fallback", Provider: "anthropic"}}}
			}
			return p.TurnResult{}, &core.SignInRequiredError{Reason: access.SignInLocked}
		})
	}
	socket := filepath.Join(t.TempDir(), "core-rpc.sock")
	token := filepath.Join(t.TempDir(), "token")
	b, err := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": keys.Task.Token})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, b, 0600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if mode == "lost-start" || mode == "lost-receipt" {
		var dropped atomic.Bool
		l = entryDropListener{l, func(m p.Message, _ <-chan struct{}) error {
			var id p.TurnID
			if mode == "lost-start" {
				var r p.TurnResult
				if json.Unmarshal(m.Result, &r) == nil {
					id = r.Turn.ID
				}
			} else {
				var r p.TurnReceipt
				if json.Unmarshal(m.Result, &r) == nil && r.Outcome != "" {
					id = r.Turn
				}
			}
			if id != "" && dropped.CompareAndSwap(false, true) {
				fmt.Fprintln(os.Stdout, id)
				return net.ErrClosed
			}
			return nil
		}}
	}
	if err := json.NewEncoder(os.Stdout).Encode([]string{socket, token}); err != nil {
		t.Fatal(err)
	}
	go func() {
		s := bufio.NewScanner(os.Stdin)
		for s.Scan() {
			if s.Text() == "release" {
				close(release)
			}
		}
		cancel()
	}()
	if err := f.server.Serve(ctx, l); err != nil {
		t.Fatal(err)
	}
	if mode == "admission" {
		if len(e.List()) != 0 {
			t.Fatal("unexpected admission")
		}
		return
	}
	if mode == "lost-start" || mode == "lost-receipt" {
		runs := e.List()
		if len(runs) != 1 || runs[0].State != core.Completed {
			t.Fatal("lost reply changed admission")
		}
		return
	}
	count := map[string]int{}
	var newer core.Run
	var forkSource core.RunID
	for _, r := range e.List() {
		count[r.Request.Prompt]++
		if r.Attendance != p.Unattended || r.Request.OwnerInput != nil || r.Request.Loop.Version != 1 || r.Request.ObserveWorkspace != (r.Request.Fork == nil) {
			t.Fatal(r.ID, r.Attendance)
		}
		if r.Request.Prompt == "equal" && r.UpdatedAt.After(newer.UpdatedAt) {
			newer = r
		}
		if r.Request.Prompt == "fork" {
			if r.Request.Fork == nil {
				t.Fatal("missing source")
			}
			forkSource = r.Request.Fork.RunID
		}
		if r.Request.Prompt == "hold" {
			_, events, _, err := e.Snapshot(r.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var claims, answers int
			for _, ev := range events {
				if ev.Kind == "turn_continued" {
					claims++
				}
				if ev.Kind == "question_answered" {
					answers++
				}
			}
			if claims != 1 || answers != 1 {
				t.Fatal(claims, answers)
			}
		}
	}
	if count["equal"] != 2 || count["fork"] != 1 || count["busy"] != 0 || forkSource != newer.ID || len(threads.ReservedThreads()) != 0 {
		t.Fatal(count)
	}
}

type entryDropListener struct {
	net.Listener
	before beforeWrite
}

func (l entryDropListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &instrumentedConn{Conn: c, before: l.before, closed: make(chan struct{})}, nil
}
