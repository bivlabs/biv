package folder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	for _, tc := range []struct {
		name, entries string
		facts         Facts
	}{
		{"empty", "", Facts{Known: true}},
		{"ignored", ".git/ .cache .DS_Store node_modules/ __pycache__/", Facts{Known: true}},
		{"directories", "photos/ docs/ photos/nested.jpg", Facts{Known: true, Dirs: 2}},
		{"web with assets", "index.html logo.svg src/", Facts{Known: true, Files: 2, Dirs: 1, Images: true, Kind: Web}},
		{"marker", "Cargo.toml README.md", Facts{Known: true, Files: 2, Kind: Web}},
		{"photos", "a.HEIC b.dng", Facts{Known: true, Files: 2, Images: true, Kind: Photos, KindFiles: 2}},
		{"docs", "data.numbers brief.hwpx", Facts{Known: true, Files: 2, Kind: Docs, KindFiles: 2}},
		{"site with a readme", "index.html style.css README.md", Facts{Known: true, Files: 3, Kind: Web}},
		{"photos with a note", "a.jpg b.jpg c.png notes.txt", Facts{Known: true, Files: 4, Images: true, Kind: Photos, KindFiles: 3}},
		{"docs with a scan", "a.pdf b.docx c.xlsx scan.png", Facts{Known: true, Files: 4, Images: true, Kind: Docs, KindFiles: 3}},
		{"mixed", "a.png b.pdf other/", Facts{Known: true, Files: 2, Dirs: 1, Images: true}},
		{"unknown file", "mystery", Facts{Known: true, Files: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range strings.Fields(tc.entries) {
				path := filepath.Join(dir, name)
				var err error
				if strings.HasSuffix(name, "/") {
					err = os.Mkdir(path, 0700)
				} else {
					err = os.WriteFile(path, nil, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := Scan(dir); got != tc.facts || got.Empty() != (tc.facts.Files+tc.facts.Dirs == 0) {
				t.Fatalf("Scan = %+v, want %+v", got, tc.facts)
			}
		})
	}
	if got := Scan(filepath.Join(t.TempDir(), "missing")); got.Known || got.Empty() {
		t.Fatalf("unreadable: %+v", got)
	}
}
