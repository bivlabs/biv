package protocol

import (
	"maps"
	"strconv"
	"strings"
	"testing"
)

func TestRunTaskSlotsNameBuildAndTheWorkSlotsTheEngineSets(t *testing.T) {
	got := RunTaskSlots([]string{"plan", "work", "frontend", "review", "light", "consult"})
	if want := map[string]int{"work": 0, "frontend": 0, "review": 0}; !maps.Equal(got, want) {
		t.Fatalf("slots %v", got)
	}
	if got := RunTaskSlots([]string{"plan", "frontend", "review"}); got != nil {
		t.Fatalf("slots without build: %v", got)
	}
	guide := RunTaskSlotInstructions([]string{"work", "frontend", "review"})
	for _, name := range []string{"work", "frontend", "review", "engineering", "research", "explore", "light", "consult"} {
		listed := name == "work" || name == "frontend" || name == "review"
		if strings.Contains(guide, strconv.Quote(name)) != listed {
			t.Fatalf("%q named %v, listed %v", name, !listed, listed)
		}
	}
}
