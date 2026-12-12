package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestLoginStartReconnectAndCancelWire(t *testing.T) {
	var starts, cancellations atomic.Int32
	c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/auth/logins":
			starts.Add(1)
			var input protocol.LoginStart
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.RequestID != "login_request" ||
				input.Provider != "openai" || input.ExpectedAuthRevision != 5 {
				t.Errorf("login precondition: %+v %v", input, err)
			}
			w.WriteHeader(http.StatusAccepted)
			authJSON(t, w, `{"login_id":"login1","provider":"openai","state":"awaiting_authorization","sequence":2,"authorization_url":"https://fixture.invalid/authorize"}`)
		case "GET /v1/auth/logins/login1":
			authJSON(t, w, `{"login_id":"login1","provider":"openai","state":"exchanging","sequence":3}`)
		case "GET /v1/auth/logins/login1/events":
			if r.URL.Query().Get("after") != "3" {
				t.Error("login cursor lost on reconnect")
			}
			authJSON(t, w, `{"sequence":4,"info":{"login_id":"login1","provider":"openai","state":"completed","sequence":4}}`+"\n")
		case "DELETE /v1/auth/logins/login1":
			cancellations.Add(1)
			authJSON(t, w, `{"login_id":"login1","provider":"openai","state":"completed","sequence":4}`)
		default:
			t.Errorf("unexpected login request: %s %s", r.Method, r.URL)
		}
	})
	info, err := c.StartLogin(t.Context(), protocol.LoginStart{
		RequestID: "login_request", Provider: "openai", ExpectedAuthRevision: 5,
	})
	if err != nil || info.Terminal() || info.AuthorizationURL == "" {
		t.Fatalf("login acceptance confused with completion: %+v %v", info, err)
	}
	info, err = c.Login(t.Context(), "login1")
	if err != nil || info.State != "exchanging" {
		t.Fatalf("reconnect: %+v %v", info, err)
	}
	var observed []uint64
	err = c.LoginEvents(t.Context(), "login1", info.Sequence, func(event protocol.LoginEvent) error {
		observed = append(observed, event.Sequence)
		return nil
	})
	if err != nil || len(observed) != 1 || observed[0] != 4 || starts.Load() != 1 || cancellations.Load() != 0 {
		t.Fatalf("event reconnect changed login lifetime: %v %v", observed, err)
	}
	info, err = c.CancelLogin(t.Context(), "login1")
	if err != nil || !info.Terminal() || info.State != "completed" || cancellations.Load() != 1 {
		t.Fatalf("cancel concealed committed result: %+v %v", info, err)
	}
}

func TestLoginObserverCancellationNeverCancelsTransaction(t *testing.T) {
	var cancelled atomic.Int32
	c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			cancelled.Add(1)
		}
		if r.URL.Path != "/v1/auth/logins/login1/events" {
			t.Errorf("observer touched unexpected route: %s %s", r.Method, r.URL)
			return
		}
		authJSON(t, w, `{"sequence":2,"info":{"login_id":"login1","provider":"openai","state":"awaiting_authorization","sequence":2}}`+"\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := c.LoginEvents(ctx, "login1", 1, func(protocol.LoginEvent) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || cancelled.Load() != 0 {
		t.Fatalf("observer cancellation changed transaction: %v", err)
	}
}

func TestLoginStreamRejectsWrongIdentityAndRegressingSequence(t *testing.T) {
	for _, test := range []struct {
		name     string
		id       string
		sequence uint64
	}{
		{"wrong identity", "other", 3},
		{"old sequence", "login1", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := authFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
				sequence := strconv.FormatUint(test.sequence, 10)
				authJSON(t, w, `{"sequence":`+sequence+`,"info":{"login_id":"`+test.id+`","provider":"openai","state":"queued","sequence":`+sequence+`}}`+"\n")
			})
			called := false
			err := c.LoginEvents(t.Context(), "login1", 2, func(protocol.LoginEvent) error {
				called = true
				return nil
			})
			if !errors.Is(err, protocol.ErrProtocol) || called {
				t.Fatalf("unrelated or replayed event reached consumer: %v", err)
			}
		})
	}
}
