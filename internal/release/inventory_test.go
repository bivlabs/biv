package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/release/fixture"
)

const team = "TEAM123456"

type fakeInspector struct {
	edit func(program string, sig *Signature)
	fail string
}

func (f fakeInspector) Inspect(_ context.Context, path string) (Signature, error) {
	program := filepath.Base(path)
	if program == f.fail {
		return Signature{}, errors.New("fixture inspection failure")
	}
	sig := Signature{Authorities: []string{"Developer ID Application: Example (" + team + ")", "Developer ID Certification Authority", "Apple Root CA"},
		TeamID: team, Identifier: program, Intact: true, DeveloperID: true, HardenedRuntime: true}
	if f.edit != nil {
		f.edit(program, &sig)
	}
	return sig, nil
}

func writeFixture(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

type file struct {
	name string
	data []byte
}

func pack(t *testing.T, files ...file) []byte {
	t.Helper()
	var entries []fixture.File
	for _, f := range files {
		entries = append(entries, fixture.File{Name: f.name, Data: f.data})
	}
	return fixture.Pack(t, entries...)
}

func buildFixtureProgram(t *testing.T, module, name, arch string) ([]byte, GoIdentity) {
	t.Helper()
	b, info := fixture.Build(t, module, name, arch, "package main\nfunc main() {}\n")
	id := GoIdentity{Command: info.Path, ModuleVersion: info.Main.Version}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			id.Revision = s.Value
		case "vcs.modified":
			v := s.Value == "true"
			id.Modified = &v
		}
	}
	return b, id
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func TestInventoryClassifiesReleaseInputs(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	biv, bivID := buildFixtureProgram(t, "../..", "biv", "arm64")
	core, coreID := buildFixtureProgram(t, "../../core", "biv-core", "arm64")
	intel, _ := buildFixtureProgram(t, "../..", "biv", "amd64")
	const builder = "biv_darwin_arm64.tar.gz"
	const engine = "biv-core_darwin_arm64.tar.gz"
	const computer = "biv-computer_darwin_arm64.tar.gz"
	const video = "biv-video_darwin_arm64.tar.gz"
	members := map[string][]byte{builder: biv, engine: core, computer: biv, video: biv}
	base := map[string][]byte{
		builder: pack(t, file{"biv", biv}), engine: pack(t, file{"biv-core", core}), computer: pack(t, file{"biv-computer", biv}),
		video: pack(t, file{"biv-video", biv}),
	}
	edit := func(program string, change func(*Signature)) fakeInspector {
		return fakeInspector{edit: func(p string, sig *Signature) {
			if p == program {
				change(sig)
			}
		}}
	}
	identifier := func(sig *Signature) { sig.Identifier = "biv-other" }
	tests := []struct {
		name      string
		index     int
		reason    Reason
		inspector fakeInspector
	}{
		{"release", 2, OK, fakeInspector{}},
		{"unsigned", 2, Unsigned, edit("biv-computer", func(s *Signature) { s.Authorities, s.TeamID, s.DeveloperID = []string{}, "", false })},
		{"altered_after_signing", 0, InvalidSignature, edit("biv", func(s *Signature) { s.Intact = false })},
		{"another_team", 1, WrongSigner, edit("biv-core", func(s *Signature) { s.TeamID = "OTHERTEAM1" })},
		{"not_developer_id", 1, WrongSigner, edit("biv-core", func(s *Signature) { s.Authorities, s.DeveloperID = []string{"Local Development"}, false })},
		{"no_hardened_runtime", 2, NoHardenedRuntime, edit("biv-computer", func(s *Signature) { s.HardenedRuntime = false })},
		{"identifier_biv", 0, InvalidIdentity, edit("biv", identifier)},
		{"identifier_biv-core", 1, InvalidIdentity, edit("biv-core", identifier)},
		{"identifier_biv-computer", 2, InvalidIdentity, edit("biv-computer", identifier)},
		{"identifier_biv-video", 3, InvalidIdentity, edit("biv-video", identifier)},
		{"no_hardened_runtime_biv-video", 3, NoHardenedRuntime, edit("biv-video", func(s *Signature) { s.HardenedRuntime = false })},
		{"inspector_error", 1, InspectionFailed, fakeInspector{fail: "biv-core"}},
		{"unreadable", 1, InspectionFailed, fakeInspector{}},
		{"wrong_arch", 0, WrongArch, fakeInspector{}},
		{"renamed_program", 0, MissingMember, fakeInspector{}},
		{"repacked_program", 0, InvalidIdentity, fakeInspector{}},
		{"changed_member", 0, ChecksumMismatch, fakeInspector{}},
		{"unexpected_name", 0, Absent, fakeInspector{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			assets := make(map[string][]byte)
			for k, v := range base {
				assets[k] = v
			}
			switch tc.name {
			case "wrong_arch":
				assets[builder] = pack(t, file{"biv", intel})
			case "renamed_program":
				assets[builder] = assets[engine]
			case "repacked_program":
				assets[builder] = pack(t, file{"biv", core})
			case "unexpected_name":
				assets["old.tar.gz"] = assets[builder]
				delete(assets, builder)
			}
			var sums strings.Builder
			for k, b := range assets {
				fmt.Fprintf(&sums, "%s  %s\n", digest(b), k)
				if tc.name == "changed_member" && k == builder {
					b = pack(t, file{"biv", append(bytes.Clone(biv), 0x7f)})
				}
				writeFixture(t, filepath.Join(dir, k), b)
			}
			writeFixture(t, filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()))
			if tc.name == "unreadable" {
				if os.Geteuid() == 0 {
					t.Skip("root reads any file")
				}
				if err := os.Chmod(filepath.Join(dir, engine), 0); err != nil {
					t.Fatal(err)
				}
			}
			load := func() Inventory {
				t.Helper()
				inv, err := Inspect(t.Context(), dir, team, tc.inspector)
				if err != nil {
					t.Fatal(err)
				}
				if len(inv.Entries) != 4 || inv.Notarization != NotSubmitted {
					t.Fatalf("entries=%d notarization=%s", len(inv.Entries), inv.Notarization)
				}
				return inv
			}
			inv := load()
			e := inv.Entries[tc.index]
			want := NotRelease
			if tc.reason == OK {
				want = Release
			}
			if e.Class != want || e.Reason != tc.reason {
				t.Fatalf("class/reason=%s/%s, want %s/%s", e.Class, e.Reason, want, tc.reason)
			}
			if err := Complete(inv); (err == nil) != (tc.reason == OK) {
				t.Fatalf("complete: %v", err)
			}
			switch tc.name {
			case "release":
				for i, asset := range Assets() {
					program := strings.TrimSuffix(asset, "_darwin_arm64.tar.gz")
					got := inv.Entries[i]
					if got.Program != program || got.Target != "arm64" || got.Architecture != "arm64" || got.Class != Release || got.Reason != OK ||
						got.Archive != asset || got.ArchiveSHA256 != digest(base[asset]) || got.Size != int64(len(base[asset])) ||
						got.Member != program || got.MemberSHA256 != digest(members[asset]) || got.Signature.Identifier != program {
						t.Fatalf("entry=%+v", got)
					}
				}
				if !reflect.DeepEqual(inv.Entries[0].Go, &bivID) || !reflect.DeepEqual(inv.Entries[1].Go, &coreID) || inv.Entries[2].Go != nil || inv.Entries[3].Go != nil {
					t.Fatalf("identities=%+v %+v %+v %+v", inv.Entries[0].Go, inv.Entries[1].Go, inv.Entries[2].Go, inv.Entries[3].Go)
				}
				first, err := json.Marshal(inv)
				if err != nil {
					t.Fatal(err)
				}
				second, err := json.Marshal(load())
				if err != nil || !bytes.Equal(first, second) {
					t.Fatalf("unstable inventory: %v", err)
				}
			case "unreadable", "inspector_error":
				if e.Signature != nil || e.MemberSHA256 != "" {
					t.Fatalf("a failed inspection kept observations: %+v", e)
				}
			case "wrong_arch":
				if e.Architecture != "amd64" || e.Target != "arm64" {
					t.Fatalf("arch=%s target=%s", e.Architecture, e.Target)
				}
			case "changed_member":
				if e.MemberSHA256 != digest(append(bytes.Clone(biv), 0x7f)) || e.ArchiveSHA256 == digest(base[builder]) {
					t.Fatalf("hashes=%s/%s", e.MemberSHA256, e.ArchiveSHA256)
				}
			case "unexpected_name":
				if len(inv.Unexpected) != 1 || inv.Unexpected[0].Reason != UnexpectedName || inv.Unexpected[0].ArchiveSHA256 != digest(base[builder]) {
					t.Fatalf("unexpected=%+v", inv.Unexpected)
				}
			}
		})
	}
}

