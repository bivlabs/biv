package protocol

import (
	"slices"
	"strings"
	"testing"
)

func TestBrowserDefaultsFollowTheModeAndGrants(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     string
		exec     bool
		modes    []string
		caller   string
		maxReads int
	}{
		{"plan reads public pages", "plan", false, []string{"search", "fresh"}, "plan", PlanBrowserReads},
		{"build with exec opens its dev server", "work", true, []string{"search", "fresh", "local", "dev"}, "work", WorkBrowserReads},
		{"build without exec renders files only", "work", false, []string{"search", "fresh", "local"}, "work", WorkBrowserReads},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DefaultBrowser(tc.mode, tc.exec)
			if got == nil || !slices.Equal(got.Modes, tc.modes) || got.Caller != tc.caller ||
				got.MaxReads != tc.maxReads || got.Priority != "interactive" || got.Profile != "" || got.Allows("profile") {
				t.Fatalf("default selection %+v, want modes %v caller %s reads %d", got, tc.modes, tc.caller, tc.maxReads)
			}
			request := Request{RequestID: "defaults", Provider: "openai", Auth: "oauth", Model: "fixture", Prompt: "task",
				Workspace: "/work", Mode: tc.mode, AllowExec: tc.exec, Browser: got}
			if err := request.Validate(); err != nil {
				t.Fatalf("the default selection is not a valid request: %v", err)
			}
		})
	}
}

func TestBrowserInstructionsFollowTheSelection(t *testing.T) {
	base := ApplicationInstructions("work")
	read, build, dev, report := browserReadInstructions, browserWorkInstructions, browserDevInstructions, browserReportInstructions
	for _, tc := range []struct {
		name       string
		mode       string
		exec       bool
		explicit   *BrowserPolicy
		paragraphs []string
		want       []string
		absent     []string
	}{
		{"plan reads", "plan", false, nil, []string{read},
			[]string{"browser_snapshot", "browser_find", "browser_text", "browser_wait"},
			[]string{"browser_act", "browser_console", "process_start", "region"}},
		{"build with exec runs the QA loop", "work", true, nil, []string{read, build, dev, report},
			[]string{"browser_snapshot", "browser_screenshot", "region", "dark", "process_start", "browser_act", "browser_console",
				"browser_layout", "browser_contrast", "browser_baseline", "browser_motion"}, nil},
		{"build without exec checks rendered files", "work", false, nil, []string{read, build, report},
			[]string{"browser_snapshot", "browser_screenshot", "region", "dark"},
			[]string{"process_start", "browser_act", "browser_console"}},
		{"explicit search only has no page", "work", true, &BrowserPolicy{Caller: "biv", Modes: []string{"search"}, MaxReads: 4, Priority: "interactive"},
			nil, nil, []string{"browser_snapshot"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := Request{Mode: tc.mode, AllowExec: tc.exec, Instructions: base, Browser: tc.explicit}
			ApplyBrowserDefaults(&request)
			added, ok := strings.CutPrefix(request.Instructions, base)
			if !ok {
				t.Fatalf("the application instructions changed: %q", request.Instructions)
			}
			if want := strings.Join(tc.paragraphs, ""); added != want {
				t.Fatalf("browser policy paragraphs differ:\n got %q\nwant %q", added, want)
			}
			if tc.explicit != nil && request.Browser != tc.explicit {
				t.Fatalf("an explicit selection was replaced: %+v", request.Browser)
			}
			for _, tool := range tc.want {
				if !strings.Contains(added, tool) {
					t.Errorf("policy lacks %s: %q", tool, added)
				}
			}
			for _, tool := range tc.absent {
				if strings.Contains(added, tool) {
					t.Errorf("policy names %s it cannot use: %q", tool, added)
				}
			}
		})
	}
}
