package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type codeOfferBackend struct {
	provider.Backend
	calls []provider.ToolCall
	offer chan []string
}

func (b *codeOfferBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func (b *codeOfferBackend) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if in.Messages[len(in.Messages)-1].Role == provider.User {
		var names []string
		for _, tool := range in.Tools {
			names = append(names, tool.Name)
		}
		select {
		case b.offer <- names:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		if len(b.calls) > 0 {
			return provider.Turn{ToolCalls: b.calls}, nil
		}
	}
	return provider.Turn{Text: "done"}, nil
}

func (b *codeOfferBackend) firstOffer(t *testing.T) []string {
	t.Helper()
	select {
	case names := <-b.offer:
		return names
	default:
		t.Fatal("completed without a provider offer")
		return nil
	}
}

func codeReplies(events []core.Event) map[string]provider.Message {
	results := make(map[string]provider.Message)
	for _, ev := range events {
		if ev.Kind == "message" && ev.Message.Role == provider.ToolRole {
			results[ev.Message.ToolCallID] = *ev.Message
		}
	}
	return results
}

func TestOrdinaryTurnCodeMapAndScopedRename(t *testing.T) {
	if os.Args[len(os.Args)-1] == "--fixture-code-server" {
		serveCodeFixture(t)
		os.Exit(0)
	}
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	files := map[string]string{
		"pkg/decl.go":    "package pkg\nvar Old = 1\n",
		"pkg/use.go":     "package pkg\nvar _ = Old\n",
		"other/other.go": "package other\nvar Old = 2\n",
	}
	for path, text := range files {
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(filepath.Join(ws, path)), 0700))
		storagecheck.OK(t, os.WriteFile(filepath.Join(ws, path), []byte(text), 0600))
	}
	b := &codeOfferBackend{offer: make(chan []string, 1)}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, e.Close()) }()
	installed := false
	e.CodeMap = lsp.NewCodeMap(e.LSP, lsp.CodeMapConfig{Languages: lsp.DefaultLanguages,
		Find: func(name string) (string, error) {
			if installed && name == "gopls" {
				return os.Args[0], nil
			}
			return "", os.ErrNotExist
		}, Now: time.Now})
	req := core.Request{RequestID: "code", Workspace: ws, Mode: "work", Prompt: "inspect",
		AllowExec: true, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Loop: core.LoopRequest{Version: 1}, MaxTurns: 4}
	selectCode := func() loopCodeSelection { return selectLoopCode(ctx, e, req) }
	t.Run("pinned-but-not-installed", func(t *testing.T) {
		bin := t.TempDir()
		launcher := filepath.Join(bin, "go")
		storagecheck.OK(t, os.WriteFile(launcher, []byte("#!/bin/sh\n: > \"$0.called\"\nexit 1\n"), 0700))
		t.Setenv("PATH", bin)
		got := selectCode()
		if _, err := os.Stat(launcher + ".called"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("installer invocation marker: %v", err)
		}
		if got.CodeMap || len(got.LSPServers) != 0 || !errors.Is(got.Fallback, loopCodeNotInstalled) {
			t.Fatalf("absent pinned server: %+v", got)
		}
	})
	installed = true
	start := func(id, workspace, language string) string {
		t.Helper()
		server, err := e.LSP.Start(ctx, lsp.StartRequest{RequestID: id, Workspace: workspace, LanguageID: language,
			Argv: []string{os.Args[0], "-test.run=^TestOrdinaryTurnCodeMapAndScopedRename$", "--", "--fixture-code-server"}})
		storagecheck.OK(t, err)
		return server.ID
	}
	start("other-project", t.TempDir(), "go")
	stopped := start("stopped", ws, "go")
	storagecheck.OK(t, e.LSP.Stop(ctx, stopped))
	start("wrong-language", ws, "python")
	id := start("selected", ws, "go")
	got := selectCode()
	if !got.CodeMap || !slices.Equal(got.LSPServers, []string{id}) || got.Fallback != nil {
		t.Fatalf("installed + connected: %+v", got)
	}
	s := NewThreads(e, present.English)
	for _, method := range []string{"references", "rename", "diagnostics"} {
		extra := ""
		if method == "rename" {
			extra = `,"new_name":"Next","documents":["pkg/use.go"]`
		}
		args := fmt.Sprintf(`{"server_id":%q,"method":%q,"path":"pkg/decl.go","line":2,"character":5,"include_declaration":%t%s}`, id, method, method == "references", extra)
		b.calls = append(b.calls, provider.ToolCall{ID: method, Name: "lsp_query", Arguments: json.RawMessage(args)})
	}
	events := admitOfferTurn(t, ctx, s, ws)
	admitted := events[0].Run.Request
	if !admitted.CodeMap || !slices.Equal(admitted.LSPServers, []string{id}) {
		t.Fatalf("admitted map %t, servers %v", admitted.CodeMap, admitted.LSPServers)
	}
	results := codeReplies(events)
	names := b.firstOffer(t)
	if !slices.Contains(names, "lsp_query") || !slices.Contains(names, "search") {
		t.Fatalf("first offer: %v", names)
	}
	assertCodeReplies(t, ws, id, files, results)
	installed = false
	got = selectCode()
	if got.CodeMap || !slices.Equal(got.LSPServers, []string{id}) || got.Fallback != nil {
		t.Fatalf("live server already serves project: %+v", got)
	}
	req.AllowExec = false
	got = selectCode()
	if got.CodeMap || !slices.Equal(got.LSPServers, []string{id}) || got.Fallback != nil {
		t.Fatalf("query-only selection: %+v", got)
	}
	storagecheck.OK(t, e.LSP.Stop(ctx, id))
	req.AllowExec = true
	got = selectCode()
	if got.CodeMap || len(got.LSPServers) != 0 || !errors.Is(got.Fallback, loopCodeNotInstalled) {
		t.Fatalf("missing server: %+v", got)
	}
	b.calls = []provider.ToolCall{{ID: "text", Name: "search", Arguments: json.RawMessage(`{"path":"pkg/decl.go","pattern":"Old","limit":2}`)}}
	events = admitOfferTurn(t, ctx, s, ws)
	admitted = events[0].Run.Request
	if admitted.CodeMap || len(admitted.LSPServers) != 0 || !strings.Contains(admitted.Instructions, string(loopCodeNotInstalled)) {
		t.Fatalf("fallback admission: map %t, servers %v, missing reason %s", admitted.CodeMap, admitted.LSPServers, loopCodeNotInstalled)
	}
	results = codeReplies(events)
	names = b.firstOffer(t)
	if slices.Contains(names, "lsp_query") || !slices.Contains(names, "search") ||
		len(results) != 1 || results["text"].ToolCallID != "text" || results["text"].IsError {
		t.Fatalf("fallback offer %v, results %+v", names, results)
	}
	installed, req.AllowExec = true, false
	got = selectCode()
	if got.CodeMap || len(got.LSPServers) != 0 || !errors.Is(got.Fallback, lsp.ErrUnavailable) || errors.Is(got.Fallback, loopCodeNotInstalled) {
		t.Fatalf("installed without startup authority: %+v", got)
	}
	req.Workspace = t.TempDir()
	storagecheck.OK(t, os.Mkdir(filepath.Join(req.Workspace, "node_modules"), 0700))
	storagecheck.OK(t, os.WriteFile(filepath.Join(req.Workspace, "node_modules", "lib.js"), nil, 0600))
	storagecheck.OK(t, os.Symlink(filepath.Join(ws, "pkg"), filepath.Join(req.Workspace, "linked")))
	got = selectCode()
	if got.CodeMap || len(got.LSPServers) != 0 || !errors.Is(got.Fallback, lsp.ErrUnsupported) {
		t.Fatalf("non-project sources: %+v", got)
	}
}

