package core

import "fmt"

const MaxRecallCalls = 12

func recallCall(name string) bool {
	switch name {
	case "memory_search", "memory_get", "memory_source", "conversation_search", "conversation_read", "read_run_event":
		return true
	}
	return false
}

func (r runTools) recallBudget() error {
	r.engine.mu.Lock()
	active := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	if active == nil {
		return ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.recallCalls > MaxRecallCalls {
		return fmt.Errorf("%w: recall budget of %d calls exhausted; use retrieved evidence or report missing context", ErrContextLimit, MaxRecallCalls)
	}
	return nil
}
