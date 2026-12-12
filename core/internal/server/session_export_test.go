package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

const plantedAccessToken = "planted-access-token-5e1f"
const plantedRefreshToken = "planted-refresh-token-9c2d"

type plantedCredentials struct{}

func (plantedCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: plantedAccessToken, RefreshToken: plantedRefreshToken,
		AccountID: "planted-account"}, nil
}

type exportBackend struct{ approvalBackend }

func (*exportBackend) Complete(ctx context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	last := input.Messages[len(input.Messages)-1]
	if last.Role == provider.User && strings.Contains(last.Content, "read the notes") {
		if err := provider.ReportProgress(ctx, provider.Progress{Kind: provider.ProgressThinking,
			Text: "planning the read"}); err != nil {
			return provider.Turn{}, err
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call-notes", Name: "read_file",
			Arguments: json.RawMessage(`{"path":"notes.txt"}`)}}}, nil
	}
	return provider.Turn{Text: "answer to: " + last.Content}, nil
}

func newExportFixture(t *testing.T) *capabilityFixture {
	t.Helper()
	return newBackendFixture(t, &exportBackend{})
}

func newBackendFixture(t *testing.T, backend provider.Backend) *capabilityFixture {
	t.Helper()
	store, token := fixtureAuthority(t)
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Control: store,
		Credentials: plantedCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: token}
	f.host = httptest.NewServer((&server.Server{Engine: engine, Control: store}).Handler())
	t.Cleanup(f.host.Close)
	return f
}

func (f *capabilityFixture) completed(t *testing.T, request core.Request) core.Run {
	t.Helper()
	run := waitCapabilityRun(t, f.engine, f.submit(t, f.operator, request).ID)
	if run.State != core.Completed {
		t.Fatalf("fixture run %s ended %s: %s", request.RequestID, run.State, run.Error)
	}
	return run
}

type treeNode struct {
	root          core.Run
	runs          int
	label         string
	revision      uint64
	lastActivity  time.Time
	sourceRun     core.RunID
	sourceSeq     uint64
	sourceSession core.SessionID
}

func deriveTree(t *testing.T, f *capabilityFixture, token, workspace string) map[core.SessionID]*treeNode {
	t.Helper()
	var runs []core.Run
	if err := json.Unmarshal(f.call(t, token, "GET", "/v1/runs", nil, 200), &runs); err != nil {
		t.Fatal(err)
	}
	var labels []core.SessionLabel
	query := "?workspace=" + url.QueryEscape(workspace)
	if err := json.Unmarshal(f.call(t, token, "GET", "/v1/sessions/labels"+query, nil, 200), &labels); err != nil {
		t.Fatal(err)
	}
	byID := make(map[core.RunID]core.Run)
	tree := make(map[core.SessionID]*treeNode)
	for _, run := range runs {
		byID[run.ID] = run
		if run.Request.Workspace != workspace || run.ParentRunID != "" {
			continue
		}
		node := tree[run.SessionID]
		if node == nil {
			node = &treeNode{}
			tree[run.SessionID] = node
		}
		node.runs++
		if run.SessionIndex == 1 {
			node.root = run
		}
		if run.UpdatedAt.After(node.lastActivity) {
			node.lastActivity = run.UpdatedAt
		}
	}
	for _, node := range tree {
		if fork := node.root.Request.Fork; fork != nil {
			node.sourceRun, node.sourceSeq, node.sourceSession = fork.RunID, fork.Sequence, byID[fork.RunID].SessionID
		}
	}
	for _, label := range labels {
		if node := tree[label.SessionID]; node != nil && label.RootRunID == node.root.ID {
			node.label, node.revision = label.Label, label.Revision
		}
	}
	return tree
}

func TestSessionTreeDerivesFromRunListAndLabels(t *testing.T) {
	f := newExportFixture(t)
	workspace := canonicalTestWorkspace(t)
	reader := f.register(t, workspace, "read")
	first := f.completed(t, scopedRequest(workspace, "plain-one"))
	continued := scopedRequest(workspace, "plain-two")
	continued.SessionID = first.SessionID
	second := f.completed(t, continued)
	other := f.completed(t, scopedRequest(workspace, "other"))
	branch := scopedRequest(workspace, "branch")
	branch.Fork = &core.ForkReference{RunID: second.ID, Sequence: second.Sequence}
	fork := f.completed(t, branch)
	nested := scopedRequest(workspace, "nested")
	nested.Fork = &core.ForkReference{RunID: fork.ID, Sequence: fork.Sequence}
	forkOfFork := f.completed(t, nested)
	f.call(t, f.operator, "POST", "/v1/sessions/labels", core.SessionLabelChange{Workspace: workspace,
		SessionID: first.SessionID, RequestID: "label-one", Label: "Release notes"}, 201)

	tree := deriveTree(t, f, reader.Token, workspace)
	if len(tree) != 4 {
		t.Fatalf("tree sessions = %d, want 4", len(tree))
	}
	plain := tree[first.SessionID]
	if plain.root.ID != first.ID || plain.runs != 2 || plain.label != "Release notes" || plain.revision == 0 ||
		plain.sourceRun != "" || plain.root.CreatedAt.IsZero() || plain.lastActivity.Before(plain.root.CreatedAt) {
		t.Fatalf("labelled plain session: %+v", plain)
	}
	if node := tree[other.SessionID]; node.runs != 1 || node.label != "" || node.revision != 0 || node.sourceRun != "" {
		t.Fatalf("unlabelled plain session: %+v", node)
	}
	if node := tree[fork.SessionID]; node.sourceRun != second.ID || node.sourceSeq != second.Sequence ||
		node.sourceSession != first.SessionID {
		t.Fatalf("fork source: %+v", node)
	}
	if node := tree[forkOfFork.SessionID]; node.sourceRun != fork.ID || node.sourceSeq != fork.Sequence ||
		node.sourceSession != fork.SessionID {
		t.Fatalf("fork of a fork source: %+v", node)
	}
}

