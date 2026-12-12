package release

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

type Signature struct {
	Authorities     []string `json:"authorities"`
	TeamID          string   `json:"team_id"`
	Identifier      string   `json:"identifier"`
	Intact          bool     `json:"intact"`
	DeveloperID     bool     `json:"verified_developer_id_application"`
	HardenedRuntime bool     `json:"hardened_runtime"`
	SecureTimestamp bool     `json:"secure_timestamp"`
}

type Inspector interface {
	Inspect(ctx context.Context, path string) (Signature, error)
}

type MacInspector struct{}

func (MacInspector) Inspect(ctx context.Context, path string) (Signature, error) {
	const codesign = "/usr/bin/codesign"
	unsigned := Signature{Authorities: []string{}}
	out, err := exec.CommandContext(ctx, codesign, "--display", "--verbose=4", path).CombinedOutput()
	if ctx.Err() != nil {
		return unsigned, ctx.Err()
	}
	if err != nil {
		if strings.Contains(string(out), "code object is not signed at all") {
			return unsigned, nil
		}
		return unsigned, fmt.Errorf("display signature: %w", err)
	}
	sig := parseDisplay(string(out))
	if sig.Intact, err = validated(ctx, codesign, "--verify", "--strict", path); err != nil {
		return sig, err
	}
	const requirement = "=anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists"
	if sig.DeveloperID, err = validated(ctx, codesign, "--verify", "--strict", "-R", requirement, path); err != nil {
		return sig, err
	}
	return sig, nil
}

func parseDisplay(out string) Signature {
	sig := Signature{Authorities: []string{}}
	for line := range strings.SplitSeq(out, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "Authority":
			sig.Authorities = append(sig.Authorities, value)
		case "TeamIdentifier":
			if value != "not set" {
				sig.TeamID = value
			}
		case "Identifier":
			sig.Identifier = value
		case "Timestamp":
			sig.SecureTimestamp = true
		}
		if rest, ok := strings.CutPrefix(line, "CodeDirectory "); ok {
			sig.HardenedRuntime = codeDirectoryFlags(rest)&0x10000 != 0
		}
	}
	return sig
}

func codeDirectoryFlags(line string) uint64 {
	for field := range strings.FieldsSeq(line) {
		if hex, ok := strings.CutPrefix(field, "flags=0x"); ok {
			hex, _, _ = strings.Cut(hex, "(")
			flags, err := strconv.ParseUint(hex, 16, 32)
			if err == nil {
				return flags
			}
		}
	}
	return 0
}

func validated(ctx context.Context, tool string, args ...string) (bool, error) {
	err := exec.CommandContext(ctx, tool, args...).Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return false, nil
	}
	return err == nil, err
}
