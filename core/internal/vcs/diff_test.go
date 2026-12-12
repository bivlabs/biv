package vcs

import (
	"strings"
	"testing"
)

func diffSaved(t *testing.T, f *fixture, files map[string][2]string) Change {
	t.Helper()
	p := f.start("diff")
	writes := map[string]Write{}
	for path, text := range files {
		f.put(path, text[1])
		w := Write{After: imageOf(text[1])}
		if text[0] != "" {
			w.Before = imageOf(text[0])
		}
		writes[path] = w
	}
	c := f.end(p, "edit", Writes{Files: writes})
	if c.Commits != 1 || !c.Attributed {
		t.Fatalf("turn was not saved: %+v", c)
	}
	return c
}

func TestDiffShowsOneEditAsUnifiedText(t *testing.T) {
	f := sandbox(t)
	f.git("init", "--template=", "-b", "topic")
	f.put("page", "one\ntwo\nthree\n")
	f.git("add", "page")
	f.git("commit", "-qm", "base")
	c := diffSaved(t, f, map[string][2]string{"page": {"one\ntwo\nthree\n", "one\n2\nthree\n"}})
	d, err := f.d.Diff(t.Context(), c, DiffTotalBytes)
	if err != nil {
		t.Fatal(err)
	}
	want := "diff --git a/page b/page\nindex " + f.git("rev-parse", "--short", c.Start+":page") + ".." +
		f.git("rev-parse", "--short", c.End+":page") + " 100644\n--- a/page\n+++ b/page\n@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n"
	if len(d.Files) != 1 || d.Cut || d.Bytes != len(want) {
		t.Fatalf("diff %+v", d)
	}
	if got := d.Files[0]; got != (DiffFile{Path: "page", Status: "modified", Added: 1, Removed: 1, Text: want}) {
		t.Fatalf("got %+v\nwant text %q", got, want)
	}
}

func TestDiffCutsLargeTextAndShowsBinaryAsCounts(t *testing.T) {
	f := sandbox(t)
	f.base()
	big := strings.Repeat(strings.Repeat("b", 39)+"\n", 300)
	huge := strings.Repeat("h\n", diffMaxLines+1)
	c := diffSaved(t, f, map[string][2]string{"big": {"", big}, "huge": {"", huge},
		"pic.bin": {"", "\x00\x01image"}, "small": {"", "one line\n"}})
	d, err := f.d.Diff(t.Context(), c, DiffTotalBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Cut || len(d.Files) != 4 {
		t.Fatalf("diff %+v", d)
	}
	byPath := map[string]DiffFile{}
	for _, file := range d.Files {
		byPath[file.Path] = file
	}
	if b := byPath["big"]; !b.Cut || b.Status != "added" || b.Added != 300 || len(b.Text) == 0 || len(b.Text) > diffFileBytes || !strings.HasSuffix(b.Text, "\n") {
		t.Fatalf("big file not cut at a line end within %d bytes: cut=%t added=%d bytes=%d", diffFileBytes, b.Cut, b.Added, len(b.Text))
	}
	if h := byPath["huge"]; !h.Cut || h.Text != "" || h.Added != diffMaxLines+1 {
		t.Fatalf("huge file kept text: %+v", h)
	}
	if p := byPath["pic.bin"]; !p.Binary || p.Cut || p.Text != "" {
		t.Fatalf("binary file: %+v", p)
	}
	if s := byPath["small"]; s.Cut || !strings.HasSuffix(s.Text, "+one line\n") {
		t.Fatalf("small file: %+v", s)
	}
	small, err := f.d.Diff(t.Context(), c, 100)
	if err != nil {
		t.Fatal(err)
	}
	used := 0
	for _, file := range small.Files {
		used += len(file.Text)
		if file.Text != "" && !strings.HasSuffix(file.Text, "\n") {
			t.Fatalf("%s cut inside a line: %q", file.Path, file.Text)
		}
	}
	if !small.Cut || used > 100 || used != small.Bytes {
		t.Fatalf("budget 100 used %d (reported %d), cut=%t", used, small.Bytes, small.Cut)
	}
}

func TestDiffFromAnUnbornBranch(t *testing.T) {
	f := sandbox(t)
	c := diffSaved(t, f, map[string][2]string{"note": {"", "hello\n"}})
	if c.Start != "" {
		t.Fatalf("start %q", c.Start)
	}
	d, err := f.d.Diff(t.Context(), c, DiffTotalBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 1 || d.Files[0].Status != "added" || !strings.HasSuffix(d.Files[0].Text, "@@ -0,0 +1 @@\n+hello\n") {
		t.Fatalf("diff %+v", d)
	}
}
