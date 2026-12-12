package core

import (
	"context"
	"time"
)

func ScanConversationsAt(e *Engine, ctx context.Context, query string, limit int, _ string, before time.Time, eligible func(Run) bool) (ConversationSearch, error) {
	return scanConversations(ctx, &e.mu, e.runs, e.Memory.Forgotten, query, limit, before, eligible, nil)
}
