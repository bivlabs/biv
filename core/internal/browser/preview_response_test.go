package browser

import (
	"context"
	"encoding/json"
	"testing"
)

type responseDriver struct {
	*windowDriver
	last   string
	params map[string]any
	body   string
}

func (d *responseDriver) call(_ context.Context, _, method string, in, out any) error {
	d.last = method
	d.params = in.(map[string]any)
	if method == "Fetch.getResponseBody" {
		return json.Unmarshal([]byte(d.body), out)
	}
	return nil
}

func TestCheckedPreviewRevalidatesActualResponse(t *testing.T) {
	const up = "http://127.0.0.1:4444"
	q := OpenRequest{Visible: true, Dev: true, Loop: true, Workspace: t.TempDir()}
	app := previewOrigin(q, up)
	d := &responseDriver{}
	owned := true
	p := &Page{ctx: t.Context(), window: true, conn: d, session: "s", mainFrame: "main", mode: "dev", origin: up, app: app,
		console: &consoleLog{}, checked: &checkedDocument{url: up + "/app", data: []byte("app")}, checkDevOwner: func(context.Context) error {
			if !owned {
				return ErrNoPage
			}
			return nil
		}}
	pause := func(raw string, status int) {
		params, err := json.Marshal(map[string]any{"requestId": "doc", "frameId": "main", "resourceType": "Document", "responseStatusCode": status, "request": map[string]string{"url": raw, "method": "GET"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.networkEvent(packet{Method: "Fetch.requestPaused", SessionID: "s", Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	address := app.address(up + "/app")
	pause(address, 0)
	if d.last != "Fetch.continueRequest" || d.params["url"] != up+"/app" || d.params["interceptResponse"] != true {
		t.Fatal(d.last, d.params)
	}
	d.body = `{"body":"YXBw","base64Encoded":true}`
	pause(address, 200)
	if d.last != "Fetch.continueRequest" {
		t.Fatal(d.last)
	}
	d.body = `{"body":"changed"}`
	pause(address, 200)
	if d.last != "Fetch.failRequest" {
		t.Fatal(d.last)
	}
	pause(address, 302)
	if d.last != "Fetch.failRequest" {
		t.Fatal(d.last)
	}
	owned = false
	pause(address, 0)
	if d.last != "Fetch.failRequest" {
		t.Fatal(d.last)
	}
}
