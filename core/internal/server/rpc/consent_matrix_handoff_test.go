package rpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

const fakePassword = "private-fixture-value-381"
const fakeQuery = "private-query-625"

func TestMatrixBrowserPeer(t *testing.T) {
	if os.Getenv("BIV_MATRIX_PEER") != "1" {
		return
	}
	if !slices.Contains(os.Args, "--remote-debugging-pipe") {
		c, err := net.DialTimeout("unix", os.Getenv("BIV_MATRIX_OWNER"), 3*time.Second)
		if err != nil {
			os.Exit(2)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		var b [1]byte
		_, err = io.ReadFull(c, b[:])
		if err != nil {
			os.Exit(3)
		}
		c.Close()
		os.Exit(0)
	}
	in := bufio.NewReader(os.NewFile(3, "input"))
	out := os.NewFile(4, "output")
	send := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			os.Exit(4)
		}
		if _, err = out.Write(append(b, 0)); err != nil {
			os.Exit(5)
		}
	}
	where := "about:blank"
	for {
		b, err := in.ReadBytes(0)
		if err != nil {
			os.Exit(0)
		}
		var m struct {
			ID     int
			Method string
			Params struct {
				URL      string
				Discover bool
			}
		}
		if json.Unmarshal(b[:len(b)-1], &m) != nil {
			os.Exit(6)
		}
		var result any = map[string]any{}
		switch m.Method {
		case "Browser.close":
			os.Exit(0)
		case "Target.setDiscoverTargets":
			if m.Params.Discover {
				send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]string{"targetId": "tab", "type": "page", "url": "about:blank"}}})
			}
		case "Target.attachToTarget":
			result = map[string]string{"sessionId": "session"}
		case "Page.getFrameTree":
			result = json.RawMessage(`{"frameTree":{"frame":{"id":"f"}}}`)
		case "Page.createIsolatedWorld":
			result = json.RawMessage(`{"executionContextId":1}`)
		case "Page.navigate":
			where = browser.MaskURL(m.Params.URL) + "?state=" + fakeQuery
			result = json.RawMessage(`{"frameId":"f"}`)
		case "Runtime.evaluate":
			result = map[string]any{"result": map[string]any{"value": map[string]string{"url": where, "title": "fixture"}}}
		case "Accessibility.getPartialAXTree", "Accessibility.getFullAXTree":
			if os.Getenv("BIV_MATRIX_PAYMENT") != "" {
				result = json.RawMessage(`{"nodes":[{"nodeId":"root","childIds":["control"]},{"nodeId":"control","parentId":"root","backendDOMNodeId":9,"role":{"value":"button"},"name":{"value":"Subscribe"}}]}`)
				break
			}
			result = json.RawMessage(`{"nodes":[{"nodeId":"root","childIds":["field"]},{"nodeId":"field","parentId":"root","backendDOMNodeId":9,"role":{"value":"textbox"},"name":{"value":"` + fakePassword + `"},"value":{"value":"` + fakePassword + `"}}]}`)
		case "DOM.describeNode":
			if os.Getenv("BIV_MATRIX_PAYMENT") != "" {
				result = json.RawMessage(`{"node":{"localName":"button"}}`)
				break
			}
			result = json.RawMessage(`{"node":{"localName":"input","attributes":["type","password"]}}`)
		case "DOM.resolveNode":
			result = json.RawMessage(`{"object":{"objectId":"button"}}`)
		case "Runtime.callFunctionOn":
			result = json.RawMessage(`{"result":{"value":""}}`)
		}
		send(map[string]any{"id": m.ID, "result": result})
	}
}

