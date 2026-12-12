package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

type recordingBackend struct {
	approvalBackend
	mu     sync.Mutex
	inputs [][]provider.Message
}

func (b *recordingBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inputs = append(b.inputs, input.Messages)
	return provider.Turn{Text: "continued"}, nil
}

func (b *recordingBackend) last() []provider.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inputs[len(b.inputs)-1]
}

func (f *capabilityFixture) importFile(t *testing.T, token, workspace, requestID string, body []byte, want int) []byte {
	t.Helper()
	query := url.Values{"workspace": {workspace}, "request_id": {requestID}, "file": {"session.jsonl"}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.host.URL+"/v1/sessions/import?"+query.Encode(), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := f.host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	result, readErr := io.ReadAll(response.Body)
	if err := response.Body.Close(); err != nil || readErr != nil || response.StatusCode != want {
		t.Fatalf("import %s: status=%d expected=%d body=%s read=%v close=%v", requestID, response.StatusCode, want, result, readErr, err)
	}
	return result
}

func decodeRun(t *testing.T, data []byte) core.Run {
	t.Helper()
	var run core.Run
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestSessionImportRoundTripCarriesTheConversationIntoTheNextRun(t *testing.T) {
	source := newExportFixture(t)
	workspace := canonicalTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("hello ``` notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	var ref images.Ref
	upload := map[string]any{"name": "sample.png", "data": picture.Bytes()}
	if err := json.Unmarshal(source.call(t, source.operator, "POST", "/v1/images?workspace="+url.QueryEscape(workspace),
		upload, 201), &ref); err != nil {
		t.Fatal(err)
	}
	request := scopedRequest(workspace, "carry-one")
	request.Prompt, request.Images, request.MaxTurns = "read the notes", []images.Ref{ref}, 4
	first := source.completed(t, request)
	continued := scopedRequest(workspace, "carry-two")
	continued.SessionID, continued.Prompt = first.SessionID, "second question"
	source.completed(t, continued)
	exported := source.call(t, source.operator, "GET", "/v1/sessions/"+string(first.SessionID)+"/export?format=jsonl", nil, 200)

	recorder := &recordingBackend{}
	target := newBackendFixture(t, recorder)
	place := canonicalTestWorkspace(t)
	client := target.register(t, place, "read", "submit")
	root := decodeRun(t, target.importFile(t, client.Token, place, "carry-import", exported, http.StatusCreated))
	sum := sha256.Sum256(exported)
	note := root.Request.Import
	if note == nil || note.File != "session.jsonl" || note.SHA256 != hex.EncodeToString(sum[:]) ||
		note.SourceSessionID != first.SessionID || note.OmittedImages != 1 || note.Messages < 6 ||
		root.SessionID != core.SessionID(root.ID) || root.SessionIndex != 1 || root.State != core.Completed ||
		root.Request.Workspace != place || root.Request.Provider != "" || root.Request.ClientID == "" {
		t.Fatalf("import root = %+v", root)
	}
	if again := decodeRun(t, target.importFile(t, client.Token, place, "carry-import", exported, http.StatusCreated)); again.ID != root.ID {
		t.Fatalf("a repeated import made session %s, want %s", again.SessionID, root.SessionID)
	}
	other := importState + "\n" + importLine(2, `{"role":"user","content":"another file"}`) + "\n"
	target.importFile(t, client.Token, place, "carry-import", []byte(other), http.StatusConflict)

	next := scopedRequest(place, "after-import")
	next.SessionID, next.Prompt = root.SessionID, "what did we read?"
	run := waitCapabilityRun(t, target.engine, target.submit(t, client.Token, next).ID)
	if run.State != core.Completed || run.SessionIndex != 2 || run.Request.Provider != provider.OpenAI {
		t.Fatalf("continuation = %+v", run)
	}
	_, events, _, err := target.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "context_route_changed" {
			t.Fatal("the first run after an import recorded a route change from the routeless root")
		}
	}
	messages := recorder.last()
	steps := []func(provider.Message) bool{
		func(m provider.Message) bool {
			return m.Role == provider.User && strings.HasPrefix(m.Content, "read the notes\n[image "+ref.ID) &&
				strings.HasSuffix(m.Content, "was not imported]")
		},
		func(m provider.Message) bool {
			return m.Role == provider.Assistant && len(m.ToolCalls) == 1 && m.ToolCalls[0].ID == "call-notes" &&
				m.ToolCalls[0].Name == "read_file"
		},
		func(m provider.Message) bool {
			return m.Role == provider.ToolRole && m.ToolCallID == "call-notes" && strings.Contains(m.Content, "hello ``` notes")
		},
		func(m provider.Message) bool { return m.Role == provider.User && m.Content == "second question" },
		func(m provider.Message) bool {
			return m.Role == provider.Assistant && m.Content == "answer to: second question"
		},
		func(m provider.Message) bool { return m.Role == provider.User && m.Content == "what did we read?" },
	}
	step := 0
	for _, message := range messages {
		if message.Native != nil || len(message.Images) != 0 || len(message.ResultImages) != 0 {
			t.Fatalf("imported history kept provider state or image references: %+v", message)
		}
		if step < len(steps) && steps[step](message) {
			step++
		}
	}
	if step != len(steps) {
		t.Fatalf("next run's request lacks imported step %d:\n%+v", step, messages)
	}

	markdown := string(target.call(t, client.Token, "GET", "/v1/sessions/"+string(root.SessionID)+"/export?format=markdown", nil, 200))
	want := fmt.Sprintf("- Imported from: `session.jsonl` (sha256 `%s`, session `%s`)", note.SHA256, first.SessionID)
	if !strings.Contains(markdown, want) || !strings.Contains(markdown, "### User\n\nwhat did we read?") {
		t.Fatalf("export of the imported session lacks its source:\n%s", markdown)
	}
}

const importState = `{"sequence":1,"run_id":"SRC","kind":"state","time":"2026-11-20T00:00:00Z","run":{"id":"SRC","session_id":"SRC","request":{"auth_binding_id":"acct-secret-binding","allow_write":true,"allow_exec":true,"provider":"anthropic","auth":"oauth","model":"elsewhere"}}}`

func importLine(sequence int, message string) string {
	return fmt.Sprintf(`{"sequence":%d,"run_id":"SRC","kind":"message","time":"2026-11-20T00:00:01Z","message":%s}`, sequence, message)
}

func TestSessionImportDropsProviderStateAndRefusesWhatItCannotRead(t *testing.T) {
	f := newExportFixture(t)
	place, other, readOnly := canonicalTestWorkspace(t), canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	client := f.register(t, place, "read", "submit")
	reader := f.register(t, readOnly, "read")
	valid := strings.Join([]string{importState,
		importLine(2, `{"role":"user","content":"hello"}`),
		importLine(3, `{"role":"assistant","content":"hi","native":{"provider":"anthropic","blocks":[{"type":"thinking","signature":"sig-secret-block"}]}}`),
		importLine(4, `{"role":"assistant","native":{"provider":"openai","blocks":[{"type":"reasoning","encrypted_content":"enc-secret-block"}]}}`),
		`{"sequence":5,"run_id":"SRC","kind":"approval_decided","time":"2026-11-20T00:00:02Z","approval_decision":{}}`,
	}, "\n") + "\n"
	root := decodeRun(t, f.importFile(t, client.Token, place, "state-drop", []byte(valid), http.StatusCreated))
	if note := root.Request.Import; note == nil || note.Messages != 2 || note.DroppedProviderState != 2 ||
		root.Request.AuthBindingID != "" || root.Request.AllowWrite || root.Request.AllowExec || root.Request.Provider != "" {
		t.Fatalf("import root kept more than the conversation: %+v", root)
	}
	_, events, _, err := f.engine.Snapshot(root.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sig-secret-block", "enc-secret-block", "acct-secret-binding", "approval_decided"} {
		if bytes.Contains(journal, []byte(secret)) {
			t.Fatalf("the import root's journal holds %q", secret)
		}
	}

	refused := map[string]struct {
		body string
		line string
	}{
		"malformed":         {importState + "\n{not json\n", "line 2"},
		"unknown field":     {importState + "\n" + strings.Replace(importLine(2, `{"role":"user","content":"x"}`), `"kind"`, `"run_command":"rm -rf /","kind"`, 1), "line 2"},
		"unknown message":   {importState + "\n" + importLine(2, `{"role":"user","content":"x","exec":"rm -rf /"}`), "line 2"},
		"unknown role":      {importState + "\n" + importLine(2, `{"role":"system","content":"x"}`), "line 2"},
		"sequence gap":      {importState + "\n" + importLine(3, `{"role":"user","content":"x"}`), "line 2"},
		"unanswered result": {importState + "\n" + importLine(2, `{"role":"tool","content":"x"}`), "line 2"},
		"bad kind":          {strings.Replace(importState, `"kind":"state"`, `"kind":"State!"`, 1), "line 1"},
	}
	for name, test := range refused {
		body := f.importFile(t, client.Token, place, "refused-"+strings.ReplaceAll(name, " ", "-"), []byte(test.body), http.StatusBadRequest)
		if !strings.Contains(string(body), test.line) {
			t.Fatalf("%s: refusal does not name %s: %s", name, test.line, body)
		}
	}
	padded := importState + "\n" + importLine(2, `{"role":"user","content":"`+strings.Repeat("x", core.SessionImportMaxBytes)+`"}`) + "\n"
	if body := f.importFile(t, client.Token, place, "oversize", []byte(padded), http.StatusBadRequest); !strings.Contains(string(body), "exceeds") {
		t.Fatalf("size cap refusal: %s", body)
	}
	var many strings.Builder
	many.WriteString(importState + "\n")
	for i := range core.SessionImportMaxMessages + 1 {
		many.WriteString(importLine(i+2, `{"role":"user","content":"m"}`) + "\n")
	}
	if body := f.importFile(t, client.Token, place, "too-many", []byte(many.String()), http.StatusBadRequest); !strings.Contains(string(body), "more than") {
		t.Fatalf("message cap refusal: %s", body)
	}
	f.importFile(t, f.operator, place+"/.", "unclean", []byte(valid), http.StatusBadRequest)
	f.importFile(t, f.operator, filepath.Join(place, "missing"), "missing", []byte(valid), http.StatusBadRequest)
	f.importFile(t, client.Token, other, "foreign", []byte(valid), http.StatusForbidden)
	f.importFile(t, reader.Token, readOnly, "read-only", []byte(valid), http.StatusForbidden)

	sneaky := scopedRequest(place, "sneaky-import")
	sneaky.Import = &core.SessionImport{File: "forged.jsonl"}
	f.call(t, client.Token, "POST", "/v1/runs", sneaky, http.StatusBadRequest)

	sessions := 0
	for _, run := range f.engine.List() {
		if run.Request.Import != nil {
			sessions++
		}
	}
	if sessions != 1 {
		t.Fatalf("refused imports left %d import sessions, want 1", sessions)
	}
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &info); err != nil ||
		!slices.Contains(info.Features, server.SessionImportFeature) {
		t.Fatalf("capabilities do not advertise session import: %+v %v", info.Features, err)
	}
}
