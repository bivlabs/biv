package core

import (
	"context"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type removeConversationFake struct{}

func (removeConversationFake) RemoveConversation(context.Context, Run, string, runtools.RemoveConversationArgs) (runtools.RemoveConversationResult, error) {
	return runtools.RemoveConversationResult{}, nil
}
func (removeConversationFake) OfferedTitle(Run, string) string { return "" }

func TestRemoveConversationIsOfferedOnlyToTheAttendedLead(t *testing.T) {
	loop := Request{Workspace: t.TempDir(), Mode: "work", Loop: LoopRequest{Version: 1}}
	for _, tc := range []struct {
		name    string
		run     Run
		remover ConversationRemover
		offered bool
	}{
		{"attended lead", Run{Request: loop}, removeConversationFake{}, true},
		{"no remover", Run{Request: loop}, nil, false},
		{"script", Run{Request: Request{Workspace: loop.Workspace, Mode: "work", Unattended: true}}, removeConversationFake{}, false},
		{"unattended request", Run{Request: Request{Workspace: loop.Workspace, Mode: "work", Loop: loop.Loop, Unattended: true}}, removeConversationFake{}, false},
		{"unattended thread", Run{Attendance: protocol.Unattended, Request: loop}, removeConversationFake{}, false},
		{"reminder", Run{Request: Request{Workspace: loop.Workspace, Mode: "work", Loop: loop.Loop, Reminder: &ReminderOrigin{}}}, removeConversationFake{}, false},
		{"helper", Run{ParentRunID: "lead", Request: loop}, removeConversationFake{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := quarantineToolEngine(t)
			e.config.Conversations = tc.remover
			run := tc.run
			run.ID = "offer"
			j := aarJournal(t, run)
			r, executor := e.runExecutor(t.Context(), j, run, run.Request)
			bound, err := r.bindOffer(t.Context(), executor, j, &contextState{})
			if err != nil {
				t.Fatal(err)
			}
			offered := slices.ContainsFunc(bound.Definitions(), func(d provider.Tool) bool { return d.Name == "remove_conversation" })
			if offered != tc.offered {
				t.Fatalf("offered = %t", offered)
			}
		})
	}
}
