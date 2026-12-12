package storagemigrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadPointerRejectsUnsafeGeneration(t *testing.T) {
	for _, damage := range []string{"format", "name", "digest", "pointer-link", "storage-link", "generation-link", "database-link", "wal-link"} {
		t.Run(damage, func(t *testing.T) {
			dir := t.TempDir()
			ok := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			p := Pointer{1, NewGeneration(), strings.Repeat("a", 64)}
			root := filepath.Join(dir, "storage")
			gen := filepath.Join(root, p.Generation)
			db := filepath.Join(gen, "state.sqlite")
			ok(os.MkdirAll(gen, 0700))
			ok(os.WriteFile(db, nil, 0600))
			path := filepath.Join(dir, "storage-format")
			if _, found, err := ReadPointer(dir); err != nil || found {
				t.Fatal(found, err)
			}
			switch damage {
			case "format":
				p.Format = 2
			case "name":
				p.Generation = "../elsewhere"
			case "digest":
				p.ManifestSHA256 = "bad"
			}
			raw, err := json.Marshal(p)
			ok(err)
			ok(os.WriteFile(path, raw, 0600))
			link := ""
			switch damage {
			case "pointer-link":
				link = path
			case "storage-link":
				link = root
			case "generation-link":
				link = gen
			case "database-link":
				link = db
			case "wal-link":
				ok(os.Symlink(db, db+"-wal"))
			}
			if link != "" {
				ok(os.Rename(link, link+".real"))
				ok(os.Symlink(link+".real", link))
			}
			if _, present, err := ReadPointer(dir); err == nil || !present {
				t.Fatal("invalid pointer treated as absent or usable", present, err)
			}
		})
	}
}
