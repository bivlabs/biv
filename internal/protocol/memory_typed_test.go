package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestMemoryModeAndExtractionDoNotGrantAuthority(t *testing.T) {
	r := Request{RequestID: "fresh", Workspace: "/work", Prompt: "task", ModelSlot: "plan", Mode: "work", MemoryScope: "workspace"}
	raw, err := json.Marshal(r)
	if err != nil || strings.Contains(string(raw), `"memory_mode"`) || strings.Contains(string(raw), `"memory_extraction"`) {
		t.Fatalf("legacy request acquired a policy: %s %v", raw, err)
	}
	for _, mode := range []MemoryMode{MemoryModeOn, MemoryModeOff, MemoryModeRecallOnly, "unknown"} {
		for _, grant := range []bool{false, true} {
			r.MemoryMode, r.AllowMemoryWrite = mode, grant
			ok := mode != "unknown" && (!grant || mode == MemoryModeOn)
			if (r.Validate() == nil) != ok {
				t.Errorf("mode=%q scope=workspace write=%t should validate=%t", mode, grant, ok)
			}
		}
	}
	r.MemoryMode, r.AllowMemoryWrite, r.MemoryScope, r.Mode, r.MaxTurns = "", false, "", "plan", 1
	r.MemoryExtraction = &MemoryExtraction{SessionID: "S", Sources: []MemorySourceRef{{"R", 1}}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Request){
		func(q *Request) { q.SessionID = "S" }, func(q *Request) { q.Mode = "work" }, func(q *Request) { q.MaxTurns = 2 },
		func(q *Request) { q.MemoryScope = "user" }, func(q *Request) { q.Research = true }, func(q *Request) { q.MaxTasks = 1 },
		func(q *Request) { q.AllowExec, q.Investigation = true, true }, func(q *Request) { q.CodeMap = true },
	} {
		q := r
		change(&q)
		if !errors.Is(q.Validate(), ErrInvalid) {
			t.Errorf("marked request acquired another context or authority: %+v", q)
		}
	}
	for _, sources := range [][]MemorySourceRef{nil, {{"R", 0}}, {{"", 1}}, {{"R", 1}, {"R", 1}}, make([]MemorySourceRef, 2049)} {
		r.MemoryExtraction.Sources = sources
		if !errors.Is(r.Validate(), ErrInvalid) {
			t.Errorf("accepted invalid manifest of length %d", len(sources))
		}
	}
}

const typedDigest = "9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e"

func TestTypedMemoryEntryDecodesAndKeepsItsOriginalJSON(t *testing.T) {
	raw := `{"scope":"workspace","workspace":"/work","id":"preference-tables","revision":9,"content":"Prefers answers as tables.",` +
		`"retracted":false,"origin":{"kind":"memory_policy","run_id":"X1"},"updated_at":"2026-11-18T10:00:00Z","future":[1],` +
		`"metadata":{"v":1,"type":"preference","uid":"m-7f3k9q2xw4hd8c5tna6b","project":"p-abcdefghijklmnop","kind":"inferred",` +
		`"state":"held","reason":"Seen once","count":{"n":2,"last":"2026-11-18T10:00:00Z"},"review_due_at":"2027-02-16T10:00:00Z",` +
		`"sources":[{"workspace":"/work","run_id":"R1","sequence":3,"sha256":"` + typedDigest + `","quote":"표로 보니까 좋네",` +
		`"start":2,"end":11,"speaker":"owner"},{"workspace":"/work","goal_id":"G1","note":4,"sha256":"` + typedDigest + `"}]}}`
	var entry MemoryEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		t.Fatal(err)
	}
	m := entry.Metadata
	if !m.Typed() || m.Type != "preference" || m.State != "held" || m.Count.N != 2 || m.Sources[0].Speaker != "owner" ||
		m.Sources[0].End != 11 || m.Sources[1].GoalID != "G1" {
		t.Fatalf("typed metadata lost a field: %+v", m)
	}
	encoded, err := json.Marshal(entry)
	if err != nil || string(encoded) != raw {
		t.Fatalf("typed entry was not preserved: %s %v", encoded, err)
	}
	for name, replace := range map[string][2]string{
		"unknown type":             {`"type":"preference"`, `"type":"mood"`},
		"unknown speaker":          {`"speaker":"owner"`, `"speaker":"boss"`},
		"empty span":               {`"start":2,"end":11`, `"start":11,"end":11`},
		"typed fields without v":   {`"v":1,`, ``},
		"unknown state":            {`"state":"held"`, `"state":"maybe"`},
		"note without its goal ID": {`"goal_id":"G1",`, ``},
	} {
		edited := strings.Replace(raw, replace[0], replace[1], 1)
		if err := json.Unmarshal([]byte(edited), new(MemoryEntry)); err == nil {
			t.Errorf("%s: an invalid typed entry was accepted", name)
		}
	}
}

