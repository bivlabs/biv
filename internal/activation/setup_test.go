package activation_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func runSetupFixture() int {
	args := os.Args[1:]
	if len(args) < 3 || args[0] != "--data-dir" {
		return 2
	}
	dir, mode := args[1], os.Getenv("BIV_TEST_SETUP_MODE")
	record := func(name, line string) {
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintln(file, line)
			file.Close()
		}
	}
	switch {
	case len(args) == 5 && args[2] == "policy" && args[3] == "install":
		if mode == "policy-fail" {
			return 1
		}
		record("policy-calls", args[4])
		fmt.Println(`{"sha256":"fixture"}`)
		return 0
	case len(args) != 4 || args[2] != "prepare" || args[3] != "--request-stdin":
		return 2
	}
	var request protocol.PreparationRequest
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil || request.Setup == nil {
		return 2
	}
	line, _ := json.Marshal(request)
	record("setup-calls", string(line))
	switch mode {
	case "unsupported":
		fmt.Fprintln(os.Stderr, "biv-core: invalid required feature")
		return 1
	case "fail":
		fmt.Fprintln(os.Stderr, "token sk-PRIVATEFIXTUREVALUE0123456789abcdef")
		fmt.Fprintln(os.Stderr, "biv-core: capability file folder /private/tmp/home/Library/biv is reached through a symlink; key AbCdEf0123456789AbCdEf0123456789\x1b[31m")
		return 1
	}
	exe := os.Getenv("BIV_TEST_SETUP_EXE")
	data, _ := os.ReadFile(exe)
	sum := sha256.Sum256(data)
	receipt := protocol.PreparationReceipt{Version: 1, Runtime: protocol.RuntimeInfo{Product: "biv-core", Version: 1, InstanceID: "fixture",
		PID: os.Getpid(), Socket: filepath.Join(dir, "core.sock"), Directory: dir, GoVersion: "fixture",
		Features:   []string{protocol.PreparationFeature, protocol.ClientFeature, protocol.ClientSetupFeature},
		Executable: exe, ExecutableSHA256: hex.EncodeToString(sum[:])}}
	if mode == "waiting" {
		receipt.Setup = &protocol.SetupOutcome{Status: protocol.SetupWaiting, ActiveWork: 2}
	} else {
		status := mode
		if !slices.Contains([]string{protocol.SetupRenewed, protocol.SetupUnchanged}, status) {
			status = protocol.SetupCreated
		}
		for _, file := range []string{request.Setup.CapabilityFile, request.Setup.ManagementCapabilityFile} {
			key, _ := json.Marshal(map[string]any{"version": 1, "socket": filepath.Join(dir, "core.sock"), "token": "fixture-" + status})
			if err := os.WriteFile(file, key, 0o600); err != nil {
				return 1
			}
		}
		expires := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Second)
		receipt.Setup = &protocol.SetupOutcome{Status: status, ExpiresAt: &expires, Initialized: true}
	}
	if mode == "drift" {
		receipt.Runtime.ExecutableSHA256 = strings.Repeat("ab", 32)
	}
	if err := json.NewEncoder(os.Stdout).Encode(receipt); err != nil {
		return 1
	}
	return 0
}

const failReason = "capability file folder /private/tmp/home/Library/biv is reached through a symlink; key [hidden][31m"

type setupBench struct {
	dir, data, config, registration, bivCore string
}

func newSetupBench(t *testing.T) setupBench {
	t.Helper()
	dir := t.TempDir()
	b := setupBench{dir: dir, data: filepath.Join(dir, "data"), config: filepath.Join(dir, "config")}
	b.registration = filepath.Join(b.config, "runtime.json")
	if err := os.MkdirAll(b.data, 0o700); err != nil {
		t.Fatal(err)
	}
	b.bivCore = filepath.Join(dir, "biv-core")
	b.build(t, "one")
	return b
}

