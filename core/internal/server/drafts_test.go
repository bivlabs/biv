package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestDraftHTTPBoundaryPersistsTextAndRejectsLostUpdates(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	host := httptest.NewServer(operatorHandler(t, engine))
	t.Cleanup(host.Close)
	key := drafts.Key{Workspace: "/work space & other", SessionID: "S1"}
	path := "/v1/drafts?" + url.Values{"workspace": {key.Workspace}, "session_id": {key.SessionID}}.Encode()
	call := func(method, path string, body []byte, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, host.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := host.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s: status=%d body=%s err=%v", path, resp.StatusCode, data, err)
		}
		return data
	}
	var initial drafts.Record
	if err := json.Unmarshal(call("GET", path, nil, 200), &initial); err != nil || initial.Revision != 0 || initial.Key != key {
		t.Fatalf("initial record: %+v %v", initial, err)
	}
	change := drafts.Change{Key: key, RequestID: "save", Text: "문맥을 보존\n  second line"}
	body, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	var receipt drafts.Receipt
	if err := json.Unmarshal(call("PUT", "/v1/drafts", body, 200), &receipt); err != nil || receipt.Revision != 1 || receipt.Key != key {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
	retry := call("PUT", "/v1/drafts", body, 200)
	var repeated drafts.Receipt
	if err := json.Unmarshal(retry, &repeated); err != nil || repeated != receipt {
		t.Fatal("HTTP retry did not return the same durable receipt")
	}
	change.RequestID, change.Text = "lost-update", "overwrite"
	body, _ = json.Marshal(change)
	call("PUT", "/v1/drafts", body, 409)
	var actual drafts.Record
	if err := json.Unmarshal(call("GET", path, nil, 200), &actual); err != nil || actual.Text != "문맥을 보존\n  second line" {
		t.Fatalf("conflict lost saved text: %+v %v", actual, err)
	}
	call("GET", "/v1/drafts?workspace=relative", nil, 400)
	call("PUT", "/v1/drafts", []byte(`{"unknown":true}`), 400)
}