func TestTypedMetadataIsNotAnOperatorChange(t *testing.T) {
	typed := &MemoryMetadata{V: 1, Type: "fact", Kind: "observed", State: "active", Reason: "seen",
		Sources: []MemorySource{{Workspace: "/work", RunID: "R1", Sequence: 1, SHA256: typedDigest}}}
	if err := typed.Validate(); err != nil || !typed.Typed() {
		t.Fatalf("typed metadata shape: %v", err)
	}
	untyped := *typed
	untyped.V, untyped.Type = 0, ""
	untyped.Sources = []MemorySource{{Workspace: "/work", RunID: "R1", Sequence: 1, SHA256: typedDigest, Speaker: "owner"}}
	if err := untyped.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an untyped note carried a speaker: %v", err)
	}
	held := *typed
	held.V, held.Type, held.State = 0, "", "held"
	if err := held.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an untyped note was held: %v", err)
	}
}

func TestOwnerInputSpansStayInsideTheirText(t *testing.T) {
	text := "붙여넣기: abc"
	ok := &OwnerInput{Pasted: []TextSpan{{Start: 6, End: 9}}}
	if err := ok.Validate(text); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []*OwnerInput{
		{Pasted: []TextSpan{{Start: 6, End: 10}}},
		{Pasted: []TextSpan{{Start: 3, End: 3}}},
		{Pasted: []TextSpan{{Start: -1, End: 2}}},
		{Pasted: make([]TextSpan, MaxPastedSpans+1)},
	} {
		if err := bad.Validate(text); !errors.Is(err, ErrInvalid) {
			t.Errorf("owner input %+v was accepted", bad)
		}
	}
	request := Request{RequestID: "r", Provider: "openai", Auth: "oauth", Model: "gpt", Prompt: text, Workspace: "/work", Mode: "work",
		OwnerInput: &OwnerInput{Pasted: []TextSpan{{Start: 6, End: 10}}}}
	if err := request.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a run request with an outside span: %v", err)
	}
	if err := (Instruction{RequestID: "i", Text: "abc", OwnerInput: &OwnerInput{Pasted: []TextSpan{{Start: 0, End: 4}}}}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an instruction with an outside span: %v", err)
	}
	note := GoalChange{RequestID: "n", ExpectedControl: 1, Action: "note", Reason: "abc", OwnerInput: &OwnerInput{}}
	if err := note.Validate(); err != nil {
		t.Fatalf("a typed goal note: %v", err)
	}
	note.Action = "pause"
	if err := note.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner input on a pause: %v", err)
	}
	encoded, _ := json.Marshal(Request{RequestID: "r"})
	if strings.Contains(string(encoded), "owner_input") {
		t.Fatal("an unmarked request names owner_input")
	}
}

