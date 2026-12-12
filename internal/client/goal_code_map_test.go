package client

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalRunsNameTheCodeMapOnlyWhenTheTemplateHasIt(t *testing.T) {
	for _, codeMap := range []bool{false, true} {
		f := newGoalFixture(t, true)
		f.goal.Spec.Template.CodeMap = codeMap
		request, err := goalRequest(f.goal, "plan", "Inspect only.", "Task")
		if err != nil {
			t.Fatal(err)
		}
		if request.CodeMap != codeMap || strings.Contains(request.Instructions, protocol.CodeMapInstructions()) != codeMap {
			t.Fatalf("template code_map %v: request code_map %v, instructions %q", codeMap, request.CodeMap, request.Instructions)
		}
	}
}
