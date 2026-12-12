package activation_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
)

func TestMissingRegistrationDoesNotCreateConfiguration(t *testing.T) {
	directory := t.TempDir()
	got, err := activation.ReadRegistration(filepath.Join(directory, "missing", "runtime.json"))
	if err != nil || got != nil {
		t.Fatalf("missing registration: %+v %v", got, err)
	}
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 0 {
		t.Fatalf("registration lookup created configuration: %v %v", files, err)
	}
}

func TestChangedExecutableIsRejectedBeforeActivation(t *testing.T) {
	fixture := runtimeBoundary(t, false)
	fixture.registration.SHA256 = strings.Repeat("0", 64)
	path := filepath.Join(t.TempDir(), "runtime.json")
	fixture.writeRegistration(t, path)
	connection := activation.New(path, fixture.socket)
	conn, err := connection.DialContext(t.Context(), "unused", "unused")
	if conn != nil {
		closeErr := conn.Close()
		t.Fatalf("unconfirmed executable was used: %v", closeErr)
	}
	if err == nil || fixture.health.Load() != 0 || fixture.runs.Load() != 0 {
		t.Fatalf("changed executable reached a runtime: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.directory, "preparation-calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("changed executable was launched: %v", err)
	}
}

func TestInvalidRegistrationDoesNotFallBackToAnotherEndpoint(t *testing.T) {
	fixture := runtimeBoundary(t, false)
	path := filepath.Join(t.TempDir(), "runtime.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"unknown":"PRIVATE_CONFIG_VALUE"}`), 0600); err != nil {
		t.Fatal(err)
	}
	connection := activation.New(path, fixture.socket)
	conn, err := connection.DialContext(t.Context(), "unused", "unused")
	if conn != nil {
		closeErr := conn.Close()
		t.Fatalf("invalid registration fell back to a different endpoint: %v", closeErr)
	}
	if err == nil || strings.Contains(err.Error(), "PRIVATE_CONFIG_VALUE") {
		t.Fatalf("invalid registration was accepted or echoed: %v", err)
	}
}

func TestRegistrationRejectsASymlink(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target.json")
	if err := os.WriteFile(target, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "runtime.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := activation.ReadRegistration(path); err == nil {
		t.Fatal("registration followed a symlink")
	}
}

func TestRegistrationRejectsAPipeWithoutWaitingForAWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.json")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := activation.ReadRegistration(path)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("registration accepted a named pipe")
		}
	case <-time.After(5 * time.Second):
		writer, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("registration reader did not stop after cleanup")
		}
		t.Fatal("registration waited for a pipe writer")
	}
}
