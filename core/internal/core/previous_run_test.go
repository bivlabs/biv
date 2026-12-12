package core_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestContinuedSessionIsToldItsPreviousRunDidNotFinish(t *testing.T) {
	write := provider.ToolCall{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"marker","content":"x"}`)}
	type record struct {
		RunID    core.RunID      `json:"run_id"`
		Mode     string          `json:"mode"`
		State    core.State      `json:"state"`
		Error    string          `json:"error"`
		Category string          `json:"category"`
		Turn     int             `json:"turn"`
		Limit    *core.RunLimit  `json:"limit"`
		Effects  core.RunEffects `json:"effects"`
	}
	for _, test := range []struct {
		name   string
		first  func(context.Context, int32) (provider.Turn, error)
		cancel bool
		want   *record
	}{
		{"failed after a write", func(_ context.Context, call int32) (provider.Turn, error) {
			if call == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{write}}, nil
			}
			return provider.Turn{}, provider.ErrOutputLimit
		}, false, &record{Mode: "work", State: core.Failed, Category: "output_limit", Turn: 2,
			Limit: &core.RunLimit{Name: "max_tokens", Value: 100}, Effects: core.RunEffects{Writes: 1}}},
		{"cancelled", func(ctx context.Context, _ int32) (provider.Turn, error) {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}, true, &record{Mode: "work", State: core.Cancelled}},
		{"completed", func(context.Context, int32) (provider.Turn, error) {
			return provider.Turn{Text: "done"}, nil
		}, false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.AllowWrite = true
			var calls atomic.Int32
			var continued atomic.Bool
			system := make(chan string, 1)
			engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				if continued.Load() {
					select {
					case system <- in.System:
					default:
					}
					return provider.Turn{Text: "answer"}, nil
				}
				return test.first(ctx, calls.Add(1))
			}})
			first, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if test.cancel {
				runEvent(t, engine, first.ID, func(e core.Event) bool { return e.Kind == "model_request" })
				if err := engine.Cancel(first.ID); err != nil {
					t.Fatal(err)
				}
			}
			ended := completed(t, engine, first.ID)
			continued.Store(true)
			next := input
			next.RequestID, next.SessionID, next.Prompt = "continue", first.SessionID, "why"
			second, err := engine.Submit(t.Context(), next)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, second.ID); final.State != core.Completed {
				t.Fatalf("continuation did not complete: %+v", final)
			}
			text := <-system
			at := strings.LastIndex(text, core.PreviousRunHeader)
			if test.want == nil {
				if at >= 0 {
					t.Fatalf("a completed previous run was reported: %s", text[at:])
				}
				return
			}
			if at < 0 {
				t.Fatal("the continued run was not told about its previous run")
			}
			var got record
			if err := json.Unmarshal([]byte(text[at+len(core.PreviousRunHeader):]), &got); err != nil {
				t.Fatal(err)
			}
			want := *test.want
			want.RunID, want.Error = first.ID, ended.Error
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("record = %+v, want %+v", got, want)
			}
		})
	}
}
