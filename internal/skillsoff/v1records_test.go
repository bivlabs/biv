package skillsoff

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

const (
	v1RecordsFile   = "testdata/v1records/skills.json"
	v1RecordsGolden = "testdata/v1records/skills.golden.json"
)

var v1RecordsWorkspaces = []string{"/private/tmp/biv-v1records/work", "/private/tmp/biv-v1records/other"}

func TestV1RecordsSkillsFileRereads(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		out := filepath.Join(t.TempDir(), "skills.json")
		v1RecordsCheck(t, saveSkillsOff(out, v1RecordsWorkspaces[0], []string{"pack/review", "own-notes"}))
		v1RecordsCheck(t, saveSkillsOff(out, v1RecordsWorkspaces[1], []string{"pack/review", "pack/plan", "other-notes"}))
		data, err := os.ReadFile(out)
		v1RecordsCheck(t, err)
		v1RecordsCheck(t, os.MkdirAll(filepath.Dir(v1RecordsFile), 0755))
		v1RecordsCheck(t, os.WriteFile(v1RecordsFile, data, 0644))
	}
	first, err := loadSkillsFile(v1RecordsFile)
	v1RecordsCheck(t, err)
	got, err := json.MarshalIndent(first, "", "  ")
	v1RecordsCheck(t, err)
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		v1RecordsCheck(t, os.WriteFile(v1RecordsGolden, got, 0644))
	}
	want, err := os.ReadFile(v1RecordsGolden)
	v1RecordsCheck(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 skills file reads differently from %s", v1RecordsGolden)
	}
	recoded := filepath.Join(t.TempDir(), "skills.json")
	for _, ws := range slices.Sorted(func(yield func(string) bool) {
		for ws := range first.Workspaces {
			if !yield(ws) {
				return
			}
		}
	}) {
		v1RecordsCheck(t, saveSkillsOff(recoded, ws, append(slices.Clone(first.Off), first.Workspaces[ws]...)))
	}
	second, err := loadSkillsFile(recoded)
	v1RecordsCheck(t, err)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("the re-encoded skills file reads differently:\n%+v\n%+v", first, second)
	}
}

func v1RecordsCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
