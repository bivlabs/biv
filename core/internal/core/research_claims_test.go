package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestResearchClaimReferencesReadTitleAndDate(t *testing.T) {
	const root = "https://docs.example/"
	const a, b, invented = root + "dated", root + "undated", root + "invented"
	const first = `<title>First paper</title><meta property="article:published_time" content="2025-04-09"><p>한 줄: blue ice</p>`
	const second = "# Second paper\nLast modified: 2026-01-01\nno timestamp"
	const answer = "“blue ice” [paper](" + a + ").\nNo timestamp: " + b + "\nAnother claim: [" + a + "#section](" + invented + ")\n“blue ice” " + b +
		"\nA native citation.\nA search candidate."
	fetch := func(id, url, content string) provider.HostedCall {
		return provider.HostedCall{Call: provider.ToolCall{ID: id, Name: "WebFetch", Arguments: json.RawMessage(`{"url":"` + url + `"}`)}, Result: content}
	}
	q := searchRequest(t, provider.OAuth, "search", "fresh")
	q.Mode = "work"
	q.Research, q.Unattended, q.Loop = true, true, core.LoopRequest{Version: 1, Reads: 4}
	q.Browser.MaxReads = 4
	search := provider.HostedCall{Call: provider.ToolCall{ID: "search", Name: "web_search"},
		Result: `{"status":"completed","citations":[{"url":"` + a + `","text":"A native citation."},{"url":"` + invented + `","text":"A search candidate."}]}`}
	model, _ := recordCalls(provider.Turn{Hosted: []provider.HostedCall{fetch("a", a, first), fetch("b", b, second), search}, Text: answer})
	e := budgetEngine(t, fixedSearch{searchBackend{model}})
	run := offerRun(t, e, q)
	if run.State != core.Completed {
		t.Fatalf("state=%s error=%s", run.State, run.Error)
	}
	events := runEvents(t, e, run.ID)
	reads := map[string]uint64{}
	var v *looprules.CompletionVerdict
	for _, ev := range events {
		if rr := ev.ResearchRead; ev.Kind == "research_read" && rr.Error == "" {
			reads[rr.URLs[0]] = ev.Sequence
		}
		if ev.CompletionVerdict != nil {
			v = ev.CompletionVerdict
		}
	}
	if len(reads) != 2 || v == nil || len(v.Sources) != 6 || v.Repair || len(v.Gaps) != 0 {
		t.Fatalf("reads=%v verdict=%+v", reads, v)
	}
	for i, claim := range v.Sources {
		if want := [...]string{a, b, invented, b, a, invented}[i]; claim.Reference != want {
			t.Fatalf("reference[%d]=%q want %q", i, claim.Reference, want)
		}
		if i >= 4 && (!claim.Annotation || string([]rune(answer)[claim.Answer.Start:claim.Answer.End]) != []string{"A native citation.", "A search candidate."}[i-4]) {
			t.Fatalf("annotation[%d]=%+v", i, claim)
		}
		if i == 2 || i == 3 || i == 5 {
			if claim.Status != "unsupported" || claim.Read != nil || len(claim.Quotes) != 0 {
				t.Fatalf("unsupported[%d]=%+v", i, claim)
			}
			continue
		}
		r := claim.Read
		if claim.Status != "supported" || r == nil || r.Sequence == 0 || r.Sequence != reads[claim.Reference] || r.URL != claim.Reference {
			t.Fatalf("claim[%d]=%+v", i, claim)
		}
	}
	one, two := v.Sources[0], v.Sources[1]
	if one.Read.Title != "First paper" || one.Read.DateKind != "published" || one.Read.Date != "2025-04-09" ||
		two.Read.Title != "Second paper" || two.Read.DateKind != "undated" || two.Read.Date != "" || len(two.Quotes) != 0 {
		t.Fatalf("publications=%+v %+v", one.Read, two.Read)
	}
	if len(one.Quotes) != 1 {
		t.Fatal(one.Quotes)
	}
	span := one.Quotes[0]
	if span.Sequence != events[one.Read.Sequence-1].ResearchRead.ResultSequence ||
		span.Start != len([]rune(strings.Split(first, "blue ice")[0])) || span.End-span.Start != len("blue ice") {
		t.Fatalf("quote=%+v", span)
	}
	for _, lang := range []present.Lang{present.English, present.Korean} {
		turn, _, _ := present.Convert(lang, events, nil)
		var notice, reply string
		for _, item := range turn.Items {
			if d := item.Detail; d != nil && d.Notice != nil && d.Notice.Kind == "sources" {
				notice = item.Text
			}
			if item.Role == "biv" {
				reply = item.Text
			}
		}
		if !strings.Contains(notice, one.Read.Title) || !strings.Contains(notice, one.Read.Date) ||
			!strings.Contains(notice, two.Read.Title) || strings.Contains(notice, invented) ||
			!strings.Contains(reply, one.Read.Title) || !strings.Contains(reply, two.Read.Title) || strings.Contains(reply, invented) {
			t.Fatalf("%s source notice=%q reply=%q", lang, notice, reply)
		}
	}
}