type codePoint struct{ Line, Character int }
type codeRange struct{ Start, End codePoint }

func assertCodeReplies(t *testing.T, ws, id string, files map[string]string, results map[string]provider.Message) {
	t.Helper()
	uri := func(path string) string { return (&url.URL{Scheme: "file", Path: filepath.Join(ws, path)}).String() }
	wanted := map[string]codeRange{
		uri("pkg/decl.go"): {codePoint{1, 4}, codePoint{1, 7}},
		uri("pkg/use.go"):  {codePoint{1, 8}, codePoint{1, 11}},
	}
	for _, method := range []string{"references", "rename", "diagnostics"} {
		var reply core.LSPQueryReply
		msg := results[method]
		storagecheck.OK(t, json.Unmarshal([]byte(msg.Content), &reply))
		res := reply.Result
		if msg.IsError || reply.Error != "" || res.ServerID != id || res.Method != method ||
			res.URI != uri("pkg/decl.go") || !res.Current || res.VersionStatus != "matched" {
			t.Fatalf("%s: %+v", method, reply)
		}
		switch method {
		case "references":
			var refs []struct {
				URI   string
				Range codeRange
			}
			storagecheck.OK(t, json.Unmarshal(res.Payload, &refs))
			if len(refs) != 2 || refs[0].URI == refs[1].URI {
				t.Fatalf("references: %+v", refs)
			}
			for _, ref := range refs {
				if want, ok := wanted[ref.URI]; !ok || ref.Range != want {
					t.Fatalf("unexpected reference: %+v", ref)
				}
			}
		case "rename":
			var proposal struct {
				Changes map[string][]struct {
					Range   codeRange
					NewText string
				}
			}
			storagecheck.OK(t, json.Unmarshal(res.Payload, &proposal))
			if len(proposal.Changes) != 2 || len(res.Candidates) != 1 || !res.Candidates[0].Available || len(res.Candidates[0].Files) != 2 {
				t.Fatalf("rename: %+v", res)
			}
			for target, want := range wanted {
				edits := proposal.Changes[target]
				if len(edits) != 1 || edits[0].Range != want || edits[0].NewText != "Next" {
					t.Fatalf("edits to %s: %+v", target, edits)
				}
			}
			for _, f := range res.Candidates[0].Files {
				if _, ok := wanted[f.URI]; !ok || f.URI != uri(f.Path) || f.Text != strings.ReplaceAll(files[f.Path], "Old", "Next") {
					t.Fatalf("unexpected candidate file: %+v", f)
				}
			}
		case "diagnostics":
			var diag struct {
				Kind  string
				Items []json.RawMessage
			}
			storagecheck.OK(t, json.Unmarshal(res.Payload, &diag))
			if res.Source != "pull" || res.DocumentVersion != 1 || diag.Kind != "full" || diag.Items == nil || len(diag.Items) != 0 {
				t.Fatalf("diagnostics: %+v", res)
			}
		}
	}
	for path, before := range files {
		got, err := os.ReadFile(filepath.Join(ws, path))
		storagecheck.OK(t, err)
		if string(got) != before {
			t.Fatalf("proposal changed %s", path)
		}
	}
}

