package service_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type privateValuePort struct {
	mu  sync.Mutex
	got map[string][]byte
}

func (*privateValuePort) Offer(context.Context, extport.Scope, string) ([]extport.Tool, string, error) {
	return nil, "private-value-offer", nil
}

func (*privateValuePort) Call(context.Context, extport.Scope, extport.Tool, provider.ToolCall) (string, error) {
	return "", errors.New("no outside tools")
}

func (port *privateValuePort) Manage(ctx context.Context, s extport.Scope, call provider.ToolCall) (string, error) {
	var in struct{ Key *struct{ Reason string } }
	if err := json.Unmarshal(call.Arguments, &in); err != nil || in.Key == nil || s.PrivateValue == nil {
		return "added without a key", err
	}
	value, err := s.PrivateValue(ctx, extport.PrivateAsk{CallID: call.ID, Where: "notes.example", Reason: in.Key.Reason})
	port.mu.Lock()
	port.got[call.ID] = bytes.Clone(value)
	port.mu.Unlock()
	clear(value)
	if err != nil || value == nil {
		return "", errors.Join(errors.New("the service was not added"), err)
	}
	return "added with a key", nil
}

func (port *privateValuePort) received(id string) ([]byte, bool) {
	port.mu.Lock()
	defer port.mu.Unlock()
	v, ok := port.got[id]
	return v, ok
}

type privateValueBackend struct{ turnFixture }

