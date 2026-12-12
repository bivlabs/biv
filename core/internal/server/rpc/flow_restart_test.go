package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type recordingVault struct{ cred provider.Credential }

func (v *recordingVault) Load(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	return v.cred, nil
}
func (v *recordingVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	return name == provider.OpenAI && mode == v.cred.Mode, nil
}
func (v *recordingVault) Save(_ context.Context, _ provider.Name, c provider.Credential) error {
	v.cred = c
	return nil
}
func (v *recordingVault) Delete(context.Context, provider.Name, provider.AuthMode) error {
	v.cred = provider.Credential{}
	return nil
}

type askBackend struct {
	provider.Backend
	calls int
}

func (b *askBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	b.calls++
	if b.calls == 1 {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "layout", Name: "ask_user",
			Arguments: []byte(`{"title":"Reading list","prompt":"How should the list be arranged?","required":true,"options":[{"id":"author","label":"By author"},{"id":"title","label":"By title"}]}`)}}}, nil
	}
	for _, m := range input.Messages {
		if m.Role == provider.ToolRole && m.ToolCallID == "layout" {
			var answer core.QuestionAnswer
			if json.Unmarshal([]byte(m.Content), &answer) == nil && reflect.DeepEqual(answer.Choices, []string{"author"}) {
				return provider.Turn{Text: "The list is sorted by author."}, nil
			}
		}
	}
	return provider.Turn{}, provider.ErrInvalidInput
}

func flowRead(t *testing.T, c peer, method string) p.Message {
	t.Helper()
	raw, err := c.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	m, fault := p.Decode(raw)
	if fault != nil {
		t.Fatal(fault)
	}
	kind, data := "result", m.Result
	if m.Method != "" {
		method, kind, data = m.Method, "params", m.Params
	} else if m.Error != nil {
		var envelope struct{ Error json.RawMessage }
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatal(err)
		}
		kind, data = "error", envelope.Error
	}
	if err := protocolschema.Validate(method, kind, data); err != nil {
		t.Fatalf("%s: %v: %s", method, err, raw)
	}
	return m
}

func reply[T any](t *testing.T, c peer, id, method string, q any) T {
	t.Helper()
	c.send(t, id, method, q)
	m := flowRead(t, c, method)
	var r T
	if m.ID != id || m.Error != nil || json.Unmarshal(m.Result, &r) != nil {
		t.Fatalf("%s: %s, %s, %v", method, m.ID, m.Method, m.Error)
	}
	return r
}

