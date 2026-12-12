package activation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

var errPreparationOutput = fmt.Errorf("%w: execution service preparation output exceeded its limit", protocol.ErrProtocol)

var ErrBuildChanged = errors.New("registered execution service changed; its selected build must be confirmed")

type PreparationError struct{ Err error }

func (e *PreparationError) Error() string { return e.Err.Error() }
func (e *PreparationError) Unwrap() error { return e.Err }

type preparationOutput struct {
	bytes.Buffer
	exceeded bool
	limit    int
}

func (b *preparationOutput) Write(data []byte) (int, error) {
	limit := b.limit
	if limit == 0 {
		limit = 64 << 10
	}
	if b.Len()+len(data) > limit {
		b.exceeded = true
		b.Buffer.Write(data[:limit-b.Len()])
		return len(data), nil
	}
	return b.Buffer.Write(data)
}

func (b *preparationOutput) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, r)
}

func verifyExecutable(registration Registration) (err error) {
	file, err := os.OpenFile(registration.Executable, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open registered execution service: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect registered execution service: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("registered execution service is not a regular executable")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("hash registered execution service: %w", err)
	}
	expected, err := hex.DecodeString(registration.SHA256)
	if err != nil || !bytes.Equal(expected, hash.Sum(nil)) {
		return ErrBuildChanged
	}
	return nil
}

func Prepare(ctx context.Context, registration Registration) (err error) {
	defer func() {
		if err != nil {
			err = &PreparationError{err}
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := verifyExecutable(registration); err != nil {
		return err
	}
	body, err := json.Marshal(protocol.PreparationRequest{Version: 1,
		RequiredFeatures: []string{protocol.PreparationFeature, protocol.ClientFeature}})
	if err != nil {
		return fmt.Errorf("encode preparation request: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, registration.Executable, "--data-dir", registration.Directory,
		"prepare", "--request-stdin")
	command.Stdin = bytes.NewReader(body)
	var output preparationOutput
	command.Stdout, command.Stderr = &output, io.Discard
	runErr := command.Run()
	if output.exceeded {
		return errPreparationOutput
	}
	if runErr != nil {
		return fmt.Errorf("execution service preparation did not complete: %w", errors.Join(runErr, ctx.Err()))
	}
	if _, err := protocol.ParsePreparationReceipt(output.Bytes(), registration.Directory); err != nil {
		return err
	}
	return nil
}
