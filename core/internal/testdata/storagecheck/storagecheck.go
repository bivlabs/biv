package storagecheck

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func OK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func Install(t *testing.T, name, dest string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "storage", name))
	OK(t, err)
	OK(t, os.MkdirAll(filepath.Dir(dest), 0700))
	OK(t, os.WriteFile(dest, data, 0600))
	return data
}

func Golden(t *testing.T, observation any) {
	t.Helper()
	const path = "testdata/storage.golden.json"
	got, err := json.MarshalIndent(observation, "", "  ")
	OK(t, err)
	got = append(got, '\n')
	if os.Getenv("BIV_STORAGE_CHARACTERIZATION_UPDATE") == "1" {
		OK(t, os.WriteFile(path, got, 0644))
		return
	}
	want, err := os.ReadFile(path)
	OK(t, err)
	if !bytes.Equal(got, want) {
		i := 0
		for i < min(len(want), len(got)) && want[i] == got[i] {
			i++
		}
		t.Fatalf("%s differs at byte %d", path, i)
	}
}

type Generation struct {
	Original []byte
	Read     func() []byte
	Restore  func()
}

func FileGeneration(t *testing.T, name, path string) Generation {
	t.Helper()
	original := Install(t, name, path)
	return Generation{Original: original, Read: func() []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		OK(t, err)
		return b
	}, Restore: func() {
		t.Helper()
		OK(t, os.WriteFile(path, original, 0600))
	}}
}
