package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type decisionPeer struct {
	net.Conn
	r *bufio.Reader
}

func (c decisionPeer) send(t *testing.T, id, method string, params any) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	line, err := p.Encode(p.Message{ID: id, Method: method, Params: raw})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Write(line); err != nil {
		t.Fatal(err)
	}
}

func (c decisionPeer) next(t *testing.T) p.Message {
	t.Helper()
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	m, f := p.Decode(line)
	if f != nil {
		t.Fatal(f)
	}
	return m
}

func TestSharedDecisionAuthority(t *testing.T) {
	for _, order := range []string{"screens", "http-first", "socket-first"} {
		t.Run(order, func(t *testing.T) {
			store, token := fixtureAuthority(t)
			feed := new(core.CommitFeed)
			e, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Control: store, Commits: []*core.CommitFeed{feed}, Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: &approvalBackend{}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			})
			httpAPI := (&server.Server{Engine: e, Control: store}).Handler()
			socket := rpc.New(store, "gates")
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			view, err := rpc.RegisterView(ctx, socket, e, feed, present.English, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { <-view.Done() })
			if err = rpc.RegisterThreads(socket, view, service.NewThreads(e, present.English)); err != nil {
				t.Fatal(err)
			}
			dir, err := os.MkdirTemp("/tmp", "biv-decisions-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			})
			ln, err := net.Listen("unix", filepath.Join(dir, "s"))
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- socket.Serve(ctx, ln) }()
			t.Cleanup(func() {
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
			dial := func() decisionPeer {
				t.Helper()
				c, err := net.Dial("unix", ln.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.Close() })
				if err = c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
					t.Fatal(err)
				}
				peer := decisionPeer{c, bufio.NewReader(c)}
				peer.send(t, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: token})
				if m := peer.next(t); m.Error != nil {
					t.Fatal(m.Error)
				}
				return peer
			}
			watch := dial()
			watch.send(t, "attach", "session/attach", p.AttachParams{})
			if m := watch.next(t); m.Error != nil {
				t.Fatal(m.Error)
			}
			req := scopedRequest(canonicalTestWorkspace(t), "gate")
			req.MaxTurns = 2
			req.AllowWrite = true
			req.ApprovalPolicy = "ask"
			req, err = core.ParseRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.Submit(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			var a p.ApprovalChanged
			for a.Approval.ID == "" {
				m := watch.next(t)
				if m.Method == "approval/requested" {
					if err = json.Unmarshal(m.Params, &a); err != nil {
						t.Fatal(err)
					}
				} else if m.Method == "turn/completed" {
					t.Fatal("no approval")
				}
			}
			if err = watch.Close(); err != nil {
				t.Fatal(err)
			}
			watch = dial()
			watch.send(t, "attached", "session/attach", p.AttachParams{})
			m := watch.next(t)
			var cut p.AttachResult
			if err = json.Unmarshal(m.Result, &cut); err != nil || cut.Snapshot == nil || len(cut.Snapshot.Approvals) != 1 || cut.Snapshot.Approvals[0].ID != a.Approval.ID {
				t.Fatal("pending approval was not retained", cut, err)
			}
			first, second := dial(), dial()
			q := p.ApprovalDecideParams{ID: a.Approval.ID, Revision: a.Approval.Revision, SHA256: a.Approval.SHA256, Decision: p.DecisionDeny, RequestKey: "left"}
			other := q
			other.Decision = p.DecisionApprove
			other.RequestKey = "right"
			httpDecide := func(want int) {
				t.Helper()
				data, err := json.Marshal(core.ApprovalDecision{ApprovalID: q.ID, RequestedSequence: q.Revision, SHA256: q.SHA256, Decision: "approve", RequestID: "from-http"})
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest("POST", fmt.Sprintf("/v1/runs/%s/approvals", run.ID), bytes.NewReader(data))
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				httpAPI.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
				}
				if want == 409 && w.Body.String() != "{\"error\":\"run conflict: approval already decided\"}\n" {
					t.Fatalf("legacy HTTP error changed: %q", w.Body.String())
				}
			}
			var winner p.Decision
			var late *p.Error
			switch order {
			case "http-first":
				httpDecide(201)
				first.send(t, "first", "approval/decide", q)
				late = first.next(t).Error
				winner = p.DecisionApprove
			case "socket-first":
				first.send(t, "first", "approval/decide", q)
				if m := first.next(t); m.Error != nil {
					t.Fatal(m.Error)
				}
				winner = q.Decision
				httpDecide(409)
			case "screens":
				first.send(t, "first", "approval/decide", q)
				second.send(t, "other", "approval/decide", other)
				l, r := first.next(t), second.next(t)
				if (l.Error == nil) == (r.Error == nil) {
					t.Fatalf("expected one winner: %+v %+v", l, r)
				}
				win, peer, input := l, first, q
				late = r.Error
				if l.Error != nil {
					win, peer, input = r, second, other
					late = l.Error
				}
				winner = input.Decision
				peer.send(t, "retry", "approval/decide", input)
				if retry := peer.next(t); !bytes.Equal(retry.Result, win.Result) {
					t.Fatal("retry changed", retry)
				}
				input.Decision = map[p.Decision]p.Decision{p.DecisionDeny: p.DecisionApprove, p.DecisionApprove: p.DecisionDeny}[winner]
				peer.send(t, "reuse", "approval/decide", input)
				if fault := peer.next(t).Error; fault == nil || fault.Data == nil || fault.Data.Kind != p.ErrConflict {
					t.Fatal(fault)
				}
			}
			var resolved p.ApprovalChanged
			for resolved.Approval.ID == "" {
				m := watch.next(t)
				if m.Method == "approval/resolved" {
					if err = json.Unmarshal(m.Params, &resolved); err != nil {
						t.Fatal(err)
					}
				}
			}
			if resolved.Approval.Decision == nil || *resolved.Approval.Decision != winner {
				t.Fatal(resolved)
			}
			if order != "socket-first" && (late == nil || late.Code != -32001 || late.Data == nil || late.Data.Kind != p.ErrAlreadyDecided || !reflect.DeepEqual(late.Data.Approval, &resolved.Approval)) {
				t.Fatalf("loser did not receive the same winning object: %+v %+v", late, resolved)
			}
			views, err := e.Approvals(run.ID)
			if err != nil || len(views) != 1 || views[0].Decided == nil || views[0].Decided.ApprovalDecision.Decision != string(winner) {
				t.Fatal(views, err)
			}
		})
	}
}
