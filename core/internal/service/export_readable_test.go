package service_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestExportReadableMasksTokenAndHomeInOrder(t *testing.T) {
	ctx := t.Context()
	dir, home := t.TempDir(), t.TempDir()
	ws := filepath.Join(home, "shop")
	storagecheck.OK(t, os.Mkdir(ws, 0700))
	token := "ghp" + "_" + strings.Repeat("a1B2", 9)
	wsJSON, err := json.Marshal(ws)
	storagecheck.OK(t, err)
	edits := map[string][2]string{
		"plan": {"Write one line.", "Write one line with " + token + "."},
		"work": {"The note is ready.", "The note is ready in " + ws + "/note.txt."},
	}
	journals := map[string][]byte{}
	for name, edit := range edits {
		data, err := os.ReadFile(filepath.Join("testdata", "legacy-modes", "runs", name+".jsonl"))
		storagecheck.OK(t, err)
		data = bytes.ReplaceAll(data, []byte(`"@workspace@"`), wsJSON)
		data = bytes.Replace(data, []byte(edit[0]), []byte(edit[1]), 1)
		journals[name] = data
		path := filepath.Join(dir, "runs", name+".jsonl")
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(path), 0700))
		storagecheck.OK(t, os.WriteFile(path, data, 0600))
	}
	e, err := activefixture.New(t, ctx, core.Config{Directory: dir})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	_, operator := legacyPrincipal(t)
	s := service.NewThreads(e, present.English)
	cut, err := s.Cut(ctx, operator, "notes")
	storagecheck.OK(t, err)
	var md bytes.Buffer
	whole, err := service.PrepareExport(e, cut.Runs, "notes", "markdown", &md)
	storagecheck.OK(t, err)
	storagecheck.OK(t, whole(ctx, ctx.Err))

	parts, masked, err := service.ExportReadable(ctx, s, operator, cut)
	storagecheck.OK(t, err)
	readable := strings.Join(parts, "")
	want := strings.ReplaceAll(strings.ReplaceAll(md.String(), home+"/", "~/"), token, "[secret]")
	if len(parts) != 2 || masked != (p.ExportMasked{Secrets: 1, HomePaths: strings.Count(md.String(), home)}) || masked.HomePaths < 2 || readable != want {
		t.Fatalf("parts %d, masked %+v:\n%s", len(parts), masked, readable)
	}
	said := []string{"Plan a note.", "Write one line with [secret].", "Make the note.", "The note is ready in ~/shop/note.txt."}
	for i, text := range said {
		at := strings.Index(readable, text)
		if at < 0 || i > 0 && at < strings.Index(readable, said[i-1]) || !strings.HasSuffix(readable[:at], "\n\n") ||
			!strings.HasPrefix(readable[strings.LastIndex(readable[:at-2], "\n")+1:], "### ") {
			t.Fatalf("%q missing, out of order or without a heading", text)
		}
	}
	if !strings.Contains(parts[0], said[1]) || strings.Contains(parts[0], said[2]) || !strings.Contains(parts[1], said[3]) {
		t.Fatal("a run's text is in another run's part")
	}

	jsonl, err := s.Export(ctx, operator, cut)
	storagecheck.OK(t, err)
	if len(jsonl) != 2 || jsonl[0] != string(journals["plan"]) || jsonl[1] != string(journals["work"]) {
		t.Fatal("the JSONL export changed")
	}
}
