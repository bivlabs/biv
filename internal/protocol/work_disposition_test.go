package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestWorkDispositionRequestReadsExactResumeOrRejectsIt(t *testing.T) {
	var request Request
	if err := json.Unmarshal([]byte(`{"work_disposition":null}`), &request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ordinary Request decode accepted null negotiation: %v", err)
	}
	hash := strings.Repeat("a", 64)
	ref := `{"run_id":"original","receipt_sequence":7,"receipt_sha256":"` + hash + `","item_index":0}`
	field := `"work_disposition":{"version":1,"resume":` + ref + `}`
	read := func(field string) (*WorkDispositionRequest, error) {
		return WorkDispositionInRequest([]byte(`{"mode":"plan","client_id":"caller",` + field + `}`))
	}
	if got, err := read(field); err != nil || got == nil || got.Resume == nil || *got.Resume != (PendingRef{"original", 7, hash, 0}) {
		t.Fatalf("original ref: %+v, %v", got, err)
	}
	for _, bad := range []string{
		`"work_disposition":null`, `"work_disposition":{"version":1,"resume":null}`, field + `,` + field,
		strings.Replace(field, `"version":1`, `"version":2`, 1), strings.Replace(field, `"version":1`, `"Version":1`, 1),
		strings.Replace(field, `"version":1`, `"version":1,"scope":"all"`, 1),
		strings.Replace(field, `"item_index":0`, `"item_index":null`, 1), strings.Replace(field, `,"item_index":0`, "", 1),
		strings.Replace(field, `"item_index":0`, `"item_index":16`, 1),
		strings.Replace(field, `"item_index":0`, `"item_index":0,"next":1`, 1), strings.Replace(field, `"item_index":0`, `"item_index":0,"item_index":1`, 1),
		strings.Replace(field, "original", "../original", 1), strings.Replace(field, hash, strings.ToUpper(hash), 1),
		field + `,"fork":{"run_id":"original","sequence":1}`, field + `,"import":{}`, field + `,"memory_extraction":{}`,
	} {
		if got, err := read(bad); err == nil || got != nil {
			t.Errorf("accepted ambiguous request %s: %+v", bad, got)
		}
	}
}

func TestWorkDispositionBindsTheOriginalFinalWithoutChangingTheAudit(t *testing.T) {
	finalRaw := `{ "sequence":8, "run_id":"r","kind":"message","message":{"role":"assistant","content":"🌱 Done aaab","native":{"future":"<&>"}}}`
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(finalRaw)))
	ev := func(raw string) Event {
		t.Helper()
		var e Event
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	final := ev(finalRaw)
	request := &WorkDispositionRequest{Version: 1, Resume: &PendingRef{"source", 5, strings.Repeat("a", 64), 0}}
	claim := `{"version":1,"origin":"model","final":{"run_id":"r","sequence":8,"sha256":"` + hash + `"},"kind":"completed","summary":{"text":"Done","start":2,"end":6},"remaining":[],"decisions":[],"evidence":[],"resolves":{"item":{"run_id":"source","receipt_sequence":5,"receipt_sha256":"` + request.Resume.ReceiptSHA256 + `","item_index":0},"statement":{"text":"Done","start":2,"end":6}}}`
	record := func(claim string) Event {
		return ev(`{"run_id":"r","sequence":9,"kind":"completion_audit","audit":{"findings":[{"kind":"placeholder","file":"keep"}],"problems":["keep"],"work_disposition":` + claim + `},"future":{"value":4}}`)
	}
	check := func(t *testing.T, claim string, req *WorkDispositionRequest, decodeOK, bound bool) {
		t.Helper()
		event := record(claim)
		a, err := DecodeCompletionAudit(event)
		if err != nil || len(a.Findings) != 1 || a.Findings[0].File != "keep" || len(a.Problems) != 1 || a.Problems[0] != "keep" || (a.WorkDisposition != nil) != decodeOK {
			t.Fatalf("lost audit or admitted bad claim: %+v, %v", a, err)
		}
		w, err := DecodeWorkDisposition(event)
		if (err == nil) != decodeOK || (w != nil) != decodeOK {
			t.Fatalf("unexpected claim decode: %+v, %v", w, err)
		}
		if decodeOK && (w.ValidateFinal(final, req) == nil) != bound {
			t.Fatalf("wrong final binding %t for %s", !bound, claim)
		}
		raw, err := final.MarshalJSON()
		if err != nil || string(raw) != finalRaw {
			t.Fatalf("final changed: %s, %v", raw, err)
		}
		raw, err = event.MarshalJSON()
		if err != nil || !strings.Contains(string(raw), `"work_disposition":`+claim) || !strings.Contains(string(raw), `"future":{"value":4}`) {
			t.Fatalf("lost raw event fields: %s, %v", raw, err)
		}
	}
	check(t, claim, request, true, true)
	check(t, claim, nil, true, false)
	wrong := *request.Resume
	wrong.ItemIndex = 1
	check(t, claim, &WorkDispositionRequest{Version: 1, Resume: &wrong}, true, false)
	for _, tc := range []struct {
		from, to string
		decoded  bool
	}{
		{`"origin":"model"`, `"origin":"user"`, false}, {`"run_id":"r"`, `"run_id":"other"`, false},
		{`"sequence":8`, `"sequence":9`, false}, {`"sequence":8`, `"sequence":7`, true},
		{hash, strings.Repeat("0", 64), true}, {`"text":"Done","start":2,"end":6`, `"text":"Done","start":5,"end":9`, true},
		{`"text":"Done","start":2,"end":6`, `"text":"aa","start":7,"end":9`, true},
		{`"text":"Done"`, `"text":"Done","future":true`, false}, {`"start":2,`, "", false},
		{`"evidence":[]`, `"evidence":null`, false}, {`"kind":"completed"`, `"kind":"partial"`, false},
		{`"kind":"completed"`, `"kind":"answered","kind":"completed"`, false},
	} {
		t.Run(tc.to, func(t *testing.T) { check(t, strings.Replace(claim, tc.from, tc.to, 1), request, tc.decoded, false) })
	}
	check(t, "17", request, false, false)
}

