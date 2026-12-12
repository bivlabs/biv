package protocol

import (
	"errors"
	"testing"
)

func TestParseLeadBlockReadsHowALeadTurnEnds(t *testing.T) {
	block := func(body string) string { return "Batch 1 is reviewed.\n" + RelayLeadFence + "\n" + body + "\n```" }
	for _, tc := range []struct {
		name, text string
		want       LeadBlock
	}{
		{"check", block(`{"status":"check","step":"verify"}`), LeadBlock{Status: "check", Step: "verify"}},
		{"done", block(`{"status":"done"}`), LeadBlock{Status: "done"}},
		{"ask", block(`{"status":"ask","question":"Which flag name?"}`), LeadBlock{Status: "ask", Question: "Which flag name?"}},
		{"continue", block(`{"status":"continue"}`), LeadBlock{Status: "continue"}},
		{"the last block", block(`{"status":"continue"}`) + "\n" + block(`{"status":"done"}`), LeadBlock{Status: "done"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseLeadBlock(tc.text); err != nil || got != tc.want {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
	for _, tc := range []struct{ name, text string }{
		{"no block", "Batch 1 is reviewed."},
		{"unclosed", RelayLeadFence + "\n" + `{"status":"done"}`},
		{"not JSON", block(`done`)},
		{"unknown field", block(`{"status":"done","build_run":"run-1"}`)},
		{"check without a step", block(`{"status":"check","step":" "}`)},
		{"check with a question", block(`{"status":"check","step":"verify","question":"Now?"}`)},
		{"done with a step", block(`{"status":"done","step":"verify"}`)},
		{"done with a question", block(`{"status":"done","question":"Ship it?"}`)},
		{"ask without a question", block(`{"status":"ask","question":"  "}`)},
		{"continue with a question", block(`{"status":"continue","question":"Why?"}`)},
		{"other status", block(`{"status":"stop"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseLeadBlock(tc.text); !errors.Is(err, ErrPlan) {
				t.Fatalf("accepted %+v %v", got, err)
			}
		})
	}
}
