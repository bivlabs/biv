package core_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
)

func TestToolJournalCompatReopenAndExport(t *testing.T) {
	const name = "tool-compat.jsonl"
	source, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := os.Mkdir(runs, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(runs, name)
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: dir}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	run, events, _, err := e.Snapshot("tool-compat", 0)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{"state", "tool_started", "text_delta", "approval_requested", "approval_decided",
		"command_started", "command_finished", "message", "tool_started", "question_requested",
		"question_answered", "message", "question_requested", "state"}
	lines := bytes.Split(bytes.TrimSuffix(source, []byte("\n")), []byte("\n"))
	if run.State != core.Cancelled || run.SessionID != "notes" || run.Sequence != uint64(len(kinds)) || len(events) != len(kinds) || len(lines) != len(kinds) {
		t.Fatalf("reopened %s at %d: state=%s, records=%d, fixture lines=%d", run.SessionID, run.Sequence, run.State, len(events), len(lines))
	}
	for i, event := range events {
		raw, err := json.Marshal(event)
		if err != nil || !bytes.Equal(raw, lines[i]) || event.Kind != kinds[i] || event.Sequence != uint64(i+1) || event.RunID != run.ID {
			t.Fatalf("record %d: want %s\n got %s (%v)", i+1, lines[i], raw, err)
		}
	}
	if events[1].ToolCall == nil || events[1].ToolCall.Name != "run_command" || events[8].ToolCall == nil || events[8].ToolCall.Name != "ask_user" {
		t.Fatal("lost a tool call on replay")
	}
	for index, id := range map[int]string{7: "print", 11: "ask"} {
		if m := events[index].Message; m == nil || m.Role != provider.ToolRole || m.ToolCallID != id || m.Content == "" {
			t.Fatalf("record %d: lost tool result for %s: %+v", index+1, id, m)
		}
	}
	start, end := events[5].Command, events[6].Command
	if start == nil || end == nil || start.Receipt.Outcome != "started" || end.StartedSequence != events[5].Sequence ||
		end.Receipt.ToolCallID != start.Receipt.ToolCallID || end.Receipt.Outcome != "exited" ||
		end.Receipt.ExitCode == nil || *end.Receipt.ExitCode != 0 || string(end.Receipt.Output) != "ok" {
		t.Fatalf("lost command receipts: start=%+v end=%+v", start, end)
	}
	const approvalDigest = "864bbc380216877d069c5f41434f4042a94cd820f2954e2448440be4025e97f5"
	approvals, err := e.Approvals(run.ID)
	if err != nil || len(approvals) != 1 || approvals[0].State != "approved" {
		t.Fatalf("replayed approvals: %+v, %v", approvals, err)
	}
	a := approvals[0]
	if a.Requested.Sequence != 4 || a.Requested.Approval.SHA256 != approvalDigest || a.Decided == nil || a.Decided.Sequence != 5 ||
		a.Decided.ApprovalDecision.SHA256 != approvalDigest || a.Decided.ApprovalDecision.RequestedSequence != a.Requested.Sequence {
		t.Fatalf("lost bound approval: %+v", a)
	}
	const questionDigest = "f6ab292a73d399076aead499e3b9921ca61a2093176b7a367383b696bb46aafa"
	questions, err := e.Questions(run.ID)
	if err != nil || len(questions) != 2 || questions[0].State != "answered" || questions[1].State != "expired" || questions[1].Answered != nil {
		t.Fatalf("replayed questions: %+v, %v", questions, err)
	}
	q := questions[0]
	if q.Requested.Sequence != 10 || q.Requested.Question.SHA256 != questionDigest || q.Answered == nil || q.Answered.Sequence != 11 ||
		q.Answered.Answer.SHA256 != questionDigest || q.Answered.Answer.RequestedSequence != q.Requested.Sequence || q.Answered.Answer.Text != "Plain text" {
		t.Fatalf("lost bound answer: %+v", q)
	}
	late := answerFor(questions[1].Requested)
	late.Text = "too late"
	_, err = e.AnswerQuestion(t.Context(), run.ID, late)
	var expired *core.DecidedError
	if !errors.As(err, &expired) || expired.Winner.Sequence != run.Sequence || expired.Winner.Run == nil || expired.Winner.Run.State != core.Cancelled {
		t.Fatalf("late answer did not return the terminal receipt: %+v (%v)", expired, err)
	}
	var out bytes.Buffer
	export, err := service.PrepareExport(e, []core.Run{run}, run.SessionID, "jsonl", &out)
	if err != nil {
		t.Fatal(err)
	}
	if err := export(t.Context(), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, out.Bytes()) {
		t.Fatalf("JSONL export changed the frozen records:\n%s", out.Bytes())
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(source, raw) {
		t.Fatalf("reopening or exporting rewrote the run journal: %v", err)
	}
}
