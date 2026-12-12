package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/loginstart"
)

type loginStartFake struct {
	jobs     []loginstart.Job
	installs int
	removes  int
}

func (f *loginStartFake) State(_ context.Context, job loginstart.Job) (loginstart.State, error) {
	f.jobs = append(f.jobs, job)
	return loginstart.Off, nil
}

func (f *loginStartFake) Install(_ context.Context, job loginstart.Job) (bool, error) {
	f.jobs = append(f.jobs, job)
	f.installs++
	return true, nil
}

func (f *loginStartFake) Remove(context.Context) (bool, error) {
	f.removes++
	return true, nil
}

func loginStartHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return filepath.Join(home, ".biv", "core")
}

func TestLoginStartDefaultDataDirIsDotBivCoreInHome(t *testing.T) {
	want := loginStartHome(t)
	if got, err := defaultDataDir(); err != nil || got != want {
		t.Fatalf("default data dir %q, %v; want %q", got, err, want)
	}
}

func TestLoginStartOnInstallsTheDefaultFolderOnly(t *testing.T) {
	dir := loginStartHome(t)
	fake := &loginStartFake{}
	var out bytes.Buffer
	c := command{directory: dir, io: Streams{Out: &out}, loginItem: fake}
	if err := c.loginStart(t.Context(), []string{"on", "--json"}); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var report loginStartReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.State != loginstart.On || !report.Changed {
		t.Fatal(out.String(), err)
	}
	if fake.installs != 1 || len(fake.jobs) != 1 || fake.jobs[0] != (loginstart.Job{Executable: self, Directory: dir}) {
		t.Fatal(fake)
	}
	scratch := command{directory: filepath.Join(t.TempDir(), ".biv", "core"), io: Streams{Out: &out}, loginItem: fake}
	if err := scratch.loginStart(t.Context(), []string{"on", "--json"}); !errors.Is(err, errLoginStartFolder) || fake.installs != 1 {
		t.Fatal(err, fake.installs)
	}
}

func TestLoginStartStatusAndOff(t *testing.T) {
	dir := loginStartHome(t)
	fake := &loginStartFake{}
	for _, tc := range []struct {
		action string
		state  loginstart.State
	}{{"status", loginstart.Off}, {"off", loginstart.Off}} {
		var out bytes.Buffer
		c := command{directory: dir, io: Streams{Out: &out}, loginItem: fake}
		if err := c.loginStart(t.Context(), []string{tc.action, "--json"}); err != nil {
			t.Fatal(tc.action, err)
		}
		var report loginStartReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.State != tc.state {
			t.Fatal(tc.action, out.String(), err)
		}
	}
	if fake.removes != 1 || fake.installs != 0 {
		t.Fatal(fake)
	}
	for _, args := range [][]string{{"on"}, {"maybe", "--json"}, {"off", "--text"}} {
		c := command{directory: dir, io: Streams{Out: &bytes.Buffer{}}, loginItem: fake}
		if err := c.loginStart(t.Context(), args); !errors.Is(err, errUsage) {
			t.Fatal(args, err)
		}
	}
}
