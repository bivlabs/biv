package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Class string
type Reason string
type Notarization string

const (
	Release    Class = "release"
	NotRelease Class = "not_release"

	OK                Reason = "ok"
	Absent            Reason = "absent"
	UnexpectedName    Reason = "unexpected_archive_name"
	InvalidArchive    Reason = "invalid_archive"
	MissingMember     Reason = "missing_member"
	InvalidMachO      Reason = "invalid_macho"
	WrongArch         Reason = "architecture_mismatch"
	InvalidIdentity   Reason = "invalid_build_identity"
	MissingChecksum   Reason = "missing_checksum"
	ChecksumMismatch  Reason = "checksum_mismatch"
	Unsigned          Reason = "unsigned"
	InvalidSignature  Reason = "invalid_signature"
	WrongSigner       Reason = "wrong_signer"
	NoHardenedRuntime Reason = "no_hardened_runtime"
	InspectionFailed  Reason = "inspection_failed"

	NotSubmitted Notarization = "not_submitted"
	Accepted     Notarization = "accepted"
)

var (
	programs = []struct{ name, module string }{
		{"biv", "github.com/bivlabs/biv"},
		{"biv-core", "github.com/bivlabs/biv/core"},
		{"biv-computer", ""},
		{"biv-video", ""},
	}
	arches = []string{"arm64"}
)

type Inventory struct {
	Entries      []Entry      `json:"entries"`
	Unexpected   []Entry      `json:"unexpected_archives,omitempty"`
	Notarization Notarization `json:"notarization"`
}

type Entry struct {
	Program       string      `json:"program,omitempty"`
	Target        string      `json:"target_arch,omitempty"`
	Architecture  string      `json:"macho_arch,omitempty"`
	Archive       string      `json:"archive"`
	ArchiveSHA256 string      `json:"archive_sha256,omitempty"`
	Size          int64       `json:"archive_size"`
	Member        string      `json:"member,omitempty"`
	MemberSHA256  string      `json:"member_sha256,omitempty"`
	Go            *GoIdentity `json:"go,omitempty"`
	Signature     *Signature  `json:"signature,omitempty"`
	Class         Class       `json:"class"`
	Reason        Reason      `json:"reason"`
}

type GoIdentity struct {
	Command       string `json:"command"`
	ModuleVersion string `json:"module_version"`
	Revision      string `json:"vcs_revision"`
	Modified      *bool  `json:"vcs_modified"`
}

func assetName(program, arch string) string { return program + "_darwin_" + arch + ".tar.gz" }

func Assets() []string {
	var names []string
	for _, p := range programs {
		for _, arch := range arches {
			names = append(names, assetName(p.name, arch))
		}
	}
	return names
}

func Complete(inv Inventory) error {
	if len(inv.Unexpected) != 0 {
		return fmt.Errorf("%s: %s", inv.Unexpected[0].Archive, inv.Unexpected[0].Reason)
	}
	want := Assets()
	if len(inv.Entries) != len(want) {
		return errors.New("incomplete release inventory")
	}
	for i, e := range inv.Entries {
		if e.Archive != want[i] || e.Archive != assetName(e.Program, e.Target) {
			return fmt.Errorf("%s: unexpected release record", e.Archive)
		}
		if e.Class != Release || e.Reason != OK {
			return fmt.Errorf("%s: %s", e.Archive, e.Reason)
		}
	}
	return nil
}

func Inspect(ctx context.Context, dir, expectedTeam string, inspector Inspector) (Inventory, error) {
	if expectedTeam == "" || inspector == nil {
		return Inventory{}, errors.New("expected team and signature inspector are required")
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return Inventory{}, err
	}
	sums, err := checksums(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return Inventory{}, err
	}
	assets := make(map[string]os.DirEntry)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".tar.gz") {
			assets[f.Name()] = f
		}
	}
	result := Inventory{Notarization: NotSubmitted}
	for _, p := range programs {
		for _, arch := range arches {
			asset := assetName(p.name, arch)
			e := Entry{Program: p.name, Target: arch, Archive: asset, Class: NotRelease, Reason: Absent}
			if f, ok := assets[asset]; ok {
				if !f.Type().IsRegular() {
					e.Reason = InvalidArchive
				} else if err := inspectArchive(ctx, filepath.Join(dir, asset), sums[asset], expectedTeam, p.module, inspector, &e); err != nil {
					if ctx.Err() != nil {
						return Inventory{}, ctx.Err()
					}
					e = Entry{Program: p.name, Target: arch, Archive: asset, Class: NotRelease, Reason: InspectionFailed}
				}
				delete(assets, asset)
			}
			result.Entries = append(result.Entries, e)
		}
	}
	for _, f := range files {
		if _, ok := assets[f.Name()]; !ok {
			continue
		}
		e := Entry{Archive: f.Name(), Class: NotRelease, Reason: UnexpectedName}
		if f.Type().IsRegular() {
			e.ArchiveSHA256, e.Size, err = hashFile(filepath.Join(dir, f.Name()))
			if err != nil {
				return Inventory{}, err
			}
		}
		result.Unexpected = append(result.Unexpected, e)
	}
	return result, ctx.Err()
}

func checksums(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("oversize checksum list")
	}
	sums := make(map[string]string)
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, errors.New("invalid checksum row")
		}
		digest, err := hex.DecodeString(fields[0])
		if err != nil || len(digest) != sha256.Size || sums[fields[1]] != "" {
			return nil, fmt.Errorf("invalid or duplicate checksum: %s", fields[1])
		}
		sums[fields[1]] = hex.EncodeToString(digest)
	}
	return sums, nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
