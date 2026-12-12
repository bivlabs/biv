package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/server"
)

type setupReceipt struct {
	Version int  `json:"version"`
	Started bool `json:"started"`
	Runtime struct {
		PID              int    `json:"pid"`
		InstanceID       string `json:"instance_id"`
		Executable       string `json:"executable"`
		ExecutableSHA256 string `json:"executable_sha256"`
	} `json:"runtime"`
	Setup struct {
		Status      string     `json:"status"`
		ExpiresAt   *time.Time `json:"expires_at"`
		ActiveWork  int        `json:"active_work"`
		Initialized bool       `json:"initialized"`
		Replaced    bool       `json:"replaced"`
	} `json:"setup"`
}

type setupFiles struct {
	client, management, pack string
}

func newSetupFiles(t *testing.T) setupFiles {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pack := filepath.Join(base, "skills")
	if err := os.Mkdir(pack, 0700); err != nil {
		t.Fatal(err)
	}
	return setupFiles{filepath.Join(base, "biv", "client.json"), filepath.Join(base, "biv", "management.json"), pack}
}

func (f setupFiles) request() string {
	data, _ := json.Marshal(map[string]any{"version": 1, "required_features": []string{server.ClientSetupFeature},
		"setup": map[string]string{"client_name": "biv", "capability_file": f.client,
			"management_capability_file": f.management, "skill_pack": f.pack}})
	return string(data)
}

