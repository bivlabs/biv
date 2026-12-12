package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAdmissionReceiptCarriesTheRouteReport(t *testing.T) {
	route := &RouteReport{Asked: "openai", Why: "both_stopped", Choices: []string{"change_plan"}}
	f := &Error{Code: CodeBiv, Data: &ErrorData{Kind: "limit.plan_window_used", Message: "words", Route: route}}
	out, ok := AdmissionReceipt(f, "thread")
	if !ok || out.Outcome != RunLimit || out.Route != route || out.Report != "words" {
		t.Fatalf("%+v", out)
	}
	for _, v := range []any{RunReceipt{Outcome: RunDone}, ErrorData{Kind: "x"}, ItemDetail{}} {
		b, err := json.Marshal(v)
		if err != nil || strings.Contains(string(b), `"route"`) {
			t.Fatalf("%s %v", b, err)
		}
	}
}
