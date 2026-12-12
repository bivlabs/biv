package processes

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

var passwordPrompt = regexp.MustCompile(`(?i)(?:password|passphrase|pin)(?: for [^\r\n:]{1,200})?:[ \t]*$`)

func (p *session) privateReady() error {
	if p.record.State != Running || p.ctx == nil || p.ctx.Err() != nil || p.terminal == nil ||
		p.inputClosed || p.inputPending != 0 || p.record.DroppedBytes != 0 {
		return fmt.Errorf("%w: private input requires a live PTY with complete output and no queued input", ErrConflict)
	}
	return privateTerminal(p.terminal)
}

func (m *Manager) SecretPrompt(ctx context.Context, id string) (SecretPrompt, error) {
	if err := ctx.Err(); err != nil {
		return SecretPrompt{}, err
	}
	p, err := m.find(id)
	if err != nil {
		return SecretPrompt{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.privateReady(); err != nil {
		return SecretPrompt{}, err
	}
	if p.index.promptOutput <= p.privateAfter {
		return SecretPrompt{}, fmt.Errorf("%w: wait for new terminal prompt output before another private input", ErrConflict)
	}
	hash, preview := p.promptOutput()
	prompt := SecretPrompt{ID: rand.Text(), ProcessID: id, Owner: p.record.Owner,
		Sequence: p.record.Sequence, SHA256: hash, Preview: preview, ExpiresAt: time.Now().UTC().Add(2 * time.Minute)}
	p.privatePrompt = &prompt
	return prompt, nil
}

func (m *Manager) SendSecret(ctx context.Context, id string, input SecretInput) (Event, error) {
	defer clear(input.Data)
	if err := input.Validate(); err != nil {
		return Event{}, err
	}
	m.mu.Lock()
	p := m.sessions[id]
	switch {
	case m.closed:
		m.mu.Unlock()
		return Event{}, ErrClosed
	case m.quarantined[id]:
		m.mu.Unlock()
		return Event{}, ErrQuarantined
	case p == nil:
		m.mu.Unlock()
		return Event{}, ErrNotFound
	}
	m.workers.Add(1)
	m.mu.Unlock()
	defer m.workers.Done()
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if sequence := p.index.secrets[input.RequestID].first; sequence != 0 {
		event, err := p.eventLocked(sequence)
		if err != nil {
			return Event{}, err
		}
		if event.Secret == nil || event.Secret.RequestID != input.RequestID {
			return Event{}, ErrInvalid
		}
		return Event{}, fmt.Errorf("%w: private input is never resent; inspect its receipt", ErrConflict)
	}
	prompt := p.privatePrompt
	if prompt == nil || prompt.ID != input.PromptID || prompt.Sequence != input.Sequence ||
		prompt.SHA256 != input.SHA256 || p.record.Sequence != prompt.Sequence || time.Now().After(prompt.ExpiresAt) {
		return Event{}, fmt.Errorf("%w: private prompt changed or expired; refresh and re-enter", ErrConflict)
	}
	if err := p.privateReady(); err != nil {
		return Event{}, err
	}
	p.privatePrompt = nil
	p.privateAfter = prompt.Sequence
	receipt := SecretReceipt{RequestID: input.RequestID, PromptID: prompt.ID,
		Sequence: prompt.Sequence, SHA256: prompt.SHA256, State: "attempted"}
	if err := p.appendLocked(Event{Kind: "secret_input", Secret: &receipt}); err != nil {
		return Event{}, err
	}
	writeErr := errors.Join(ctx.Err(), p.privateReady())
	if writeErr == nil {
		deadline := time.Now().Add(2 * time.Second)
		if caller, ok := ctx.Deadline(); ok && caller.Before(deadline) {
			deadline = caller
		}
		writeErr = p.terminal.SetWriteDeadline(deadline)
		if writeErr == nil {
			frame := make([]byte, len(input.Data)+1)
			copy(frame, input.Data)
			frame[len(frame)-1] = '\n'
			n, err := p.terminal.Write(frame)
			clear(frame)
			writeErr = err
			if err == nil && n != len(input.Data)+1 {
				writeErr = io.ErrShortWrite
			}
			writeErr = errors.Join(writeErr, p.terminal.SetWriteDeadline(time.Time{}))
		}
	}
	outcome := receipt
	outcome.State = "written"
	event := Event{Kind: "secret_input", Secret: &outcome}
	if writeErr != nil {
		outcome.State = "failed"
		event.Error = "private input delivery failed; partial delivery is possible; inspect without resending"
	}
	return p.appendEventLocked(event)
}

func (m *Manager) SecretReceipt(id, requestID string) (Event, error) {
	if !safeID.MatchString(requestID) {
		return Event{}, ErrInvalid
	}
	p, err := m.find(id)
	if err != nil {
		return Event{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sequence := p.index.secrets[requestID].latest
	if sequence == 0 {
		return Event{}, ErrNotFound
	}
	event, err := p.eventLocked(sequence)
	if err != nil {
		return Event{}, err
	}
	if event.Secret == nil || event.Secret.RequestID != requestID {
		return Event{}, ErrInvalid
	}
	return event, nil
}
