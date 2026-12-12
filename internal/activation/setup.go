package activation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/bivlabs/biv/internal/protocol"
)

var ErrNotSetUp = errors.New("not set up · run biv setup")

var ErrSetupUnsupported = errors.New("this Biv Core cannot set up Biv")

type SetupError struct{ Reason string }

func (e *SetupError) Error() string {
	if e.Reason == "" {
		return "Biv Core setup did not complete"
	}
	return "Biv Core setup did not complete: " + e.Reason
}

var keyLike = regexp.MustCompile(`[A-Za-z0-9+/=_.-]{24,}`)

func bivCoreReason(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	line := strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "biv-core: ")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, line)
	line = keyLike.ReplaceAllStringFunc(line, func(run string) string {
		if strings.Contains(run, "/") && !strings.ContainsAny(run, "+=") {
			return run
		}
		return "[hidden]"
	})
	if runes := []rune(line); len(runes) > 200 {
		line = string(runes[:200]) + "…"
	}
	return line
}

type SetupBusyError struct{ ActiveWork int }

func (e *SetupBusyError) Error() string {
	return fmt.Sprintf("Biv Core is busy with %d running tasks · run biv setup again when they end", e.ActiveWork)
}

type SetupPlan struct {
	InitialLanguage             string
	BivCore                     string
	DataDir                     string
	RegistrationPath            string
	CapabilityFile              string
	ManagementCapabilityFile    string
	RPCCapabilityFile           string
	RPCManagementCapabilityFile string
	SkillPack                   string
	Biv                         string
	BivSHA256                   string
}

type SetupResult struct {
	Registration Registration
	Outcome      protocol.SetupOutcome
}

func Setup(ctx context.Context, plan SetupPlan) (SetupResult, error) {
	for _, file := range []string{plan.RegistrationPath, plan.CapabilityFile, plan.ManagementCapabilityFile} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return SetupResult{}, fmt.Errorf("create the Biv configuration folder: %w", err)
		}
	}
	registration := Registration{Version: 1, Directory: plan.DataDir,
		CapabilityFile: plan.CapabilityFile, ManagementCapabilityFile: plan.ManagementCapabilityFile,
		RPCCapabilityFile: plan.RPCCapabilityFile, RPCManagementCapabilityFile: plan.RPCManagementCapabilityFile,
		SkillPack: plan.SkillPack}
	request := registration.setupRequest(plan.SkillPack)
	request.InitialLanguage = plan.InitialLanguage
	receipt, err := setupPrepare(ctx, plan.BivCore, plan.DataDir, request)
	if err != nil {
		return SetupResult{}, err
	}
	if receipt.Setup.Status == protocol.SetupWaiting {
		return SetupResult{Outcome: *receipt.Setup}, &SetupBusyError{ActiveWork: receipt.Setup.ActiveWork}
	}
	exe := receipt.Runtime.Executable
	if digest, err := ExecutableDigest(exe); err != nil || digest != receipt.Runtime.ExecutableSHA256 {
		return SetupResult{}, errors.New("Biv Core changed during setup · run biv setup again")
	}
	registration.Executable, registration.SHA256 = exe, receipt.Runtime.ExecutableSHA256
	registration.ExpiresAt, registration.BivCoreVersion = receipt.Setup.ExpiresAt, ExecutableVersion(exe)
	if plan.Biv != "" {
		if err := installPolicy(ctx, exe, plan.DataDir, plan.Biv); err != nil {
			return SetupResult{}, err
		}
	}
	registration.BivSHA256 = plan.BivSHA256
	if err := WriteRegistration(plan.RegistrationPath, registration); err != nil {
		return SetupResult{}, err
	}
	return SetupResult{Registration: registration, Outcome: *receipt.Setup}, nil
}

type UpkeepOptions struct {
	Now        time.Time
	Biv        string
	BivSHA256  string
	SkillPack  func() (string, error)
	RemovePack func(ctx context.Context, path string) error
}

type UpkeepResult struct {
	Notes    []Note
	Prepared bool
}

