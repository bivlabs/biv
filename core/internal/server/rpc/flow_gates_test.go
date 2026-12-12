package rpc_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func gateFixture(t *testing.T, question bool) (*recording, chan struct{}) {
	t.Helper()
	gate := make(chan struct{})
	ask := new(askBackend)
	count := 0
	model := streamingFunc{fn: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		if err := waitGate(ctx, gate); err != nil {
			return provider.Turn{}, err
		}
		count++
		if count == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "invite", Name: "run_command",
				Arguments: []byte(`{"argv":["./gh","pr","create","--title","Invite Lee"],"timeout_seconds":10}`)}}}, nil
		}
		return provider.Turn{Text: "The invitation was recorded locally."}, nil
	}}
	var backend provider.Backend = model
	if question {
		backend = gatedQuestion{askBackend: ask, gate: gate}
	}
	r := newRecording(t, bootRecording(t, recordingDir(t), backend, flowCredentials{}, flowSettings{lang: present.English}))
	title := "Print a reading list"
	if !question {
		title = "Send an invitation"
		if err := os.WriteFile(filepath.Join(r.ws, "gh"), []byte("#!/bin/sh\nprintf 'one\\n' >> invitation-receipt\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	r.seed(t, title, false)
	return r, gate
}

type gatedQuestion struct {
	*askBackend
	gate <-chan struct{}
}

func (b gatedQuestion) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	if err := waitGate(ctx, b.gate); err != nil {
		return provider.Turn{}, err
	}
	return b.askBackend.Complete(ctx, in, emit)
}

func (r *recording) awaitEvent(t *testing.T, kind string) core.Event {
	t.Helper()
	var pos uint64
	for {
		run, events, changed, err := r.engine.EventBatch(core.RunID(r.turn), pos)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			pos = e.Sequence
			if e.Kind == kind {
				return e
			}
		}
		if pos < run.Sequence {
			continue
		}
		if run.State != core.Running {
			t.Fatalf("%s before %s: %v", run.State, kind, run.Error)
		}
		if err := waitGate(r.ctx, changed); err != nil {
			t.Fatal(kind, err)
		}
	}
}

func (r *recording) checkGate(t *testing.T, m p.Message) {
	t.Helper()
	var bytes []byte
	var digest string
	var revision uint64
	switch m.Method {
	case "approval/requested":
		var c p.ApprovalChanged
		if err := json.Unmarshal(m.Params, &c); err != nil {
			t.Fatal(err)
		}
		e := r.awaitEvent(t, "approval_requested")
		if c.Approval.ID != e.Approval.ID || c.Approval.Revision != e.Sequence || c.Approval.Effect != p.EffectOutbound {
			t.Fatal("approval is not the committed outbound action")
		}
		bytes, _ = json.Marshal(struct {
			Workspace string            `json:"workspace"`
			ToolCall  provider.ToolCall `json:"tool_call"`
		}{e.Approval.Workspace, e.Approval.ToolCall})
		digest, revision = c.Approval.SHA256, e.Sequence
	case "question/requested":
		var c p.QuestionChanged
		if err := json.Unmarshal(m.Params, &c); err != nil {
			t.Fatal(err)
		}
		e := r.awaitEvent(t, "question_requested")
		if c.Question.ID != e.Question.ID || c.Question.Revision != e.Sequence {
			t.Fatal("question is not the committed request")
		}
		bytes, _ = json.Marshal(struct {
			RunID core.RunID        `json:"run_id"`
			Call  string            `json:"tool_call_id"`
			Spec  core.QuestionSpec `json:"spec"`
		}{e.RunID, e.Question.ToolCallID, e.Question.Spec})
		digest, revision = c.Question.SHA256, e.Sequence
	default:
		return
	}
	if fmt.Sprintf("%x", sha256.Sum256(bytes)) != digest {
		t.Fatalf("%s at revision %d does not bind its exact journal request", m.Method, revision)
	}
}

func TestRecordedGates(t *testing.T) {
	for _, name := range []string{"approval", "question"} {
		t.Run(name, func(t *testing.T) {
			question := name == "question"
			r, gate := gateFixture(t, question)
			opened := false
			r.before = func(s flowStep) {
				if !opened && s.Dir == "to_screen" && s.Msg.Method != "" {
					opened = true
					close(gate)
				}
				if s.Conn == "a" && s.Msg.Method == "approval/decide" {
					r.awaitEvent(t, "approval_decided")
				}
			}
			r.after = func(_ flowStep, got p.Message) { r.checkGate(t, got) }
			r.run(t, name)
			if !question {
				b, err := os.ReadFile(filepath.Join(r.ws, "invitation-receipt"))
				if err != nil || string(b) != "one\n" {
					t.Fatalf("expected one local effect, got %q: %v", b, err)
				}
			}
		})
	}
}