func (privateValueBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if in.Messages[len(in.Messages)-1].Role != provider.User {
		return provider.Turn{Text: "Done."}, nil
	}
	for _, tool := range in.Tools {
		if tool.Name == "add_service" && strings.Contains(string(tool.Parameters), `"key"`) {
			call := func(id, host string) provider.ToolCall {
				return provider.ToolCall{ID: id, Name: "add_service", Arguments: []byte(`{"url":"https://` + host + `/mcp","key":{"reason":"Reading your notes needs this service's key."}}`)}
			}
			brief := provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"add my notes service","for_whom":"owner","done_when":["added"],"files_estimate":0}`)}
			return provider.Turn{ToolCalls: []provider.ToolCall{brief, call("key-a", "notes.example"), call("key-b", "files.example")}}, nil
		}
	}
	return provider.Turn{Text: "No key offer."}, nil
}

func privateValueSecret() []byte { return []byte("pv" + rand.Text() + rand.Text()) }

func privateValueThread(t *testing.T, f *memoryLife) p.ThreadID {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.ws, "notes.txt"), []byte("shopping list\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: f.ws, RequestKey: "private-value"})
	if err != nil {
		t.Fatal(err)
	}
	return th.Thread.ID
}

func privateValueCard(t *testing.T, f *memoryLife, id core.RunID, skip string) core.Event {
	t.Helper()
	return typedAnswerWait(t, f, id, func(ev core.Event) bool {
		return ev.Kind == "question_requested" && ev.Question.Private != nil && ev.Question.ID != skip
	})
}

func privateValueSettled(t *testing.T, f *memoryLife, id core.RunID) core.Run {
	t.Helper()
	for {
		r, changed, err := f.s.Engine.Status(id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State != core.Running && r.State != core.NeedsAnswer {
			return r
		}
		select {
		case <-changed:
		case <-f.tctx.Done():
			t.Fatal(f.tctx.Err())
		}
	}
}

func privateValueAbsent(t *testing.T, secret []byte, blobs map[string][]byte) {
	t.Helper()
	sum := sha256.Sum256(secret)
	for name, blob := range blobs {
		for _, form := range [][]byte{secret, []byte(hex.EncodeToString(secret)), []byte(hex.EncodeToString(sum[:]))} {
			if bytes.Contains(blob, form) {
				t.Fatalf("%s holds the private value", name)
			}
		}
	}
}

func privateValueFiles(t *testing.T, blobs map[string][]byte, roots ...string) {
	t.Helper()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			blobs[path] = data
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func privateValueEvents(t *testing.T, f *memoryLife, id core.RunID, blobs map[string][]byte) []core.Event {
	t.Helper()
	_, events, _, err := f.s.Engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	replay := present.NewRun(present.English, nil)
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := json.Marshal(replay.Apply(ev))
		if err != nil {
			t.Fatal(err)
		}
		blobs["event "+ev.Kind] = append(blobs["event "+ev.Kind], raw...)
		blobs["change "+ev.Kind] = append(blobs["change "+ev.Kind], changes...)
	}
	return events
}

func TestPrivateValueReachesOnlyItsCall(t *testing.T) {
	secret := privateValueSecret()
	port := &privateValuePort{got: map[string][]byte{}}
	f := leaveMemoryLife(t, true, privateValueBackend{}, func(c *core.Config) { c.ExtTools = port })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	thread := privateValueThread(t, f)
	res, err := f.s.StartTurn(service.WithPrivateValues(f.tctx), f.task, p.TurnStartParams{RequestKey: "turn", Thread: thread, Text: "add my notes service"})
	if err != nil {
		t.Fatal(err)
	}
	id := core.RunID(res.Turn.ID)
	first := privateValueCard(t, f, id, "")
	q := first.Question
	if q.ToolCallID != "key-a" || q.Private.For != p.PrivateServiceKey || q.Private.Where != "notes.example" {
		t.Fatalf("card %+v", q)
	}
	before, _, err := f.s.Engine.Status(id)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(key string, a p.Answer, private []byte) (p.QuestionResult, error) {
		return f.s.Answer(f.tctx, f.task, p.QuestionAnswerParams{RequestKey: key, ID: q.ID, Revision: first.Sequence, SHA256: q.SHA256, Answer: a, Private: string(private)})
	}
	if _, err := answer("unmasked", p.Answer{Text: string(secret)}, nil); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("text answer to a private card: %v", err)
	}
	if after, _, err := f.s.Engine.Status(id); err != nil || after.Sequence != before.Sequence {
		t.Fatalf("a refused answer changed the journal: %d -> %d %v", before.Sequence, after.Sequence, err)
	}
	given, err := answer("give", p.Answer{}, secret)
	if err != nil || given.Question.Answer == nil || !given.Question.Answer.Given || given.Question.Private == nil {
		t.Fatalf("give: %+v %v", given.Question, err)
	}
	second := privateValueCard(t, f, id, q.ID)
	if second.Question.ToolCallID != "key-b" {
		t.Fatalf("second card %+v", second.Question)
	}
	declined, err := f.s.Answer(f.tctx, f.task, p.QuestionAnswerParams{RequestKey: "decline", ID: second.Question.ID, Revision: second.Sequence, SHA256: second.Question.SHA256})
	if err != nil || declined.Question.Answer == nil || declined.Question.Answer.Given {
		t.Fatalf("decline: %+v %v", declined.Question, err)
	}
	run := privateValueSettled(t, f, id)
	if run.State != core.Completed {
		t.Fatalf("run %s: %s", run.State, run.Error)
	}
	if got, ok := port.received("key-a"); !ok || !bytes.Equal(got, secret) {
		t.Fatal("the asking call did not receive exactly the value")
	}
	if got, ok := port.received("key-b"); !ok || got != nil {
		t.Fatal("the second call received a value")
	}

	blobs := map[string][]byte{}
	events := privateValueEvents(t, f, id, blobs)
	var answers int
	for _, ev := range events {
		if a := ev.Answer; ev.Kind == "question_answered" && a != nil {
			answers++
			if a.Text != "" || len(a.Choices) != 0 || a.Given != (a.QuestionID == q.ID) {
				t.Fatalf("answer record %+v", a)
			}
		}
	}
	if answers != 2 {
		t.Fatalf("%d answer records", answers)
	}
	for name, v := range map[string]any{"given": given, "declined": declined} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		blobs["answer "+name] = data
	}
	if _, err := (service.ReceiptReader{Threads: f.s}).Read(f.tctx, f.task, p.TurnResumeParams{Turn: res.Turn.ID, Mode: p.ResumeObserve}); err == nil {
		t.Fatal("a turn receipt was served for a private card's turn")
	}
	_, reader := legacyPrincipal(t)
	cut, err := f.s.Cut(f.tctx, reader, thread)
	if err != nil {
		t.Fatal(err)
	}
	readable, _, err := service.ExportReadable(f.tctx, f.s, reader, cut)
	if err != nil {
		t.Fatal(err)
	}
	jsonl, err := f.s.Export(f.tctx, reader, cut)
	if err != nil {
		t.Fatal(err)
	}
	blobs["readable export"], blobs["export"] = []byte(strings.Join(readable, "")), []byte(strings.Join(jsonl, ""))
	next := core.Run{ID: "next", SessionID: run.SessionID, SessionIndex: run.SessionIndex + 1, Request: core.Request{Workspace: run.Request.Workspace}}
	report, err := (&service.ProblemReports{Runs: f.s.Engine, Bodies: f.s.Engine.Diagnostics}).WriteProblemReport(f.tctx, next, runtools.ProblemReportArgs{Words: "the key card"})
	if err != nil {
		t.Fatal(err)
	}
	if blobs["problem report"], err = os.ReadFile(report.File); err != nil {
		t.Fatal(err)
	}
	privateValueFiles(t, blobs, f.removalDir, f.ws, home)
	privateValueAbsent(t, secret, blobs)
}

func TestPrivateValueAfterStopIsRefused(t *testing.T) {
	secret := privateValueSecret()
	port := &privateValuePort{got: map[string][]byte{}}
	f := leaveMemoryLife(t, true, privateValueBackend{}, func(c *core.Config) { c.ExtTools = port })
	thread := privateValueThread(t, f)
	res, err := f.s.StartTurn(service.WithPrivateValues(f.tctx), f.task, p.TurnStartParams{RequestKey: "turn", Thread: thread, Text: "add my notes service"})
	if err != nil {
		t.Fatal(err)
	}
	id := core.RunID(res.Turn.ID)
	card := privateValueCard(t, f, id, "")
	if _, err := f.s.Stop(f.tctx, f.task, p.TurnStopParams{RequestKey: "stop", Turn: res.Turn.ID}); err != nil {
		t.Fatal(err)
	}
	stopped := privateValueSettled(t, f, id)
	if _, err := f.s.Answer(f.tctx, f.task, p.QuestionAnswerParams{RequestKey: "late", ID: card.Question.ID, Revision: card.Sequence,
		SHA256: card.Question.SHA256, Private: string(secret)}); err == nil {
		t.Fatal("a value after the stop was accepted")
	}
	if after, _, err := f.s.Engine.Status(id); err != nil || after.Sequence != stopped.Sequence {
		t.Fatalf("a late value changed the journal: %d -> %d %v", stopped.Sequence, after.Sequence, err)
	}
	if got, ok := port.received("key-a"); !ok || got != nil {
		t.Fatal("the stopped call received a value")
	}
	blobs := map[string][]byte{}
	privateValueEvents(t, f, id, blobs)
	privateValueFiles(t, blobs, f.removalDir, f.ws)
	privateValueAbsent(t, secret, blobs)
}

func TestPrivateValueNeedsTheScreensFeature(t *testing.T) {
	port := &privateValuePort{got: map[string][]byte{}}
	f := leaveMemoryLife(t, true, privateValueBackend{}, func(c *core.Config) { c.ExtTools = port })
	res, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "turn", Thread: privateValueThread(t, f), Text: "add my notes service"})
	if err != nil {
		t.Fatal(err)
	}
	if run := privateValueSettled(t, f, core.RunID(res.Turn.ID)); run.State != core.Completed {
		t.Fatalf("run %s: %s", run.State, run.Error)
	}
	if _, ok := port.received("key-a"); ok {
		t.Fatal("key was offered to a screen that cannot mask it")
	}
}
