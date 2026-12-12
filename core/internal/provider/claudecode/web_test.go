package claudecode_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

func TestClaudeCodeSearchesWithItsOwnWebSearchUpToTheRunsLimit(t *testing.T) {
	if !(&claudecode.Client{}).HostsWebSearch(provider.OAuth) {
		t.Fatal("the Claude Code route must offer its hosted search")
	}
	for _, test := range []struct {
		name          string
		search        provider.WebSearch
		tools         string
		second, fetch string
	}{
		{"search only, one left", provider.WebSearch{Limit: 1}, "WebSearch", "used its 1", "not offered"},
		{"search and page reads", provider.WebSearch{Fetch: true, Limit: 3}, "WebSearch,WebFetch", "allow", "allow"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, _, seen := client(t, "web")
			search := test.search
			turn, err := c.Complete(t.Context(), provider.Input{RunID: "run-web", Model: "sonnet", WebSearch: &search,
				Messages: []provider.Message{{Role: provider.User, Content: "When did Go 1.30 ship?"}},
				Tools:    []provider.Tool{{Name: "echo", Description: "Returns its text.", Parameters: json.RawMessage(`{"type":"object"}`)}}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			args := seen().Args
			if i := slices.Index(args, "--tools"); i < 0 || args[i+1] != test.tools {
				t.Fatalf("Claude Code was started with %v", args)
			}
			if i := slices.Index(args, "--allowedTools"); i < 0 || args[i+1] != "mcp__biv__echo" {
				t.Fatalf("the web tools must ask the permission tool: %v", args)
			}
			answers := strings.Split(turn.Text, " | ")
			if len(answers) != 3 || !strings.Contains(answers[0], `"behavior":"allow"`) ||
				!strings.Contains(answers[0], `"updatedInput":{"query":"go release"}`) ||
				!strings.Contains(answers[1], test.second) || !strings.Contains(answers[2], test.fetch) {
				t.Fatalf("permission answers %q", answers)
			}
			if len(turn.Hosted) != 1 {
				t.Fatalf("hosted calls %+v", turn.Hosted)
			}
			hosted := turn.Hosted[0]
			if hosted.Call.ID != "toolu_w1" || hosted.Call.Name != "WebSearch" || !hosted.Call.Hosted || hosted.Failed ||
				string(hosted.Call.Arguments) != `{"query":"go release"}` || !strings.Contains(hosted.Result, "https://go.dev/doc/devel/release") {
				t.Fatalf("the search was recorded as %+v", hosted)
			}
		})
	}
}
