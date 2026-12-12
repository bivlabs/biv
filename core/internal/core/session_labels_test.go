package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSessionLabelSurvivesRestartWithoutChangingHistory(t *testing.T) {
	inputs := make(chan provider.Input, 2)
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
			inputs <- input
			return provider.Turn{Text: "done"}, nil
		}}}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	input := request(t)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	change := core.SessionLabelChange{Workspace: input.Workspace, SessionID: run.SessionID, RequestID: "label-1", Label: "first plan"}
	receipt, err := engine.ChangeSessionLabel(t.Context(), change)
	if err != nil {
		t.Fatal(err)
	}
	stale := change
	stale.RequestID, stale.Label = "stale", "overwrite"
	if _, err := engine.ChangeSessionLabel(t.Context(), stale); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("stale label accepted: %v", err)
	}
	wrongScope := change
	wrongScope.Workspace = t.TempDir()
	if _, err := engine.ChangeSessionLabel(t.Context(), wrongScope); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("label crossed workspaces: %v", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := engine.ChangeSessionLabel(t.Context(), change)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(receipt)
	got, _ := json.Marshal(retry)
	if string(got) != string(want) {
		t.Fatal("restart retry changed the original label receipt")
	}
	labels, err := engine.SessionLabels(input.Workspace)
	if err != nil || len(labels) != 1 || labels[0].Label != "first plan" || labels[0].Revision != receipt.Sequence ||
		labels[0].RootRunID != run.ID || labels[0].Record == nil {
		t.Fatalf("reopened label = %+v, %v", labels, err)
	}
	next := input
	next.RequestID, next.SessionID = "continue", run.SessionID
	second, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, second.ID)
	for range 2 {
		observed := <-inputs
		for _, message := range observed.Messages {
			if strings.Contains(message.Content, "first plan") {
				t.Fatal("session metadata leaked into model history")
			}
		}
	}
	labels, err = engine.SessionLabels(input.Workspace)
	if err != nil || len(labels) != 1 || labels[0].RootRunID != run.ID {
		t.Fatal("continuation moved the session label to another run")
	}
	clear := change
	clear.RequestID, clear.ExpectedRevision, clear.Label = "clear", receipt.Sequence, ""
	if _, err := engine.ChangeSessionLabel(t.Context(), clear); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"line\nbreak", " control ", string([]byte{0xff})} {
		clear.Label = invalid
		if _, err := engine.ChangeSessionLabel(t.Context(), clear); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid label accepted: %v", err)
		}
	}
}