func TestDecisionAcrossRestartAndSignedOutContinuation(t *testing.T) {
	dir := recordingDir(t)
	backend := &askBackend{}
	vault := &recordingVault{provider.Credential{Mode: provider.OAuth, AccessToken: "fixture"}}
	auth, err := accessfixture.Open(t, t.Context(), access.Config{Directory: filepath.Join(dir, "auth-control"), Vault: vault})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := auth.Close(); err != nil {
			t.Error(err)
		}
	})
	var boot string
	var cursor uint64
	var run core.Run
	var answer p.QuestionAnswerParams
	var decided p.QuestionResult
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !t.Run("HTTP-turn-RPC-decision", func(t *testing.T) {
		f := bootRecording(t, dir, backend, auth)
		c := f.dial(t)
		hello := p.InitializeParams{Protocol: p.Version, Credential: f.issued.Token, Client: p.ClientInfo{Name: "screen", Version: "1"}, Features: p.Features}
		boot = reply[p.InitializeResult](t, c, "init", "session/initialize", hello).Incarnation
		cut := reply[p.AttachResult](t, c, "attach", "session/attach", p.AttachParams{Incarnation: boot})
		cursor = cut.Seq
		http := client.NewWithToken(server.Socket(dir), f.issued.Token)
		q := core.Request{RequestID: "seed", Workspace: ws, Mode: "work", Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Prompt: "Sort the reading list.", MaxTurns: 3}
		if err := http.Call(f.ctx, "POST", "/v1/runs", q, &run); err != nil {
			t.Fatal(err)
		}
		for {
			m := flowRead(t, c, "")
			var change p.Change
			if err := json.Unmarshal(m.Params, &change); err != nil || change.Seq != cursor+1 {
				t.Fatal("non-contiguous change", cursor, m)
			}
			cursor = change.Seq
			if m.Method == "question/requested" {
				var event p.QuestionChanged
				if err := json.Unmarshal(m.Params, &event); err != nil {
					t.Fatal(err)
				}
				q := event.Question
				answer = p.QuestionAnswerParams{ID: q.ID, Revision: q.Revision, SHA256: q.SHA256, RequestKey: "layout-author-01", Answer: p.Answer{Choices: []string{"author"}}}
				writer := f.dial(t)
				reply[p.InitializeResult](t, writer, "init", "session/initialize", hello)
				decided = reply[p.QuestionResult](t, writer, "decide", "question/answer", answer)
				if !reflect.DeepEqual(decided.Question.Answer, &answer.Answer) {
					t.Fatal("RPC did not return the selected answer")
				}
			}
			if m.Method == "turn/completed" {
				break
			}
		}
		var answers int
		var text string
		if err := http.Events(f.ctx, run.ID, 0, func(e core.Event) error {
			if e.Answer != nil && e.Answer.QuestionID == answer.ID && reflect.DeepEqual(e.Answer.Choices, answer.Answer.Choices) {
				answers++
			}
			if e.Message != nil && e.Message.Role == provider.Assistant {
				text = e.Message.Content
			}
			return nil
		}); err != nil || answers != 1 || text != "The list is sorted by author." {
			t.Fatalf("HTTP journal: answers=%d text=%q err=%v", answers, text, err)
		}
	}) {
		return
	}
	deletion, err := auth.Change(t.Context(), access.ChangeInput{RequestID: "remove-test-credential", Provider: provider.OpenAI, Mode: provider.OAuth, ExpectedRevision: 1, Operation: access.Delete})
	if err != nil || deletion.Snapshot.Configured || deletion.Snapshot.AuthState != access.NotConfigured {
		t.Fatal("fixture route was not signed out", err)
	}
	f := bootRecording(t, dir, backend, auth)
	c := f.dial(t)
	hello := reply[p.InitializeResult](t, c, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: f.issued.Token, Features: p.Features})
	t.Run("old-cursor-replaces-state-and-winner-survives", func(t *testing.T) {
		cut := reply[p.AttachResult](t, c, "cut", "session/attach", p.AttachParams{Incarnation: boot, After: &cursor})
		if hello.Incarnation == "" || hello.Incarnation == boot || cut.Incarnation != hello.Incarnation ||
			cut.Mode != p.AttachSnapshot || cut.Snapshot == nil || len(cut.Snapshot.Questions) != 0 || len(cut.Snapshot.Threads) != 1 ||
			cut.Snapshot.Threads[0].ID != p.ThreadID(run.SessionID) || cut.Snapshot.Threads[0].Turns != 1 {
			t.Fatalf("old cursor did not replace the screen state: %+v", cut)
		}
		if got := reply[p.QuestionResult](t, c, "retry", "question/answer", answer); !reflect.DeepEqual(got, decided) {
			t.Fatalf("stored decision changed: %+v", got)
		}
	})
	t.Run("error-recording-signed-out", func(t *testing.T) {
		data, err := os.ReadFile("../../../protocol/testdata/flows/error.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		var request p.Message
		for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
			var row struct{ Msg p.Message }
			if err := json.Unmarshal(line, &row); err != nil {
				t.Fatal(err)
			}
			if row.Msg.Method == "turn/start" {
				request = row.Msg
				var q p.TurnStartParams
				if err := json.Unmarshal(request.Params, &q); err != nil {
					t.Fatal(err)
				}
				q.Thread = p.ThreadID(run.SessionID)
				c.send(t, request.ID, request.Method, q)
			} else if request.ID != "" && row.Msg.ID == request.ID && row.Msg.Error != nil {
				got := flowRead(t, c, request.Method)
				want := row.Msg.Error
				if got.ID != request.ID || got.Error == nil || got.Error.Code != want.Code || got.Error.Data == nil || got.Error.Data.Kind != want.Data.Kind {
					raw, err := json.Marshal(got)
					if err != nil {
						t.Fatal(err)
					}
					t.Fatalf("error.jsonl:%d: signed-out continuation of a completed thread: want id=%s code=%d kind=%s, got %s", i+1, request.ID, want.Code, want.Data.Kind, raw)
				}
				return
			}
		}
		t.Fatal("missing recorded sign-in failure")
	})
	t.Run("different-account-keeps-pin", func(t *testing.T) {
		_, err := auth.Change(t.Context(), access.ChangeInput{RequestID: "replacement", Provider: provider.OpenAI, Mode: provider.OAuth,
			Operation: access.Set, ExpectedRevision: deletion.Snapshot.Revision, Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "other-fixture"}})
		if err != nil {
			t.Fatal(err)
		}
		c.send(t, "another", "turn/start", p.TurnStartParams{Thread: p.ThreadID(run.SessionID), RequestKey: "different-account", Text: "Continue."})
		got := flowRead(t, c, "turn/start")
		if got.ID != "another" || got.Error == nil || got.Error.Code != p.CodeBiv || got.Error.Data == nil || got.Error.Data.Kind != p.ErrConflict {
			t.Fatalf("pinned account: %+v", got)
		}
		http := client.NewWithToken(server.Socket(dir), f.issued.Token)
		var runs []core.Run
		if err := http.Call(f.ctx, "GET", "/v1/runs", nil, &runs); err != nil || len(runs) != 1 || runs[0].ID != run.ID {
			t.Fatalf("refused continuations must not admit a run: %v (%d runs)", err, len(runs))
		}
	})
}
