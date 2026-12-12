//go:build darwin

package processes_test

import (
	"errors"
	"net"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

func TestFitFollowsTheScreenForTheModelsTerminalsOnly(t *testing.T) {
	m := manager(t)
	modelListener := terminalListener(t)
	owner, request := terminalRequest(t, modelListener)
	model, err := m.StartFitted(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	modelConn, modelReplies, ready := acceptTerminal(t, modelListener)
	if ready.Cols != 80 || ready.Rows != 24 || model.Cols != 80 || model.Rows != 24 {
		t.Fatalf("an unfitted start did not open at the requested size: %+v %+v", ready, model)
	}
	editorListener := terminalListener(t)
	editorOwner, editorRequest := terminalRequest(t, editorListener)
	editorOwner.RunID, editorRequest.RequestID = "editor-draft", "editor-start"
	editor, err := m.StartGuarded(t.Context(), editorOwner, editorRequest, nil)
	if err != nil {
		t.Fatal(err)
	}
	editorConn, editorReplies, _ := acceptTerminal(t, editorListener)

	for _, bad := range []struct {
		session    string
		cols, rows int
	}{{"", 100, 30}, {"session", 0, 30}, {"session", 100, 201}, {"../session", 100, 30}} {
		if err := m.Fit(t.Context(), bad.session, bad.cols, bad.rows); !errors.Is(err, processes.ErrInvalid) {
			t.Fatalf("invalid fit %+v accepted: %v", bad, err)
		}
	}
	if err := m.Fit(t.Context(), owner.SessionID, 100, 30); err != nil {
		t.Fatal(err)
	}
	terminalCommand(t, modelConn, terminalMessage{Command: "signal"})
	if reply := terminalReply(t, modelReplies); reply.Cols != 100 || reply.Rows != 30 {
		t.Fatalf("the running model terminal did not follow the screen: %+v", reply)
	}
	terminalCommand(t, editorConn, terminalMessage{Command: "size"})
	if reply := terminalReply(t, editorReplies); reply.Cols != 80 || reply.Rows != 24 {
		t.Fatalf("the editor terminal was fitted: %+v", reply)
	}
	fitted, _, err := m.Status(model.ID)
	if err != nil || fitted.Cols != 100 || fitted.Rows != 30 || fitted.Request.Cols != 80 || fitted.Request.Rows != 24 {
		t.Fatalf("fitted record: %+v %v", fitted, err)
	}
	view, _, err := m.Snapshot(model.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, event := range view.Events {
		if event.Resize != nil && event.Resize.Cols == 100 && event.Resize.Rows == 30 {
			kinds = append(kinds, event.Kind)
		}
	}
	if len(kinds) != 2 || kinds[0] != "resize_queued" || kinds[1] != "resized" {
		t.Fatalf("fit was not journaled as a resize: %v", kinds)
	}
	if err := m.Fit(t.Context(), owner.SessionID, 100, 30); err != nil {
		t.Fatal(err)
	}
	if again, _, err := m.Status(model.ID); err != nil || again.Sequence != fitted.Sequence {
		t.Fatalf("a repeated size wrote events: %d -> %d %v", fitted.Sequence, again.Sequence, err)
	}

	laterListener := terminalListener(t)
	laterOwner, laterRequest := terminalRequest(t, laterListener)
	laterRequest.RequestID = "pty-later"
	later, err := m.StartFitted(t.Context(), laterOwner, laterRequest)
	if err != nil {
		t.Fatal(err)
	}
	laterConn, _, laterReady := acceptTerminal(t, laterListener)
	if laterReady.Cols != 100 || laterReady.Rows != 30 || later.Cols != 100 || later.Rows != 30 ||
		later.Request.Cols != 80 || later.Request.Rows != 24 {
		t.Fatalf("a later model terminal did not open at the screen's size: %+v %+v", laterReady, later)
	}
	if again, err := m.StartFitted(t.Context(), laterOwner, laterRequest); err != nil || again.ID != later.ID {
		t.Fatalf("a retransmitted fitted start conflicted: %+v %v", again, err)
	}

	for id, conn := range map[string]net.Conn{model.ID: modelConn, editor.ID: editorConn, later.ID: laterConn} {
		terminalCommand(t, conn, terminalMessage{Command: "exit"})
		observe(t, m, id, func(v processes.View) bool { return v.Process.State != processes.Running })
	}
}