func readDelivery(t *testing.T, path, socket string) string {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		t.Fatalf("delivery file %s is not private: %v %v", path, info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var delivery struct {
		Version int    `json:"version"`
		Socket  string `json:"socket"`
		Token   string `json:"token"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&delivery); err != nil || delivery.Version != 1 || delivery.Socket != socket || delivery.Token == "" {
		t.Fatalf("delivery file %s: %+v %v", path, delivery, err)
	}
	return delivery.Token
}

func prepareSetup(t *testing.T, directory, request string) (setupReceipt, string, error) {
	t.Helper()
	var out, diagnostics bytes.Buffer
	err := cli.Run(t.Context(), []string{"--data-dir", directory, "prepare", "--request-stdin"},
		cli.Streams{In: strings.NewReader(request), Out: &out, Err: &diagnostics})
	var receipt setupReceipt
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &receipt)
	}
	return receipt, out.String() + diagnostics.String(), err
}

func TestPrepareSetupDeliversPrivateCapabilitiesOnceAndKeepsThem(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) { t.Error("setup contacted a provider") })
	files := newSetupFiles(t)
	socket := filepath.Join(h.directory, "core.sock")
	receipt, output, err := prepareSetup(t, h.directory, files.request())
	if err != nil || receipt.Setup.Status != "created" || receipt.Setup.ExpiresAt == nil || receipt.Setup.Replaced ||
		receipt.Setup.Initialized || time.Until(*receipt.Setup.ExpiresAt) < 29*24*time.Hour {
		t.Fatalf("setup: %+v %v", receipt, err)
	}
	task, management := readDelivery(t, files.client, socket), readDelivery(t, files.management, socket)
	if task == management || strings.Contains(output, task) || strings.Contains(output, management) {
		t.Fatal("setup reused one key or printed key material")
	}
	if log, err := os.ReadFile(filepath.Join(h.directory, "core.log")); err == nil && (bytes.Contains(log, []byte(task)) || bytes.Contains(log, []byte(management))) {
		t.Fatal("setup logged key material")
	}
	record, err := os.ReadFile(filepath.Join(h.directory, "delivered-tokens.json"))
	var delivered struct {
		Version int      `json:"version"`
		Paths   []string `json:"paths"`
	}
	if err != nil || json.Unmarshal(record, &delivered) != nil || delivered.Version != 1 ||
		strings.Join(delivered.Paths, "\n") != files.client+"\n"+files.management ||
		bytes.Contains(record, []byte(task)) || bytes.Contains(record, []byte(management)) {
		t.Fatalf("setup did not record its token files, paths only: %s %v", record, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var runs, packs json.RawMessage
	if err := client.NewWithToken(socket, task).Call(ctx, http.MethodGet, "/v1/runs", nil, &runs); err != nil {
		t.Fatalf("task capability: %v", err)
	}
	if err := client.NewWithToken(socket, task).Call(ctx, http.MethodGet, "/v1/skills/packs", nil, &packs); err == nil {
		t.Fatal("the task capability reached a management route")
	}
	if err := client.NewWithToken(socket, management).Call(ctx, http.MethodGet, "/v1/skills/packs", nil, &packs); err != nil ||
		!strings.Contains(string(packs), files.pack) {
		t.Fatalf("management capability or skill pack: %s %v", packs, err)
	}
	impact := func(token string) bool {
		var auth json.RawMessage
		if err := client.NewWithToken(socket, token).Call(ctx, http.MethodGet, "/v1/auth", nil, &auth); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(auth), "affected_active_work_count")
	}
	if !impact(management) || impact(task) {
		t.Fatal("active-work impact counts do not follow the management capability")
	}
	before, err := os.Stat(files.client)
	if err != nil {
		t.Fatal(err)
	}
	again, _, err := prepareSetup(t, h.directory, files.request())
	if err != nil || again.Setup.Status != "unchanged" || !again.Setup.ExpiresAt.Equal(*receipt.Setup.ExpiresAt) ||
		readDelivery(t, files.client, socket) != task || readDelivery(t, files.management, socket) != management {
		t.Fatalf("repeated setup: %+v %v", again, err)
	}
	if after, err := os.Stat(files.client); err != nil || !os.SameFile(before, after) {
		t.Fatal("an unchanged setup rewrote the capability file")
	}
	if err := os.Remove(files.management); err != nil {
		t.Fatal(err)
	}
	if restored, _, err := prepareSetup(t, h.directory, files.request()); err != nil || restored.Setup.Status != "unchanged" ||
		readDelivery(t, files.management, socket) != management {
		t.Fatalf("a missing capability file was not restored: %+v %v", restored, err)
	}
}

func TestPrepareSetupRefusesUnsafeTargetsWithoutWriting(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) { t.Error("setup contacted a provider") })
	files := newSetupFiles(t)
	relative := setupFiles{"biv/client.json", files.management, files.pack}
	if _, _, err := prepareSetup(t, h.directory, relative.request()); err == nil {
		t.Fatal("a relative capability path was accepted")
	}
	if _, err := os.Stat(filepath.Dir(files.management)); !os.IsNotExist(err) {
		t.Fatalf("a refused setup wrote files: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(files.client), 0700); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(t.TempDir(), "decoy")
	if err := os.WriteFile(decoy, []byte("decoy"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoy, files.client); err != nil {
		t.Fatal(err)
	}
	_, output, err := prepareSetup(t, h.directory, files.request())
	if err == nil || !strings.Contains(err.Error(), "symlink") || strings.Contains(output, "ppc1_") || strings.Contains(err.Error(), "ppc1_") {
		t.Fatalf("a symlinked target was accepted: %v %s", err, output)
	}
	if data, err := os.ReadFile(decoy); err != nil || string(data) != "decoy" {
		t.Fatal("setup wrote through a symlink")
	}
	if _, err := os.Stat(files.management); !os.IsNotExist(err) {
		t.Fatalf("setup wrote the other file after refusing one: %v", err)
	}
}

func TestPrepareSetupWaitsWhileAnOtherBuildHasActiveWork(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	h := newHarnessWith(t, func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		http.Error(w, "fixture released", http.StatusServiceUnavailable)
	}, func(service *server.Server) {
		service.Executable, service.ExecutableSHA256 = "/older/biv-core", "older"
	})
	defer close(release)
	if _, err := h.run(t.Context(), "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--mode", "plan", "--prompt", "hold", "--detach"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture run did not start")
	}
	files := newSetupFiles(t)
	receipt, _, err := prepareSetup(t, h.directory, files.request())
	if err != nil || receipt.Setup.Status != "waiting" || receipt.Setup.ActiveWork != 1 || receipt.Setup.Replaced ||
		receipt.Setup.ExpiresAt != nil || receipt.Runtime.ExecutableSHA256 != "older" {
		t.Fatalf("setup with active work: %+v %v", receipt, err)
	}
	if _, err := h.run(t.Context(), "health"); err != nil {
		t.Fatalf("the busy engine was stopped: %v", err)
	}
	if _, err := os.Stat(files.client); !os.IsNotExist(err) {
		t.Fatalf("a waiting setup wrote capabilities: %v", err)
	}
}

func setupProcess(t *testing.T, ctx context.Context, executable, directory, request string, observer *preparationObserver) (setupReceipt, error) {
	t.Helper()
	command := exec.CommandContext(ctx, executable, "--data-dir", directory, "prepare", "--request-stdin")
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(),
		"BIV_CORE_TEST_CLI_PROCESS=1", "BIV_CORE_TEST_BOOTSTRAP_OBSERVER=" + observer.address}
	command.Stdin = strings.NewReader(request)
	var out, diagnostics bytes.Buffer
	command.Stdout, command.Stderr = &out, &diagnostics
	err := command.Run()
	var receipt setupReceipt
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &receipt)
	}
	if err != nil {
		err = fmt.Errorf("prepare process: %w; %s", err, diagnostics.String())
	}
	return receipt, err
}

func TestPrepareSetupInitializesAnEmptyDataDirectory(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "biv-core-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	directory = filepath.Join(directory, "data")
	observer := observePreparation(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	files := newSetupFiles(t)
	receipt, err := setupProcess(t, ctx, executable, directory, files.request(), observer)
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Started || !receipt.Setup.Initialized || receipt.Setup.Status != "created" || receipt.Setup.Replaced {
		t.Fatalf("first setup: %+v", receipt)
	}
	readDelivery(t, files.client, filepath.Join(directory, "core.sock"))
	readDelivery(t, files.management, filepath.Join(directory, "core.sock"))
}

func TestPrepareSetupReplacesAnIdleEngineFromAnotherExecutable(t *testing.T) {
	directory := preparationDirectory(t)
	observer := observePreparation(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(t.TempDir(), "older-biv-core")
	source, err := os.Open(current)
	if err != nil {
		t.Fatal(err)
	}
	target, err := os.OpenFile(older, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(target, source)
	if err := errors.Join(copyErr, source.Close(), target.Close()); err != nil {
		t.Fatal(err)
	}
	files := newSetupFiles(t)
	first, err := setupProcess(t, ctx, older, directory, files.request(), observer)
	if err != nil || first.Setup.Status != "created" {
		t.Fatalf("setup from the older executable: %+v %v", first, err)
	}
	var oldPeer *preparationPeer
	select {
	case oldPeer = <-observer.entered:
	case <-ctx.Done():
		t.Fatal("the older engine did not start")
	}
	task := readDelivery(t, files.client, filepath.Join(directory, "core.sock"))
	second, err := setupProcess(t, ctx, current, directory, files.request(), observer)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-oldPeer.done:
		if err != nil {
			t.Fatalf("the older engine did not stop cleanly: %v", err)
		}
		oldPeer.stopped.Do(func() {})
	case <-ctx.Done():
		t.Fatal("the older engine kept running")
	}
	resolved, err := filepath.EvalSymlinks(current)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Setup.Replaced || !second.Started || second.Runtime.PID == first.Runtime.PID ||
		second.Runtime.Executable != resolved || second.Setup.Status != "unchanged" ||
		readDelivery(t, files.client, filepath.Join(directory, "core.sock")) != task {
		t.Fatalf("replacement: %+v", second)
	}
}
