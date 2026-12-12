package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	v1RecordsEngine       = "../testdata/v1records/engine"
	v1RecordsEngineGolden = "../testdata/v1records/engine.golden.json"
	v1RecordsWorkspace    = "/private/tmp/biv-v1records/work"
)

type v1RecordsEvent core.Event

type v1RecordsRun struct {
	File        string              `json:"file"`
	SHA256      string              `json:"sha256"`
	ID          core.RunID          `json:"id"`
	Session     core.SessionID      `json:"session"`
	State       core.State          `json:"state"`
	Parent      core.RunID          `json:"parent,omitempty"`
	Root        core.RunID          `json:"root,omitempty"`
	Depth       int                 `json:"depth,omitempty"`
	Attendance  string              `json:"attendance,omitempty"`
	Loop        int                 `json:"loop,omitempty"`
	Unattended  bool                `json:"unattended,omitempty"`
	Fork        *core.ForkReference `json:"fork,omitempty"`
	Goal        bool                `json:"goal,omitempty"`
	Recorded    int                 `json:"recorded"`
	Kinds       []string            `json:"kinds"`
	AfterReopen []string            `json:"after_reopen,omitempty"`
}

type v1RecordsEngineState struct {
	Runs   []v1RecordsRun  `json:"runs"`
	Kinds  []string        `json:"kinds"`
	Others v1RecordsOthers `json:"others"`
}

