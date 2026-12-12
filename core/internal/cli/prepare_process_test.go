package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
)

func preparationProcess(t *testing.T, ctx context.Context, directory string, observer *preparationObserver) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, executable, "--data-dir", directory, "prepare", "--request-stdin")
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"TMPDIR=" + os.TempDir(),
		"BIV_CORE_TEST_CLI_PROCESS=1",
		"BIV_CORE_TEST_BOOTSTRAP_OBSERVER=" + observer.address,
	}
	command.Stdin = strings.NewReader(`{"version":1,"required_features":["runtime.prepare.v1"]}`)
	return command
}

func preparationDirectory(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "biv-core-prepare-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	if err := control.Initialize(filepath.Join(directory, "control")); err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestPrepareConcurrentProcessesConvergeOnOneRuntime(t *testing.T) {
	directory := preparationDirectory(t)
	observer := observePreparation(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	type outcome struct {
		receipt preparationReceipt
		err     error
	}
	results := make(chan outcome, 4)
	for range 4 {
		command := preparationProcess(t, ctx, directory, observer)
		go func() {
			var out, diagnostic bytes.Buffer
			command.Stdout, command.Stderr = &out, &diagnostic
			err := command.Run()
			var receipt preparationReceipt
			if err == nil {
				err = json.Unmarshal(out.Bytes(), &receipt)
			}
			if err != nil {
				err = fmt.Errorf("prepare process: %w; %s", err, diagnostic.String())
			}
			results <- outcome{receipt, err}
		}()
	}
	var instance string
	var pid, starters int
	for range 4 {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.receipt.Version != 1 || result.receipt.Runtime.InstanceID == "" ||
				result.receipt.Runtime.Directory != directory {
				t.Fatalf("invalid shared readiness receipt: %+v", result.receipt)
			}
			if instance != "" && (result.receipt.Runtime.InstanceID != instance || result.receipt.Runtime.PID != pid) {
				t.Fatal("concurrent preparations returned different runtime instances")
			}
			instance, pid = result.receipt.Runtime.InstanceID, result.receipt.Runtime.PID
			if result.receipt.Started {
				starters++
			}
		case <-ctx.Done():
			t.Fatal("concurrent preparation did not finish")
		}
	}
	if starters != 1 || observer.starts.Load() != 1 {
		t.Fatalf("runtime launch ownership was duplicated: receipts=%d processes=%d", starters, observer.starts.Load())
	}
}

func TestPrepareObserverExitPreservesTheStartingRuntime(t *testing.T) {
	directory := preparationDirectory(t)
	observer := observePreparation(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	firstCtx, disconnect := context.WithCancel(ctx)
	first := preparationProcess(t, firstCtx, directory, observer)
	var firstOut, firstErr bytes.Buffer
	first.Stdout, first.Stderr = &firstOut, &firstErr
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	var peer *preparationPeer
	select {
	case peer = <-observer.entered:
	case <-ctx.Done():
		t.Fatal("runtime subprocess did not reach its startup boundary")
	}
	disconnect()
	if err := first.Wait(); err == nil {
		t.Fatal("disconnected preparation returned success")
	}
	lock, err := os.OpenFile(filepath.Join(directory, "prepare.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	lockErr := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	closeErr := lock.Close()
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if !errors.Is(lockErr, syscall.EWOULDBLOCK) && !errors.Is(lockErr, syscall.EAGAIN) {
		t.Fatalf("observer exit released the child's startup ownership: %v", lockErr)
	}
	second := preparationProcess(t, ctx, directory, observer)
	var out, diagnostic bytes.Buffer
	second.Stdout, second.Stderr = &out, &diagnostic
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	peer.allow(t)
	if err := second.Wait(); err != nil {
		t.Fatalf("replacement observer could not attach: %v; %s", err, diagnostic.String())
	}
	var receipt preparationReceipt
	if err := json.Unmarshal(out.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Started || receipt.Runtime.PID != peer.pid || receipt.Runtime.InstanceID == "" ||
		observer.starts.Load() != 1 {
		t.Fatalf("observer exit cancelled or replaced the shared runtime: %+v, starts=%d", receipt, observer.starts.Load())
	}
}
