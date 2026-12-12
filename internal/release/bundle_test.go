package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/release/fixture"
)

func bundlePrograms(t *testing.T) string {
	t.Helper()
	from := t.TempDir()
	fixture.Programs(t, from, "package main\nfunc main() {}\n", "package main\nfunc main() {}\n")
	return from
}

func bundleOptions(t *testing.T, from string) Options {
	t.Helper()
	return Options{From: from, Dir: filepath.Join(t.TempDir(), "release"), Installer: filepath.Join(t.TempDir(), "install-biv.sh"),
		Script: "../../install.sh", Team: team}
}

func TestAssembleIgnoresExtendedAttributes(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS extended attributes")
	}
	t.Setenv("TMPDIR", t.TempDir())
	from := bundlePrograms(t)
	for _, name := range []string{"biv", "biv-core", "biv-computer", "biv-video"} {
		path := filepath.Join(from, "arm64", name)
		if out, err := exec.CommandContext(t.Context(), "/usr/bin/xattr", "-w", "dev.biv.fixture", "attribute", path).CombinedOutput(); err != nil {
			t.Fatalf("xattr: %v %s", err, out)
		}
	}
	o := bundleOptions(t, from)
	inv, err := Assemble(t.Context(), o, fakeInspector{})
	if err != nil {
		t.Fatal(err)
	}
	if err := Complete(inv); err != nil || inv.Notarization != NotSubmitted {
		t.Fatalf("complete=%v notarization=%s", err, inv.Notarization)
	}
	for _, e := range inv.Entries {
		archive, err := os.ReadFile(filepath.Join(o.Dir, e.Archive))
		if err != nil {
			t.Fatal(err)
		}
		gz, err := gzip.NewReader(bytes.NewReader(archive))
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(gz)
		h, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		member, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		source, err := os.ReadFile(filepath.Join(from, "arm64", e.Program))
		if err != nil {
			t.Fatal(err)
		}
		if h.Name != e.Program || h.Typeflag != tar.TypeReg || h.Mode != 0o755 || !h.ModTime.Equal(time.Unix(0, 0)) ||
			h.Format != tar.FormatUSTAR || len(h.PAXRecords) != 0 || !bytes.Equal(member, source) {
			t.Fatalf("%s: header %+v", e.Archive, h)
		}
		if _, err := tr.Next(); err != io.EOF {
			t.Fatalf("%s: a second entry: %v", e.Archive, err)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(o.Dir, "inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	installer, err := os.ReadFile(o.Installer)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(installer), "pin='"+digest(manifest)+"'") || strings.Contains(string(installer), pinMarker) {
		t.Fatal("installer does not pin this inventory")
	}
	if _, err := Assemble(t.Context(), o, fakeInspector{}); err == nil {
		t.Fatal("an earlier release was overwritten")
	}
}

func TestAssembleRefusesUnlessEveryAssetPasses(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	from := bundlePrograms(t)
	o := bundleOptions(t, from)
	unsigned := fakeInspector{edit: func(program string, sig *Signature) {
		if program == "biv-computer" {
			sig.Authorities = []string{}
		}
	}}
	inv, err := Assemble(t.Context(), o, unsigned)
	if err == nil || len(inv.Entries) != 4 || inv.Entries[2].Reason != Unsigned {
		t.Fatalf("err=%v entries=%+v", err, inv.Entries)
	}
	for _, path := range []string{filepath.Join(o.Dir, "inventory.json"), o.Installer} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s written for a refused bundle: %v", path, err)
		}
	}
	inside := bundleOptions(t, from)
	inside.Installer = filepath.Join(inside.Dir, "install-biv.sh")
	if _, err := Assemble(t.Context(), inside, fakeInspector{}); err == nil {
		t.Fatal("installer accepted inside the release folder")
	}
	notarized := bundleOptions(t, from)
	notarized.Notarized = true
	if inv, err := Assemble(t.Context(), notarized, fakeInspector{}); err != nil || inv.Notarization != Accepted {
		t.Fatalf("err=%v notarization=%s", err, inv.Notarization)
	}
}
