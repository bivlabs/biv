package rpc_test

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedAccounts(t *testing.T) {
	f := serveAccounts(t)
	c := f.dial(t)
	var trace bytes.Buffer
	trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	raw := func(v any) json.RawMessage {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal("cannot encode accounts frame")
		}
		return b
	}
	record := func(dir, method, kind string, m p.Message) {
		t.Helper()
		body := m.Params
		if kind == "result" {
			body = m.Result
		}
		if protocolschema.Validate(method, kind, body) != nil {
			t.Fatalf("%s %s violates schema", method, kind)
		}
		m.JSONRPC = "2.0"
		if err := json.NewEncoder(&trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
			t.Fatal("cannot record accounts frame")
		}
	}
	var queued []p.Message
	var incarnation string
	call := func(id, method string, params any) {
		t.Helper()
		c.send(t, id, method, params)
		if q, ok := params.(p.InitializeParams); ok {
			q.Credential = "test-credential"
			params = q
		}
		record("to_engine", method, "params", p.Message{ID: id, Method: method, Params: raw(params)})
		for {
			m := c.receive(t)
			if m.Method == "auth/updated" {
				queued = append(queued, m)
				continue
			}
			if m.ID != id || m.Error != nil {
				t.Fatalf("%s did not succeed", method)
			}
			switch method {
			case "session/initialize":
				var r p.InitializeResult
				if json.Unmarshal(m.Result, &r) != nil || r.Incarnation == "" {
					t.Fatal("initialize failed")
				}
				incarnation = r.Incarnation
				r.Incarnation, r.Engine.Version = "fixture-engine", "development"
				m.Result = raw(r)
			case "session/attach":
				var r p.AttachResult
				if json.Unmarshal(m.Result, &r) != nil || r.Incarnation != incarnation || r.Snapshot == nil || len(r.Snapshot.Auth) != 2 {
					t.Fatal("initial cut lacks account state")
				}
				r.Incarnation = "fixture-engine"
				m.Result = raw(r)
			case "auth/login":
				var r p.AuthLoginResult
				if json.Unmarshal(m.Result, &r) != nil || r.URL != "https://example.invalid/authorize?state=private-fixture" || r.Login != "fixture-"+params.(p.AuthLoginParams).RequestKey {
					t.Fatal("login did not return the live browser handoff")
				}
				r.URL = "[masked]"
				m.Result = raw(r)
			}
			record("to_screen", method, "result", m)
			return
		}
	}
	update := func(state p.SignIn, waiting bool) {
		t.Helper()
		var m p.Message
		if len(queued) != 0 {
			m, queued = queued[0], queued[1:]
		} else {
			m = c.receive(t)
		}
		var u p.AuthChanged
		if m.Method != "auth/updated" || json.Unmarshal(m.Params, &u) != nil || u.Auth.Provider != "openai" ||
			u.Auth.State != state || (u.Auth.Display.Doing != "") != waiting {
			t.Fatal("wrong account transition")
		}
		record("to_screen", m.Method, "params", m)
	}
	call("init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: f.management,
		Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features})
	call("attach", "session/attach", p.AttachParams{})
	call("status", "auth/status", p.Empty{})
	call("login", "auth/login", p.AuthLoginParams{Provider: "openai", RequestKey: "login"})
	update(p.SignedOut, true)
	call("cancel", "auth/cancel", p.AuthCancelParams{Login: "fixture-login", RequestKey: "cancel"})
	update(p.SignedOut, false)
	call("again", "auth/login", p.AuthLoginParams{Provider: "openai", RequestKey: "another-login"})
	update(p.SignedOut, true)
	expiry := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := f.vault.Save(f.ctx, provider.OpenAI, provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-vault-value", ExpiresAt: expiry}); err != nil {
		t.Fatal("fixture credential not admitted")
	}
	update(p.SignedIn, true)
	f.browser.set(false)
	update(p.SignedIn, false)
	call("logout", "auth/logout", p.AuthLogoutParams{Provider: "openai", RequestKey: "logout"})
	update(p.SignedOut, false)
	trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	for _, secret := range []string{f.management, f.issued.Token, "example.invalid", "private-fixture", "fixture-vault-value"} {
		if bytes.Contains(trace.Bytes(), []byte(secret)) {
			t.Fatal("private account data reached the recorder")
		}
	}
	const file = "../../../protocol/testdata/flows/accounts.jsonl"
	if os.Getenv("BIV_ACCOUNTS_RECORDING_UPDATE") == "1" {
		if err := os.WriteFile(file, trace.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(want, trace.Bytes()) {
		t.Fatal("masked accounts flow differs from the recorded conversation")
	}
}
