package lsp

import (
	"context"
	"slices"
	"strings"
)

func (s *session) useDocument(d *document) {
	s.mu.Lock()
	s.uses++
	d.used = s.uses
	s.mu.Unlock()
}

func (s *session) closeLeastUsed(ctx context.Context) error {
	s.mu.Lock()
	var oldest *document
	for _, d := range s.docs {
		if oldest == nil || d.used < oldest.used {
			oldest = d
		}
	}
	s.mu.Unlock()
	if oldest == nil {
		return nil
	}
	return s.closeDocument(ctx, oldest)
}

type DocumentMark struct {
	workspace string
	opened    map[string]uint64
}

func (m *Manager) MarkDocuments(workspace string) DocumentMark {
	mark := DocumentMark{workspace: workspace, opened: map[string]uint64{}}
	for id, s := range m.workspaceSessions(workspace) {
		s.mu.Lock()
		mark.opened[id] = s.uses
		s.mu.Unlock()
	}
	return mark
}

func (m *Manager) CloseDocumentsSince(ctx context.Context, mark DocumentMark) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), queryMax)
	defer cancel()
	for id, s := range m.workspaceSessions(mark.workspace) {
		s.closeOpenedAfter(ctx, mark.opened[id])
	}
}

func (m *Manager) workspaceSessions(workspace string) map[string]*session {
	m.mu.Lock()
	defer m.mu.Unlock()
	sessions := map[string]*session{}
	for id, s := range m.sessions {
		s.mu.Lock()
		if s.record.Request.Workspace == workspace {
			sessions[id] = s
		}
		s.mu.Unlock()
	}
	return sessions
}

func (s *session) closeOpenedAfter(ctx context.Context, since uint64) {
	select {
	case s.queryGate <- struct{}{}:
		defer func() { <-s.queryGate }()
	case <-ctx.Done():
		return
	}
	s.mu.Lock()
	running := s.record.State == "running" && !s.stopping
	var opened []*document
	for _, d := range s.docs {
		if d.opened > since {
			opened = append(opened, d)
		}
	}
	s.mu.Unlock()
	if !running {
		return
	}
	slices.SortFunc(opened, func(a, b *document) int { return strings.Compare(a.path, b.path) })
	for _, d := range opened {
		if s.closeDocument(ctx, d) != nil {
			return
		}
	}
}
