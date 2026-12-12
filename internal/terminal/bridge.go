package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

var (
	ErrDetached  = errors.New("terminal detached; no cancellation was requested")
	ErrTruncated = errors.New("PTY output retention limit reached; detached rather than accepting blind input")
)

type Peer interface {
	Process(context.Context, string) (protocol.Process, error)
	ProcessEvents(context.Context, string, uint64, func(protocol.ProcessEvent) error) (uint64, error)
	WriteProcess(context.Context, string, protocol.ProcessInput) (protocol.ProcessReceipt, error)
	ResizeProcess(context.Context, string, protocol.ProcessResize) (protocol.ProcessReceipt, error)
}

type Bridge struct {
	Peer          Peer
	ProcessID     string
	Cursor        uint64
	PendingInput  *protocol.ProcessInput
	PendingResize *protocol.ProcessResize
	ctx           context.Context
	in            io.Reader
	out           io.Writer
}

func New(ctx context.Context, peer Peer, processID string) *Bridge {
	return &Bridge{ctx: ctx, Peer: peer, ProcessID: processID}
}

func (b *Bridge) SetStdin(input io.Reader)   { b.in = input }
func (b *Bridge) SetStdout(output io.Writer) { b.out = output }
func (b *Bridge) SetStderr(io.Writer)        {}

type localTerminal struct {
	input   io.ReadCloser
	size    func() (int, int, error)
	restore func() error
}

func (b *Bridge) Run() (err error) {
	if err := protocol.ValidateID(b.ProcessID); err != nil {
		return err
	}
	process, err := b.Peer.Process(b.ctx, b.ProcessID)
	if err != nil {
		return err
	}
	if !process.Request.PTY || process.State != protocol.Running {
		return fmt.Errorf("interactive attachment requires a running PTY; %s is %s", process.ID, process.State)
	}
	if process.DroppedBytes > 0 {
		return ErrTruncated
	}
	if b.PendingInput != nil || b.PendingResize != nil {
		return errors.New("resolve the previous input or resize request before reusing this attachment")
	}
	input, ok := b.in.(*os.File)
	if !ok || b.out == nil {
		return errors.New("interactive PTY attachment requires terminal stdin and an output writer")
	}
	terminal, err := openLocalTerminal(input)
	if err != nil {
		return err
	}
	defer func() {
		if restoreErr := terminal.restore(); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
	}()
	ctx, stop := signal.NotifyContext(b.ctx, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	return b.forward(ctx, terminal.input, terminal.size)
}

func definiteRejection(err error) bool {
	var status *client.HTTPError
	return errors.Is(err, protocol.ErrInvalid) ||
		errors.As(err, &status) && status.Status >= 400 && status.Status < 500
}

func (b *Bridge) resize(ctx context.Context, size func() (int, int, error)) error {
	cols, rows, err := size()
	if err != nil {
		return err
	}
	request := protocol.ProcessResize{RequestID: rand.Text(), Cols: cols, Rows: rows}
	b.PendingResize = &request
	_, err = b.Peer.ResizeProcess(ctx, b.ProcessID, request)
	if err == nil || definiteRejection(err) {
		b.PendingResize = nil
	}
	return err
}

func (b *Bridge) forward(parent context.Context, input io.ReadCloser, size func() (int, int, error)) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if err := b.resize(ctx, size); err != nil {
		_ = input.Close()
		return err
	}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)
	results := make(chan error, 3)
	var workers sync.WaitGroup
	workers.Add(3)
	go func() {
		defer workers.Done()
		cursor, err := b.Peer.ProcessEvents(ctx, b.ProcessID, 0, func(event protocol.ProcessEvent) error {
			if event.Kind == "output_truncated" {
				return ErrTruncated
			}
			if event.Kind == "output" && len(event.Data) != 0 {
				n, err := b.out.Write(event.Data)
				if err != nil {
					return err
				}
				if n != len(event.Data) {
					return io.ErrShortWrite
				}
			}
			return nil
		})
		b.Cursor = cursor
		if err == nil {
			process, inspectErr := b.Peer.Process(ctx, b.ProcessID)
			switch {
			case inspectErr != nil:
				err = inspectErr
			case process.DroppedBytes > 0:
				err = ErrTruncated
			case process.State != protocol.Completed:
				err = fmt.Errorf("process %s is %s: %s", process.ID, process.State, process.Error)
			case process.ExitCode == nil || *process.ExitCode != 0:
				err = errors.New("process ended without an observed zero exit code")
			}
		}
		results <- err
	}()
	go func() {
		defer workers.Done()
		buffer := make([]byte, 4096)
		for {
			n, readErr := input.Read(buffer)
			if ctx.Err() != nil {
				return
			}
			data := buffer[:n]
			detach := bytes.IndexByte(data, 0x1d)
			if detach >= 0 {
				data = data[:detach]
			}
			if len(data) != 0 {
				request := protocol.ProcessInput{RequestID: rand.Text(), Data: bytes.Clone(data)}
				b.PendingInput = &request
				_, err := b.Peer.WriteProcess(ctx, b.ProcessID, request)
				if err == nil || definiteRejection(err) {
					b.PendingInput = nil
				}
				if err != nil {
					results <- fmt.Errorf("process input request %s failed: %w", request.RequestID, err)
					return
				}
			}
			if detach >= 0 || errors.Is(readErr, io.EOF) {
				results <- ErrDetached
				return
			}
			if readErr != nil {
				results <- readErr
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-resized:
				if err := b.resize(ctx, size); err != nil {
					results <- err
					return
				}
			}
		}
	}()
	var result error
	select {
	case result = <-results:
	case <-ctx.Done():
		result = ctx.Err()
	}
	cancel()
	closeErr := input.Close()
	workers.Wait()
	if errors.Is(closeErr, os.ErrClosed) {
		closeErr = nil
	}
	if result == nil && b.PendingInput != nil {
		result = fmt.Errorf("process ended with unresolved input request %s", b.PendingInput.RequestID)
	}
	if result == nil && b.PendingResize != nil {
		result = fmt.Errorf("process ended with unresolved resize request %s", b.PendingResize.RequestID)
	}
	if closeErr != nil {
		return errors.Join(result, closeErr)
	}
	return result
}