func matrixBrowserExe(t *testing.T, dir string) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_MATRIX_BINARY", bin)
	exe := filepath.Join(dir, "fixture")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexport BIV_MATRIX_PEER=1\nexec \"$BIV_MATRIX_BINARY\" -test.run='^TestMatrixBrowserPeer$' -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestConsentMatrixRow7Browser(t *testing.T) {
	ws := matrixDir(t)
	t.Setenv("HOME", ws)
	t.Setenv("BIV_MATRIX_PAYMENT", "1")
	exe := matrixBrowserExe(t, t.TempDir())
	m := matrixConfigured(t, ws, p.Attended, core.Config{}, func(e *core.Engine, s *service.Threads) {
		s.Policy = turnpolicy.Interactive
		if err := e.Browser.Configure(browser.Config{Executable: exe}); err != nil {
			t.Fatal(err)
		}
	},
		provider.ToolCall{ID: "open", Name: "browser_open", Arguments: []byte(`{"url":"` + provider.ChatAccountOrigin + `/account"}`)},
		provider.ToolCall{ID: "snapshot", Name: "browser_snapshot", Arguments: []byte(`{}`)},
		provider.ToolCall{ID: "pay", Name: "browser_act", Arguments: []byte(`{"action":"click","ref":"s1e1"}`)})
	evs := m.finish(t, func(a p.Approval) { t.Fatalf("forbidden action requested approval %s", a.ID) })
	for _, ev := range evs {
		if msg := ev.Message; msg != nil && msg.ToolCallID == "pay" {
			var r struct{ Refused, Class string }
			if !msg.IsError || json.Unmarshal([]byte(msg.Content), &r) != nil || r.Refused != "not_available" || r.Class != "subscription_purchase" {
				t.Fatal(msg.Content)
			}
			return
		}
	}
	t.Fatal("missing refusal")
}

func TestConsentMatrixRow6SignInHandoff(t *testing.T) {
	t.Setenv("TMPDIR", "/private/tmp")
	ws := matrixDir(t)
	t.Setenv("HOME", ws)
	dir := t.TempDir()
	sock := filepath.Join(dir, "owner")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(7 * time.Second)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_MATRIX_OWNER", sock)
	exe := matrixBrowserExe(t, dir)
	m := matrixConfigured(t, ws, p.Attended, core.Config{}, func(e *core.Engine, s *service.Threads) {
		s.Policy = turnpolicy.Interactive
		if err := e.Browser.Configure(browser.Config{Executable: exe}); err != nil {
			t.Fatal(err)
		}
	},
		provider.ToolCall{ID: "open", Name: "browser_open", Arguments: []byte(`{"url":"https://fixture.example.org/login"}`)},
		provider.ToolCall{ID: "handoff", Name: "browser_handoff", Arguments: []byte(`{"reason":"sign in"}`)})
	asked := 0
	m.onQuestion = func(q p.Question) {
		asked++
		if _, err := m.engine.Browser.Snapshot(t.Context(), ws, string(m.id), browser.SnapshotRequest{}); !errors.Is(err, browser.ErrNoPage) {
			t.Fatalf("automated page during handoff: %v", err)
		}
		c, err := l.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err = c.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		if _, err = c.Read(b[:]); err != io.EOF {
			t.Fatalf("standalone peer: %v", err)
		}
		c.Close()
		invoke[p.QuestionResult](t, m.task, "question/answer", p.QuestionAnswerParams{RequestKey: q.ID, ID: q.ID, Revision: q.Revision, SHA256: q.SHA256, Answer: p.Answer{Choices: []string{"continue"}}})
	}
	evs := m.finish(t, func(a p.Approval) { t.Fatalf("unexpected approval %s", a.ID) })
	data, err := json.Marshal(evs)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, ev := range evs {
		if msg := ev.Message; msg != nil && msg.ToolCallID == "handoff" {
			if msg.IsError {
				t.Fatal(msg.Content)
			}
			var result browser.HandoffResult
			ok = json.Unmarshal([]byte(msg.Content), &result) == nil && result.Snapshot.URL == "https://fixture.example.org/login" && result.Snapshot.Refs == 1 && strings.Contains(result.Snapshot.Tree, "[hidden]")
		}
	}
	if asked != 1 || !ok || bytes.Contains(data, []byte(fakePassword)) || bytes.Contains(data, []byte(fakeQuery)) {
		t.Fatalf("questions=%d resumed=%t leaked=%t", asked, ok, bytes.Contains(data, []byte(fakePassword)) || bytes.Contains(data, []byte(fakeQuery)))
	}
}
