package rpc

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type checklistBackend struct {
	provider.Backend
	respond func(context.Context, provider.Input) (provider.Turn, error)
}

func (b checklistBackend) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	return b.respond(ctx, in)
}

func TestCloseReopenContinuesRemainingChecklist(t *testing.T) {
	barrier := make(chan struct{})
	var calls atomic.Int32
	call := func(id, name, args string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
	}
	todos := func(id, a, b, c string) provider.ToolCall {
		return call(id, "set_todo", fmt.Sprintf(`{"items":[{"id":"A","title":"one","status":%q},{"id":"B","title":"two","status":%q},{"id":"C","title":"three","status":%q}]}`, a, b, c))
	}
	write := func(id string) provider.ToolCall {
		prefix, _, _ := strings.Cut("ABC", id)
		return call("write-"+id, "append_file", fmt.Sprintf(`{"path":"steps","content":%q,"expected_sha256":"%x"}`, id, sha256.Sum256([]byte(prefix))))
	}
	f := threadEngine(t, checklistBackend{respond: func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				call("brief", "set_brief", `{"kind":"change","scale":"small_change","goal":"letters","for_whom":"reader","done_when":["ABC"],"files_estimate":1}`),
				todos("first", "doing", "pending", "pending"), write("A"), todos("cut", "done", "pending", "pending"),
			}}, nil
		case 2:
			close(barrier)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		case 3:
			_, data, found := strings.Cut(in.System, core.PreviousRunHeader)
			var record struct {
				Run core.RunID          `json:"run_id"`
				Cut looprules.Checklist `json:"checklist"`
			}
			if !found || json.Unmarshal([]byte(data), &record) != nil || record.Run == "" || record.Cut.Goal != "letters" ||
				!slices.Equal(record.Cut.DoneWhen, []string{"ABC"}) || !slices.Equal(record.Cut.Done, []string{"A"}) ||
				!slices.Equal(record.Cut.Remaining, []string{"B", "C"}) || len(record.Cut.Effects) != 1 ||
				record.Cut.Effects[0].Run != string(record.Run) || record.Cut.Effects[0].Sequence == 0 || record.Cut.Effects[0].Step != "A" {
				return provider.Turn{}, fmt.Errorf("incorrect continuation cut: %+v", record)
			}
			b, c := record.Cut.Remaining[0], record.Cut.Remaining[1]
			return provider.Turn{ToolCalls: []provider.ToolCall{todos("b", "done", "doing", "pending"), write(b), todos("c", "done", "done", "doing"), write(c), todos("end", "done", "done", "done")}}, nil
		default:
			return provider.Turn{Text: "ABC"}, nil
		}
	}})
	dial := func() viewPeer {
		client, server := net.Pipe()
		done := make(chan struct{})
		go func() { defer close(done); f.server.connection(t.Context(), server) }()
		t.Cleanup(func() { client.Close(); <-done })
		if err := client.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
		c := viewPeer{client, bufio.NewReader(client), done}
		invoke[p.InitializeResult](t, c, "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: f.token, Features: p.Features})
		return c
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "steps"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := dial()
	th := invoke[p.ThreadResult](t, first, "thread/start", p.ThreadStartParams{RequestKey: "new", Workspace: f.workspace}).Thread
	start := p.TurnStartParams{Thread: th.ID, RequestKey: "first", Text: "letters", Loop: p.LoopRequest{Version: 1}}
	a := invoke[p.TurnResult](t, first, "turn/start", start).Turn
	select {
	case <-barrier:
	case <-time.After(10 * time.Second):
		t.Fatal("no committed cut")
	}
	first.Close()
	second := dial()
	for range 2 {
		h := invoke[p.ThreadReadResult](t, second, "thread/read", p.ThreadReadParams{Thread: th.ID})
		if len(h.Turns) != 1 || h.Turns[0].ID != a.ID || h.Turns[0].State != p.TurnRunning {
			t.Fatal(h)
		}
	}
	invoke[p.TurnResult](t, second, "turn/stop", p.TurnStopParams{RequestKey: "stop", Turn: a.ID})
	waitTurn(t, f.engine, a.ID)
	start.RequestKey, start.Text = "next", "continue"
	b := invoke[p.TurnResult](t, second, "turn/start", start).Turn
	if r := waitTurn(t, f.engine, b.ID); r.State != core.Completed {
		t.Fatalf("continuation: %s %s", r.State, r.Error)
	}
	second.Close()
	h := invoke[p.ThreadReadResult](t, dial(), "thread/read", p.ThreadReadParams{Thread: th.ID})
	if len(h.Turns) != 2 || h.Turns[0].ID != b.ID || h.Turns[1].ID != a.ID {
		t.Fatal(h)
	}
	data, err := os.ReadFile(filepath.Join(f.workspace, "steps"))
	if err != nil || string(data) != "ABC" {
		t.Fatalf("effects: %q %v", data, err)
	}
}
