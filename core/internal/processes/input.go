package processes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

func (m *Manager) Write(ctx context.Context, id string, input Input) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if !safeID.MatchString(input.RequestID) || len(input.Data) > 64<<10 || len(input.Data) == 0 && !input.EOF {
		return Receipt{}, ErrInvalid
	}
	p, err := m.find(id)
	if err != nil {
		return Receipt{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.record.Request.PTY && input.EOF {
		return Receipt{}, fmt.Errorf("%w: PTY EOF would close the output stream; send an explicit Ctrl-D byte (0x04) instead", ErrInvalid)
	}
	if sequence := p.index.inputs[input.RequestID]; sequence != 0 {
		event, err := p.eventLocked(sequence)
		if err != nil {
			return Receipt{}, err
		}
		if event.Kind != "input_queued" || event.Input == nil || event.Input.RequestID != input.RequestID {
			return Receipt{}, ErrInvalid
		}
		if event.Input.EOF != input.EOF || !bytes.Equal(event.Input.Data, input.Data) {
			return Receipt{}, ErrConflict
		}
		return Receipt{id, input.RequestID, event.Sequence}, nil
	}
	if p.terminal != nil {
		_, tail := p.promptOutput()
		if passwordPrompt.Match(tail) {
			hidden, err := terminalEchoDisabled(p.terminal)
			if err != nil {
				return Receipt{}, fmt.Errorf("%w: cannot verify password prompt echo state", ErrConflict)
			}
			if hidden {
				return Receipt{}, fmt.Errorf("%w: password prompt requires the private input control", ErrInvalid)
			}
		}
	}
	if p.record.State != Running || p.ctx.Err() != nil || p.inputClosed || len(p.inputs) == cap(p.inputs) || p.index.inputBytes+len(input.Data) > 1<<20 {
		return Receipt{}, ErrConflict
	}
	input.Data = bytes.Clone(input.Data)
	if err := p.appendLocked(Event{Kind: "input_queued", Input: &input}); err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{id, input.RequestID, p.record.Sequence}
	p.inputClosed = input.EOF
	p.inputPending++
	p.inputs <- input
	return receipt, nil
}

func (p *session) writeInputs() {
	defer close(p.inputDone)
	for {
		select {
		case <-p.ctx.Done():
			return
		case input := <-p.inputs:
			p.writeMu.Lock()
			if p.ctx.Err() != nil {
				p.writeMu.Unlock()
				return
			}
			var err error
			if len(input.Data) != 0 {
				var n int
				n, err = p.stdin.Write(input.Data)
				if err == nil && n != len(input.Data) {
					err = io.ErrShortWrite
				}
			}
			if err == nil && input.EOF {
				err = p.stdin.Close()
			}
			event := Event{Kind: "input_written", Input: &input}
			if err != nil {
				event.Kind, event.Error = "input_failed", "stdin write failed; partial delivery may have occurred"
			}
			p.mu.Lock()
			persistErr := p.appendLocked(event)
			if persistErr == nil {
				p.inputPending--
			}
			p.mu.Unlock()
			p.writeMu.Unlock()
			if persistErr != nil || err != nil || input.EOF {
				if err != nil && !errors.Is(err, os.ErrClosed) {
					p.cancel()
				}
				return
			}
		}
	}
}