func TestWorkDispositionRequiresCoherentSourceReferences(t *testing.T) {
	h := strings.Repeat("1", 64)
	ref := func(run string, n int) string {
		return fmt.Sprintf(`{"run_id":%q,"sequence":%d,"sha256":%q}`, run, n, h)
	}
	question := `{"source":"question_answer","ref":` + ref("r", 5) + `,"text":"Go","start":0,"end":2,"field":"choice_label","provenance":"controlling_caller","question":` + ref("r", 3) + `,"tool_call_id":"ask","choice_id":"go"}`
	file := `{"ref":` + ref("child", 4) + `,"tool_call_id":"write","kind":"file_write","outcome":"applied","started":` + ref("child", 3) + `}`
	resolves := `"resolves":{"item":{"run_id":"orig","receipt_sequence":6,"receipt_sha256":"` + h + `","item_index":0},"statement":{"text":"ok","start":0,"end":2}}`
	resolution := `"resolution":{"state":"reported_resolved","blockers":[],"repairs":[],"through":[` + ref("orig", 8) + `,` + ref("r", 10) + `]}`
	sample := `{"run_id":"r","sequence":11,"kind":"completion_audit","audit":{"findings":[],"work_disposition":{"version":1,"origin":"model","final":` + ref("r", 10) + `,"kind":"answered","summary":{"text":"ok","start":0,"end":2},"remaining":[],"decisions":[` + question + `],"evidence":[` + file + `],` + resolves + `,` + resolution + `}}}`
	read := func(s string) error {
		var e Event
		if err := json.Unmarshal([]byte(s), &e); err != nil {
			t.Fatal(err)
		}
		_, err := DecodeWorkDisposition(e)
		return err
	}
	if err := read(sample); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ from, to string }{
		{ref("r", 5), ref("other", 5)}, {ref("r", 3), ref("r", 5)}, {`"choice_label"`, `"text"`}, {`"controlling_caller"`, `"owner_screen_declaration"`},
		{ref("child", 3), ref("other", 3)}, {ref("child", 3), ref("child", 4)}, {`"applied"`, `"succeeded"`}, {`"tool_call_id":"write"`, `"exit_code":0,"tool_call_id":"write"`},
		{`"blockers":[]`, `"blockers":[{"code":"purpose_unconfirmed","refs":[]}]`},
		{`"through":[` + ref("orig", 8) + `,` + ref("r", 10), `"through":[` + ref("r", 9)},
		{`"repairs":[]`, `"repairs":[{"kind":"file_state","earlier":` + ref("r", 6) + `,"later":` + ref("r", 5) + `}]`},
	} {
		if err := read(strings.Replace(sample, tc.from, tc.to, 1)); !errors.Is(err, ErrProtocol) {
			t.Errorf("accepted conflicting reference %s -> %s: %v", tc.from, tc.to, err)
		}
	}
}
