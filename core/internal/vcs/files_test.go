package vcs

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestLargeAndSecretFilesStayOut(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.put(".env", "staged secret")
	f.git("add", ".env")
	f.put("large", "")
	if err := os.Truncate(filepath.Join(f.root, "large"), 50_000_001); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(f.root, "page"), 50_000_001); err != nil {
		t.Fatal(err)
	}
	f.put("small", "keep")
	p := f.start("t")
	if !slices.Equal(p.LeftOut, []string{".env", "large", "page"}) || f.git("ls-tree", "--name-only", "HEAD") != "page\nsmall" || f.git("show", "HEAD:page") != "old" || f.git("diff", "--cached", "--name-only") != ".env" {
		t.Fatal(p)
	}
	f.put("small", "change")
	c := f.saveWrites(p, map[string]Write{"small": {Before: imageOf("keep"), After: imageOf("change")}})
	if !slices.Equal(c.Files, []string{"small"}) || f.git("diff", "--cached", "--name-only") != ".env" {
		t.Fatal(c)
	}
}

func TestUntrackedBudget(t *testing.T) {
	f := sandbox(t)
	f.base()
	want := []string{"a", "b", "c", "d", "e"}
	for i, p := range want {
		f.put(p, "")
		n := int64(50_000_000)
		if i == 4 {
			n = 1
		}
		if err := os.Truncate(filepath.Join(f.root, p), n); err != nil {
			t.Fatal(err)
		}
	}
	f.put("page", "keep tracked")
	p := f.start("budget")
	if !slices.Equal(p.LeftOut, want) || f.git("ls-tree", "--name-only", "HEAD") != "page" || f.git("show", "HEAD:page") != "keep tracked" {
		t.Fatal(p)
	}
}

func TestSavePointsExcludeBatchRecovery(t *testing.T) {
	f := sandbox(t)
	f.base()
	first := ".biv/.biv-staging/id/photo"
	second := "sub/.BIV-STAGING/id/file"
	f.put(first, "recovery")
	f.put("page", "user edit")
	p := f.start("recovery")
	if !slices.Equal(p.LeftOut, []string{first}) || f.git("ls-tree", "-r", "--name-only", "HEAD") != "page" {
		t.Fatal(p)
	}
	f.put(second, "another recovery")
	f.put("normal", "keep")
	c := f.end(p, "Save work", Writes{Files: map[string]Write{
		second:   {After: imageOf("another recovery")},
		"normal": {After: imageOf("keep")},
	}})
	if !slices.Equal(c.Files, []string{"normal"}) || !slices.Equal(c.LeftOut, []string{first, second}) ||
		f.git("ls-tree", "-r", "--name-only", "HEAD") != "normal\npage" {
		t.Fatal(c)
	}
}

func TestBinaryUndoAndRedo(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.put("photo.bin", "\x00\x01\xff")
	p := f.start("p")
	f.put("photo.bin", "\x00\x02\xff")
	c := f.end(p, "Change photo", Writes{Files: map[string]Write{"photo.bin": {Before: imageOf("\x00\x01\xff"), After: imageOf("\x00\x02\xff")}}})
	undoPoint := f.start("undo")
	u := f.undo(c)
	b, err := os.ReadFile(filepath.Join(f.root, "photo.bin"))
	if err != nil || string(b) != "\x00\x01\xff" || u.Notice != "Undo covers files only." || f.git("show", "-s", "--format=%s") != "Undo: Change photo" {
		t.Fatal(u, b, err)
	}
	if got := f.git("show", "-s", "--format=%(trailers:key=Biv-Undo,valueonly)"); got != "p\n" {
		t.Fatalf("undo trailer %q", got)
	}
	redo := f.undo(f.end(undoPoint, "Restore photo", Writes{Inverses: []string{u.Commit}}))
	b, err = os.ReadFile(filepath.Join(f.root, "photo.bin"))
	if err != nil || string(b) != "\x00\x02\xff" || redo.Commit == "" {
		t.Fatal(redo, b, err)
	}
}

func TestMissingLFS(t *testing.T) {
	f := sandbox(t)
	f.base()
	lookup := f.d.lookup
	f.d.lookup = func(s string) (string, error) {
		if s == "git-lfs" {
			return "", exec.ErrNotFound
		}
		return lookup(s)
	}
	f.git("config", "filter.lfs.required", "true")
	f.git("config", "filter.lfs.process", "missing-filter")
	f.put(".gitattributes", "*.asset filter=lfs\n")
	f.put("image.asset", "do not save unfiltered")
	p := f.start("lfs")
	if !slices.Equal(p.LeftOut, []string{"image.asset"}) || f.git("ls-tree", "--name-only", "HEAD") != ".gitattributes\npage" {
		t.Fatal(p)
	}
}

func TestNestedRepository(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.put("nested/note", "own work")
	f.git("-C", "nested", "init", "--template=")
	p := f.start("nested")
	if !slices.Equal(p.LeftOut, []string{"nested"}) || p.UserCommit != "" || f.git("ls-tree", "--name-only", "HEAD") != "page" {
		t.Fatal(p)
	}
}

func TestSubmodulePointerAndDirtyContents(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.put("module/file", "version one")
	f.git("-C", "module", "init", "--template=")
	f.git("-C", "module", "add", "file")
	f.git("-C", "module", "commit", "-qm", "one")
	f.put(".gitmodules", "[submodule \"module\"]\n path = module\n url = ./module\n")
	f.git("add", ".gitmodules")
	h := f.git("-C", "module", "rev-parse", "HEAD")
	f.git("update-index", "--add", "--cacheinfo", "160000,"+h+",module")
	f.git("commit", "-qm", "track pointer")
	p := f.start("module")
	f.put("module/file", "version two")
	f.git("-C", "module", "commit", "-qam", "two")
	next := f.git("-C", "module", "rev-parse", "HEAD")
	f.put("module/file", "unfinished")
	c := f.saveWrites(p, map[string]Write{"module/file": {Before: imageOf("version two"), After: imageOf("unfinished")}})
	if c.Commits != 0 || len(c.Files) != 0 || !slices.Equal(c.LeftOut, []string{"module/file"}) || f.git("rev-parse", "HEAD:module") != h ||
		f.git("-C", "module", "rev-parse", "HEAD") != next || f.git("-C", "module", "status", "--porcelain") != " M file" {
		t.Fatal(c)
	}
}
