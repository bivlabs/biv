package runtools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestProblemReportArguments(t *testing.T) {
	words := func(n int) string {
		data, err := json.Marshal(map[string]string{"words": strings.Repeat("말", n)})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, tc := range []struct {
		name, args string
		ok         bool
	}{
		{"write_problem_report", `{}`, true},
		{"write_problem_report", words(problemReportMaxWords), true},
		{"write_problem_report", words(problemReportMaxWords + 1), false},
		{"write_problem_report", `{"turn":"run_1"}`, false},
		{"write_problem_report", `[]`, false},
		{"name_conversation", `{}`, false},
	} {
		args, err := parseProblemReport(provider.ToolCall{Name: tc.name, Arguments: json.RawMessage(tc.args)})
		if (err == nil) != tc.ok || err != nil && !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s %.40s: %v", tc.name, tc.args, err)
		}
		if tc.ok && len([]rune(args.Words)) > problemReportMaxWords {
			t.Fatalf("kept %d characters", len([]rune(args.Words)))
		}
	}
}
