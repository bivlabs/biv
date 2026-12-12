package storagefixture

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const Workspace = "/work/notes"

func Threads(t *testing.T, coreData string) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := os.CopyFS(runs, os.DirFS(filepath.Join(coreData, "storagefixture", "runs"))); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(coreData, "tool-compat.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	labels, err := os.ReadFile(filepath.Join(coreData, "storagefixture", "labels.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(filepath.Join(runs, "tool-compat.jsonl"), append(append(bytes.TrimSpace(original), '\n'), labels...), 0600)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func Golden(t *testing.T, name string, value any) {
	t.Helper()
	path := filepath.Join("testdata", "storage", name+".json")
	got, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if os.Getenv("BIV_STORAGE_CHARACTERIZATION_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		i := 0
		for i < min(len(want), len(got)) && want[i] == got[i] {
			i++
		}
		t.Fatalf("%s differs at byte %d: want %q, got %q", path, i, want[i:min(i+28, len(want))], got[i:min(i+28, len(got))])
	}
}
