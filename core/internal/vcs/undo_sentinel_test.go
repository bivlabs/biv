package vcs

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func imageOf(data string) Image {
	return Image{SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
}

func (f *fixture) saveWrites(p Point, files map[string]Write) Change {
	f.t.Helper()
	return f.end(p, "edit", Writes{Files: files})
}

func TestUndoPreservesUnrelatedSentinelAndRefusesOverlap(t *testing.T) {
	type layers struct{ work, index, blob string }
	for _, which := range []string{"unrelated", "worktree", "index", "pre-turn snapshot", "old range"} {
		t.Run(which, func(t *testing.T) {
			f := sandbox(t)
			f.base()
			read := func(path string) layers {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(f.root, path))
				if err != nil {
					t.Fatal(err)
				}
				return layers{string(b), f.git("show", ":"+path), f.git("show", "HEAD:"+path)}
			}
			f.put("during", "start")
			f.put("after", "start")
			p := f.start("build")
			f.put("during", "person\x00during")
			f.put("page", "made by Biv")
			c := f.saveWrites(p, map[string]Write{"page": {Before: imageOf("old"), After: imageOf("made by Biv")}})
			if c.Commits != 1 || c.Start != p.Head || !slices.Equal(c.Files, []string{"page"}) ||
				read("during") != (layers{"person\x00during", "start", "start"}) {
				t.Fatalf("turn claimed unrelated bytes: %+v, %+v", c, read("during"))
			}
			f.put("after", "person\x00staged")
			f.git("add", "after")
			f.put("after", "person\x00after")
			wantReason := Overlap
			switch which {
			case "unrelated":
				wantReason = ""
			case "worktree":
				f.put("page", "my edit")
			case "index":
				f.put("page", "my staged edit")
				f.git("add", "page")
				f.put("page", "made by Biv")
			case "pre-turn snapshot":
				f.put("page", "my later edit")
				staged := read("after")
				if p := f.start("undo"); p.UserCommit == "" {
					t.Fatal(p)
				}
				if read("after") != staged {
					t.Fatalf("pre-turn snapshot consumed the staged sentinel: %+v", read("after"))
				}
			case "old range":
				c.Attributed, wantReason = false, Uncertain
			}
			before, branch := f.git("rev-parse", "HEAD"), f.git("symbolic-ref", "HEAD")
			page, during, after := read("page"), read("during"), read("after")
			u := f.undo(c)
			if u.Reason != wantReason || read("during") != during || read("after") != after || f.git("symbolic-ref", "HEAD") != branch {
				t.Fatalf("undo=%+v during=%+v after=%+v", u, read("during"), read("after"))
			}
			head := f.git("rev-parse", "HEAD")
			switch wantReason {
			case "":
				if head != u.Commit || f.git("rev-parse", "HEAD^") != before || read("page") != (layers{"old", "old", "old"}) || !slices.Equal(u.Files, []string{"page"}) {
					t.Fatal(u, read("page"))
				}
			default:
				if u.Commit != "" || head != before || read("page") != page || wantReason == Overlap && !slices.Equal(u.Conflicts, []string{"page"}) {
					t.Fatal(u, read("page"))
				}
			}
		})
	}
}

func TestUndoRefusesEitherEndOfRename(t *testing.T) {
	for _, path := range []string{"page", "new"} {
		t.Run(path, func(t *testing.T) {
			f := sandbox(t)
			f.base()
			p := f.start("move")
			if err := os.Rename(filepath.Join(f.root, "page"), filepath.Join(f.root, "new")); err != nil {
				t.Fatal(err)
			}
			c := f.saveWrites(p, map[string]Write{"page": {Before: imageOf("old")}, "new": {After: imageOf("old")}})
			if !c.Attributed || c.Commits != 1 {
				t.Fatal(c)
			}
			f.put(path, "later")
			u := f.undo(c)
			data, err := os.ReadFile(filepath.Join(f.root, path))
			if err != nil || string(data) != "later" || u.Commit != "" || u.Reason != Overlap || !slices.Equal(u.Conflicts, []string{path}) || f.git("rev-parse", "HEAD") != c.End {
				t.Fatal(u, err)
			}
		})
	}
}

func TestTurnRefusesMixedOwnership(t *testing.T) {
	for _, which := range []string{"before write", "after write", "other commit"} {
		t.Run(which, func(t *testing.T) {
			f := sandbox(t)
			f.base()
			p := f.start("build")
			w := Write{Before: imageOf("old"), After: imageOf("biv")}
			data := "biv"
			switch which {
			case "before write":
				w.Before = imageOf("person")
			case "after write":
				data = "person"
			case "other commit":
				f.put("other", "person")
				f.git("add", "other")
				f.git("commit", "-qm", "during")
			}
			f.put("page", data)
			head := f.git("rev-parse", "HEAD")
			c := f.saveWrites(p, map[string]Write{"page": w})
			if c.Reason != Uncertain || c.Attributed || c.Commits != 0 || f.git("rev-parse", "HEAD") != head || f.git("show", ":page") != "old" {
				t.Fatal(c)
			}
		})
	}
}
