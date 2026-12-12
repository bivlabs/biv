package core

import (
	"cmp"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ProcessNoticeSchedule struct {
	First, Every time.Duration
}

type processNotices struct {
	mu   sync.Mutex
	sent map[string]int
}

func (e *Engine) noticeProcesses(j *journal, run Run) ([]provider.Message, error) {
	if e.Processes == nil || !run.Request.AllowExec {
		return nil, nil
	}
	now := time.Now()
	first := cmp.Or(e.config.ProcessNotices.First, 10*time.Minute)
	every := cmp.Or(e.config.ProcessNotices.Every, 30*time.Minute)
	var messages []provider.Message
	for _, record := range e.Processes.List() {
		age := now.Sub(record.CreatedAt)
		if record.State != processes.Running || record.Owner.SessionID != string(run.SessionID) || age < first {
			continue
		}
		due := 1 + int((age-first)/every)
		e.notices.mu.Lock()
		if e.notices.sent == nil {
			e.notices.sent = make(map[string]int)
		}
		sent := e.notices.sent[record.ID]
		e.notices.sent[record.ID] = max(sent, due)
		e.notices.mu.Unlock()
		if due <= sent {
			continue
		}
		command := strings.Join(record.Request.Argv, " ")
		if len(command) > 200 {
			command = command[:200] + "..."
		}
		message := provider.Message{Role: provider.User, Content: fmt.Sprintf(
			"[Biv Core] Background process %s (%s) has been running for %s. Stop it with process_cancel if it is no longer needed.",
			record.ID, command, age.Round(time.Minute))}
		if err := j.append(Event{Kind: "process_notice", Message: &message}); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, nil
}
