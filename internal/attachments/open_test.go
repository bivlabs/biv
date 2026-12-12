//go:build !windows

package attachments

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestReadRefusesAPathSwappedForAPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, samplePNGBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	swapped := func(name string, flag int, perm os.FileMode) (*os.File, error) {
		if err := os.Remove(name); err != nil {
			return nil, err
		}
		if err := syscall.Mkfifo(name, 0o600); err != nil {
			return nil, err
		}
		return os.OpenFile(name, flag, perm)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readFile(t.Context(), path, swapped)
		done <- err
	}()
	limit, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	select {
	case err := <-done:
		if !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("a pipe was not refused as a picture: %v", err)
		}
	case <-limit.Done():
		if w, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
			<-done
		}
		t.Fatal("reading a path swapped for a pipe waited for a writer")
	}
}

func TestReadChecksAndReadsTheOpenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shot.png")
	data := samplePNGBytes(t)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	opened := 0
	f, err := readFile(t.Context(), path, func(name string, flag int, perm os.FileMode) (*os.File, error) {
		opened++
		return os.OpenFile(name, flag, perm)
	})
	if err != nil || opened != 1 || string(f.Data) != string(data) || f.Ref.Name != "shot.png" {
		t.Fatalf("read %d bytes after %d opens: %v", len(f.Data), opened, err)
	}
	if _, err := Read(t.Context(), t.TempDir()); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a folder was not refused: %v", err)
	}
}
