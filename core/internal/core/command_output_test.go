package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
	"github.com/bivlabs/biv/core/internal/tools"
)

func commandFixture(t *testing.T) (*Engine, Run) {
	t.Helper()
	e := quarantineToolEngine(t)
	run := quarantineRun(t, e, "source", t.TempDir())
	run.Request.AllowExec = true
	return e, run
}

func commandCall(t *testing.T, name string, args any) provider.ToolCall {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: "reused-id", Name: name, Arguments: raw}
}

type archivedResult struct {
	Exit      *int                    `json:"exit_code"`
	Output    string                  `json:"output"`
	Truncated bool                    `json:"truncated"`
	Ref       *tools.CommandOutputRef `json:"output_ref"`
	State     string                  `json:"capture_state"`
}

func captureCommand(t *testing.T, e *Engine, r Run, script string, timeout int) (archivedResult, error) {
	t.Helper()
	_, ex := e.runExecutor(t.Context(), e.runs[r.ID].journal, r, r.Request)
	out, err := workspaceBinding(t, ex).Execute(t.Context(), commandCall(t, "run_command", map[string]any{"argv": []string{"/bin/sh", "-c", script}, "timeout_seconds": timeout}))
	var a archivedResult
	if decodeErr := json.Unmarshal([]byte(out), &a); decodeErr != nil {
		t.Fatalf("missing command result: %v (command: %v)", decodeErr, err)
	}
	return a, err
}

func readArchived(t *testing.T, e *Engine, r Run, source string, ref tools.CommandOutputRef, offset int64) (outputRange, error) {
	t.Helper()
	ex := testRunBinding(t, e, r)
	out, err := ex.Execute(t.Context(), commandCall(t, "read_command_output", map[string]any{"source": source, "sequence": ref.Sequence, "sha256": ref.SHA256, "offset_bytes": offset}))
	if err != nil {
		return outputRange{}, err
	}
	var value outputRange
	if err := json.Unmarshal([]byte(out), &value); err != nil {
		t.Fatal(err)
	}
	return value, nil
}

func TestCommandOutputReconstructsOriginalAcrossPreview(t *testing.T) {
	for _, withEvidence := range []bool{false, true} {
		t.Run(fmt.Sprint(withEvidence), func(t *testing.T) {
			e, r := commandFixture(t)
			if withEvidence {
				r.Request.Evidence = &evidence.Scope{Paths: []string{"missing"}}
			}
			want := append(bytes.Repeat([]byte{0xff, 0, 3}, 23000), []byte("last error\n")...)
			if err := os.WriteFile(filepath.Join(r.Request.Workspace, "blob"), want[:69000], 0600); err != nil {
				t.Fatal(err)
			}
			result, err := captureCommand(t, e, r, "cat blob; printf 'last error\\n' >&2; exit 7", 5)
			if err == nil || !strings.Contains(err.Error(), "status 7") || result.Exit == nil || *result.Exit != 7 || !result.Truncated || strings.Contains(result.Output, "last error") || result.State != "complete" || result.Ref == nil || result.Ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) || result.Ref.TotalBytes != int64(len(want)) {
				t.Fatalf("bad archive state=%s ref=%v err=%v", result.State, result.Ref, err)
			}
			first, err := readArchived(t, e, r, "current", *result.Ref, 0)
			if err != nil || first.Next != 65536 || first.EOF || first.Text != nil || len(first.Data) != 65536 {
				t.Fatalf("first range %d/%d %v", len(first.Data), first.Next, err)
			}
			last, err := readArchived(t, e, r, "current", *result.Ref, first.Next)
			if err != nil || !last.EOF || !bytes.Equal(append(first.Data, last.Data...), want) || last.RunID != r.ID || last.Ref != *result.Ref {
				t.Fatalf("reconstruction failed: %v", err)
			}
			tail, err := readArchived(t, e, r, "current", *result.Ref, 69000)
			if err != nil || tail.Text == nil || *tail.Text != "last error\n" {
				t.Fatalf("late stderr missing: %v", err)
			}
			if withEvidence {
				j := e.runs[r.ID].journal
				_, ev, err := e.Event(r.ID, j.run.Sequence)
				if err != nil || ev.Command == nil || ev.Command.Receipt.OutputState != "truncated" || ev.Command.Receipt.OutputRef == nil || *ev.Command.Receipt.OutputRef != *result.Ref || !bytes.Equal(ev.Command.Receipt.Output, want[:65536]) {
					t.Fatalf("evidence receipt mismatch: %v", err)
				}
			}
		})
	}
}