func serveCodeFixture(t *testing.T) {
	reader := bufio.NewReader(os.Stdin)
	for {
		header, err := textproto.NewReader(reader).ReadMIMEHeader()
		storagecheck.OK(t, err)
		n, err := strconv.Atoi(header.Get("Content-Length"))
		storagecheck.OK(t, err)
		body := make([]byte, n)
		_, err = io.ReadFull(reader, body)
		storagecheck.OK(t, err)
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct {
				TextDocument struct{ URI string }
				Position     codePoint
				NewName      string
			}
		}
		storagecheck.OK(t, json.Unmarshal(body, &msg))
		var result string
		switch msg.Method {
		case "initialize":
			result = `{"capabilities":{"textDocumentSync":1,"referencesProvider":true,"renameProvider":true,"diagnosticProvider":{}}}`
		case "textDocument/references", "textDocument/rename":
			decl := msg.Params.TextDocument.URI
			if !strings.HasSuffix(decl, "/pkg/decl.go") || msg.Params.Position != (codePoint{1, 4}) {
				t.Fatalf("wrong symbol: %+v", msg.Params)
			}
			use := strings.TrimSuffix(decl, "decl.go") + "use.go"
			const def = `{"start":{"line":1,"character":4},"end":{"line":1,"character":7}}`
			const ref = `{"start":{"line":1,"character":8},"end":{"line":1,"character":11}}`
			if msg.Method == "textDocument/references" {
				result = fmt.Sprintf(`[{"uri":%q,"range":%s},{"uri":%q,"range":%s}]`, decl, def, use, ref)
			} else {
				result = fmt.Sprintf(`{"changes":{%q:[{"range":%s,"newText":%q}],%q:[{"range":%s,"newText":%q}]}}`,
					decl, def, msg.Params.NewName, use, ref, msg.Params.NewName)
			}
		case "textDocument/diagnostic":
			result = `{"kind":"full","items":[]}`
		case "shutdown":
			result = "null"
		case "exit":
			return
		default:
			if len(msg.ID) != 0 {
				t.Fatalf("unexpected method %q", msg.Method)
			}
			continue
		}
		reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, msg.ID, result)
		_, err = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(reply), reply)
		storagecheck.OK(t, err)
	}
}
