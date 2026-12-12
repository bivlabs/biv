package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSmallWindowRetainsAuthoritativeLoopState(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "fallback"}[fallback], func(t *testing.T) {
			q := request(t)
			q.Loop.Version, q.AllowWrite, q.MaxTurns = 1, true, 8
			q.ContextWindowTokens, q.CompactionMaxTokens = 16000, 128
			if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
			brief := looprules.Brief{Kind: looprules.Change, Scale: looprules.SmallChange, Goal: "page", GoalID: "g", ForWhom: "owner", DoneWhen: []string{"saved"}, FinishIDs: []string{"f"}, FilesEstimate: 1,
				OpenChoices: []string{"theme", "audience"}, Choices: []looprules.Choice{
					{ID: "theme", Class: "taste", Reason: "palette", Provenance: "unresolved", Recommended: "light", Paths: []string{"out"}},
					{ID: "audience", Class: "scope", Reason: "copy", Provenance: "unresolved", Recommended: "all", Paths: []string{"copy.txt"}},
				}}
			opts := `{"choice_id":"theme","title":"Theme","prompt":"Palette?","options":[{"id":"light","label":"Light (Recommended)","description":"bright"},{"id":"dark","label":"Dark","description":"dim"}],"multi_select":false,"required":true}`
			var rounds, summaries atomic.Int32
			var sent []provider.Message
			var sentPrefix []byte
			var packed, counted []byte
			call := func(id, name, args string) provider.ToolCall {
				return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
			}
			adapter := countingBackend{kind: provider.ProviderEstimate,
				count: func(_ context.Context, in provider.Input) (provider.TokenCount, error) {
					for _, m := range in.Messages {
						if strings.Contains(m.Content, `"done_ids"`) {
							counted, _ = json.Marshal(in.Messages)
							break
						}
					}
					return provider.TokenCount{Kind: provider.ProviderEstimate, Source: "fixture", InputTokens: windowTokens(in)}, nil
				}, compactBackend: compactBackend{
					compact: func(context.Context, provider.Input) (provider.Compacted, error) {
						text := "{}"
						if fallback {
							text = strings.Repeat("x", 100000)
						}
						return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: text}}}, nil
					},
					backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
						if len(in.Tools) == 0 {
							summaries.Add(1)
							return provider.Turn{Text: "{}"}, nil
						}
						switch rounds.Add(1) {
						case 1:
							raw, _ := json.Marshal(brief)
							return provider.Turn{ToolCalls: []provider.ToolCall{call("brief", "set_brief", string(raw)), call("list", "set_todo", `{"items":[{"id":"plan","title":"Outline","status":"done"},{"id":"save","title":"Save","status":"doing"}]}`), call("ask", "ask_user", opts)}}, nil
						case 2:
							for _, m := range in.Messages {
								if m.Role == provider.ToolRole && m.IsError {
									return provider.Turn{}, fmt.Errorf("setup %s: %s", m.ToolCallID, m.Content)
								}
							}
							return provider.Turn{ToolCalls: []provider.ToolCall{call("inspect", "read_file", `{"path":"seed"}`)}}, nil
						case 3:
							return provider.Turn{}, provider.ErrContextOverflow
						case 4:
							for _, m := range in.Messages {
								_, payload, ok := strings.Cut(m.Content, "\n")
								if !ok {
									continue
								}
								var cut looprules.Checklist
								if json.Unmarshal([]byte(payload), &cut) != nil || cut.GoalID != "g" {
									continue
								}
								if cut.Goal != "page" || !slices.Equal(cut.Done, []string{"plan"}) || !slices.Equal(cut.Remaining, []string{"save"}) || !slices.Equal(cut.Unanswered, []string{"audience"}) ||
									len(cut.Decisions) != 1 || cut.Decisions[0].ID != "theme" || !slices.Equal(cut.Decisions[0].Choices, []string{"dark"}) {
									return provider.Turn{}, fmt.Errorf("cut=%+v", cut)
								}
								sent = slices.Clone(in.Messages)
								sentPrefix, _ = json.Marshal([]any{in.System, in.Tools})
								packed, _ = json.Marshal(sent)
								if !bytes.Equal(packed, counted) || windowTokens(in) > q.ContextWindowTokens-int64(q.MaxTokens) {
									return provider.Turn{}, errors.New("sent input was not the packed budget input")
								}
								return provider.Turn{ToolCalls: []provider.ToolCall{call(cut.Remaining[0], "write_file", `{"path":"out","content":"x"}`)}}, nil
							}
							return provider.Turn{}, errors.New("missing journal-derived checklist")
						default:
							return provider.Turn{Text: "ok"}, nil
						}
					}},
				}}
			cfg := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if engine != nil {
					engine.Close()
				}
			}()
			r, err := engine.Submit(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			ev := runEvent(t, engine, r.ID, func(ev core.Event) bool { return ev.Question != nil || ev.Run != nil && ev.Run.State != core.Running })
			if ev.Question == nil {
				t.Fatalf("no question: %+v", ev.Run)
			}
			ans := answerFor(ev)
			ans.Choices = []string{"dark"}
			if _, err = engine.AnswerQuestion(t.Context(), r.ID, ans); err != nil {
				t.Fatal(err)
			}
			end := completed(t, engine, r.ID)
			if end.State != core.Completed {
				t.Fatalf("run %s %s", end.State, end.Error)
			}
			var writes, asks, grants int
			var cutSeq uint64
			for _, e := range runEvents(t, engine, r.ID) {
				switch e.Kind {
				case "model_request":
					if e.Purpose == "" && e.ModelRequest.MessagesSHA256 == fmt.Sprintf("%x", sha256.Sum256(packed)) {
						cutSeq = e.Sequence
					}
				case "file_write_finished":
					if e.File.Outcome == "applied" {
						writes++
					}
				case "question_requested":
					asks++
				case "approval_decided":
					grants++
				}
			}
			if len(packed) == 0 || writes != 1 || asks != 1 || grants != 0 || (summaries.Load() > 0) != fallback {
				t.Fatalf("packed=%d writes=%d asks=%d grants=%d summaries=%d", len(packed), writes, asks, grants, summaries.Load())
			}
			if err = engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine, err = newTestEngine(t, t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if cutSeq == 0 {
				t.Fatal("no generation receipt for sent input")
			}
			restored, err := core.ChecklistInputAtForTest(engine, r.ID, cutSeq)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(restored.Messages)
			prefix, _ := json.Marshal([]any{restored.System, restored.Tools})
			if !bytes.Equal(got, packed) || !bytes.Equal(prefix, sentPrefix) {
				t.Fatalf("restored generation input differs at %d: messages=%t prefix=%t", cutSeq, bytes.Equal(got, packed), bytes.Equal(prefix, sentPrefix))
			}
		})
	}
}