func reopenOutput(t *testing.T, e *Engine, r Run) {
	t.Helper()
	active := e.runs[r.ID]
	j, err := openJournal(active.journal.file.Name())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	active.journal = j
}

func TestCommandOutputBudgetAndGapSurviveRestart(t *testing.T) {
	e, r := commandFixture(t)
	payload := make([]byte, (8<<20)+137)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(filepath.Join(r.Request.Workspace, "large"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	var first tools.CommandOutputRef
	for i := range 4 {
		a, err := captureCommand(t, e, r, "cat large", 60)
		if err != nil || a.State != "partial" || a.Ref == nil || a.Ref.TotalBytes != int64(len(payload)) || a.Ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(payload)) {
			t.Fatalf("output %d state=%s ref=%v err=%v", i, a.State, a.Ref, err)
		}
		if i == 0 {
			first = *a.Ref
		}
	}
	reopenOutput(t, e, r)
	head, err := readArchived(t, e, r, "current", first, 0)
	if err != nil || len(head.Omitted) != 1 || len(head.Retained) != 2 || !bytes.Equal(head.Data, payload[:65536]) {
		t.Fatalf("missing bounded head/gap: %v", err)
	}
	g := head.Omitted[0]
	if g.End-g.Start != 137 || g.Start < 1 || g.End >= int64(len(payload)) {
		t.Fatalf("bad gap %+v", g)
	}
	cross, err := readArchived(t, e, r, "current", first, g.Start-1)
	if err != nil || cross.Next != g.Start || !bytes.Equal(cross.Data, payload[g.Start-1:g.Start]) {
		t.Fatalf("read jumped over gap: %v", err)
	}
	gap, err := readArchived(t, e, r, "current", first, g.Start+1)
	if err != nil || gap.Gap == nil || *gap.Gap != g || gap.Next != g.End || gap.Data == nil || len(gap.Data) != 0 || gap.Text != nil {
		t.Fatalf("wrong gap response: %+v %v", gap.Gap, err)
	}
	tail, err := readArchived(t, e, r, "current", first, gap.Next)
	if err != nil || !tail.EOF || !bytes.Equal(tail.Data, payload[gap.Next:]) {
		t.Fatalf("lost tail: %v", err)
	}
	a, err := captureCommand(t, e, r, "printf end; exit 9", 5)
	if err == nil || a.Exit == nil || *a.Exit != 9 || a.State != "partial" || a.Output != "end" || a.Ref == nil {
		t.Fatalf("run budget masked exit: %+v %v", a, err)
	}
	exhausted, err := readArchived(t, e, r, "current", *a.Ref, 0)
	if err != nil || exhausted.Gap == nil || *exhausted.Gap != (outputSpan{0, 3}) || !exhausted.EOF {
		t.Fatalf("run budget not enforced after restart: %v", err)
	}
	if err := os.WriteFile(filepath.Join(r.Request.Workspace, "plain"), bytes.Repeat([]byte("x"), 70000), 0600); err != nil {
		t.Fatal(err)
	}
	a, err = captureCommand(t, e, r, "cat plain; printf 'FINAL-FAILURE\\n' >&2; exit 9", 5)
	if err == nil || a.Exit == nil || *a.Exit != 9 || a.State != "partial" || !a.Truncated ||
		len(a.Output) > 64<<10 || !strings.Contains(a.Output, "preview gap: bytes") ||
		!strings.Contains(a.Output, "FINAL-FAILURE") {
		t.Fatalf("exhausted retention hid the final failure from the bounded preview: %+v %v", a, err)
	}
}

func TestCommandOutputSelectedMembershipAndRedaction(t *testing.T) {
	e, r := commandFixture(t)
	a, err := captureCommand(t, e, r, "printf abc", 5)
	if err != nil || a.Ref == nil {
		t.Fatalf("command: %v", err)
	}
	j := e.runs[r.ID].journal
	_, f, err := e.Event(r.ID, a.Ref.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	manifest := *f.OutputManifest
	cloned := manifest
	cloned.CaptureID = "unrelated-capture"
	if err := j.append(Event{Kind: "command_output_finalized", OutputManifest: &cloned}); err != nil {
		t.Fatal(err)
	}
	badIdentity := *a.Ref
	badIdentity.Sequence = j.run.Sequence
	cloned = manifest
	cloned.Chunks = append([]CommandChunkRef(nil), manifest.Chunks...)
	cloned.Chunks[0].SHA256 = strings.Repeat("0", 64)
	if err := j.append(Event{Kind: "command_output_finalized", OutputManifest: &cloned}); err != nil {
		t.Fatal(err)
	}
	badChunk := *a.Ref
	badChunk.Sequence = j.run.Sequence
	if err := j.append(Event{Kind: "command_output", CommandOutput: &CommandOutput{Bytes: 3, Tail: "abc"}}); err != nil {
		t.Fatal(err)
	}
	legacy := *a.Ref
	legacy.Sequence = j.run.Sequence
	pending := j.newCommandCapture("interrupted")
	lost := make([]byte, 65536)
	if _, err := pending.Write(lost); err != nil {
		t.Fatal(err)
	}
	unfinished := tools.CommandOutputRef{Sequence: j.run.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(lost)), TotalBytes: int64(len(lost))}
	reopenOutput(t, e, r)
	reader := quarantineRun(t, e, "reader", r.Request.Workspace)
	reader.Request.SourceRunID, reader.Request.SourceSequence = r.ID, a.Ref.Sequence
	readerJournal := e.runs[reader.ID].journal
	for range 13 {
		recall := commandCall(t, "read_run_event", map[string]any{"sequence": 1})
		if err := readerJournal.append(Event{Kind: "tool_started", ToolCall: &recall}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testRunBinding(t, e, reader).Execute(t.Context(), commandCall(t, "read_run_event", map[string]any{"sequence": 1})); !errors.Is(err, ErrContextLimit) {
		t.Fatalf("general recall limit widened: %v", err)
	}
	got, err := readArchived(t, e, reader, "selected", *a.Ref, 1)
	if err != nil || string(got.Data) != "bc" || got.RunID != r.ID {
		t.Fatalf("selected original: %v", err)
	}
	miss := *a.Ref
	miss.SHA256 = strings.Repeat("f", 64)
	orphan := *a.Ref
	orphan.Sequence = manifest.Chunks[0].Sequence
	for _, ref := range []tools.CommandOutputRef{badIdentity, badChunk, miss, orphan, legacy, unfinished} {
		_, err := readArchived(t, e, r, "current", ref, 0)
		if err == nil || (ref == legacy || ref == orphan || ref == unfinished) && !errors.Is(err, errOutputNotRetained) {
			t.Fatalf("invalid ref %+v: %v", ref, err)
		}
	}
	for _, variant := range []string{"current", "cutoff", "workspace", "run_id", "range", "unselected", "raw_chunk"} {
		rr := reader
		switch variant {
		case "current":
			_, err = readArchived(t, e, rr, "current", *a.Ref, 0)
		case "cutoff":
			rr.Request.SourceSequence--
			_, err = readArchived(t, e, rr, "selected", *a.Ref, 0)
		case "workspace":
			rr.Request.Workspace = t.TempDir()
			_, err = readArchived(t, e, rr, "selected", *a.Ref, 0)
		case "unselected":
			rr.Request.SourceRunID = ""
			_, err = readArchived(t, e, rr, "selected", *a.Ref, 0)
		case "raw_chunk":
			_, err = (runTools{e, rr}).readRunEvent(t.Context(), commandCall(t, "read_run_event", map[string]any{"sequence": orphan.Sequence}))
		default:
			args := map[string]any{"source": "selected", "sequence": a.Ref.Sequence, "sha256": a.Ref.SHA256}
			if variant == "range" {
				args["limit_bytes"] = 65537
			} else {
				args["run_id"] = r.ID
			}
			_, err = (runTools{e, rr}).readCommandOutput(t.Context(), commandCall(t, "read_command_output", args))
		}
		if err == nil {
			t.Fatalf("widened %s", variant)
		}
	}
	j = e.runs[r.ID].journal
	if err := j.append(Event{Kind: "message", Redaction: &EventRedaction{}}); err != nil {
		t.Fatal(err)
	}
	reopenOutput(t, e, r)
	if _, err := readArchived(t, e, reader, "selected", *a.Ref, 0); !errors.Is(err, errOutputNotRetained) {
		t.Fatalf("redacted journal read: %v", err)
	}
	e.noteProblem(recordlog.Problem{Kind: "run", ID: string(r.ID), Attributed: true, Workspace: r.Request.Workspace})
	if _, err := readArchived(t, e, reader, "selected", *a.Ref, 0); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("quarantined journal: %v", err)
	}
}
