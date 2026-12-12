package turnpolicy

import (
	"slices"
	"strings"
	"testing"
)

func TestInteractiveDefaults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		grants Grants
		first  bool
		reads  int
		memory string
		modes  []string
		ceil   int
	}{
		{"read only", Grants{}, true, 2, "", []string{"search", "fresh"}, 2},
		{"exec only", Grants{Exec: true, ReadUserMemory: true}, false, 4, "user", []string{"search", "fresh"}, 12},
		{"write only", Grants{Write: true, ReadWorkspaceMemory: true}, false, 4, "workspace", []string{"search", "fresh", "local"}, 12},
		{"write and exec", Grants{Write: true, Exec: true, ReadUserMemory: true, ReadWorkspaceMemory: true}, true, 8, "all", []string{"search", "fresh", "local", "dev"}, 24},
		{"waived", Grants{Write: true, Exec: true, ReadWorkspaceMemory: true}, false, 0, "workspace", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := Interactive(tc.grants, tc.first, tc.reads)
			if opts.WorkDispositionVersion != 1 || opts.LoopVersion != 1 || opts.ObserveWorkspace != tc.first ||
				opts.MemoryScope != tc.memory || opts.Research != (tc.reads > 0) || opts.Reads != tc.reads {
				t.Fatalf("unexpected options: %+v", opts)
			}
			if tc.modes == nil {
				if opts.Browser != nil {
					t.Fatalf("waived turn offers browser: %+v", opts.Browser)
				}
				return
			}
			p := opts.Browser
			if p == nil || p.MaxReads != tc.ceil || p.Priority != "interactive" || !slices.Equal(p.Modes, tc.modes) {
				t.Fatalf("unexpected browser selection: %+v", p)
			}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInteractiveInstructionSections(t *testing.T) {
	text := Interactive(Grants{}, true, 4).Instructions
	var headings []string
	for section := range strings.SplitSeq(text, "\n\n") {
		heading, body, ok := strings.Cut(section, "\n")
		if !ok || strings.TrimSpace(body) == "" {
			t.Fatalf("missing section body: %q", section)
		}
		headings = append(headings, heading)
	}
	if !slices.Equal(headings, []string{"Intent:", "Plan:", "Research:", "Verification:", "Report:", "Voice:"}) {
		t.Fatalf("interactive sections: %v", headings)
	}
}