func TestMemoryDecisionStatusesAndNoticeLine(t *testing.T) {
	raw := `{"run_id":"X1","items":[` +
		`{"index":0,"op":"add","status":"adopted"},{"index":1,"op":"revise","status":"adopted"},` +
		`{"index":2,"op":"merge","status":"adopted","retracted":[{"scope":"user","id":"fact-old"}]},` +
		`{"index":3,"op":"retract","status":"adopted"},{"index":4,"op":"add","status":"held"},` +
		`{"index":5,"op":"revise","status":"unresolved"},{"index":6,"op":"add","status":"rejected","reason":"secret_in_quote","rule":"C5"}]}`
	var decision MemoryDecision
	if err := json.Unmarshal([]byte(raw), &decision); err != nil {
		t.Fatal(err)
	}
	counts := CountMemoryDecision(decision)
	if counts != (MemoryChangeCounts{Added: 1, Corrected: 2, Retracted: 1, Unresolved: 1}) ||
		counts.Line() != "memory +1 · corrected 2 · retracted 1 · unresolved 1" || (MemoryChangeCounts{}).Line() != "" {
		t.Fatalf("notice counts: %+v %q", counts, counts.Line())
	}
	for _, bad := range []string{
		`{"run_id":"X1","items":[{"index":0,"status":"maybe"}]}`,
		`{"run_id":"X1","items":[{"index":0,"status":"rejected"}]}`,
		`{"run_id":"X1","items":[{"index":0,"status":"held"},{"index":0,"status":"held"}]}`,
		`{"run_id":"","items":[]}`,
	} {
		if err := json.Unmarshal([]byte(bad), new(MemoryDecision)); !errors.Is(err, ErrProtocol) {
			t.Errorf("decision %s was accepted: %v", bad, err)
		}
	}
}

func TestMemoryDecisionPresumedCountsOnceAndOnlyWhenConfirmed(t *testing.T) {
	const confirmed = `{"run_id":"X9","counts":{"presumed":1,"future":2},"items":[` +
		`{"index":0,"op":"revise","key":{"scope":"user","id":"preference-tables"},"status":"adopted",` +
		`"presumed":{"revision":44,"sessions":["R7K2QX","R9M4TB"],"confirmed_in":"R9M4TB","evidence":[` +
		`{"session":"R9M4TB","said":"2026-11-12T09:05:40Z","source":{"workspace":"/work","run_id":"R9M4TB","sequence":3,` +
		`"sha256":"` + memoryDigest + `","quote":"이번에도 표가 낫다","start":0,"end":10,"speaker":"owner"}}]}},` +
		`{"index":1,"op":"add","status":"adopted"}]}`
	var decision MemoryDecision
	if err := json.Unmarshal([]byte(confirmed), &decision); err != nil {
		t.Fatal(err)
	}
	presumed := decision.Items[0].Presumed
	if decision.Counts.Presumed != 1 || presumed == nil || presumed.Revision != 44 || presumed.ConfirmedIn != "R9M4TB" ||
		len(presumed.Evidence) != 1 || presumed.Evidence[0].Source.Quote != "이번에도 표가 낫다" {
		t.Fatalf("presumed fields: %+v %+v", decision.Counts, presumed)
	}
	if raw, err := json.Marshal(decision); err != nil || string(raw) != confirmed {
		t.Fatalf("the decision lost its original bytes: %s %v", raw, err)
	}
	counts := CountMemoryDecision(decision)
	if counts != (MemoryChangeCounts{Added: 1, Corrected: 1, Presumed: 1}) || counts.Line() != "memory +1 · corrected 1 · presumed 1 in use" {
		t.Fatalf("presumed notice: %+v %q", counts, counts.Line())
	}
	for _, raw := range []string{
		`{"run_id":"X9","counts":{"presumed":0},"items":[{"index":0,"op":"add","status":"held"}]}`,
		`{"run_id":"X9","items":[{"index":0,"op":"add","status":"held"}]}`,
	} {
		var held MemoryDecision
		if err := json.Unmarshal([]byte(raw), &held); err != nil {
			t.Fatal(err)
		}
		if c := CountMemoryDecision(held); c != (MemoryChangeCounts{}) || c.Line() != "" {
			t.Fatalf("%s counted %+v %q", raw, c, c.Line())
		}
	}
	for _, bad := range []string{
		`{"run_id":"X9","counts":{"presumed":2},"items":[{"index":0,"op":"add","status":"adopted"}]}`,
		`{"run_id":"X9","counts":{"presumed":-1},"items":[]}`,
		`{"run_id":"X9","items":[{"index":0,"op":"add","status":"held","presumed":{"revision":3}}]}`,
		`{"run_id":"X9","items":[{"index":0,"op":"add","status":"adopted","presumed":{"revision":0}}]}`,
	} {
		if err := json.Unmarshal([]byte(bad), new(MemoryDecision)); !errors.Is(err, ErrProtocol) {
			t.Errorf("decision %s was accepted: %v", bad, err)
		}
	}
}

const memoryDigest = "9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e"

