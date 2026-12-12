package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type packet struct {
	ID        uint64          `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

const mockKeychain = "--use-mock-keychain"

type pipe struct {
	mu       sync.Mutex
	writeMu  sync.Mutex
	next     uint64
	waiters  map[uint64]chan packet
	events   chan packet
	done     chan struct{}
	err      error
	input    *os.File
	output   *os.File
	cmd      *exec.Cmd
	exited   chan struct{}
	readDone chan struct{}
	close    sync.Once
	closeErr error
}

func startPipe(ctx context.Context, executable string, args []string) (*pipe, error) {
	childInput, input, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	output, childOutput, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, childInput.Close(), input.Close())
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.ExtraFiles = []*os.File{childInput, childOutput}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	p := &pipe{input: input, output: output, cmd: cmd, waiters: make(map[uint64]chan packet),
		events: make(chan packet, 128), done: make(chan struct{}), exited: make(chan struct{}),
		readDone: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, input.Close(), output.Close(), childInput.Close(), childOutput.Close())
	}
	if err := errors.Join(childInput.Close(), childOutput.Close()); err != nil {
		p.fail(err)
		_ = cmd.Cancel()
		return nil, errors.Join(err, cmd.Wait(), input.Close(), output.Close())
	}
	go func() {
		err := cmd.Wait()
		if err == nil {
			err = io.EOF
		}
		p.fail(fmt.Errorf("Chromium exited: %w", err))
		close(p.exited)
	}()
	go p.receive()
	return p, nil
}

func (p *pipe) fail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err == nil {
		p.err = err
		close(p.done)
	}
}

func (p *pipe) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *pipe) receive() {
	defer close(p.readDone)
	scanner := bufio.NewScanner(p.output)
	scanner.Buffer(make([]byte, 4096), 12<<20)
	scanned := 0
	scanner.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(data[scanned:], 0); i >= 0 {
			end := scanned + i
			scanned = 0
			return end + 1, data[:end], nil
		}
		scanned = len(data)
		if eof && len(data) > 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		var message packet
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			p.fail(fmt.Errorf("invalid CDP packet: %w", err))
			return
		}
		if message.ID != 0 {
			p.mu.Lock()
			waiter := p.waiters[message.ID]
			delete(p.waiters, message.ID)
			p.mu.Unlock()
			if waiter != nil {
				waiter <- message
			}
			continue
		}
		select {
		case p.events <- message:
		case <-p.done:
			return
		default:
			p.fail(errors.New("Chromium event buffer exceeded"))
			return
		}
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	p.fail(fmt.Errorf("read CDP pipe: %w", err))
}

func (p *pipe) call(ctx context.Context, session, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	arguments, err := json.Marshal(params)
	if err != nil {
		return err
	}
	p.mu.Lock()
	if p.err != nil {
		err := p.err
		p.mu.Unlock()
		return err
	}
	p.next++
	id := p.next
	reply := make(chan packet, 1)
	p.waiters[id] = reply
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiters, id)
		p.mu.Unlock()
	}()
	data, err := json.Marshal(packet{ID: id, SessionID: session, Method: method, Params: arguments})
	if err != nil {
		return err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(10 * time.Second)
	}
	p.writeMu.Lock()
	err = p.input.SetWriteDeadline(deadline)
	if err == nil {
		_, err = p.input.Write(append(data, 0))
	}
	p.writeMu.Unlock()
	if err != nil {
		p.fail(err)
		return err
	}
	select {
	case message := <-reply:
		if message.Error != nil {
			return fmt.Errorf("CDP %s: %d %s", method, message.Error.Code, message.Error.Message)
		}
		if result != nil {
			return json.Unmarshal(message.Result, result)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("CDP %s: %w", method, ctx.Err())
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.err
	}
}

func (p *pipe) Close() error {
	p.close.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.call(ctx, "", "Browser.close", map[string]any{}, nil)
		select {
		case <-p.exited:
		case <-ctx.Done():
			_ = p.cmd.Cancel()
			<-p.exited
		}
		if err := p.cmd.Cancel(); err != nil && !errors.Is(err, syscall.ESRCH) {
			p.closeErr = err
		}
		p.fail(errors.New("Chromium connection closed"))
		p.closeErr = errors.Join(p.closeErr, p.input.Close(), p.output.Close())
		<-p.readDone
	})
	return p.closeErr
}
