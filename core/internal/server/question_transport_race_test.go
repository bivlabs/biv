package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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

type transportQuestionBackend struct {
	approvalBackend
	results []provider.Message
}

func (b *transportQuestionBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	if b.calls.Add(1) == 1 {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "format", Name: "ask_user",
			Arguments: []byte(`{"title":"Format","prompt":"Which format?","options":[],"multi_select":false,"required":true}`)}}}, nil
	}
	for _, m := range input.Messages {
		if m.Role == provider.ToolRole {
			b.results = append(b.results, m)
		}
	}
	return provider.Turn{Text: "Answered."}, nil
}

func questionPeer(t *testing.T, addr, token string) decisionPeer {
	t.Helper()
	c, err := net.Dial("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := decisionPeer{c, bufio.NewReader(c)}
	peer.send(t, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: token})
	if m := peer.next(t); m.Error != nil {
		t.Fatal(m.Error)
	}
	return peer
}

func questionChange(t *testing.T, watch decisionPeer, method string) p.Question {
	t.Helper()
	for {
		m := watch.next(t)
		if m.Method == method {
			var change p.QuestionChanged
			if err := json.Unmarshal(m.Params, &change); err != nil {
				t.Fatal(err)
			}
			return change.Question
		}
		if m.Method == "turn/completed" {
			t.Fatalf("turn completed before %s: %s", method, m.Params)
		}
	}
}

func TestQuestionTransportRace(t *testing.T) {
	for _, order := range []string{"http-first", "rpc-first", "simultaneous"} {
		t.Run(order, func(t *testing.T) {
			store, token := fixtureAuthority(t)
			feed, model := new(core.CommitFeed), new(transportQuestionBackend)
			e, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Control: store, Commits: []*core.CommitFeed{feed},
				Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			})
			handler := (&server.Server{Engine: e, Control: store}).Handler()
			socket := rpc.New(store, "questions")
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			view, err := rpc.RegisterView(ctx, socket, e, feed, present.English, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { <-view.Done() })
			if err := rpc.RegisterThreads(socket, view, service.NewThreads(e, present.English)); err != nil {
				t.Fatal(err)
			}
			dir, err := os.MkdirTemp("/tmp", "biv-questions-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			})
			addr := filepath.Join(dir, "s")
			ln, err := net.Listen("unix", addr)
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
			watch, peer := questionPeer(t, addr, token), questionPeer(t, addr, token)
			watch.send(t, "watch", "session/attach", p.AttachParams{})
			if m := watch.next(t); m.Error != nil {
				t.Fatal(m.Error)
			}
			req := scopedRequest(canonicalTestWorkspace(t), "transport")
			req.MaxTurns = 2
			req, err = core.ParseRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.Submit(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			q := questionChange(t, watch, "question/requested")
			httpAnswer := core.QuestionAnswer{RequestID: "from-http", QuestionID: q.ID, RequestedSequence: q.Revision, SHA256: q.SHA256, Text: "plain"}
			body, err := json.Marshal(httpAnswer)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/v1/runs/"+string(run.ID)+"/answers", bytes.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			params, err := json.Marshal(p.QuestionAnswerParams{RequestKey: "from-rpc", ID: q.ID, Revision: q.Revision, SHA256: q.SHA256, Answer: p.Answer{Text: "html"}})
			if err != nil {
				t.Fatal(err)
			}
			frame, err := p.Encode(p.Message{ID: "answer", Method: "question/answer", Params: params})
			if err != nil {
				t.Fatal(err)
			}
			ready, start := make(chan struct{}), make(chan struct{})
			httpDone, rpcDone := make(chan struct{}), make(chan struct{})
			wrote := make(chan error, 1)
			go func() {
				defer close(httpDone)
				ready <- struct{}{}
				<-start
				if order == "rpc-first" {
					select {
					case <-rpcDone:
					case <-ctx.Done():
						return
					}
				}
				handler.ServeHTTP(w, r)
			}()
			go func() {
				ready <- struct{}{}
				<-start
				if order == "http-first" {
					<-httpDone
				}
				_, err := peer.Write(frame)
				wrote <- err
			}()
			<-ready
			<-ready
			close(start)
			if err := <-wrote; err != nil {
				t.Fatal(err)
			}
			reply := peer.next(t)
			close(rpcDone)
			<-httpDone
			resolved := questionChange(t, watch, "question/answered")
			winText := "html"
			httpWon := w.Code == 201
			if (order == "http-first" && !httpWon) || (order == "rpc-first" && httpWon) {
				t.Fatalf("unexpected winner for %s: HTTP %d: %s", order, w.Code, w.Body)
			}
			if httpWon {
				winText = httpAnswer.Text
				f := reply.Error
				if f == nil || f.Code != p.CodeBiv || f.Data == nil || f.Data.Kind != p.ErrAlreadyDecided || !reflect.DeepEqual(f.Data.Question, &resolved) {
					t.Fatalf("RPC loser: %+v; want already_decided with %+v", f, resolved)
				}
			} else {
				if w.Code != 409 || w.Body.String() != "{\"error\":\"run conflict: question already decided\"}\n" {
					t.Fatalf("HTTP loser: %d %q", w.Code, w.Body)
				}
				var result p.QuestionResult
				if reply.Error != nil || json.Unmarshal(reply.Result, &result) != nil || !reflect.DeepEqual(result.Question, resolved) {
					t.Fatalf("RPC winner: %+v; want %+v", reply, resolved)
				}
			}
			if resolved.ID != q.ID || resolved.SHA256 != q.SHA256 || resolved.Revision != q.Revision || !reflect.DeepEqual(resolved.Answer, &p.Answer{Text: winText}) {
				t.Fatalf("wrong resolved question: %+v", resolved)
			}
			if final := waitCapabilityRun(t, e, run.ID); final.State != core.Completed {
				t.Fatalf("run ended %s: %s", final.State, final.Error)
			}
			_, events, _, err := e.Snapshot(run.ID, q.Revision)
			if err != nil {
				t.Fatal(err)
			}
			var receipts []core.Event
			for _, event := range events {
				if event.Kind == "question_answered" {
					receipts = append(receipts, event)
				}
			}
			if len(receipts) != 1 || receipts[0].Answer == nil {
				t.Fatalf("want one committed answer, got %+v", receipts)
			}
			winner := receipts[0].Answer
			if winner.Text != winText || winner.QuestionID != q.ID || winner.RequestedSequence != q.Revision || winner.SHA256 != q.SHA256 {
				t.Fatalf("wrong winning receipt: %+v", winner)
			}
			if httpWon {
				var response core.Event
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || !reflect.DeepEqual(response, receipts[0]) || !reflect.DeepEqual(winner, &httpAnswer) {
					t.Fatalf("HTTP winner differs from journal: %s", w.Body)
				}
			}
			if model.calls.Load() != 2 || len(model.results) != 1 {
				t.Fatalf("model calls=%d tool results=%d, want 2 and 1", model.calls.Load(), len(model.results))
			}
			m := model.results[0]
			var delivered core.QuestionAnswer
			if m.IsError || m.ToolCallID != "format" || json.Unmarshal([]byte(m.Content), &delivered) != nil || !reflect.DeepEqual(&delivered, winner) {
				t.Fatalf("model received %+v; want %+v", m, winner)
			}
		})
	}
}
