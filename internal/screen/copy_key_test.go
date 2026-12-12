package screen

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

type copyKeyFake struct {
	texts []string
	err   error
}

func (f *copyKeyFake) write(_ context.Context, text string) error {
	f.texts = append(f.texts, text)
	return f.err
}

func copyKeyScreen(t *testing.T, fake *copyKeyFake) *Model {
	t.Helper()
	m := findScreen(t, detailState(
		findItem("ask", p.RoleUser, "Make the page brighter"),
		findItem("answer", p.RoleBiv, "Sure.\nI changed the colors."),
		findStep("edit", "Edited page.css", "Changed the styles"),
	))
	slot[copyKeySlot](m).write = fake.write
	return m
}

func copyKeyRun(m *Model) tea.Cmd {
	cmd := press(m, 'y', true)
	if cmd != nil {
		m.Update(cmd())
	}
	return cmd
}

func TestCopyKeyWritesTheFocusedAnswerAndRequest(t *testing.T) {
	fake := &copyKeyFake{}
	m := copyKeyScreen(t, fake)
	labels := m.frame.Copy.Clipboard

	m.focus = "answer"
	copyKeyRun(m)
	if len(fake.texts) != 1 || fake.texts[0] != "Sure.\nI changed the colors." || m.notice != labels.CopiedAnswer {
		t.Fatalf("answer: writes %q notice %q", fake.texts, m.notice)
	}

	m.focus = "ask"
	copyKeyRun(m)
	if len(fake.texts) != 2 || fake.texts[1] != "Make the page brighter" || m.notice != labels.CopiedRequest {
		t.Fatalf("request: writes %q notice %q", fake.texts, m.notice)
	}
}

func TestCopyKeyFailureShowsTheFailureLabel(t *testing.T) {
	fake := &copyKeyFake{err: errors.New("no clipboard")}
	m := copyKeyScreen(t, fake)
	m.focus = "answer"
	copyKeyRun(m)
	if len(fake.texts) != 1 || m.notice != m.frame.Copy.Clipboard.CopyFailed {
		t.Fatalf("writes %q notice %q", fake.texts, m.notice)
	}
}

func TestCopyKeyDoesNothingOnOtherItemsOrNone(t *testing.T) {
	fake := &copyKeyFake{}
	m := copyKeyScreen(t, fake)
	m.focus = "edit"
	if cmd := copyKeyRun(m); cmd != nil || len(fake.texts) != 0 || m.notice != "" {
		t.Fatalf("step: cmd %v writes %q notice %q", cmd != nil, fake.texts, m.notice)
	}

	empty := &copyKeyFake{}
	m = findScreen(t, view.State{})
	slot[copyKeySlot](m).write = empty.write
	if cmd := copyKeyRun(m); cmd != nil || len(empty.texts) != 0 || m.notice != "" {
		t.Fatalf("empty: cmd %v writes %q notice %q", cmd != nil, empty.texts, m.notice)
	}
}

func TestCopyKeyIsNotTakenOverACardOrDetails(t *testing.T) {
	fake := &copyKeyFake{}
	m := copyKeyScreen(t, fake)
	m.focus = "answer"
	m.features = withFeature(m.features, feature{name: "copy-key-card", cardOpen: func(*Model) bool { return true }})
	if cmd := copyKeyRun(m); cmd != nil || len(fake.texts) != 0 {
		t.Fatalf("card: cmd %v writes %q", cmd != nil, fake.texts)
	}

	m = copyKeyScreen(t, fake)
	m.focus = "answer"
	press(m, 'o', true)
	if m.detail == nil {
		t.Fatal("details view did not open")
	}
	if copyKeyRun(m); len(fake.texts) != 0 {
		t.Fatalf("details: writes %q", fake.texts)
	}
}