func (b setupBench) build(t *testing.T, note string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\n# build %s\nBIV_TEST_SETUP_HELPER=1 BIV_TEST_SETUP_EXE='%s' exec '%s' \"$@\"\n", note, b.bivCore, exe)
	if err := os.WriteFile(b.bivCore, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (b setupBench) plan() activation.SetupPlan {
	return activation.SetupPlan{BivCore: b.bivCore, DataDir: b.data, RegistrationPath: b.registration,
		CapabilityFile: filepath.Join(b.config, "client.json"), ManagementCapabilityFile: filepath.Join(b.config, "management.json"),
		RPCCapabilityFile: filepath.Join(b.config, "rpc-client.json"), RPCManagementCapabilityFile: filepath.Join(b.config, "rpc-management.json"),
		SkillPack: filepath.Join(b.dir, "pack-a"), Biv: "/opt/biv/bin/biv", BivSHA256: strings.Repeat("1", 64)}
}

func (b setupBench) lines(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(b.data, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (b setupBench) read(t *testing.T) activation.Registration {
	t.Helper()
	registration, err := activation.ReadRegistration(b.registration)
	if err != nil || registration == nil {
		t.Fatalf("runtime.json: %v %v", registration, err)
	}
	return *registration
}

func digestOf(t *testing.T, path string) string {
	t.Helper()
	digest, err := activation.ExecutableDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func noteLines(notes []activation.Note) []string {
	lines := make([]string, 0, len(notes))
	for _, n := range notes {
		lines = append(lines, n.String())
	}
	return lines
}

func TestSetupPairsPinsAndWritesTheRegistration(t *testing.T) {
	b := newSetupBench(t)
	result, err := activation.Setup(t.Context(), b.plan())
	if err != nil {
		t.Fatal(err)
	}
	got := b.read(t)
	if got.Executable != b.bivCore || got.SHA256 != digestOf(t, b.bivCore) || got.Directory != b.data || got.ExpiresAt == nil ||
		got.SkillPack != b.plan().SkillPack || got.BivSHA256 != b.plan().BivSHA256 || got.CapabilityFile != b.plan().CapabilityFile ||
		got.ManagementCapabilityFile != b.plan().ManagementCapabilityFile || got.RPCCapabilityFile != b.plan().RPCCapabilityFile ||
		got.RPCManagementCapabilityFile != b.plan().RPCManagementCapabilityFile || result.Outcome.Status != protocol.SetupCreated {
		t.Fatalf("registration %+v, outcome %+v", got, result.Outcome)
	}
	if info, err := os.Stat(b.registration); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("runtime.json mode: %v %v", info, err)
	}
	calls := b.lines(t, "setup-calls")
	var request protocol.PreparationRequest
	if len(calls) != 1 || json.Unmarshal([]byte(calls[0]), &request) != nil ||
		!slices.Equal(request.RequiredFeatures, []string{protocol.PreparationFeature, protocol.ClientSetupFeature}) ||
		*request.Setup != (protocol.PreparationSetup{ClientName: "biv", CapabilityFile: b.plan().CapabilityFile,
			ManagementCapabilityFile: b.plan().ManagementCapabilityFile, RPCCapabilityFile: b.plan().RPCCapabilityFile,
			RPCManagementCapabilityFile: b.plan().RPCManagementCapabilityFile, SkillPack: b.plan().SkillPack}) {
		t.Fatalf("setup request: %v", calls)
	}
	if !slices.Equal(b.lines(t, "policy-calls"), []string{"/opt/biv/bin/biv"}) {
		t.Fatalf("policy: %v", b.lines(t, "policy-calls"))
	}
	again := b.plan()
	again.Biv = ""
	t.Setenv("BIV_TEST_SETUP_MODE", protocol.SetupUnchanged)
	if result, err := activation.Setup(t.Context(), again); err != nil || result.Outcome.Status != protocol.SetupUnchanged ||
		len(b.lines(t, "policy-calls")) != 1 || b.read(t).BivSHA256 != again.BivSHA256 {
		t.Fatalf("a second setup: %+v %v, policy %v", result.Outcome, err, b.lines(t, "policy-calls"))
	}
}

func TestSetupSaysWhyItCouldNotPair(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want func(error) bool
	}{
		{"unsupported", func(err error) bool { return errors.Is(err, activation.ErrSetupUnsupported) }},
		{"fail", func(err error) bool {
			var refused *activation.SetupError
			return errors.As(err, &refused) && err.Error() == "Biv Core setup did not complete: "+failReason
		}},
		{"waiting", func(err error) bool {
			var busy *activation.SetupBusyError
			return errors.As(err, &busy) && busy.ActiveWork == 2 && strings.Contains(err.Error(), "busy with 2 running tasks")
		}},
		{"policy-fail", func(err error) bool { return err != nil && strings.Contains(err.Error(), "could not pin") }},
		{"drift", func(err error) bool {
			return err != nil && strings.Contains(err.Error(), "Biv Core changed during setup")
		}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			b := newSetupBench(t)
			t.Setenv("BIV_TEST_SETUP_MODE", tc.mode)
			if _, err := activation.Setup(t.Context(), b.plan()); !tc.want(err) {
				t.Fatalf("%v", err)
			}
			if _, err := os.Stat(b.registration); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("runtime.json was written: %v", err)
			}
		})
	}
}

func TestUpkeepKeepsASetUpConnectionQuietly(t *testing.T) {
	now := time.Now()
	setUp := func(t *testing.T, change func(*activation.Registration)) setupBench {
		t.Helper()
		b := newSetupBench(t)
		if _, err := activation.Setup(t.Context(), b.plan()); err != nil {
			t.Fatal(err)
		}
		r := b.read(t)
		change(&r)
		if err := activation.WriteRegistration(b.registration, r); err != nil {
			t.Fatal(err)
		}
		return b
	}
	in := func(d time.Duration) *time.Time { at := now.Add(d); return &at }
	opts := activation.UpkeepOptions{Now: now, BivSHA256: strings.Repeat("1", 64)}
	if _, err := activation.Upkeep(t.Context(), filepath.Join(t.TempDir(), "runtime.json"), opts); !errors.Is(err, activation.ErrNotSetUp) {
		t.Fatalf("before setup: %v", err)
	}
	t.Run("written by hand", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = nil; r.SHA256 = strings.Repeat("0", 64) })
		result, err := activation.Upkeep(t.Context(), b.registration, opts)
		if err != nil || len(result.Notes) != 0 || result.Prepared || len(b.lines(t, "setup-calls")) != 1 {
			t.Fatalf("%+v %v", result, err)
		}
	})
	t.Run("fresh", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(20 * 24 * time.Hour) })
		result, err := activation.Upkeep(t.Context(), b.registration, opts)
		if err != nil || len(result.Notes) != 0 || result.Prepared || len(b.lines(t, "setup-calls")) != 1 {
			t.Fatalf("%+v %v", result, err)
		}
	})
	t.Run("renewed within seven days", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(3 * 24 * time.Hour) })
		t.Setenv("BIV_TEST_SETUP_MODE", protocol.SetupRenewed)
		result, err := activation.Upkeep(t.Context(), b.registration, opts)
		if err != nil || len(result.Notes) != 0 || !result.Prepared || len(b.lines(t, "setup-calls")) != 2 ||
			b.read(t).ExpiresAt.Before(now.Add(20*24*time.Hour)) {
			t.Fatalf("%+v %v, expires %v", result, err, b.read(t).ExpiresAt)
		}
		calls := b.lines(t, "setup-calls")
		if calls[1] != calls[0] {
			t.Fatal("renewal did not request the original delivery paths")
		}
	})
	t.Run("renewal failed", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(47 * time.Hour) })
		t.Setenv("BIV_TEST_SETUP_MODE", "fail")
		result, err := activation.Upkeep(t.Context(), b.registration, opts)
		if err != nil || !slices.Equal(noteLines(result.Notes), []string{"connection ends in 2 days · biv setup · " + failReason}) || result.Prepared {
			t.Fatalf("%+v %v", result, err)
		}
		r := b.read(t)
		r.ExpiresAt = in(-time.Hour)
		activation.WriteRegistration(b.registration, r)
		if result, _ := activation.Upkeep(t.Context(), b.registration, opts); !slices.Equal(noteLines(result.Notes), []string{"connection ended · biv setup · " + failReason}) {
			t.Fatalf("ended: %+v", result)
		}
		r.ExpiresAt = in(20 * time.Hour)
		activation.WriteRegistration(b.registration, r)
		if result, _ := activation.Upkeep(t.Context(), b.registration, opts); !slices.Equal(noteLines(result.Notes), []string{"connection ends in 1 day · biv setup · " + failReason}) {
			t.Fatalf("one day: %+v", result)
		}
	})
	t.Run("Biv Core updated at the same path", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(20 * 24 * time.Hour); r.BivCoreVersion = "v1" })
		b.build(t, "two")
		result, err := activation.Upkeep(t.Context(), b.registration, opts)
		r := b.read(t)
		if err != nil || !slices.Equal(result.Notes, []activation.Note{{Kind: activation.NoteUpdated}}) || !result.Prepared ||
			r.SHA256 != digestOf(t, b.bivCore) || r.BivCoreVersion != "" {
			t.Fatalf("%+v %v, %+v", result, err, r)
		}
	})
	t.Run("the update waits for running work", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(3 * 24 * time.Hour) })
		pinned := b.read(t).SHA256
		b.build(t, "two")
		t.Setenv("BIV_TEST_SETUP_MODE", protocol.SetupWaiting)
		result, err := activation.Upkeep(t.Context(), b.registration, opts)
		if err != nil || !slices.Equal(noteLines(result.Notes), []string{"update waits for 2 running tasks", "connection ends in 3 days · biv setup"}) ||
			!result.Prepared || b.read(t).SHA256 != pinned {
			t.Fatalf("%+v %v", result, err)
		}
	})
	t.Run("Biv Core changed while it was checked", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(3 * 24 * time.Hour) })
		t.Setenv("BIV_TEST_SETUP_MODE", "drift")
		if _, err := activation.Upkeep(t.Context(), b.registration, opts); err == nil || !strings.Contains(err.Error(), "changed while it was checked") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a changed Biv Core that cannot be checked", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(20 * 24 * time.Hour) })
		b.build(t, "two")
		t.Setenv("BIV_TEST_SETUP_MODE", "fail")
		if _, err := activation.Upkeep(t.Context(), b.registration, opts); err == nil || !strings.Contains(err.Error(), "changed and could not be checked") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("Biv Core gone", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(20 * 24 * time.Hour) })
		os.Remove(b.bivCore)
		if _, err := activation.Upkeep(t.Context(), b.registration, opts); err == nil || !strings.Contains(err.Error(), "Biv Core is missing at "+b.bivCore) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("Biv changed", func(t *testing.T) {
		b := setUp(t, func(r *activation.Registration) { r.ExpiresAt = in(20 * 24 * time.Hour) })
		var removed []string
		changed := opts
		changed.Biv, changed.BivSHA256 = "/opt/biv/bin/biv-2", strings.Repeat("2", 64)
		changed.SkillPack = func() (string, error) { return filepath.Join(b.dir, "pack-b"), nil }
		changed.RemovePack = func(_ context.Context, path string) error { removed = append(removed, path); return nil }
		result, err := activation.Upkeep(t.Context(), b.registration, changed)
		r := b.read(t)
		calls := b.lines(t, "setup-calls")
		if err != nil || len(result.Notes) != 0 || r.BivSHA256 != changed.BivSHA256 || r.SkillPack != filepath.Join(b.dir, "pack-b") ||
			!slices.Equal(removed, []string{filepath.Join(b.dir, "pack-a")}) || len(calls) != 2 || !strings.Contains(calls[1], "pack-b") ||
			!slices.Equal(b.lines(t, "policy-calls"), []string{"/opt/biv/bin/biv", "/opt/biv/bin/biv-2"}) {
			t.Fatalf("%+v %v, %+v, removed %v, calls %v", result, err, r, removed, calls)
		}
	})
}

