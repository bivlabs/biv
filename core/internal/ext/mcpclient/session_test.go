package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var impl = &mcp.Implementation{Name: "fixture", Version: "1"}
var object = json.RawMessage(`{"type":"object"}`)

func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}
func memory(t *testing.T, srv *mcp.Server, p Ports) (context.Context, *Session) {
	t.Helper()
	ctx := bounded(t)
	a, b := mcp.NewInMemoryTransports()
	ss, e := srv.Connect(ctx, a, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { ss.Close() })
	s, e := connect(ctx, Config{Name: "my.server"}, p, listTransport{b}, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	})
	return ctx, s
}
func echo(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(r.Params.Arguments)}, &mcp.ImageContent{MIMEType: "image/png", Data: []byte("private image")}}, StructuredContent: map[string]any{"status": "failed"}, IsError: true}, nil
}

func TestOfferAndCall(t *testing.T) {
	srv := mcp.NewServer(impl, &mcp.ServerOptions{PageSize: 1})
	f := false
	srv.AddTool(&mcp.Tool{Name: "note.get", Description: "look up", InputSchema: object, Annotations: &mcp.ToolAnnotations{OpenWorldHint: &f}}, echo)
	srv.AddTool(&mcp.Tool{Name: "plain", InputSchema: object}, echo)
	ctx, s := memory(t, srv, Ports{})
	specs, e := s.Tools(ctx)
	if e != nil || len(specs) != 2 {
		t.Fatalf("tools: %+v %v", specs, e)
	}
	a := specs[0]
	if a.Name != "mcp__my_server__note_get" || a.RemoteName != "note.get" || a.Description != "my.server: look up" || string(a.InputSchema) != string(object) || a.Annotations.OpenWorldHint == nil || *a.Annotations.OpenWorldHint || a.Annotations.DestructiveHint != nil || specs[1].Annotations != (Annotations{}) {
		t.Fatalf("offer: %+v", specs)
	}
	res, e := s.Call(ctx, a.RemoteName, json.RawMessage(`{"key":"a"}`))
	if e != nil || !res.IsError || res.Text != "{\"key\":\"a\"}\n[image: image/png]" || res.StructuredContent.(map[string]any)["status"] != "failed" {
		t.Fatalf("call: %+v %v", res, e)
	}
	srv.AddTool(&mcp.Tool{Name: "note_get", InputSchema: object}, echo)
	if _, e = s.Tools(ctx); e == nil || !strings.Contains(e.Error(), "collision") {
		t.Fatalf("collision: %v", e)
	}
}
func TestNameBudget(t *testing.T) {
	prefix := strings.Repeat("x", 100)
	a, b := toolName(prefix, "a"), toolName(prefix, "b")
	if len(a) != 54 || len(b) != 54 || a == b || a != toolName(prefix, "a") || toolName("a.💡", "b-c") != "mcp__a____b-c" {
		t.Fatal(a, b, toolName("a.💡", "b-c"))
	}
}

type elicitFunc func(context.Context, Question) (*string, error)

func (f elicitFunc) Elicit(ctx context.Context, q Question) (*string, error) { return f(ctx, q) }
func asking(schema string) mcp.ToolHandler {
	return func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if resp, ok := r.Params.InputResponses["answer"].(*mcp.ElicitResult); ok {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprint(resp.Action, ":", resp.Content["field"])}}}, nil
		}
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"answer": &mcp.ElicitParams{Message: "Which one?", RequestedSchema: json.RawMessage(schema)}}}, nil
	}
}
func TestQuestionsAndSampling(t *testing.T) { synctest.Test(t, questionsAndSampling) }

func questionsAndSampling(t *testing.T) {
	srv := mcp.NewServer(impl, nil)
	for n, f := range map[string]string{"choice": `{"type":"string","oneOf":[{"const":"a","title":"Alpha"}]}`, "text": `{"type":"string"}`, "unsupported": `{"type":"boolean"}`} {
		srv.AddTool(&mcp.Tool{Name: n, InputSchema: object}, asking(`{"type":"object","properties":{"field":`+f+`}}`))
	}
	srv.AddTool(&mcp.Tool{Name: "fast", InputSchema: object}, echo)
	srv.AddTool(&mcp.Tool{Name: "sample", InputSchema: object}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"model": &mcp.CreateMessageParams{MaxTokens: 1, Messages: []*mcp.SamplingMessage{{Role: "user", Content: &mcp.TextContent{Text: "test"}}}}}}, nil
	})
	opened := make(chan Question, 1)
	release := make(chan struct{})
	notices := make(chan string, 1)
	type caller struct{}
	ctx, s := memory(t, srv, Ports{Elicitor: elicitFunc(func(ctx context.Context, q Question) (*string, error) {
		if ctx.Value(caller{}) != "turn" {
			return nil, errors.New("lost caller identity")
		}
		v := "answer"
		if len(q.Choices) > 0 {
			opened <- q
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			v = q.Choices[0].Value
		}
		return &v, nil
	}), Notice: func(_ context.Context, msg string) error { notices <- msg; return nil }})
	ctx = context.WithValue(ctx, caller{}, "turn")
	finished := make(chan error, 1)
	go func() {
		r, e := s.Call(ctx, "choice", nil)
		if e == nil && r.Text != "accept:a" {
			e = fmt.Errorf("choice: %v", r)
		}
		finished <- e
	}()
	select {
	case q := <-opened:
		if q.Field != "field" || q.Choices[0] != (Choice{"a", "Alpha"}) {
			t.Fatal(q)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	blocked, cancel := context.WithCancel(ctx)
	queued := make(chan error, 1)
	go func() { _, err := s.Call(blocked, "fast", nil); queued <- err }()
	synctest.Wait()
	select {
	case err := <-queued:
		t.Fatalf("second call overtook open question: %v", err)
	default:
	}
	cancel()
	if e := <-queued; !errors.Is(e, context.Canceled) {
		t.Fatalf("queued call: %v", e)
	}
	close(release)
	select {
	case e := <-finished:
		if e != nil {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for n, want := range map[string]string{"text": "accept:answer", "unsupported": "decline:<nil>"} {
		r, e := s.Call(ctx, n, nil)
		if e != nil || r.Text != want {
			t.Fatalf("%s: %v %v", n, r, e)
		}
	}
	select {
	case <-notices:
	default:
		t.Fatal("missing unsupported question notice")
	}
	if _, e := s.Call(ctx, "sample", nil); e == nil || !strings.Contains(e.Error(), "does not support CreateMessage") {
		t.Fatalf("sampling: %v", e)
	}
}
