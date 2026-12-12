package service_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func correctionLimitLine(t *testing.T, f correctionLife, run core.Run) (memory.BundleLine, string) {
	t.Helper()
	for _, in := range voiceCalls(f.memoryLife, run.ID) {
		for raw := range strings.SplitSeq(in.System, "\n") {
			var line memory.BundleLine
			if json.Unmarshal([]byte(raw), &line) == nil && line.Name == correctionID {
				return line, raw
			}
		}
	}
	return memory.BundleLine{}, ""
}

func TestMemoryCorrectionLimitReachesLaterTurn(t *testing.T) {
	for _, tc := range []struct{ lang, first, second, earlier, latest string }{
		{"ko", correctionPrompt, correctionNewer, correctionQuote, correctionLatest},
		{"en", "No, use dates in full.", "No:  Write dates out!  Please.", "use dates in full.", " Write dates out! "},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			f := newCorrectionLife(t)
			first, _ := f.turnIn(t, f.thread, tc.first)
			second, _ := f.turnIn(t, f.newThread(t), tc.second)
			entry, ok := f.correctionEntry(t, memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID})
			if !ok || !entry.Metadata.Presumed() || len(entry.Metadata.Sources) != 2 || first.SessionID == second.SessionID {
				t.Fatalf("correction not learned across two sessions: %+v", entry)
			}
			f.correctionRecalled(t)
			f.correctionRecalled(t)
			later, _ := f.turnIn(t, f.newThread(t), tc.second)
			brief := f.correctionRecalled(t)["date-format"]
			if brief != memory.CorrectionLimitReason+": "+tc.latest {
				t.Errorf("brief correction=%q", brief)
			}
			line, raw := correctionLimitLine(t, f, later)
			t.Logf("content=%q detail=%q sources=%q line=%s brief=%q", entry.Content, entry.Metadata.Detail, entry.Metadata.OwnerQuotes(), raw, brief)
			if entry.Content != tc.latest || entry.Metadata.Detail != correctionRule || !slices.Equal(entry.Metadata.OwnerQuotes(), []string{tc.latest, tc.earlier}) {
				t.Errorf("stored content=%q detail=%q sources=%q", entry.Content, entry.Metadata.Detail, entry.Metadata.OwnerQuotes())
			}
			if line.Text != tc.latest || line.Basis != "user_set_limit" || line.Scope != "workspace" || !slices.Equal(line.Evidence, []string{tc.latest, tc.earlier}) {
				t.Errorf("later turn: %s", raw)
			}
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			f.ws = other
			outside, _ := f.turnIn(t, f.newThread(t), "prepare a report")
			if _, raw := correctionLimitLine(t, f, outside); raw != "" || outside.Request.Workspace != other {
				t.Fatalf("other project: %s", raw)
			}
		})
	}
}
