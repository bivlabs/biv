package core_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestUnfamiliarRequiresReadOrReason(t *testing.T) {
	const a, b = "https://docs.example/a", "https://docs.example/b"
	const topic = "Parquet"
	search := provider.HostedCall{Call: provider.ToolCall{ID: "search", Name: "web_search"},
		Result: `{"status":"completed","action":{"sources":[{"url":"` + a + `"},{"url":"` + b + `"}]}}`}
	fetch := func(id, url, body string, failed bool) provider.HostedCall {
		return provider.HostedCall{Call: provider.ToolCall{ID: id, Name: "WebFetch",
			Arguments: json.RawMessage(fmt.Sprintf(`{"url":%q}`, url))}, Result: body, Failed: failed}
	}
	for _, tc := range []struct {
		name  string
		kind  looprules.Kind
		reads int
		waive looprules.Waiver
	}{
		{"write", looprules.Change, 4, ""},
		{"korean", looprules.Change, 4, ""},
		{"hosted-alias", looprules.Change, 4, ""},
		{"advice", looprules.Answer, 4, ""},
		{"zero", looprules.Change, 0, looprules.NearLimit},
		{"all-failed", looprules.Change, 4, looprules.FailedResearch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := searchRequest(t, provider.OAuth, "search", "fresh")
			q.Mode, q.AllowWrite, q.Research, q.Unattended = "work", true, true, true
			q.Loop = core.LoopRequest{Version: 1, Reads: tc.reads}
			q.Browser.MaxReads, q.MaxTurns = 8, 12
			spec := looprules.Brief{Kind: tc.kind, Goal: "Explain the format",
				ForWhom: "reader", DoneWhen: []string{"explained"}, Unfamiliar: []string{topic}, Risky: true,
				PlanPage: "Read, then explain."}
			if tc.kind != looprules.Answer {
				spec.Scale = looprules.SmallChange
				if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			brief := toolCall(t, "brief", "set_brief", spec)
			turns := []provider.Turn{{ToolCalls: []provider.ToolCall{brief}}}
			if tc.reads > 0 {
				early := provider.Turn{Hosted: []provider.HostedCall{search}, Text: "early"}
				if tc.kind == looprules.Change {
					early.ToolCalls = []provider.ToolCall{saveWrite("early", "early")}
				}
				turns = append(turns, early, provider.Turn{Hosted: []provider.HostedCall{
					fetch("a", "https://DOCS.example:443/a#section", "", true)}})
				other := fetch("other", "https://elsewhere.example/parquet", "A recipe for soup.", tc.waive != "")
				if tc.name == "hosted-alias" {
					other = fetch("other", a, "Parquet has row groups.", false)
				}
				if tc.name != "write" {
					turns = append(turns, provider.Turn{Hosted: []provider.HostedCall{other}})
				}
				body := "PARQUET stores column chunks."
				if tc.name == "korean" {
					body = "Parquet는 데이터를 열 단위로 저장해요."
				}
				turns = append(turns, provider.Turn{Hosted: []provider.HostedCall{
					fetch("b", b, body, tc.waive != "")}})
			}
			if tc.kind == looprules.Change {
				turns = append(turns, provider.Turn{ToolCalls: []provider.ToolCall{saveWrite("allowed", "explanation")}})
			}
			turns = append(turns, provider.Turn{Text: "finished"})
			for i := 1; i < len(turns)-1; i++ {
				if len(turns[i].Hosted) > 0 && len(turns[i].ToolCalls) == 0 && turns[i].Text == "" {
					turns[i].ToolCalls = []provider.ToolCall{{ID: fmt.Sprintf("todo%d", i), Name: "set_todo", Arguments: json.RawMessage(`{"items":[]}`)}}
				}
			}
			model, _ := recordCalls(turns...)
			e := budgetEngine(t, fixedSearch{searchBackend{model}})
			run := offerRun(t, e, q)
			if run.State != core.Completed {
				t.Fatalf("state=%s error=%s", run.State, run.Error)
			}
			var reads []string
			var waivers []looprules.Waiver
			var discovery, blockedFinal, alternative, readB, waiver, applied uint64
			var blockedWrite bool
			results := map[string]uint64{}
			for _, ev := range runEvents(t, e, run.ID) {
				switch {
				case ev.Message != nil && ev.Message.Role == provider.ToolRole:
					results[ev.Message.ToolCallID] = ev.Sequence
					if ev.Message.ToolCallID == "early" {
						blockedWrite = ev.Message.IsError
					}
				case ev.Kind == "research_discovery":
					discovery = ev.Sequence
					if !slices.Equal(ev.ResearchRead.URLs, []string{a, b}) {
						t.Fatalf("candidates=%v", ev.ResearchRead.URLs)
					}
				case ev.Kind == "research_read":
					rr := ev.ResearchRead
					reads = append(reads, rr.ToolCallID)
					if rr.ResultSequence != results[rr.ToolCallID] || rr.ResultSequence == 0 {
						t.Fatalf("observation=%+v results=%v", rr, results)
					}
					switch rr.ToolCallID {
					case "a":
						if !slices.Equal(rr.URLs, []string{a}) || rr.Error == "" {
							t.Fatalf("A=%+v", rr)
						}
					case "other":
						if rr.Error == "" {
							t.Fatalf("accepted nonqualifying result: %+v", rr)
						}
					case "b":
						if !slices.Equal(rr.URLs, []string{b}) || (rr.Error != "") != (tc.waive != "") {
							t.Fatalf("B=%+v", rr)
						}
						if tc.waive == "" && rr.Topic != topic {
							t.Fatalf("B topic=%q", rr.Topic)
						}
						readB = rr.ResultSequence
					}
				case ev.Kind == "instruction_queued" && ev.Instruction.RequestID == fmt.Sprintf("research-%d", results["a"]):
					alternative = ev.Sequence
				case ev.Kind == "research_required":
					blockedFinal = ev.Sequence
				case ev.Kind == "research_waiver":
					waivers = append(waivers, ev.ResearchWaiver)
					waiver = ev.Sequence
				case ev.Kind == "file_write_finished" && ev.File.Outcome == "applied":
					applied = ev.Sequence
				}
			}
			var wantReads []string
			if tc.reads != 0 {
				wantReads = []string{"a", "other", "b"}
				if tc.name == "write" {
					wantReads = []string{"a", "b"}
				}
				if !(0 < discovery && discovery < results["a"] && results["a"] < alternative && alternative < readB) {
					t.Fatalf("discovery=%d A=%d alternative=%d B=%d", discovery, results["a"], alternative, readB)
				}
			}
			if !slices.Equal(reads, wantReads) {
				t.Fatalf("reads=%v want=%v", reads, wantReads)
			}
			if tc.kind == looprules.Answer {
				if blockedFinal <= discovery || blockedFinal >= readB || applied != 0 {
					t.Fatalf("blocked final=%d discovery=%d B=%d applied=%d", blockedFinal, discovery, readB, applied)
				}
			} else {
				if tc.reads > 0 && !blockedWrite || applied <= readB {
					t.Fatalf("early refused=%t B=%d applied=%d", blockedWrite, readB, applied)
				}
				if _, err := os.Stat(filepath.Join(q.Workspace, "early")); !os.IsNotExist(err) {
					t.Fatalf("early write: %v", err)
				}
				if data, err := os.ReadFile(filepath.Join(q.Workspace, "explanation")); err != nil || string(data) != "saved" {
					t.Fatalf("allowed write=%q err=%v", data, err)
				}
			}
			if tc.waive != "" {
				if !slices.Equal(waivers, []looprules.Waiver{tc.waive}) || waiver <= readB || waiver >= applied {
					t.Fatalf("waivers=%v B=%d waiver=%d applied=%d", waivers, readB, waiver, applied)
				}
			} else if len(waivers) != 0 {
				t.Fatalf("unexpected waivers=%v", waivers)
			}
		})
	}
}