func TestTheRegistrationKeepsWhatSetupWrote(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runtime.json")
	expires := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	good := activation.Registration{Version: 1, Executable: "/bin/biv-core", SHA256: strings.Repeat("ab", 32), Directory: "/d",
		CapabilityFile: "/c/client.json", ManagementCapabilityFile: "/c/management.json", ExpiresAt: &expires,
		SkillPack: "/s/pack", BivCoreVersion: "v0.2.0", BivSHA256: strings.Repeat("cd", 32)}
	if err := activation.WriteRegistration(path, good); err != nil {
		t.Fatal(err)
	}
	if got, err := activation.ReadRegistration(path); err != nil || got == nil || !got.ExpiresAt.Equal(expires) || got.SkillPack != good.SkillPack ||
		got.BivCoreVersion != good.BivCoreVersion || got.BivSHA256 != good.BivSHA256 {
		t.Fatalf("%+v %v", got, err)
	}
	for name, change := range map[string]func(*activation.Registration){
		"a short Biv digest":             func(r *activation.Registration) { r.BivSHA256 = "cd" },
		"a version with a newline":       func(r *activation.Registration) { r.BivCoreVersion = "v1\nv2" },
		"a relative skill pack":          func(r *activation.Registration) { r.SkillPack = "pack" },
		"a relative RPC path":            func(r *activation.Registration) { r.RPCCapabilityFile = "rpc.json" },
		"an unclean RPC management path": func(r *activation.Registration) { r.RPCManagementCapabilityFile = dir + "/./manage.json" },
	} {
		bad := good
		change(&bad)
		if err := activation.WriteRegistration(path, bad); err != nil {
			t.Fatal(err)
		}
		if got, err := activation.ReadRegistration(path); err == nil {
			t.Errorf("%s was read: %+v", name, got)
		}
	}
}

func TestAPreparedConnectionSkipsItsOwnPreparation(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "biv-mark-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	exe := filepath.Join(dir, "biv-core")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runtime.json")
	if err := activation.WriteRegistration(path, activation.Registration{Version: 1, Executable: exe, SHA256: strings.Repeat("0", 64),
		Directory: dir, CapabilityFile: filepath.Join(dir, "client.json")}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := activation.New(path, "/unused.sock").DialContext(ctx, "unix", ""); !errors.Is(err, activation.ErrBuildChanged) {
		t.Fatalf("an unprepared connection: %v", err)
	}
	connection := activation.New(path, "/unused.sock")
	if err := connection.MarkPrepared(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := connection.DialContext(ctx, "unix", "")
	if err != nil {
		t.Fatalf("a prepared connection: %v", err)
	}
	conn.Close()
}
