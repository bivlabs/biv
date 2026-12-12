package printturn

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/protocol"
)

func TestPrintCountsPicturesNotSent(t *testing.T) {
	receipt := protocol.TurnReceipt{RunReceipt: protocol.RunReceipt{Outcome: "done", Report: "done"}, PicturesKept: 2}
	var plain, kept, wire bytes.Buffer
	if err := Text(&plain, protocol.TurnReceipt{RunReceipt: receipt.RunReceipt}); err != nil {
		t.Fatal(err)
	}
	if err := Text(&kept, receipt); err != nil {
		t.Fatal(err)
	}
	if err := JSON(&wire, receipt); err != nil {
		t.Fatal(err)
	}
	var object struct {
		PicturesKept int `json:"pictures_kept"`
	}
	if err := json.Unmarshal(wire.Bytes(), &object); err != nil || object.PicturesKept != 2 {
		t.Fatalf("JSON %q: %v", wire.String(), err)
	}
	if !strings.HasPrefix(kept.String(), plain.String()) || strings.Count(kept.String(), "\n") != strings.Count(plain.String(), "\n")+2 ||
		!strings.Contains(kept.String(), "2") || ExitCode(receipt.Outcome) != 0 {
		t.Fatalf("text %q after %q", kept.String(), plain.String())
	}
}

func TestPrintOutputContract(t *testing.T) {
	const marker = "fixture-result-17"
	const secret = "fixture-private-19"
	log := []byte("credential=" + secret + "\nreport=" + marker)
	for _, tc := range []struct {
		outcome protocol.RunOutcome
		exit    int
	}{
		{"done", 0}, {"failed", 1}, {"needs_answer", 2}, {"needs_owner", 3}, {"denied", 7},
		{"limit", 4}, {"sign_in_required", 5}, {"empty", 6}, {"cancelled", 130},
	} {
		t.Run(string(tc.outcome), func(t *testing.T) {
			receipt := protocol.TurnReceipt{RunReceipt: protocol.RunReceipt{Outcome: tc.outcome, Report: "first line\n" + marker}}
			var text, wire, diag bytes.Buffer
			if err := Text(&text, receipt); err != nil {
				t.Fatal(err)
			}
			if err := JSON(&wire, receipt); err != nil {
				t.Fatal(err)
			}
			if err := Diagnostics(nil, receipt, log); err != nil {
				t.Fatal(err)
			}
			if err := Diagnostics(&diag, receipt, log); err != nil {
				t.Fatal(err)
			}
			if got := ExitCode(receipt.Outcome); got != tc.exit {
				t.Errorf("exit = %d, want %d", got, tc.exit)
			}
			if text.String() != receipt.Report {
				t.Errorf("text = %q, want %q", text.String(), receipt.Report)
			}
			line, newline := strings.CutSuffix(wire.String(), "\n")
			if !newline || strings.Contains(line, "\n") {
				t.Fatalf("not one JSON line: %q", wire.String())
			}
			var object map[string]string
			if err := json.Unmarshal([]byte(line), &object); err != nil {
				t.Fatal(err)
			}
			if object["outcome"] != string(tc.outcome) || object["report"] != receipt.Report {
				t.Errorf("wrong JSON receipt: %v", object)
			}
			if strings.Count(line, marker) != 1 || strings.Contains(line, secret) ||
				diag.Len() == 0 || strings.Contains(diag.String(), secret) || strings.Contains(diag.String(), marker) {
				t.Errorf("diagnostic isolation: JSON=%q diag=%q", line, diag.String())
			}
		})
	}
	if got := ExitCode("future_outcome"); got != 1 {
		t.Errorf("unknown outcome exit = %d, want 1", got)
	}
}

func TestPrintKeepsUsageInJSONAndOutOfText(t *testing.T) {
	plain := protocol.TurnReceipt{RunReceipt: protocol.RunReceipt{Outcome: protocol.RunDone, Report: "done"}}
	var text, wire bytes.Buffer
	if err := Text(&text, plain); err != nil {
		t.Fatal(err)
	}
	if err := JSON(&wire, plain); err != nil {
		t.Fatal(err)
	}
	if text.String() != "done" || wire.String() != `{"outcome":"done","report":"done"}`+"\n" {
		t.Fatalf("a receipt without either changed: %q %q", text.String(), wire.String())
	}
	twelve, three, four, five := int64(12), int64(3), int64(4), int64(5)
	both := plain
	both.ToolsNotOffered = []string{"mcp__svc__lookup"}
	both.Usage = &protocol.UsageSplit{Billing: "unmeasured", HelperRuns: 2,
		Lead:    protocol.UsageTokens{TotalInput: protocol.UsageCounter{Value: &twelve, Reported: 1}, Output: protocol.UsageCounter{Value: &three, Reported: 1, Unreported: 1}},
		Helpers: protocol.UsageTokens{TotalInput: protocol.UsageCounter{Value: &four, Reported: 2}, Output: protocol.UsageCounter{Unreported: 2}},
		Total:   protocol.UsageTokens{TotalInput: protocol.UsageCounter{Value: &five, Reported: 3}}}
	text.Reset()
	wire.Reset()
	if err := Text(&text, both); err != nil {
		t.Fatal(err)
	}
	if err := JSON(&wire, both); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(text.String(), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "done" || !strings.HasSuffix(lines[1], "mcp__svc__lookup") {
		t.Fatalf("text %q", text.String())
	}
	only := plain
	only.Usage = both.Usage
	text.Reset()
	if err := Text(&text, only); err != nil || text.String() != "done" {
		t.Fatalf("usage alone changed the text: %q %v", text.String(), err)
	}
	var got protocol.TurnReceipt
	if err := json.Unmarshal(wire.Bytes(), &got); err != nil || !slices.Equal(got.ToolsNotOffered, both.ToolsNotOffered) || !reflect.DeepEqual(got.Usage, both.Usage) {
		t.Fatalf("json %s: %v", wire.String(), err)
	}
}
