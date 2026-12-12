package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestRestrictedDevRedirectAndListenerChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	t.Setenv("TMPDIR", t.TempDir())
	m, launches := windowManager(t, t.TempDir())
	owned := true
	check := func(context.Context) error {
		if !owned {
			return errors.New("retired listener")
		}
		return nil
	}
	const origin = "http://127.0.0.1:8100"
	const public = "https://public.example/page"
	req := OpenRequest{Workspace: "ws", RunID: "run", URL: origin, Dev: true, CheckDevOwner: check}
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	page := m.pages[pageKey(req.Workspace, req.RunID)]
	driver := (*launches)[0]
	if !slices.Contains(driver.args, "--headless=new") || m.LivePageKind("ws", "run") != DevelopmentPage {
		t.Fatal("owned page not available headlessly")
	}
	wire := &gateDriver{}
	gate := Page{ctx: ctx, m: m, conn: wire, console: &consoleLog{}, mode: "fresh"}
	request := func(method, url, want string) {
		t.Helper()
		args := fmt.Sprintf(`{"requestId":"r","resourceType":"Document","request":{"method":%q,"url":%q}}`, method, url)
		if err := gate.networkEvent(packet{SessionID: "s", Method: "Fetch.requestPaused", Params: json.RawMessage(args)}); err != nil {
			t.Fatal(err)
		}
		if last := wire.calls[len(wire.calls)-1]; last != "s Fetch."+want {
			t.Errorf("%s %s: %s", method, url, last)
		}
	}
	request("GET", public, "continueRequest")
	request("POST", public, "failRequest")
	gate.mode, gate.origin, gate.checkDevOwner = "dev", origin, check
	request("POST", origin+"/form", "continueRequest")
	request("GET", public, "failRequest")
	request("GET", "http://127.0.0.1:8101/", "failRequest")
	request("GET", "data:text/html,redirect", "failRequest")
	refuseAct := func() {
		t.Helper()
		if got := m.LivePageKind("ws", "run"); got != UnknownPage {
			t.Errorf("live kind after target change %d", got)
		}
		page.snap = &snapshotState{gen: 1, refs: map[string]refTarget{"s1e1": {Session: page.session, Backend: 1}}}
		start := len(driver.methods)
		_, err := m.Act(ctx, "ws", "run", ActRequest{Action: "type", Ref: "s1e1", Text: "x"})
		if err == nil || slices.Contains(driver.methods[start:], "Input.insertText") {
			t.Fatal("delivered input after target change", err)
		}
	}
	driver.url = public
	refuseAct()
	driver.url, owned = origin, false
	request("POST", origin+"/form", "failRequest")
	refuseAct()
}