func Upkeep(ctx context.Context, path string, opts UpkeepOptions) (UpkeepResult, error) {
	var result UpkeepResult
	registration, err := ReadRegistration(path)
	if err != nil {
		return result, err
	}
	if registration == nil {
		return result, ErrNotSetUp
	}
	if registration.ExpiresAt == nil {
		return result, nil
	}
	digest, err := ExecutableDigest(registration.Executable)
	if err != nil {
		return result, fmt.Errorf("Biv Core is missing at %s · biv setup --biv-core PATH", registration.Executable)
	}
	left := registration.ExpiresAt.Sub(opts.Now)
	renew, changed := left <= 7*24*time.Hour, digest != registration.SHA256
	ownChanged := opts.BivSHA256 != "" && opts.BivSHA256 != registration.BivSHA256
	pack := registration.SkillPack
	if ownChanged && opts.SkillPack != nil {
		if unpacked, err := opts.SkillPack(); err == nil {
			pack = unpacked
		}
	}
	updated := *registration
	if renew || changed || pack != registration.SkillPack {
		receipt, err := setupPrepare(ctx, registration.Executable, registration.Directory, registration.setupRequest(pack))
		switch {
		case err != nil && changed:
			return result, fmt.Errorf("Biv Core at %s changed and could not be checked · biv setup", registration.Executable)
		case err != nil:
			note := endsIn(left)
			var refused *SetupError
			if errors.As(err, &refused) && refused.Reason != "" {
				note.Reason = refused.Reason
			}
			result.Notes = append(result.Notes, note)
		case receipt.Setup.Status == protocol.SetupWaiting:
			result.Prepared = true
			if changed {
				result.Notes = append(result.Notes, Note{Kind: NoteUpdateWaits, Count: receipt.Setup.ActiveWork})
			}
			if renew {
				result.Notes = append(result.Notes, endsIn(left))
			}
		case receipt.Runtime.ExecutableSHA256 != digest:
			return result, errors.New("Biv Core changed while it was checked · start biv again")
		default:
			result.Prepared = true
			updated.ExpiresAt = receipt.Setup.ExpiresAt
			if changed {
				version := ExecutableVersion(registration.Executable)
				result.Notes = append(result.Notes, Note{Kind: NoteUpdated})
				updated.SHA256, updated.BivCoreVersion = digest, version
			}
			if pack != registration.SkillPack {
				if registration.SkillPack != "" && opts.RemovePack != nil {
					_ = opts.RemovePack(ctx, registration.SkillPack)
				}
				updated.SkillPack = pack
			}
		}
	}
	if ownChanged && opts.Biv != "" && installPolicy(ctx, registration.Executable, registration.Directory, opts.Biv) == nil {
		updated.BivSHA256 = opts.BivSHA256
	}
	if !sameRegistration(updated, *registration) {
		if err := WriteRegistration(path, updated); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (r Registration) setupRequest(pack string) protocol.PreparationSetup {
	return protocol.PreparationSetup{ClientName: "biv", CapabilityFile: r.CapabilityFile,
		ManagementCapabilityFile: r.ManagementCapabilityFile, RPCCapabilityFile: r.RPCCapabilityFile,
		RPCManagementCapabilityFile: r.RPCManagementCapabilityFile, SkillPack: pack}
}

func sameRegistration(a, b Registration) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Equal(left, right)
}

func ExecutableVersion(path string) string {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return ""
	}
	return protocol.ShortBuildVersion(info)
}

func WriteRegistration(path string, registration Registration) (err error) {
	data, err := json.MarshalIndent(registration, "", "  ")
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create the Biv configuration folder: %w", err)
	}
	file, err := os.CreateTemp(directory, ".runtime-*.json")
	if err != nil {
		return fmt.Errorf("write runtime.json: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return errors.Join(fmt.Errorf("write runtime.json: %w", err), file.Close())
	}
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("write runtime.json: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("write runtime.json: %w", err)
	}
	return os.Rename(file.Name(), path)
}

func setupPrepare(ctx context.Context, executable, directory string, setup protocol.PreparationSetup) (protocol.PreparationReceipt, error) {
	body, err := json.Marshal(protocol.PreparationRequest{Version: 1,
		RequiredFeatures: []string{protocol.PreparationFeature, protocol.ClientSetupFeature}, Setup: &setup})
	if err != nil {
		return protocol.PreparationReceipt{}, fmt.Errorf("encode setup request: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "--data-dir", directory, "prepare", "--request-stdin")
	command.Stdin = bytes.NewReader(body)
	var output, stderr preparationOutput
	command.Stdout, command.Stderr = &output, &stderr
	if err := command.Run(); err != nil {
		if strings.Contains(stderr.String(), "required feature") {
			return protocol.PreparationReceipt{}, ErrSetupUnsupported
		}
		return protocol.PreparationReceipt{}, &SetupError{Reason: bivCoreReason(stderr.String())}
	}
	if output.exceeded {
		return protocol.PreparationReceipt{}, errPreparationOutput
	}
	return protocol.ParseSetupReceipt(output.Bytes(), directory)
}

func installPolicy(ctx context.Context, executable, directory, policy string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "--data-dir", directory, "policy", "install", policy)
	var output preparationOutput
	command.Stdout, command.Stderr = &output, io.Discard
	if err := command.Run(); err != nil {
		return fmt.Errorf("Biv Core could not pin Biv's executable (%v)", err)
	}
	return nil
}

func ExecutableDigest(path string) (_ string, err error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", errors.New("not a regular executable")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
