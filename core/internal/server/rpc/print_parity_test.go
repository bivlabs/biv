package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/vcs"
	p "github.com/bivlabs/biv/core/protocol"
)

type parityExtension struct{ extport.Tools }

func (parityExtension) Offer(context.Context, extport.Scope, string) ([]extport.Tool, string, error) {
	return []extport.Tool{{Server: "example", Fingerprint: "fixture", RemoteName: "read",
		Definition: provider.Tool{Name: "mcp__example__read", Description: "Read fixture", Parameters: json.RawMessage(`{"type":"object"}`)}}}, "fixture", nil
}

func TestPrintParityPeer(t *testing.T) {
	mode := os.Getenv("BIV_PRINT_PARITY_PEER")
	if mode != "1" && mode != "failure" {
		t.Skip("peer of the builder's TestPrintAndScreenUseSameService")
	}
	var first sync.Map
	var backend provider.Backend = checklistBackend{respond: func(_ context.Context, in provider.Input) (provider.Turn, error) {
		first.LoadOrStore(in.RunID, in)
		return provider.Turn{Text: "42"}, nil
	}}
	if mode == "failure" {
		round := 0
		backend = viewModel{complete: func(_ context.Context, emit func(string) error) (provider.Turn, error) {
			round++
			switch round {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"record","for_whom":"reader","done_when":["stored"],"files_estimate":1}`)},
					{ID: "file", Name: "write_file", Arguments: []byte(`{"path":"result","content":"stored"}`)},
					{ID: "cut", Name: "set_todo", Arguments: []byte(`{"items":[{"id":"first","title":"record","status":"done"},{"id":"second","title":"review","status":"pending"}]}`)},
				}}, nil
			default:
				if err := emit("unfinished"); err != nil {
					return provider.Turn{}, err
				}
				return provider.Turn{}, &provider.HTTPError{Status: 400, ModelNamed: true}
			}
		}}
	}
	f, engine, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t),
		ExtTools: parityExtension{},
		TurnStart: func(_ context.Context, run core.Run) (core.SavePoint, error) {
			return core.SavePoint{Root: run.Request.Workspace, Head: "before"}, nil
		},
		TurnEnd: func(_ context.Context, _ core.Run, pt core.SavePoint, _ string, _ vcs.Writes) (core.TurnRange, error) {
			return core.TurnRange{Start: pt.Head, End: pt.Head}, nil
		},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	if _, err := engine.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(root, "lookup"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "lookup", "SKILL.md"), []byte("---\nname: lookup\ndescription: Look up a fixture\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Skills.AddPackRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	seed := memory.Change{Key: memory.Key{Scope: "user", ID: "parity-note"}, RequestID: "seed", Content: "fixture-recall-47a"}
	if _, err := engine.Memory.Apply(t.Context(), seed, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal(err)
	}
	client := attendanceClient(t, f, "parity", "submit", "read", "write", "exec", "memory.user.read", "memory.workspace.read")
	dir := t.TempDir()
	socket := filepath.Join(dir, "rpc")
	capability := filepath.Join(dir, "delivery")
	data, err := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": client.Token})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capability, data, 0600); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := l.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode([]string{socket, capability}); err != nil {
		t.Fatal(err)
	}
	count := 4
	if mode == "failure" {
		count = 1
	}
	for i := range count {
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			c = &instrumentedConn{Conn: c, closed: make(chan struct{}), before: func(m p.Message, _ <-chan struct{}) error {
				var receipt p.TurnReceipt
				if json.Unmarshal(m.Result, &receipt) == nil && receipt.Outcome != "" {
					return net.ErrClosed
				}
				return nil
			}}
		}
		f.server.connection(ctx, c)
	}
	if mode == "failure" {
		return
	}
	runs := engine.List()
	if len(runs) != 2 {
		t.Fatalf("got %d runs, want two", len(runs))
	}
	s, u := runs[0], runs[1]
	if s.Attendance == p.Unattended {
		s, u = u, s
	}
	if s.Attendance != "" || u.Attendance != p.Unattended || s.SessionID == u.SessionID || s.SessionIndex != 1 || u.SessionIndex != 1 ||
		s.State != core.Completed || u.State != core.Completed ||
		s.Request.Unattended || !u.Request.Unattended || u.Request.OwnerInput != nil ||
		s.Request.Loop.Version != 1 || !s.Request.ObserveWorkspace || !s.Request.AllowWrite || !s.Request.AllowExec ||
		s.Request.MemoryScope != "all" || s.Request.AutoSkills == nil || len(s.Request.AutoSkills.Candidates) != 1 {
		t.Fatalf("unexpected admissions: %q/%q, %s/%s", s.Attendance, u.Attendance, s.State, u.State)
	}
	a, b := s.Request, u.Request
	if a.RequestID == "" || b.RequestID == "" || a.RequestID == b.RequestID {
		t.Fatal("expected independent request keys")
	}
	b.RequestID, b.Unattended = a.RequestID, false
	compareFields(t, a, b)
	input := func(r core.Run) provider.Input {
		t.Helper()
		value, ok := first.Load(string(r.ID))
		if !ok {
			t.Fatal("missing first provider input")
		}
		in := value.(provider.Input)
		if in.RunID != string(r.ID) || in.CacheKey != fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:v1:"+string(r.SessionID)))) ||
			len(in.Messages) == 0 || len(in.Tools) == 0 || !strings.Contains(in.System, seed.Content) {
			t.Fatal("missing input or incorrect run/cache binding")
		}
		in.RunID, in.CacheKey = "", ""
		_, events, _, err := engine.Snapshot(r.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var entry, saved, checked bool
		for _, e := range events {
			if v := e.WorkspaceEntry; v != nil {
				part := `"captured_at":"` + v.CapturedAt.Format(time.RFC3339Nano) + `"`
				if v.Workspace != r.Request.Workspace || v.CapturedAt.IsZero() || strings.Count(in.System, part) != 1 {
					t.Fatal("provider input did not contain its own workspace observation")
				}
				in.System = strings.Replace(in.System, part, `"captured_at":"<capture>"`, 1)
				entry = true
			}
			if pt := e.SavePoint; pt != nil {
				saved = reflect.DeepEqual(*pt, core.SavePoint{Root: r.Request.Workspace, Head: "before"})
			}
			if v := e.CompletionVerdict; v != nil {
				checked = len(v.Gaps) == 0 && !v.Repair
			}
		}
		if !entry || !saved || !checked {
			t.Fatalf("workspace entry=%v save point=%v checks=%v", entry, saved, checked)
		}
		return in
	}
	si, ui := input(s), input(u)
	si.Tools = sharedPrintTools(t, si.Tools, true)
	ui.Tools = sharedPrintTools(t, ui.Tools, false)
	compareFields(t, si, ui)
}

func sharedPrintTools(t *testing.T, tools []provider.Tool, attended bool) []provider.Tool {
	t.Helper()
	var common []provider.Tool
	seen := map[string]bool{}
	for _, def := range tools {
		seen[def.Name] = true
		switch def.Name {
		case "show_in_browser", "browser_handoff", "browser_signins":
			continue
		case "browser_act":
			if attended {
				def.Parameters = bytes.Replace(def.Parameters, []byte(`,"dialog_accept","dialog_dismiss"`), nil, 1)
			}
			fallthrough
		case "browser_open", "ask_user":
			def.Description = ""
		}
		common = append(common, def)
	}
	if seen["show_in_browser"] != attended || seen["browser_handoff"] != attended || seen["browser_signins"] != attended ||
		!seen["mcp__example__read"] || !seen["skill_select"] || !seen["ask_user"] || !seen["browser_act"] || !seen["browser_open"] {
		t.Fatal("unexpected owner-only or shared offer")
	}
	return common
}

func compareFields[T any](t *testing.T, screen, print T) {
	t.Helper()
	a, b := reflect.ValueOf(screen), reflect.ValueOf(print)
	for i := range a.NumField() {
		if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			t.Errorf("%s.%s differs", a.Type(), a.Type().Field(i).Name)
		}
	}
}
