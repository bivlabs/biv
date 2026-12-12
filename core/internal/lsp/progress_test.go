package lsp

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestQueriesWaitForReportedServerWork(t *testing.T) {
	s := newSession(t.Context(), Server{})
	report := func(method, params string) {
		s.progress(wireMessage{envelope: envelope{JSONRPC: "2.0", Method: method, Params: json.RawMessage(params)}})
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if !s.waitSettled(t.Context(), settleMax) {
		t.Fatal("a server without reported work was not settled")
	}
	report("$/progress", `{"token":"load","value":{"kind":"begin","title":"Loading"}}`)
	report("$/progress", `{"token":7,"value":{"kind":"begin"}}`)
	if s.waitSettled(stopped, settleMax) {
		t.Fatal("a server with running work was settled")
	}
	settled := make(chan bool, 1)
	go func() { settled <- s.waitSettled(t.Context(), settleMax) }()
	report("$/progress", `{"token":"load","value":{"kind":"report","message":"half"}}`)
	report("$/progress", `{"token":"load","value":{"kind":"end"}}`)
	s.mu.Lock()
	running := len(s.work)
	s.mu.Unlock()
	if running != 1 {
		t.Fatalf("one ended token left %d running", running)
	}
	report("$/progress", `{"token":7,"value":{"kind":"end"}}`)
	if !<-settled {
		t.Fatal("the query did not go on once all work ended")
	}
	report("experimental/serverStatus", `{"health":"ok","quiescent":false}`)
	if s.waitSettled(stopped, settleMax) {
		t.Fatal("a busy rust-analyzer status was settled")
	}
	report("experimental/serverStatus", `{"health":"ok","quiescent":true}`)
	if !s.waitSettled(t.Context(), settleMax) {
		t.Fatal("a quiescent status was not settled")
	}
}

func TestQueriesWaitOnceForAServerStatus(t *testing.T) {
	s := newSession(t.Context(), Server{Request: StartRequest{ServerStatus: true}})
	status := func(quiescent string) {
		s.progress(wireMessage{envelope: envelope{JSONRPC: "2.0", Method: "experimental/serverStatus",
			Params: json.RawMessage(`{"health":"ok","quiescent":` + quiescent + `}`)}})
	}
	if s.waitSettled(t.Context(), time.Nanosecond) {
		t.Fatal("a server that had not reported its status was settled")
	}
	if s.waitSettled(t.Context(), time.Hour) {
		t.Fatal("a server still loading was settled")
	}
	status("false")
	if s.waitSettled(t.Context(), time.Hour) {
		t.Fatal("a busy status was settled")
	}
	status("true")
	if !s.waitSettled(t.Context(), time.Hour) {
		t.Fatal("a quiescent status was not settled")
	}
	s.mu.Lock()
	waitedOut := s.waitedOut
	s.mu.Unlock()
	if waitedOut {
		t.Fatal("settling did not let later queries wait again")
	}
}