func TestSessionExportStreamsMarkdownAndJSONLWithoutSecretsOrImageBytes(t *testing.T) {
	f := newExportFixture(t)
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
	if err := json.Unmarshal(f.call(t, f.operator, "POST", "/v1/images?workspace="+url.QueryEscape(workspace),
		upload, 201), &ref); err != nil {
		t.Fatal(err)
	}
	request := scopedRequest(workspace, "export-one")
	request.Prompt, request.Images, request.MaxTurns = "read the notes", []images.Ref{ref}, 4
	first := f.completed(t, request)
	continued := scopedRequest(workspace, "export-two")
	continued.SessionID, continued.Prompt = first.SessionID, "second question"
	second := f.completed(t, continued)
	f.call(t, f.operator, "POST", "/v1/sessions/labels", core.SessionLabelChange{Workspace: workspace,
		SessionID: first.SessionID, RequestID: "label-export", Label: "Notes review"}, 201)
	second = waitCapabilityRun(t, f.engine, second.ID)
	first = waitCapabilityRun(t, f.engine, first.ID)
	reader := f.register(t, workspace, "read")
	path := "/v1/sessions/" + string(first.SessionID) + "/export?format="

	markdown := string(f.call(t, reader.Token, "GET", path+"markdown", nil, 200))
	for _, want := range []string{
		"# Notes review\n",
		"## Run 1 · `" + string(first.ID) + "`",
		"## Run 2 · `" + string(second.ID) + "`",
		"- Route: openai / oauth / fixture",
		"### User\n\nread the notes\n\n- Image `" + ref.ID + "` (image/png, ",
		"<details>\n<summary>Thinking</summary>\n\n```text\nplanning the read\n```\n\n</details>",
		"<details>\n<summary>Tool call: read_file</summary>\n\n```json\n{\n  \"path\": \"notes.txt\"\n}\n```\n\n</details>",
		"<details>\n<summary>Tool result: read_file</summary>\n\n````text\nhello ``` notes\n````\n\n</details>",
		"### Assistant\n\nanswer to: second question",
		"_Label set: Notes review_",
		"_Run completed_",
	} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown export lacks %q:\n%s", want, markdown)
		}
	}

	jsonl := f.call(t, reader.Token, "GET", path+"jsonl", nil, 200)
	lines := strings.Split(strings.TrimSuffix(string(jsonl), "\n"), "\n")
	if uint64(len(lines)) != first.Sequence+second.Sequence {
		t.Fatalf("jsonl lines = %d, want %d", len(lines), first.Sequence+second.Sequence)
	}
	expected := []core.RunID{first.ID, second.ID}
	run, next := 0, uint64(1)
	for _, line := range lines {
		var event core.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.RunID != expected[run] || event.Sequence != next {
			if next == 1 || event.RunID != expected[run+1] || event.Sequence != 1 {
				t.Fatalf("jsonl order broke at %s/%d: %s", event.RunID, event.Sequence, line)
			}
			run++
		}
		next = event.Sequence + 1
	}
	if run != 1 {
		t.Fatal("jsonl did not reach the second run")
	}

	pictureBase64 := base64.StdEncoding.EncodeToString(picture.Bytes())
	for name, export := range map[string]string{"markdown": markdown, "jsonl": string(jsonl)} {
		for _, secret := range []string{plantedAccessToken, plantedRefreshToken, pictureBase64, string(picture.Bytes())} {
			if strings.Contains(export, secret) {
				t.Fatalf("%s export exposed credential or image bytes", name)
			}
		}
	}
}

func TestSessionExportAuthorityFormatsAndFeature(t *testing.T) {
	f := newExportFixture(t)
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	session := f.completed(t, scopedRequest(a, "authority"))
	branch := scopedRequest(a, "authority-fork")
	branch.Fork = &core.ForkReference{RunID: session.ID, Sequence: session.Sequence}
	fork := f.completed(t, branch)
	own, foreign := f.register(t, a, "read"), f.register(t, b, "read", "submit", "control")
	path := "/v1/sessions/" + string(session.SessionID) + "/export?format=markdown"

	f.call(t, own.Token, "GET", path, nil, 200)
	f.call(t, foreign.Token, "GET", path, nil, 403)
	f.call(t, foreign.Token, "GET", "/v1/sessions/unknown-session/export?format=jsonl", nil, 403)
	f.call(t, f.operator, "GET", "/v1/sessions/unknown-session/export?format=jsonl", nil, 404)
	f.call(t, own.Token, "GET", "/v1/sessions/"+string(session.SessionID)+"/export?format=html", nil, 400)
	f.call(t, "", "GET", path, nil, 401)

	markdown := string(f.call(t, own.Token, "GET", "/v1/sessions/"+string(fork.SessionID)+"/export?format=markdown", nil, 200))
	want := "- Forked from: run `" + string(session.ID) + "` at event "
	if !strings.Contains(markdown, want) || !strings.Contains(markdown, "(session `"+string(session.SessionID)+"`)") {
		t.Fatalf("fork export lacks its source:\n%s", markdown)
	}

	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &info); err != nil ||
		!slices.Contains(info.Features, server.SessionExportFeature) {
		t.Fatalf("capabilities do not advertise session export: %+v %v", info.Features, err)
	}
}
