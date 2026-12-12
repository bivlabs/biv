package videolook

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const Program = "biv-video"

type Kind string

const (
	OK                Kind = "ok"
	UnsupportedFormat Kind = "unsupported_format"
	Damaged           Kind = "damaged"
	Protected         Kind = "protected"
	NoVideo           Kind = "no_video"
	OutsideClip       Kind = "outside_clip"
	TooSlow           Kind = "too_slow"
	ReaderFailed      Kind = "reader_failed"
	ReaderMissing     Kind = "reader_missing"
)

const (
	MaxMoments    = 18
	MaxSheets     = 2
	PerSheet      = 9
	MaxSheetEdge  = 2000
	MaxSheetBytes = 2 << 20
	MaxReply      = 6 << 20
	Limit         = 60 * time.Second
)

var types = map[string]bool{"mov": true, "mp4": true, "m4v": true}

func Type(name string) (string, bool) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	return ext, types[ext]
}

type Request struct {
	File       *os.File
	Type       string
	Start, End *float64
}

type Look struct {
	Kind     Kind
	Duration float64
	Times    []float64
	Sheets   [][]byte
}

type Reader func(context.Context, Request) (Look, error)

func Beside() Reader {
	return func(ctx context.Context, r Request) (Look, error) {
		program, err := videoBesidePath()
		if err != nil {
			return Look{Kind: ReaderMissing}, nil
		}
		return Run(program)(ctx, r)
	}
}

func videoBesidePath() (string, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	return filepath.Join(filepath.Dir(self), Program), err
}

func Run(program string) Reader {
	return func(ctx context.Context, r Request) (Look, error) {
		deadline := time.NewTimer(Limit)
		defer deadline.Stop()
		return look(ctx, program, deadline.C, r)
	}
}

var (
	errReplyTooLong = errors.New("video reply too long")
	errTooSlow      = errors.New("video reader past its deadline")
)

func look[T any](ctx context.Context, program string, expire <-chan T, r Request) (Look, error) {
	if info, err := os.Stat(program); !filepath.IsAbs(program) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return Look{Kind: ReaderMissing}, nil
	}
	if r.File == nil || !types[r.Type] {
		return Look{Kind: UnsupportedFormat}, nil
	}
	running, end := context.WithCancelCause(ctx)
	defer end(nil)
	go func() {
		select {
		case <-expire:
			end(errTooSlow)
		case <-running.Done():
		}
	}()
	out := &videoOutput{limit: MaxReply, over: func() { end(errReplyTooLong) }}
	cmd := exec.CommandContext(running, program, Arguments(r)...)
	cmd.Env, cmd.Dir = []string{}, "/"
	cmd.ExtraFiles = []*os.File{r.File}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	switch {
	case ctx.Err() != nil:
		return Look{}, ctx.Err()
	case errors.Is(context.Cause(running), errTooSlow):
		return Look{Kind: TooSlow}, nil
	case errors.Is(context.Cause(running), errReplyTooLong), err != nil:
		return Look{Kind: ReaderFailed}, nil
	}
	return decode(out.data)
}

func Arguments(r Request) []string {
	args := []string{"--type", r.Type, "--count", strconv.Itoa(MaxMoments)}
	if r.Start != nil {
		args = append(args, "--start", strconv.FormatFloat(*r.Start, 'f', -1, 64))
	}
	if r.End != nil {
		args = append(args, "--end", strconv.FormatFloat(*r.End, 'f', -1, 64))
	}
	return args
}

type videoOutput struct {
	limit int
	data  []byte
	over  func()
	full  bool
}

func (o *videoOutput) Write(p []byte) (int, error) {
	if o.full || len(o.data)+len(p) > o.limit {
		if !o.full {
			o.full = true
			o.over()
		}
		return 0, errReplyTooLong
	}
	o.data = append(o.data, p...)
	return len(p), nil
}
