package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/bivlabs/biv/core/protocol"
)

func TestOrdinaryTurnCodeToolsUnusedOnDirectAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	const source = "package example\nconst Value = 42\n"
	path := filepath.Join(ws, "example.go")
	storagecheck.OK(t, os.WriteFile(path, []byte(source), 0600))

	bin := t.TempDir()
	for _, name := range []string{"gopls", "go"} {
		storagecheck.OK(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n: > \"$0.called\"\nexit 1\n"), 0700))
	}
	t.Setenv("PATH", bin)
	b := &codeOfferBackend{offer: make(chan []string, 1)}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, e.Close()) }()
	e.CodeMap = lsp.NewCodeMap(e.LSP, lsp.CodeMapConfig{Languages: lsp.DefaultLanguages, Find: exec.LookPath, Now: time.Now})

	events := admitOfferTurn(t, ctx, NewThreads(e, present.English), ws, "write")
	root := events[0].Run
	req := root.Request
	if names := b.firstOffer(t); req.Loop.Version != 1 || !req.CodeMap || len(req.LSPServers) != 0 ||
		strings.Contains(req.Instructions, string(loopCodeNotInstalled)) || !slices.Contains(names, "lsp_query") {
		t.Fatalf("code offer: loop=%d map=%t servers=%v instructions=%q tools=%v", req.Loop.Version, req.CodeMap, req.LSPServers, req.Instructions, names)
	}
	for _, ev := range events {
		if ev.Kind == "tool_started" || ev.Message != nil && (ev.Message.Role == provider.ToolRole || len(ev.Message.ToolCalls) != 0) {
			t.Errorf("unexpected tool activity at event %d: %+v %+v", ev.Sequence, ev.ToolCall, ev.Message)
		}
	}
	if servers := e.LSP.List(); len(servers) != 0 {
		t.Errorf("unexpected language servers: %+v", servers)
	}
	for _, name := range []string{"gopls", "go"} {
		if _, err := os.Stat(filepath.Join(bin, name+".called")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s invocation marker: %v", name, err)
		}
	}
	settled, err := FinalReceipt(ctx, e, root.ID)
	storagecheck.OK(t, err)
	if settled == nil {
		t.Fatal("missing final settlement")
	}
	r := settled.Receipt
	if r.Outcome != protocol.RunDone || r.Report != "done" || r.Reason != "report_only" ||
		len(r.Checks) != 0 || len(r.Changes) != 0 || len(r.OpenQuestions) != 0 || len(settled.Children) != 0 {
		t.Errorf("direct settlement: %+v", settled)
	}
	entries, err := os.ReadDir(ws)
	storagecheck.OK(t, err)
	if len(entries) != 1 || entries[0].Name() != "example.go" || !entries[0].Type().IsRegular() {
		t.Fatalf("workspace entries after direct answer: %v", entries)
	}
	after, err := os.ReadFile(path)
	storagecheck.OK(t, err)
	if string(after) != source {
		t.Errorf("workspace file changed: %q", after)
	}
}
