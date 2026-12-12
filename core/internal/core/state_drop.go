package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
)

type ProviderStateDrop struct {
	Dropped int `json:"dropped"`
}

var errProviderStateRejected = errors.New("provider refused provider-owned state")

const preferenceRefresh = "preference_revision_changed"

func refreshGenerationState(j *journal, history []historyRun, state *contextState, preferences preferenceView) error {
	if preferences.generation == 0 {
		return dropProviderState(j, history, state, "memory_applicability_changed")
	}
	if !state.compacted && !holdsProviderState(state.messages) {
		return nil
	}
	return dropProviderState(j, history, state, preferenceRefresh)
}

func recordedPortable(kind string, c *ContextCheckpoint, derived []byte) ([]byte, error) {
	if kind == "context_provider_state_dropped" && c.Reason == preferenceRefresh && c.Messages == nil {
		return derived, nil
	}
	return json.Marshal(c.Messages)
}

func holdsProviderState(messages []provider.Message) bool {
	return slices.ContainsFunc(messages, func(message provider.Message) bool { return message.Native != nil })
}

func (state *contextState) providerStateDropped() {
	state.compacted, state.nativeRoute = false, nil
	for i := range state.plainRoutes {
		state.plainRoutes[i] = historyRoute{}
	}
}

func dropProviderState(j *journal, history []historyRun, state *contextState, reason string) error {
	original, err := replayHistory(history, true)
	if err != nil {
		return err
	}
	messages := original.plain
	j.mu.Lock()
	err = j.scanLocked(0, j.log.Count(), func(event Event) error {
		if event.Message != nil && event.Kind != "input_sources" {
			message := *event.Message
			message.MemoryReference = event.Kind == "memory_gate" && event.Gate != nil
			messages = append(messages, message)
		}
		if event.ToolFold != nil {
			applyToolFold(messages, *event.ToolFold)
		}
		return nil
	})
	j.mu.Unlock()
	if err != nil {
		return err
	}
	portable, dropped, _ := portableMessages(messages, func(int) bool { return false })
	source, err := json.Marshal(state.messages)
	if err != nil {
		return fmt.Errorf("encode provider state drop source: %w", err)
	}
	after, err := json.Marshal(portable)
	if err != nil {
		return fmt.Errorf("encode context without provider state: %w", err)
	}
	checkpoint := ContextCheckpoint{SourceCount: len(state.messages),
		SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(source)), Messages: portable,
		BeforeBytes: len(source), AfterBytes: len(after), Reason: reason}
	record := checkpoint
	if reason == preferenceRefresh {
		record.Messages = nil
	}
	if err := j.append(Event{Kind: "context_provider_state_dropped", Checkpoint: &record,
		StateDrop: &ProviderStateDrop{Dropped: dropped}}); err != nil {
		return err
	}
	tail := len(state.messages) - state.cut
	if err := state.apply(checkpoint); err != nil {
		return err
	}
	state.cut = len(state.messages) - tail
	state.providerStateDropped()
	return nil
}
