package removal_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/removal"
)

func marksFile(t *testing.T, lines ...string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "removed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "removed", "marks.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMarksSkipALineThisVersionCannotRead(t *testing.T) {
	dir := marksFile(t,
		`{"v":1,"thread":"kept","workspace":"/w","state":"marked","at":"2026-03-02T09:00:00Z"}`,
		`{"v":1,"thread":"damaged","workspace":"/w","state":"marked","at":"2026-03-02T09:00:00Z"}`,
		`{"v":1,"thread":"damaged","workspace":"/w","state":"ma\u0000rked","at":"2026-03-02T09:01:00Z"}`,
		`{"v":1,"thread":"later","workspace":"/w","state":"marked","at":"2026-03-02T09:00:00Z"}`,
		`{"v":2,"thread":"later","workspace":"/w","state":"archived","at":"2026-03-02T09:02:00Z"}`,
	)
	var skipped []error
	marks, err := removal.OpenMarks(dir, func(err error) { skipped = append(skipped, err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := marks.Close(); err != nil {
			t.Error(err)
		}
	})
	if len(skipped) != 2 {
		t.Fatalf("skipped %v", skipped)
	}
	for thread, want := range map[string]bool{"kept": true, "damaged": false, "later": false} {
		if _, marked := marks.Marked(thread); marked != want {
			t.Errorf("%s marked %v", thread, marked)
		}
	}
	holding := marks.Holding()
	if len(holding) != 1 || holding[0].Thread != "kept" {
		t.Fatalf("holding %+v", holding)
	}
	if err := marks.Append(removal.Mark{Version: 1, Thread: "later", Workspace: "/w", State: removal.LeaveMarked, At: holding[0].At}); err != nil {
		t.Fatal(err)
	}
	if _, marked := marks.Marked("later"); !marked {
		t.Fatal("a mark this version wrote after a skipped one does not hold")
	}
}

func TestMarksRefuseALineThatIsNotJSON(t *testing.T) {
	dir := marksFile(t, `{"v":1,"thread":"kept","workspace":"/w","state":"marked","at":"2026-03-02T09:00:00Z"}`, `not json`)
	if marks, err := removal.OpenMarks(dir, nil); err == nil {
		marks.Close()
		t.Fatal("opened marks with a line that is not JSON")
	}
}
