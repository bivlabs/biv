package core_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

var eraseReadersPrompt = memory.MaskRange(saidfixture.Erased+" the "+saidfixture.Word+" for March", 0, len(saidfixture.Erased))

func eraseReadersStart(t *testing.T, calls map[string]string) *saidEngine {
	t.Helper()
	in := request(t)
	dir := saidfixture.Write(t, in.Workspace)
	eraseReadersEdit(t, dir, `"The `+saidfixture.Word+` draft`, `"`+saidfixture.Erased+` done. The `+saidfixture.Word+` draft`)
	return eraseReadersOpen(t, dir, in, calls)
}

func eraseReadersEdit(t *testing.T, dir, from, to string) {
	t.Helper()
	path := filepath.Join(dir, "runs", saidfixture.Said+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := bytes.Replace(data, []byte(from), []byte(to), 1)
	if bytes.Equal(edited, data) {
		t.Fatalf("%s not found in the said journal", from)
	}
	if err := os.WriteFile(path, edited, 0600); err != nil {
		t.Fatal(err)
	}
}

func eraseReadersConfig(dir string, script *saidScript) core.Config {
	return core.Config{Directory: dir, Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: script.backend()}}
}

func eraseReadersOpen(t *testing.T, dir string, in core.Request, calls map[string]string) *saidEngine {
	t.Helper()
	script := &saidScript{calls: calls, results: map[string]provider.Message{}}
	e, err := newTestEngine(t, t.Context(), eraseReadersConfig(dir, script))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return &saidEngine{Engine: e, script: script, in: in}
}

func eraseReadersClean(t *testing.T, reader string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(saidfixture.Erased)) {
		t.Fatalf("%s still holds the erased word: %s", reader, data)
	}
}

func eraseReadersHeader(t *testing.T, reader string, run core.Run, err error) {
	t.Helper()
	if err != nil || run.ID != saidfixture.Said || run.Request.Prompt != eraseReadersPrompt {
		t.Fatalf("%s header %q, want %q: %v", reader, run.Request.Prompt, eraseReadersPrompt, err)
	}
	eraseReadersClean(t, reader, run)
}

func eraseReadersHeaderIn(t *testing.T, reader string, run core.Run, err error, workspace string) {
	t.Helper()
	if err != nil || run.ID != saidfixture.Said || run.Request.Prompt != eraseReadersPrompt || run.Request.Workspace != workspace {
		t.Fatalf("%s header %q in %q, want %q in %q: %v", reader, run.Request.Prompt, run.Request.Workspace, eraseReadersPrompt, workspace, err)
	}
	run.Request.Workspace = ""
	eraseReadersClean(t, reader, run)
}

func TestEraseMasksRunHeadersWithoutRestart(t *testing.T) {
	s := eraseReadersStart(t, nil)
	saidfixture.Erase(t, s.Engine, s.in.Workspace)
	status, _, err := s.Status(saidfixture.Said)
	eraseReadersHeader(t, "status", status, err)
	listed := 0
	for _, run := range s.List() {
		eraseReadersClean(t, "list", run)
		if run.ID == saidfixture.Said && run.Request.Prompt == eraseReadersPrompt {
			listed++
		}
	}
	if listed != 1 {
		t.Fatalf("list shows the masked request %d times", listed)
	}
	header, _, err := s.Event(saidfixture.Said, 1)
	eraseReadersHeader(t, "event", header, err)
	header, events, _, err := s.EventBatch(saidfixture.Said, 0)
	eraseReadersHeader(t, "event batch", header, err)
	header, _, _, err = s.Snapshot(saidfixture.Said, 0)
	eraseReadersHeader(t, "snapshot", header, err)
	eraseReadersClean(t, "events", events)
	reply := events[saidfixture.PrefixSequence+1].Message
	if reply == nil || !strings.HasPrefix(reply.Content, memory.Mask(saidfixture.Erased)+" done.") {
		t.Fatalf("later reply was not masked: %+v", reply)
	}
}

