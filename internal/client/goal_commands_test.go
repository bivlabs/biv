package client

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalCommandRuleComesOnlyWithBuildRuns(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Commands = []protocol.GoalCommandGrant{{Argv: []string{"go", "test", "./..."}, Cwd: "/work"}}
	budget := goalBudgetInstructions(f.goal)
	if prose, _, _ := strings.Cut(budget, goalBudgetHeader); strings.Contains(prose, "routine_commands") {
		t.Fatalf("the budget paragraph still reads routine_commands as a command list: %q", prose)
	}
	for _, tc := range []struct {
		mode       string
		paragraphs []string
	}{
		{"plan", nil},
		{"work", []string{protocol.GoalCommandInstructions()}},
	} {
		request, err := goalRequest(f.goal, tc.mode, "Base.", "Task")
		if err != nil {
			t.Fatal(err)
		}
		if want := "Base." + strings.Join(tc.paragraphs, "") + budget; request.Instructions != want {
			t.Fatalf("%s goal run instructions differ:\n got %q\nwant %q", tc.mode, request.Instructions, want)
		}
	}
}
