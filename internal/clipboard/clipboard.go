package clipboard

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/oscommand"
)

const timeout = 2 * time.Second

var ErrUnavailable = unavailableError{}

type unavailableError struct{}

func (unavailableError) Error() string              { return "no clipboard here" }
func (unavailableError) ClipboardUnavailable() bool { return true }

type reader struct {
	getenv   func(string) string
	lookPath func(string) (string, error)
	run      oscommand.Runner
	input    func(context.Context, string, string) error
}

var systemReader = reader{
	getenv:   os.Getenv,
	lookPath: exec.LookPath,
	run:      oscommand.Output,
	input:    oscommand.Input,
}

func Write(ctx context.Context, text string) error {
	return systemReader.write(ctx, text)
}

func (r reader) write(ctx context.Context, text string) error {
	if !r.available() {
		return ErrUnavailable
	}
	const name = "/usr/bin/pbcopy"
	if _, err := r.lookPath(name); err != nil {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := r.input(ctx, name, text)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (r reader) available() bool {
	if r.getenv("SSH_CONNECTION") != "" || r.getenv("SSH_TTY") != "" {
		return false
	}
	for _, name := range []string{"osascript", "pbpaste"} {
		if _, err := r.lookPath(name); err != nil {
			return false
		}
	}
	return true
}

func Read(ctx context.Context) (image []byte, text string, err error) {
	return systemReader.read(ctx)
}

func (r reader) read(ctx context.Context) ([]byte, string, error) {
	if !r.available() {
		return nil, "", ErrUnavailable
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, err := r.run(ctx, "osascript", "-e", "the clipboard as «class PNGf»")
	if isTimeout(ctx, err) {
		return nil, "", context.DeadlineExceeded
	}
	if errors.Is(err, exec.ErrNotFound) {
		return nil, "", ErrUnavailable
	}
	if err == nil {
		if png, ok := parsePNGf(out); ok {
			return png, "", nil
		}
	}

	txt, err := r.run(ctx, "pbpaste")
	if isTimeout(ctx, err) {
		return nil, "", context.DeadlineExceeded
	}
	if errors.Is(err, exec.ErrNotFound) {
		return nil, "", ErrUnavailable
	}
	if err == nil && len(txt) > 0 {
		return nil, string(txt), nil
	}
	return nil, "", nil
}

func isTimeout(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func parsePNGf(out []byte) ([]byte, bool) {
	s := strings.TrimSpace(string(out))
	const prefix = "«data PNGf"
	const suffix = "»"
	if !strings.HasPrefix(s, prefix) || !strings.HasSuffix(s, suffix) {
		return nil, false
	}
	hexBody := strings.TrimSpace(s[len(prefix) : len(s)-len(suffix)])
	if hexBody == "" {
		return nil, false
	}
	data, err := hex.DecodeString(hexBody)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}
