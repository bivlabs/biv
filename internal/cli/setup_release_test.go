package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/release"
)

func TestSetupReleaseRefusesAnInventoryThatIsNotAllRelease(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skip("the release is for Macs with Apple silicon")
	}
	home, config := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	entry := func(program, digit string) release.Entry {
		return release.Entry{Program: program, Target: "arm64", Archive: program + "_darwin_arm64.tar.gz",
			MemberSHA256: strings.Repeat(digit, 64), Class: release.Release, Reason: release.OK}
	}
	full := func() release.Inventory {
		return release.Inventory{Entries: []release.Entry{entry("biv", "a"), entry("biv-core", "b"), entry("biv-computer", "c"), entry("biv-video", "d")},
			Notarization: release.NotSubmitted}
	}
	use := func(inv release.Inventory) {
		t.Helper()
		source := t.TempDir()
		data, err := json.Marshal(inv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "inventory.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		pin := sha256.Sum256(data)
		t.Setenv("BIV_SETUP_SOURCE", source)
		t.Setenv("BIV_SETUP_INSTALLER", filepath.Join(source, "install.sh"))
		t.Setenv("BIV_INSTALL_PIN", hex.EncodeToString(pin[:]))
		t.Setenv("BIV_SETUP_BIN", filepath.Join(home, "bin"))
	}
	use(full())
	r, err := localSetupRelease(config)
	if err != nil || r.Biv != strings.Repeat("a", 64) || r.Core != strings.Repeat("b", 64) || r.Computer != strings.Repeat("c", 64) ||
		r.Video != strings.Repeat("d", 64) {
		t.Fatalf("release=%+v err=%v", r, err)
	}
	receipt := filepath.Join(config, "setup-release.json")
	before, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*release.Inventory){
		"unsigned_program": func(inv *release.Inventory) {
			inv.Entries[2].Class, inv.Entries[2].Reason = release.NotRelease, release.Unsigned
		},
		"unexpected_archive": func(inv *release.Inventory) {
			inv.Unexpected = []release.Entry{{Archive: "old.tar.gz", Class: release.NotRelease, Reason: release.UnexpectedName}}
		},
		"missing_program": func(inv *release.Inventory) { inv.Entries = inv.Entries[:2] },
		"missing_video":   func(inv *release.Inventory) { inv.Entries = inv.Entries[:3] },
	} {
		inv := full()
		change(&inv)
		use(inv)
		if _, err := localSetupRelease(config); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if after, err := os.ReadFile(receipt); err != nil || !bytes.Equal(after, before) {
			t.Errorf("%s: the earlier release record changed: %v", name, err)
		}
	}
}
