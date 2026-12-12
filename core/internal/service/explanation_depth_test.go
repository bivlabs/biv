package service_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type depthModel struct {
	turnFixture
	started, release chan struct{}
}

func (m *depthModel) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if m.release != nil && in.Messages[len(in.Messages)-1].Content == "자세히" {
		select {
		case <-m.release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}
	if in.Messages[len(in.Messages)-1].Content == "fixture:pause" {
		select {
		case m.started <- struct{}{}:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		select {
		case <-m.release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}
	_, settings, _ := strings.Cut(in.System, "\nexplanation_depth=")
	level, style, _ := strings.Cut(settings, "\n")
	details := "overview"
	if level == "detailed" {
		details += ",derivation,worked-example"
	}
	return provider.Turn{Text: fmt.Sprintf("%s|%s|%x", level, details, sha256.Sum256([]byte(style)))}, nil
}

func TestOnlyPersonalTypingChangesExplanationDepth(t *testing.T) {
	const detail = "  자세히!"
	var style string
	answer := func(t *testing.T, f *memoryLife, r core.Run, level, ids string) {
		t.Helper()
		_, events, _, err := f.s.Engine.Snapshot(r.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var out string
		for _, ev := range events {
			if ev.Brief != nil {
				t.Fatal("unexpected brief")
			}
			if ev.Message != nil && ev.Message.Role == provider.Assistant {
				out = ev.Message.Content
			}
		}
		fields := strings.Split(out, "|")
		if len(fields) != 3 || fields[0] != level || fields[1] != ids {
			t.Fatalf("response %q", out)
		}
		if level != "" {
			if style == "" {
				style = fields[2]
			}
			if fields[2] == fmt.Sprintf("%x", sha256.Sum256(nil)) || fields[2] != style {
				t.Fatalf("style fingerprint %s", fields[2])
			}
		}
	}
	for _, source := range []p.InputSource{p.InputTyped, p.InputPasted} {
		t.Run(string(source), func(t *testing.T) {
			f := memoryLifeWithBackend(t, true, &depthModel{})
			key := memory.Key{Scope: "workspace", Workspace: f.ws, ID: "fact-explanation-depth"}
			r, _ := f.turn(t, "fixture:question", p.InputTyped)
			answer(t, f, r, "simple", "overview")
			r, seq := f.turn(t, detail, source)
			if r.Request.AllowMemoryWrite {
				t.Fatal("depth request granted a general memory-writing tool")
			}
			level, ids := "simple", "overview"
			if source == p.InputTyped {
				level, ids = "detailed", "overview,derivation,worked-example"
			}
			answer(t, f, r, level, ids)
			entry, err := f.s.Engine.ReadMemory(f.tctx, key)
			if source == p.InputTyped {
				if err != nil || entry.Content != level || entry.Metadata == nil || len(entry.Metadata.Sources) != 1 {
					t.Fatalf("entry %+v: %v", entry, err)
				}
				s := entry.Metadata.Sources[0]
				if s.Start != 2 || s.End != 5 || s.Sequence != seq || s.RunID != string(r.ID) || s.Speaker != "owner" || s.Quote != "자세히" {
					t.Fatalf("source %+v", s)
				}
			} else if !errors.Is(err, memory.ErrNotFound) {
				t.Fatalf("pasted entry %+v: %v", entry, err)
			}
			for _, text := range []string{`"더 쉽게"`, "> 더 쉽게", "```\n더 쉽게\n```", "fixture:question"} {
				r, _ = f.turn(t, text, p.InputTyped)
				answer(t, f, r, level, ids)
			}
			if source == p.InputTyped {
				r, _ = f.turn(t, "더 쉽게", p.InputPasted)
				answer(t, f, r, level, ids)
				r, _ = f.turn(t, "더 쉽게", p.InputTyped)
				answer(t, f, r, "simple", "overview")
				next, err := f.s.Engine.ReadMemory(f.tctx, key)
				if err != nil || next.Revision <= entry.Revision || next.Content != "simple" {
					t.Fatal(next, err)
				}
			}
		})
	}
	for _, mode := range []string{"pipe", "unpaired-task", "typed-steer", "pasted-steer", "unbound-steer", "helper"} {
		t.Run(mode, func(t *testing.T) {
			m := &depthModel{started: make(chan struct{}, 1), release: make(chan struct{})}
			f := memoryLifeWithBackend(t, mode != "unpaired-task", m)
			key := memory.Key{Scope: "workspace", Workspace: f.ws, ID: "fact-explanation-depth"}
			if mode == "pipe" || mode == "unpaired-task" {
				source := p.InputTyped
				if mode == "pipe" {
					thread, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{RequestKey: "pipe", Workspace: f.ws, Attendance: p.Unattended})
					if err != nil {
						t.Fatal(err)
					}
					f.thread, source = thread.Thread.ID, ""
				}
				r, _ := f.turn(t, detail, source)
				answer(t, f, r, "", "overview")
			} else {
				result, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "running", Thread: f.thread, Text: "fixture:pause", InputSource: p.InputPasted})
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-m.started:
				case <-f.tctx.Done():
					t.Fatal(f.tctx.Err())
				}
				id := core.RunID(result.Turn.ID)
				if mode == "helper" {
					child, err := f.s.Engine.Delegate(f.tctx, id, core.TaskRequest{RequestID: "fixture-child", Prompt: "자세히", MaxTurns: 1})
					if err != nil {
						t.Fatal(err)
					}
					_, err = f.s.Engine.MessageTask(f.tctx, child.ID, core.TaskMessageRequest{RequestID: "detail", Text: detail})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					source, ctx := p.InputTyped, f.tctx
					if mode == "pasted-steer" {
						source = p.InputPasted
					}
					if mode == "unbound-steer" {
						ctx = service.WithAttendanceConnection(ctx, f.task)
					}
					_, err = f.s.Steer(ctx, f.task, p.TurnSteerParams{RequestKey: "detail", Turn: result.Turn.ID, Text: detail, InputSource: source})
					if err != nil {
						t.Fatal(err)
					}
				}
				close(m.release)
				r, _ := f.awaitTurn(t, id, "fixture:pause")
				if mode == "typed-steer" {
					answer(t, f, r, "detailed", "overview,derivation,worked-example")
					entry, err := f.s.Engine.ReadMemory(f.tctx, key)
					if err != nil || entry.Content != "detailed" || len(entry.Metadata.Sources) != 1 {
						t.Fatal(entry, err)
					}
					s := entry.Metadata.Sources[0]
					_, ev, err := f.s.Engine.Event(id, s.Sequence)
					if err != nil || ev.Kind != "instruction_queued" || ev.Owner == nil || s.Start != 2 || s.End != 5 || s.Speaker != "owner" {
						t.Fatal(ev.Kind, s, err)
					}
					return
				}
				answer(t, f, r, "simple", "overview")
			}
			if _, err := f.s.Engine.ReadMemory(f.tctx, key); !errors.Is(err, memory.ErrNotFound) {
				t.Fatalf("unexpected fact: %v", err)
			}
		})
	}
}
