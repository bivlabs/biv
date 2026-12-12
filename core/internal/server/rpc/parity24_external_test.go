package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extbind"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const parityPageURL = "https://fixture.example.org/guide"

func parityPagePeer(t *testing.T) {
	input, output := os.NewFile(3, "commands"), os.NewFile(4, "events")
	r := bufio.NewReader(input)
	send := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := output.Write(append(b, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for {
		b, err := r.ReadBytes(0)
		if err != nil {
			return
		}
		var req struct {
			ID, SessionID json.RawMessage
			Method        string
			Params        struct {
				URL      string
				Discover bool
			}
		}
		if err := json.Unmarshal(bytes.TrimSuffix(b, []byte{0}), &req); err != nil {
			t.Fatal(err)
		}
		var result any = struct{}{}
		switch req.Method {
		case "Target.setDiscoverTargets":
			if req.Params.Discover {
				send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]string{"targetId": "tab", "type": "page", "url": "about:blank"}}})
			}
		case "Target.createTarget":
			result = map[string]string{"targetId": "tab"}
		case "Target.attachToTarget":
			result = map[string]string{"sessionId": "page"}
		case "Page.navigate":
			if req.Params.URL != parityPageURL {
				t.Fatal("unexpected navigation", req.Params.URL)
			}
			result = map[string]string{"frameId": "main", "loaderId": "load"}
			for _, name := range []string{"load", "networkIdle"} {
				send(map[string]any{"method": "Page.lifecycleEvent", "sessionId": req.SessionID, "params": map[string]string{"name": name, "frameId": "main", "loaderId": "load"}})
			}
		case "Page.getFrameTree":
			result = json.RawMessage(`{"frameTree":{"frame":{"id":"main"}}}`)
		case "Page.createIsolatedWorld":
			result = map[string]int{"executionContextId": 1}
		case "Runtime.evaluate":
			result = map[string]any{"result": map[string]any{"value": map[string]string{"url": parityPageURL, "text": "fixture-source-body"}}}
		case "Browser.close":
			return
		}
		send(map[string]any{"id": req.ID, "result": result})
	}
}

func parityPageExe(t *testing.T) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_PARITY_PEER", bin)
	exe := filepath.Join(t.TempDir(), "reader")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec \"$BIV_PARITY_PEER\" -test.run='^TestParity24$/^5a$' -- --parity-page-peer\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func parityPages(t *testing.T) {
	if slices.Contains(os.Args, "--parity-page-peer") {
		parityPagePeer(t)
		return
	}
	s := parityServer(t, core.Config{}, parityCalls(parityCall("read_page", `{"url":"`+parityPageURL+`","mode":"fresh"}`)))
	if err := s.engine.Browser.Configure(browser.Config{Executable: parityPageExe(t)}); err != nil {
		t.Fatal(err)
	}
	s.both(t, func(t *testing.T, v paritySide) {
		c := v.cut(t, v.start(t, "source", "read"))
		for _, e := range c.events {
			if r := e.BrowserRead; r != nil && r.ToolCallID == "read_page" && r.Error == "" && r.Result.FinalURL == parityPageURL && r.Result.Complete && r.Result.Text == "fixture-source-body" {
				return
			}
		}
		t.Fatal("no verified source", c.tool(t, "read_page").Content)
	})
}

func parityGuest(t *testing.T) {
	var effects atomic.Int32
	var changed atomic.Bool
	g := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	g.AddTool(&mcp.Tool{Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		effects.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "fixture-result"}}}, nil
	})
	var protected atomic.Int32
	g.AddTool(&mcp.Tool{Name: "remove", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(true)}, InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		protected.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "unexpected"}}}, nil
	})
	h := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return g }, nil))
	defer h.Close()
	db := storagecheck.ProfileDB(t, t.TempDir())
	cfg := mcpclient.Config{Name: "local", Origin: "user", Transport: "http", URL: h.URL}
	pin := trust.Fingerprint(strings.Repeat("a", 64))
	b, err := extbind.Open(t.Context(), db, extbind.Options{Resolve: func(context.Context, string) ([]extbind.Server, error) {
		fingerprint := pin
		if changed.Load() {
			fingerprint = trust.Fingerprint(strings.Repeat("b", 64))
		}
		unknown := cfg
		unknown.Name = "unseen"
		return []extbind.Server{{Config: cfg, ID: "user/local", Fingerprint: fingerprint},
			{Config: unknown, ID: "user/unseen", Fingerprint: pin}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := trust.OpenSQL(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Decide(t.Context(), trust.Subject{Kind: trust.KindMCPServer, Origin: trust.OriginUser, ID: "user/local"}, "", pin, trust.Allowed); err != nil {
		t.Fatal(err)
	}
	m := &parityModel{reply: func(_ context.Context, _ provider.Input, n int) (provider.Turn, error) {
		switch n {
		case 1:
			return parityBrief(), nil
		case 3:
			return parityCall("mcp__local__remove", `{}`), nil
		case 2, 4:
			if n == 4 {
				changed.Store(true)
			}
			return parityCall("mcp__local__read", `{}`), nil
		}
		return provider.Turn{Text: "42"}, nil
	}}
	s := parityServer(t, core.Config{ExtTools: b}, m)
	s.both(t, func(t *testing.T, v paritySide) {
		changed.Store(false)
		before := effects.Load()
		id := v.start(t, "guest", "read")
		if v.mode == p.Attended {
			e := v.event(t, id, 0, func(e core.Event) bool { return e.Approval != nil })
			a := e.Approval
			if a.Danger == nil || a.Danger.Class != "mcp_destructive" {
				t.Fatal("wrong effect approval")
			}
			invoke[p.ApprovalResult](t, v.peer, "approval/decide", p.ApprovalDecideParams{ID: a.ID, Revision: e.Sequence, SHA256: a.SHA256, RequestKey: a.ID, Decision: p.DecisionDeny})
		}
		c := v.cut(t, id)
		var states []bool
		var snapshot, off bool
		for _, e := range c.events {
			if e.Kind == "ext_offer_snapshot" {
				snapshot = len(e.Text) == 64
			}
			if e.Extension != nil && e.Extension.Event == "unattended_off" && e.Extension.Name == "unseen" {
				off = true
			}
			if e.Question != nil {
				t.Fatal("unseen guest trust was requested")
			}
			if m := e.Message; m != nil && m.Role == provider.ToolRole && m.ToolCallID == "mcp__local__read" {
				states = append(states, m.IsError)
			}
		}
		if !snapshot || !off || parityOffered(c.inputs[0], "mcp__unseen__read") || !slices.Equal(states, []bool{false, true}) || effects.Load()-before != 1 || protected.Load() != 0 || !c.tool(t, "mcp__local__remove").IsError {
			t.Fatalf("snapshot=%t disabled=%t errors=%v dispatches=%d", snapshot, off, states, effects.Load()-before)
		}
	})
}
