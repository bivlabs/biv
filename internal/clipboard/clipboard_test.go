package clipboard

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestReaderDecodesPNGfHexInMemory(t *testing.T) {
	want := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	var calls []string
	r := reader{
		getenv:   func(string) string { return "" },
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name)
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("missing clipboard deadline")
			}
			return []byte("«data PNGf" + hex.EncodeToString(want) + "»\n"), nil
		},
	}
	img, text, err := r.read(t.Context())
	if err != nil || text != "" || !bytes.Equal(img, want) {
		t.Fatalf("got img=%x text=%q err=%v", img, text, err)
	}
	if len(calls) != 1 || calls[0] != "osascript" {
		t.Fatalf("calls = %v, want only [osascript]", calls)
	}
}

func TestReaderFallsBackToPbpasteWhenOsascriptFindsNoImage(t *testing.T) {
	var calls []string
	r := reader{
		getenv:   func(string) string { return "" },
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name)
			if name == "osascript" {
				return nil, errors.New("exit status 1")
			}
			return []byte("copied text\nline 2"), nil
		},
	}
	img, text, err := r.read(t.Context())
	if err != nil || len(img) != 0 || text != "copied text\nline 2" {
		t.Fatalf("got img=%v text=%q err=%v", img, text, err)
	}
	if len(calls) != 2 || calls[0] != "osascript" || calls[1] != "pbpaste" {
		t.Fatalf("calls = %v, want [osascript pbpaste]", calls)
	}

	r.run = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name == "osascript" {
			return []byte("not pngf"), nil
		}
		return nil, nil
	}
	img, text, err = r.read(t.Context())
	if err != nil || len(img) != 0 || text != "" {
		t.Fatalf("empty clipboard returned img=%v text=%q err=%v", img, text, err)
	}
}

func TestReaderUnavailableOverSSHOrMissingBinaries(t *testing.T) {
	for _, env := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		ran := false
		r := reader{
			getenv: func(k string) string {
				if k == env {
					return "1"
				}
				return ""
			},
			lookPath: func(string) (string, error) { ran = true; return "/bin/x", nil },
			run:      func(context.Context, string, ...string) ([]byte, error) { ran = true; return nil, nil },
		}
		if _, _, err := r.read(t.Context()); !errors.Is(err, ErrUnavailable) || ran {
			t.Fatalf("%s: err=%v ran=%v", env, err, ran)
		}
	}

	for _, missing := range []string{"osascript", "pbpaste"} {
		ran := false
		r := reader{
			getenv: func(string) string { return "" },
			lookPath: func(name string) (string, error) {
				if name == missing {
					return "", exec.ErrNotFound
				}
				return "/usr/bin/" + name, nil
			},
			run: func(context.Context, string, ...string) ([]byte, error) { ran = true; return nil, nil },
		}
		if _, _, err := r.read(t.Context()); !errors.Is(err, ErrUnavailable) || ran {
			t.Fatalf("missing %s: err=%v ran=%v", missing, err, ran)
		}
	}
}

func TestReaderReportsTimeoutWithDeadlineExceeded(t *testing.T) {
	r := reader{
		getenv:   func(string) string { return "" },
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		run: func(ctx context.Context, name string, _ ...string) ([]byte, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > timeout+50*time.Millisecond {
				t.Fatalf("unexpected deadline ok=%v rem=%v", ok, time.Until(deadline))
			}
			return nil, context.DeadlineExceeded
		},
	}
	if _, _, err := r.read(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got err=%v, want DeadlineExceeded", err)
	}
}

func TestWriteUsesBoundedStandardInput(t *testing.T) {
	text := "https://fixture.invalid/?a=1&b=2"
	failed := errors.New("no desktop")
	r := reader{getenv: func(string) string { return "" },
		lookPath: func(name string) (string, error) { return name, nil }}
	for _, want := range []error{nil, failed} {
		calls := 0
		r.input = func(ctx context.Context, name, stdin string) error {
			calls++
			_, bounded := ctx.Deadline()
			if !bounded || name != "/usr/bin/pbcopy" || stdin != text {
				t.Fatal("wrong clipboard command")
			}
			return want
		}
		if err := r.write(t.Context(), text); err != want || calls != 1 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
	r.input = nil
	r.getenv = func(string) string { return "SSH" }
	if err := r.write(t.Context(), text); err != ErrUnavailable {
		t.Fatal(err)
	}
	r.getenv = func(string) string { return "" }
	r.lookPath = func(name string) (string, error) {
		if name == "/usr/bin/pbcopy" {
			return "", exec.ErrNotFound
		}
		return name, nil
	}
	if err := r.write(t.Context(), text); err != ErrUnavailable {
		t.Fatal(err)
	}
}