func TestV1RecordsRunJournalsReread(t *testing.T) {
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteEngine(t)
	}
	first := v1RecordsReadEngine(t, v1RecordsEngine, nil)
	got, err := json.MarshalIndent(first, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		if err := os.WriteFile(v1RecordsEngineGolden, got, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(v1RecordsEngineGolden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 journals read differently from %s at byte %d", v1RecordsEngineGolden, v1RecordsDiff(got, want))
	}
	second := v1RecordsReadEngine(t, v1RecordsEngine, func(line []byte) []byte {
		var plain v1RecordsEvent
		if err := json.Unmarshal(line, &plain); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(plain)
		if err != nil {
			t.Fatal(err)
		}
		return out
	})
	if !reflect.DeepEqual(first, second) {
		t.Fatal("the re-encoded journals read differently")
	}
}

func v1RecordsReadEngine(t *testing.T, from string, recode func([]byte) []byte) v1RecordsEngineState {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "engine")
	var st v1RecordsEngineState
	recorded := map[core.RunID]v1RecordsRun{}
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(dest, 0700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if filepath.Dir(rel) == "runs" && filepath.Ext(rel) == ".jsonl" {
			run := v1RecordsCheckJournal(t, rel, data)
			recorded[run.ID] = run
			if recode != nil {
				var out []byte
				for _, line := range bytes.SplitAfter(data, []byte("\n")) {
					if body := bytes.TrimSuffix(line, []byte("\n")); len(body) != 0 {
						out = append(append(out, recode(body)...), '\n')
					}
				}
				data = out
			}
		}
		mode := os.FileMode(0600)
		if filepath.Dir(rel) == "policies" {
			mode = 0500
		}
		return os.WriteFile(dest, data, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: dir, Credentials: credentials{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	kinds := map[string]bool{}
	for _, id := range slices.Sorted(func(yield func(core.RunID) bool) {
		for id := range recorded {
			if !yield(id) {
				return
			}
		}
	}) {
		r := recorded[id]
		run, events, _, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatalf("%s: %v", r.File, err)
		}
		if run.State != r.State {
			r.State = run.State
		}
		for _, event := range events[r.Recorded:] {
			r.AfterReopen = append(r.AfterReopen, event.Kind)
		}
		for _, kind := range r.Kinds {
			kinds[kind] = true
		}
		st.Runs = append(st.Runs, r)
	}
	st.Others = v1RecordsReadOthers(t, engine, dir, st.Runs)
	st.Kinds = slices.Sorted(func(yield func(string) bool) {
		for kind := range kinds {
			if !yield(kind) {
				return
			}
		}
	})
	return st
}

func v1RecordsCheckJournal(t *testing.T, rel string, data []byte) v1RecordsRun {
	t.Helper()
	r := v1RecordsRun{File: filepath.ToSlash(rel), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Kinds: []string{}}
	for n, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		var plain v1RecordsEvent
		if err := json.Unmarshal(line, &plain); err != nil {
			t.Fatalf("%s:%d: %v", rel, n+1, err)
		}
		again, err := json.Marshal(plain)
		if err != nil {
			t.Fatalf("%s:%d: %v", rel, n+1, err)
		}
		if !bytes.Equal(again, line) {
			i := v1RecordsDiff(again, line)
			t.Fatalf("%s:%d (%s): today's schema re-encodes the line differently at byte %d: %s", rel, n+1, plain.Kind, i,
				again[max(0, i-80):min(len(again), i+80)])
		}
		var kept core.Event
		if err := json.Unmarshal(line, &kept); err != nil {
			t.Fatalf("%s:%d: %v", rel, n+1, err)
		}
		if raw, err := json.Marshal(kept); err != nil || !bytes.Equal(raw, line) {
			t.Fatalf("%s:%d: the kept form is not the line: %v", rel, n+1, err)
		}
		if plain.Sequence != uint64(n+1) {
			t.Fatalf("%s:%d: sequence %d", rel, n+1, plain.Sequence)
		}
		if plain.Run != nil {
			h := plain.Run
			r.ID, r.Session, r.State, r.Parent, r.Root, r.Depth = h.ID, h.SessionID, h.State, h.ParentRunID, h.RootRunID, h.Depth
			r.Attendance, r.Loop, r.Unattended, r.Fork = string(h.Attendance), h.Request.Loop.Version, h.Request.Unattended, h.Request.Fork
			r.Goal = h.Request.Goal != nil
		}
		r.Kinds = append(r.Kinds, plain.Kind)
		r.Recorded++
	}
	return r
}

func v1RecordsDiff(a, b []byte) int {
	i := 0
	for i < min(len(a), len(b)) && a[i] == b[i] {
		i++
	}
	return i
}

type v1RecordsModel struct {
	mu      sync.Mutex
	blocked chan struct{}
	graph   json.RawMessage
}

var v1RecordsChildID = regexp.MustCompile(`"id":"([^"]+)","session_id"`)

func (m *v1RecordsModel) Complete(ctx context.Context, in provider.Input, stream func(string) error) (provider.Turn, error) {
	first, last := in.Messages[0].Content, in.Messages[len(in.Messages)-1]
	m.mu.Lock()
	defer m.mu.Unlock()
	call := func(id, name, args string) (provider.Turn, error) {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: json.RawMessage(args)}}}, nil
	}
	switch {
	case first == "v1 blocked":
		close(m.blocked)
		m.mu.Unlock()
		<-ctx.Done()
		m.mu.Lock()
		return provider.Turn{}, ctx.Err()
	case last.Role == provider.ToolRole && last.ToolCallID == "spawn":
		id := v1RecordsChildID.FindStringSubmatch(last.Content)
		if id == nil {
			return provider.Turn{}, fmt.Errorf("spawn result has no run ID")
		}
		return call("wait", "task_wait", `{"id":"`+id[1]+`"}`)
	case first == "lead-hold" && len(in.Messages) == 1:
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "graph", Name: "task_graph", Arguments: m.graph}}}, nil
	case last.Role != provider.User || len(in.Messages) != 1:
	case first == "v1 plain":
		return call("edit", "write_file", `{"path":"notes.txt","content":"kept\n"}`)
	case first == "v1 parent":
		return call("spawn", "task_spawn", `{"request_id":"v1-child","prompt":"v1 child","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":2,"max_tokens":64,"timeout_seconds":30}`)
	}
	if stream != nil {
		for _, part := range []string{"do", "ne"} {
			if err := stream(part); err != nil {
				return provider.Turn{}, err
			}
		}
	}
	return provider.Turn{Text: "done", Usage: provider.Usage{InputTokens: 12, OutputTokens: 2}}, nil
}

func (*v1RecordsModel) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrInvalidInput
}
func (*v1RecordsModel) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
func (*v1RecordsModel) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
