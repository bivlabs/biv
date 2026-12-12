package lsp

import (
	"context"
	"errors"
	"fmt"
)

type SynchronizationError struct{ Err error }

func (e *SynchronizationError) Error() string {
	return "synchronize edited documents: " + e.Err.Error()
}
func (e *SynchronizationError) Unwrap() error { return e.Err }

func (m *Manager) WithCurrentDocuments(ctx context.Context, id string, documents []DocumentSnapshot, apply func(context.Context) error) error {
	if len(documents) == 0 || len(documents) > maxDocuments {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, queryMax)
	defer cancel()
	s, err := m.find(id)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(s.queryCtx, cancel)
	defer stop()
	select {
	case s.queryGate <- struct{}{}:
		defer func() { <-s.queryGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, captured := range documents {
		s.mu.Lock()
		doc := s.docs[captured.URI]
		healthy := s.record.State == "running" && !s.stopping
		matched := captured.Current && doc != nil && doc.version == captured.Version &&
			doc.hash == captured.SHA256 && captured.SHA256 == captured.AfterSHA256
		s.mu.Unlock()
		if !healthy {
			return ErrUnavailable
		}
		if !matched {
			return fmt.Errorf("%w: captured LSP document version changed", ErrConflict)
		}
		text, err := s.readDocument(ctx, captured.Path)
		if err != nil {
			return err
		}
		if digest(text) != captured.SHA256 {
			return fmt.Errorf("%w: captured document %s changed after preview", ErrConflict, captured.Path)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	effectErr := apply(ctx)
	syncCtx, syncCancel := context.WithTimeout(context.WithoutCancel(ctx), queryMax)
	defer syncCancel()
	syncStop := context.AfterFunc(s.queryCtx, syncCancel)
	defer syncStop()
	for _, captured := range documents {
		text, err := s.readDocument(syncCtx, captured.Path)
		if err == nil {
			_, err = s.syncDocument(syncCtx, captured.Path, text)
		}
		if err != nil {
			failure := &SynchronizationError{Err: err}
			s.fail(failure)
			return errors.Join(effectErr, failure)
		}
	}
	return effectErr
}