func TestMemoryEndLineJoinsEveryCountInOneOrder(t *testing.T) {
	all := MemoryEndCounts{Added: 1, Corrected: 2, Retracted: 3, Restored: 4, Erased: 5, Unresolved: 6, Presumed: 7}
	for _, tc := range []struct {
		parts []MemoryEndCounts
		want  string
	}{
		{[]MemoryEndCounts{all}, "memory +1 · corrected 2 · retracted 3 · restored 4 · erased 5 · unresolved 6 · presumed 7 in use"},
		{[]MemoryEndCounts{MemoryRequestResult{Retracted: 1}.End(), {Erased: 1}}, "memory retracted 1 · erased 1"},
		{[]MemoryEndCounts{{Erased: 1}}, "memory erased 1"},
		{[]MemoryEndCounts{MemoryChangeCounts{Added: 1, Retracted: 1, Presumed: 1}.End(), MemoryRequestResult{Retracted: 1, Restored: 1}.End()},
			"memory +1 · retracted 2 · restored 1 · presumed 1 in use"},
		{[]MemoryEndCounts{{Presumed: 2}}, "memory presumed 2 in use"},
		{[]MemoryEndCounts{{}, MemoryChangeCounts{}.End(), MemoryRequestResult{}.End()}, ""},
		{nil, ""},
	} {
		if got := MemoryEndLine(tc.parts...); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.parts, got, tc.want)
		}
	}
	change := MemoryChangeCounts{Added: 2, Corrected: 1, Unresolved: 1}
	if change.Line() != MemoryEndLine(change.End()) || change.Line() != "memory +2 · corrected 1 · unresolved 1" ||
		change.Add(MemoryChangeCounts{Presumed: 1}).Presumed != 1 {
		t.Fatalf("the extraction notice left the end line: %q", change.Line())
	}
}

func TestMemoryInstructionsTurnPresumptionsIntoReviseAndRetract(t *testing.T) {
	for name, text := range map[string]string{"extraction": MemoryExtractionInstructions(), "goal": GoalAARInstructions("workspace")} {
		for _, want := range []string{
			`A record marked "presumption":"held" is an inferred preference or lesson seen once and not yet confirmed: ` +
				`when the user's words show it again, revise that record by name and cite the new owner words instead of adding another record.`,
			`When the user's words contradict a presumption, "held" or "in use", retract it and cite those words.`,
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s instructions lack %q", name, want)
			}
		}
	}
}

func TestMemoryExtractionEnvelopeLeavesItemsToTheEngine(t *testing.T) {
	proposal := MemoryExtractionProposal{Version: 2, Changes: []MemoryExtractionChange{{Op: "add", Type: "boundary",
		Name: "boundary-no-deploy", Scope: "workspace", Kind: "explicit", Content: "다음 주까지는 배포하지 마", Until: "다음 주까지",
		Reason: "Deployment is paused", Sources: []MemoryExtractionSource{{RunID: "R7", Sequence: 9, End: 14}}}}}
	text := proposal.String()
	if MemoryProposalVersionOf(text) != 2 || CheckMemoryExtractionEnvelope(text) != nil || strings.Contains(text, `\u003c`) {
		t.Fatalf("a valid proposal was refused: %s", text)
	}
	if err := CheckMemoryExtractionEnvelope(`{"version":2,"changes":[{"op":"add","uid":"m-x"}]}`); err != nil {
		t.Fatalf("the client was stricter than the engine about an item: %v", err)
	}
	for _, bad := range []string{`{"version":1,"changes":[]}`, `{"version":2}`, `{"version":2,"changes":[]} {}`,
		`{"version":2,"changes":[` + strings.Repeat(`{},`, 8) + `{}]}`, "```json\n{}\n```"} {
		if err := CheckMemoryExtractionEnvelope(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("envelope %q was accepted", bad)
		}
	}
	if !MemoryExtractionRequestID(MemoryExtractionPrefix+"ABC") || MemoryExtractionRequestID("run-1") {
		t.Fatal("extraction request IDs are not recognized")
	}
	if !strings.Contains(MemoryExtractionInstructions(), `"version":2`) || !strings.Contains(GoalAARInstructions("workspace"), `"version":2`) {
		t.Fatal("instructions do not ask for a version-2 proposal")
	}
}
