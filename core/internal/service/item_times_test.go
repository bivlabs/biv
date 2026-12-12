package service_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestItemTimesJournal(t *testing.T) {
	dir := t.TempDir()
	ws, err := json.Marshal(t.TempDir())
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.Mkdir(filepath.Join(dir, "runs"), 0700))
	for _, name := range []string{"plan", "work", "lead"} {
		data, err := os.ReadFile(filepath.Join("testdata", "legacy-modes", "runs", name+".jsonl"))
		storagecheck.OK(t, err)
		data = bytes.ReplaceAll(data, []byte(`"@workspace@"`), ws)
		data = bytes.ReplaceAll(data, []byte(`"time":"2025-01-14T10:00:02Z",`), nil)
		storagecheck.OK(t, os.WriteFile(filepath.Join(dir, "runs", name+".jsonl"), data, 0600))
	}
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: dir})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	s := service.NewThreads(engine, present.English)
	_, who := legacyPrincipal(t)
	q := p.ItemTimesParams{Thread: "notes", Items: []p.ItemID{"work:3", "plan:2", "lead:2", "plan:3", "missing", "work:3", "work:4"}}
	result, err := s.ItemTimes(t.Context(), who, q)
	storagecheck.OK(t, err)
	want := []p.ItemTime{
		{Item: "work:3", At: time.Date(2025, 1, 14, 10, 1, 2, 0, time.UTC)},
		{Item: "plan:2", At: time.Date(2025, 1, 14, 10, 0, 1, 0, time.UTC)},
	}
	if !slices.Equal(result.Times, want) {
		t.Fatalf("times = %v, want %v", result.Times, want)
	}
	if _, err := s.ItemTimes(t.Context(), control.Principal{}, q); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("unauthorized read: %v", err)
	}
	q.Items = make([]p.ItemID, 257)
	if _, err := s.ItemTimes(t.Context(), who, q); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("257 IDs: %v", err)
	}
}

func TestItemTimesDurations(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	ws, err := json.Marshal(workspace)
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.Mkdir(filepath.Join(dir, "runs"), 0700))
	begin := time.Date(2025, 1, 14, 11, 0, 0, 0, time.UTC)
	after := func(d time.Duration) time.Time { return begin.Add(d) }
	header := func(seq int, state string, at time.Time) string {
		return fmt.Sprintf(`{"sequence":%d,"run_id":"steps","kind":"state","time":%q,"run":{"id":"steps","session_id":"steps","session_index":1,"state":%q,"request":{"request_id":"steps","mode":"work","allow_write":true,"workspace":%s,"prompt":"Check the note."},"created_at":%q,"updated_at":%q,"sequence":%d}}`,
			seq, at.Format(time.RFC3339Nano), state, ws, begin.Format(time.RFC3339), at.Format(time.RFC3339Nano), seq)
	}
	a := provider.ToolCall{ID: "a", Name: "read_file", Arguments: []byte(`{"path":"note.txt"}`)}
	b := provider.ToolCall{ID: "b", Name: "run_command", Arguments: []byte(`{"argv":["git","push"]}`)}
	sum := strings.Repeat("ab", 32)
	result := func(id string) *provider.Message {
		return &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: "ok"}
	}
	body := []core.Event{
		{Kind: "message", Time: after(time.Second), Message: &provider.Message{Role: provider.User, Content: "Check the note."}},
		{Kind: "tool_started", Time: after(3 * time.Second), ToolCall: &a},
		{Kind: "message", Time: after(4500 * time.Millisecond), Message: result(a.ID)},
		{Kind: "tool_started", Time: after(5 * time.Second), ToolCall: &b},
		{Kind: "approval_requested", Time: after(5100 * time.Millisecond), Approval: &core.ApprovalRequest{ID: "ask", Workspace: workspace, ToolCall: b, SHA256: sum}},
		{Kind: "approval_decided", Time: after(2*time.Minute + 5100*time.Millisecond),
			ApprovalDecision: &core.ApprovalDecision{RequestID: "yes", ApprovalID: "ask", RequestedSequence: 6, SHA256: sum, Decision: "approve"}},
		{Kind: "message", Time: after(2*time.Minute + 5350*time.Millisecond), Message: result(b.ID)},
		{Kind: "message", Time: after(2*time.Minute + 6*time.Second), Message: &provider.Message{Role: provider.Assistant, Content: "Pushed."}},
	}
	lines := []string{header(1, "running", begin)}
	for k, e := range body {
		e.Sequence, e.RunID = uint64(k+2), "steps"
		line, err := json.Marshal(e)
		storagecheck.OK(t, err)
		lines = append(lines, string(line))
	}
	lines = append(lines, header(len(body)+2, "completed", after(2*time.Minute+7*time.Second)))
	storagecheck.OK(t, os.WriteFile(filepath.Join(dir, "runs", "steps.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0600))
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: dir})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	_, who := legacyPrincipal(t)
	got, err := service.NewThreads(engine, present.English).ItemTimes(t.Context(), who,
		p.ItemTimesParams{Thread: "steps", Items: []p.ItemID{"steps:3", "steps:5", "steps:6"}})
	storagecheck.OK(t, err)
	want := []p.ItemTime{
		{Item: "steps:3", At: after(3 * time.Second), DurationMS: 1500},
		{Item: "steps:5", At: after(5 * time.Second), DurationMS: 250},
		{Item: "steps:6", At: after(5100 * time.Millisecond)},
	}
	if !slices.Equal(got.Times, want) {
		t.Fatalf("times = %+v, want %+v", got.Times, want)
	}
	wire, err := json.Marshal(got.Times[2])
	storagecheck.OK(t, err)
	if string(wire) != `{"item":"steps:6","at":"2025-01-14T11:00:05.1Z"}` {
		t.Fatalf("a step with no duration changed shape: %s", wire)
	}
}
