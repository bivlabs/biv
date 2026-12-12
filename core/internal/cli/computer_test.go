package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
)

func TestComputerStatusDuringServe(t *testing.T) {
	cli.ServeEnvKeep(t)
	dir, err := os.MkdirTemp("/private/tmp", "biv-i-serve-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := cli.Run(ctx, append([]string{"--data-dir", dir}, args...), cli.Streams{Out: &b, Err: io.Discard})
		return b.String(), err
	}
	if _, err := run("init"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	life, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		done <- cli.Run(life, []string{"--data-dir", dir, "serve"}, cli.Streams{Err: io.Discard,
			Out: readinessProbe(func(p []byte) (int, error) { close(ready); return len(p), nil })})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("serve: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
		for _, name := range []string{"token", "helper.sock", "status.sock"} {
			if _, err := os.Stat(filepath.Join(dir, "helper", name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s after serve: %v", name, err)
			}
		}
	}()
	path := filepath.Join(dir, "helper", "token")
	before, err := os.ReadFile(path)
	if err != nil || len(before) == 0 {
		t.Fatal("helper token missing at readiness", err)
	}
	if _, err := run("serve"); err == nil {
		t.Fatal("second serve took the profile")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("second serve disturbed the helper", err)
	}
	out, err := run("computer", "status")
	if err != nil || !strings.Contains(out, "Computer program: not connected\n") || strings.Contains(out, string(before)) {
		t.Fatal("unexpected computer status or exposed token", err)
	}
	marker := filepath.Join(dir, "helper", "stopped")
	if err := os.WriteFile(marker, []byte("thread"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("computer", "resume"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("resume left the stop latch", err)
	}
}