func TestCompleteRequiresExactlyTheReleaseSet(t *testing.T) {
	want := []string{"biv_darwin_arm64.tar.gz", "biv-core_darwin_arm64.tar.gz", "biv-computer_darwin_arm64.tar.gz", "biv-video_darwin_arm64.tar.gz"}
	if !slices.Equal(Assets(), want) {
		t.Fatalf("assets=%v", Assets())
	}
	entry := func(program, arch string) Entry {
		return Entry{Program: program, Target: arch, Archive: assetName(program, arch), Class: Release, Reason: OK}
	}
	full := func() Inventory {
		return Inventory{Entries: []Entry{entry("biv", "arm64"), entry("biv-core", "arm64"), entry("biv-computer", "arm64"), entry("biv-video", "arm64")}}
	}
	if err := Complete(full()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Inventory){
		"missing":     func(inv *Inventory) { inv.Entries = inv.Entries[:2] },
		"no_video":    func(inv *Inventory) { inv.Entries = inv.Entries[:3] },
		"extra_cpu":   func(inv *Inventory) { inv.Entries = append(inv.Entries, entry("biv", "amd64")) },
		"reordered":   func(inv *Inventory) { inv.Entries[0], inv.Entries[1] = inv.Entries[1], inv.Entries[0] },
		"renamed":     func(inv *Inventory) { inv.Entries[2].Program = "biv" },
		"not_release": func(inv *Inventory) { inv.Entries[2].Class, inv.Entries[2].Reason = NotRelease, Unsigned },
		"unexpected": func(inv *Inventory) {
			inv.Unexpected = []Entry{{Archive: "old.tar.gz", Class: NotRelease, Reason: UnexpectedName}}
		},
	} {
		inv := full()
		change(&inv)
		if Complete(inv) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseDisplayReadsTheSignatureFields(t *testing.T) {
	signed := strings.Join([]string{
		"Executable=/release/biv-computer",
		"Identifier=biv-computer",
		"Format=Mach-O thin (arm64)",
		"CodeDirectory v=20500 size=2950 flags=0x10000(runtime) hashes=81+7 location=embedded",
		"Authority=Developer ID Application: Example (" + team + ")",
		"Authority=Developer ID Certification Authority",
		"Authority=Apple Root CA",
		"Timestamp=8 Dec 2026 at 10:00:00",
		"TeamIdentifier=" + team,
	}, "\n")
	got := parseDisplay(signed)
	want := Signature{Authorities: []string{"Developer ID Application: Example (" + team + ")", "Developer ID Certification Authority", "Apple Root CA"},
		TeamID: team, Identifier: "biv-computer", HardenedRuntime: true, SecureTimestamp: true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("signed=%+v", got)
	}
	adhoc := strings.Join([]string{
		"Executable=/release/biv",
		"Identifier=biv",
		"CodeDirectory v=20400 size=500 flags=0x20002(adhoc,linker-signed) hashes=12+0 location=embedded",
		"Signature=adhoc",
		"Signed Time=8 Dec 2026 at 10:00:00",
		"TeamIdentifier=not set",
	}, "\n")
	got = parseDisplay(adhoc)
	if !reflect.DeepEqual(got, Signature{Authorities: []string{}, Identifier: "biv"}) {
		t.Fatalf("adhoc=%+v", got)
	}
}
