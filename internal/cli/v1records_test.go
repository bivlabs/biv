package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/release"
)

const (
	v1RecordsDir    = "testdata/v1records"
	v1RecordsGolden = "testdata/v1records/setup.golden.json"
	v1RecordsRoot   = "/private/tmp/biv-v1records"
)

type v1RecordsSetup struct {
	Release    setupRelease `json:"setup_release"`
	HintsFiles []string     `json:"shell_hints_files"`
}

func TestV1RecordsSetupFilesReread(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BIV_SETUP_SOURCE", "")
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteSetup(t)
	}
	first := v1RecordsReadSetup(t, v1RecordsDir)
	got, err := json.MarshalIndent(first, "", "  ")
	v1RecordsOK(t, err)
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		v1RecordsOK(t, os.WriteFile(v1RecordsGolden, got, 0644))
	}
	want, err := os.ReadFile(v1RecordsGolden)
	v1RecordsOK(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 setup files read differently from %s", v1RecordsGolden)
	}
	recoded := t.TempDir()
	data, err := json.Marshal(first.Release)
	v1RecordsOK(t, err)
	v1RecordsOK(t, os.WriteFile(filepath.Join(recoded, "setup-release.json"), data, 0600))
	for _, file := range first.HintsFiles {
		shellHintsRemember(filepath.Join(recoded, shellHintsRecord), file)
	}
	if second := v1RecordsReadSetup(t, recoded); !reflect.DeepEqual(first, second) {
		t.Fatalf("the re-encoded setup files read differently:\n%+v\n%+v", first, second)
	}
}

func v1RecordsReadSetup(t *testing.T, dir string) v1RecordsSetup {
	t.Helper()
	r, err := localSetupRelease(dir)
	v1RecordsOK(t, err)
	s := v1RecordsSetup{Release: r}
	data, err := os.ReadFile(filepath.Join(dir, shellHintsRecord))
	v1RecordsOK(t, err)
	record := filepath.Join(dir, shellHintsRecord)
	for _, file := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !shellHintsRecorded(record, file) {
			t.Fatalf("the hints record does not hold %s", file)
		}
		s.HintsFiles = append(s.HintsFiles, file)
	}
	return s
}

func v1RecordsOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func v1RecordsWriteSetup(t *testing.T) {
	t.Helper()
	source := filepath.Join(v1RecordsRoot, "release")
	v1RecordsOK(t, os.MkdirAll(source, 0700))
	t.Cleanup(func() { v1RecordsOK(t, os.RemoveAll(v1RecordsRoot)) })
	entry := func(program, digit string) release.Entry {
		return release.Entry{Program: program, Target: runtime.GOARCH, Archive: program + "_darwin_" + runtime.GOARCH + ".tar.gz",
			MemberSHA256: strings.Repeat(digit, 64), Class: release.Release, Reason: release.OK}
	}
	inv := release.Inventory{Entries: []release.Entry{entry("biv", "a"), entry("biv-core", "b"), entry("biv-computer", "c"),
		entry("biv-video", "d")}, Notarization: release.NotSubmitted}
	data, err := json.Marshal(inv)
	v1RecordsOK(t, err)
	v1RecordsOK(t, os.WriteFile(filepath.Join(source, "inventory.json"), data, 0600))
	pin := sha256.Sum256(data)
	t.Setenv("BIV_SETUP_SOURCE", source)
	t.Setenv("BIV_SETUP_INSTALLER", filepath.Join(source, "install.sh"))
	t.Setenv("BIV_INSTALL_PIN", hex.EncodeToString(pin[:]))
	t.Setenv("BIV_SETUP_BIN", filepath.Join(v1RecordsRoot, "bin"))
	config := t.TempDir()
	_, err = localSetupRelease(config)
	v1RecordsOK(t, err)
	t.Setenv("BIV_SETUP_SOURCE", "")
	for _, file := range []string{".zshrc", ".bashrc"} {
		shellHintsRemember(filepath.Join(config, shellHintsRecord), filepath.Join(v1RecordsRoot, "home", file))
	}
	v1RecordsOK(t, os.MkdirAll(v1RecordsDir, 0755))
	for _, name := range []string{"setup-release.json", shellHintsRecord} {
		data, err := os.ReadFile(filepath.Join(config, name))
		v1RecordsOK(t, err)
		v1RecordsOK(t, os.WriteFile(filepath.Join(v1RecordsDir, name), data, 0644))
	}
}
