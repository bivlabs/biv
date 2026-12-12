//go:build darwin || linux

package recordlog

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAppendPartialWrite(t *testing.T) {
	const fixtureEnv = "BIV_CORE_RECORDLOG_PARTIAL_WRITE_FILE"
	path := os.Getenv(fixtureEnv)
	if path == "" {
		file := fixture(t, "one\n")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAppendPartialWrite$", "-test.count=1")
		command.Env = append(os.Environ(), fixtureEnv+"="+file.Name())
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("partial-write subprocess: %v\n%s", err, output)
		}
		return
	}

	file, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	log, err := Open(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	limit.Cur = 7
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	failure := log.Append([]byte("second"))
	if failure == nil || !strings.Contains(failure.Error(), "write record") || log.Count() != 1 {
		t.Fatalf("partial Append = %v, count %d", failure, log.Count())
	}
	if got := diskContents(t, file); got != "one\nsec" {
		t.Fatalf("ambiguous tail = %q, want partial bytes preserved", got)
	}
	if err := log.Append([]byte("third")); err != failure {
		t.Fatalf("poisoned Append = %v, want %v", err, failure)
	}
	if got := diskContents(t, file); got != "one\nsec" {
		t.Fatalf("poisoned append touched file: %q", got)
	}
	raw, err := log.Read(1)
	if err != nil || string(raw) != "one" {
		t.Fatalf("committed Read = %q, %v", raw, err)
	}
	batch, err := log.Batch(0, 1, 1, 100)
	if err != nil || len(batch) != 1 || string(batch[0]) != "one" {
		t.Fatalf("committed Batch = %q, %v", batch, err)
	}
	if err := log.Scan(0, 1, func(sequence uint64, raw []byte) error {
		if sequence != 1 || string(raw) != "one" {
			t.Fatalf("committed Scan = %d:%q", sequence, raw)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	recovered, err := Open(file, nil)
	if err != nil || recovered.Count() != 1 {
		t.Fatalf("recovery = %v, %v", recovered, err)
	}
	if got := diskContents(t, file); got != "one\n" {
		t.Fatalf("recovery left incomplete tail: %q", got)
	}
}
