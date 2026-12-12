package tools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSystemTrashTransferKeepsFileAndOccupiedNames(t *testing.T) {
	stage, bin := t.TempDir(), t.TempDir()
	if err := os.Chmod(bin, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(stage)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	batchPut(t, stage, "note", "incoming")
	batchPut(t, bin, "note", "existing")
	problem := errors.New("unavailable fixture directory")
	v := volumeTrash{find: func(*os.File) (string, error) { return "", problem }}
	if !errors.Is(v.Trash(dir, "note"), problem) {
		t.Fatal("unexpected resolution result")
	}
	batchBytes(t, stage, "note", "incoming")
	original, err := os.Stat(filepath.Join(stage, "note"))
	if err != nil {
		t.Fatal(err)
	}
	v.find = func(*os.File) (string, error) { return bin, nil }
	if err := v.Trash(dir, "note"); err != nil {
		t.Fatal(err)
	}
	items, err := os.ReadDir(bin)
	if err != nil || len(items) != 2 {
		t.Fatalf("%v %v", items, err)
	}
	batchBytes(t, bin, "note", "existing")
	batchMissing(t, stage, "note")
	for _, item := range items {
		if item.Name() != "note" {
			info, err := item.Info()
			if err != nil || !os.SameFile(original, info) {
				t.Fatal("lost original file object", err)
			}
			batchBytes(t, bin, item.Name(), "incoming")
		}
	}
}