func TestEraseLeavesConversationToolsAtOnce(t *testing.T) {
	read := `conversation_read {"run_id":"` + saidfixture.Said + `","sequence":4,"before":2,"after":0}`
	s := eraseReadersStart(t, map[string]string{
		"search erased": `conversation_search {"query":"` + saidfixture.Erased + ` invoice March"}`,
		"read erased":   read,
	})
	saidfixture.Erase(t, s.Engine, s.in.Workspace)
	for _, loop := range []bool{false, true} {
		var found core.ConversationSearch
		content := s.turn(t, "search erased", loop)
		if err := json.Unmarshal([]byte(content), &found); err != nil || len(found.Matches) == 0 {
			t.Fatalf("search after erasure: %s %v", content, err)
		}
		eraseReadersClean(t, "conversation_search", content)
	}
	var result core.ConversationRead
	content := s.turn(t, "read erased", false)
	if err := json.Unmarshal([]byte(content), &result); err != nil || result.Through != saidfixture.PrefixSequence+2 {
		t.Fatalf("read after erasure: %s %v", content, err)
	}
	eraseReadersClean(t, "conversation_read", content)
}

func TestEraseAcceptsAHeldRunWithoutItsWorker(t *testing.T) {
	in := request(t)
	dir := saidfixture.Write(t, in.Workspace)
	eraseReadersEdit(t, dir, `"state":"completed"`, `"state":"needs_answer"`)
	s := eraseReadersOpen(t, dir, in, nil)
	if run, _, err := s.Status(saidfixture.Said); err != nil || run.State != core.NeedsAnswer {
		t.Fatalf("recovered held run: %s %v", run.State, err)
	}
	saidfixture.Erase(t, s.Engine, in.Workspace)
	run, _, err := s.Status(saidfixture.Said)
	eraseReadersHeader(t, "held run", run, err)
	if run.State != core.NeedsAnswer {
		t.Fatalf("erasure moved the held run to %s", run.State)
	}
}

func TestEraseKeepsAWorkspaceThatHoldsTheErasedWord(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := request(t)
	in.Workspace = filepath.Join(root, saidfixture.Erased+" desk")
	if err := os.Mkdir(in.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	config := eraseReadersConfig(saidfixture.Write(t, in.Workspace), &saidScript{results: map[string]provider.Message{}})
	e, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	saidfixture.Erase(t, e, in.Workspace)
	eraseReadersWorkspace(t, e, in, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if e, err = newTestEngine(t, t.Context(), config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	eraseReadersWorkspace(t, e, in, 2)
}

func eraseReadersWorkspace(t *testing.T, e *core.Engine, in core.Request, turn int) {
	t.Helper()
	status, _, err := e.Status(saidfixture.Said)
	eraseReadersHeaderIn(t, fmt.Sprint("status ", turn), status, err, in.Workspace)
	if !slices.ContainsFunc(e.List(), func(r core.Run) bool { return r.ID == saidfixture.Said && r.Request.Workspace == in.Workspace }) {
		t.Fatalf("turn %d: said is not listed in its workspace", turn)
	}
	who, threads := saidfixture.Owner(t), service.NewThreads(e, present.English)
	page, err := threads.List(t.Context(), who, p.ThreadListParams{Workspace: in.Workspace, Limit: 100})
	if err != nil || !slices.ContainsFunc(page.Threads, func(th p.Thread) bool { return th.ID == saidfixture.Said }) {
		t.Fatalf("turn %d: thread list %+v %v", turn, page.Threads, err)
	}
	cut, err := threads.Cut(t.Context(), who, saidfixture.Said)
	if err != nil {
		t.Fatal(err)
	}
	if read, err := threads.Read(t.Context(), who, p.ThreadReadParams{Thread: saidfixture.Said, Limit: 10}, cut); err != nil || len(read.Turns) == 0 {
		t.Fatalf("turn %d: thread read %+v %v", turn, read, err)
	}
	r := in
	r.RequestID, r.SessionID, r.Prompt, r.AllowRouteChange = fmt.Sprint("resume-", turn), saidfixture.Said, "go on", true
	r.Loop = core.LoopRequest{Version: 1}
	if run := offerRun(t, e, r); run.State != core.Completed || run.SessionID != saidfixture.Said || run.Request.Workspace != in.Workspace {
		t.Fatalf("turn %d: resumed run %s in %q: %s", turn, run.SessionID, run.Request.Workspace, run.Error)
	}
}
