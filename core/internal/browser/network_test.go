package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type gateDriver struct {
	driver
	calls  []string
	params []any
}

type labelDriver struct {
	gateDriver
	label, form string
}

func (d *labelDriver) call(ctx context.Context, session, method string, params, out any) error {
	switch method {
	case "Runtime.evaluate":
		return remarshal(map[string]any{"result": map[string]any{"value": location{URL: "https://one.test/page"}}}, out)
	case "Accessibility.getPartialAXTree":
		return remarshal(map[string]any{"nodes": []axNode{node("button", "root", "button", d.label, 7)}}, out)
	case "Runtime.callFunctionOn":
		return remarshal(map[string]any{"result": map[string]string{"value": d.form}}, out)
	}
	return d.gateDriver.call(ctx, session, method, params, out)
}

func TestBrowserIrreversibleUsesLiveNameAndForm(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d := &labelDriver{}
	p := Page{m: &Manager{allowLocal: true}, conn: d, session: "page", snap: &snapshotState{gen: 1, refs: map[string]refTarget{"s1e1": {Backend: 7, Session: "page"}}}}
	for _, tc := range []struct {
		label, form, action string
		submit, want        bool
	}{
		{"Open", "", "click", false, false}, {"Post", "", "click", false, true}, {"결제하기", "", "key", false, true}, {"내용", "게시하기", "type", true, true}, {"Details", "Delete account", "key", false, true}, {"Postcard", "", "click", false, false},
	} {
		d.label, d.form = tc.label, tc.form
		req := ActRequest{Action: tc.action, Ref: "s1e1", Submit: tc.submit, Key: "Enter"}
		i, err := p.impact(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if got := i.Assessment().Danger(); (got != nil) != tc.want || got != nil && got.Class != "browser_irreversible" {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func (d *gateDriver) call(_ context.Context, session, method string, params, out any) error {
	d.calls = append(d.calls, session+" "+method)
	d.params = append(d.params, params)
	switch method {
	case "Fetch.takeResponseBodyAsStream":
		return remarshal(map[string]string{"stream": "fixture"}, out)
	case "IO.read":
		return remarshal(map[string]any{"data": "aGVsbG8=", "base64Encoded": true, "eof": true}, out)
	}
	return nil
}

func TestSiteGateWorkersDialogsAuthAndDownloads(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d := &gateDriver{}
	p := Page{ctx: ctx, m: &Manager{allowLocal: true}, Masked: true, mode: "fresh", window: true, session: "page", mainFrame: "frame", downloadDir: t.TempDir(), conn: d}
	const origin = "https://one.test"
	event := func(session, method, raw string) {
		t.Helper()
		err := handlePageEvent(&p, packet{SessionID: session, Method: method, Params: json.RawMessage(raw)})
		if err != nil {
			t.Fatal(err)
		}
	}
	worker := `{"sessionId":"worker","targetInfo":{"type":"worker","url":"https://one.test/w.js"}}`
	event("page", "Target.attachedToTarget", worker)
	if len(d.calls) != 0 {
		t.Fatal("resumed worker without consent")
	}
	if err := p.setSite(ctx, origin); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(d.params[0])
	if err != nil || !strings.Contains(string(encoded), "wss://one.test/*") {
		t.Fatalf("socket settings %s %v", encoded, err)
	}
	event("page", "Target.attachedToTarget", worker)
	if !slices.Contains(d.calls, "worker Fetch.enable") || d.calls[len(d.calls)-1] != "worker Runtime.runIfWaitingForDebugger" {
		t.Fatal(d.calls)
	}
	event("worker", "Fetch.requestPaused", `{"requestId":"1","request":{"method":"POST","url":"https://one.test/api"}}`)
	if d.calls[len(d.calls)-1] != "worker Fetch.continueRequest" {
		t.Fatal(d.calls)
	}
	event("page", "Page.javascriptDialogOpening", `{"type":"confirm","url":"https://one.test/private?q=x","message":"Publish?"}`)
	snap, err := p.snapshot(ctx, SnapshotRequest{})
	if err != nil || !strings.Contains(snap.Tree, "Publish?") || strings.Contains(snap.URL, "?") {
		t.Fatalf("snapshot %+v %v", snap, err)
	}
	impact, err := p.impact(ctx, ActRequest{Action: "dialog_accept"})
	if err != nil || impact.Assessment().Danger() == nil {
		t.Fatalf("dialog impact %+v %v", impact, err)
	}
	if err := p.answerDialog(ctx, ActRequest{Checked: &impact, Action: "dialog_accept"}); err != nil {
		t.Fatal(err)
	}
	if p.pendingDialog().Origin != "" {
		t.Fatal("answered dialog still open")
	}
	event("page", "Fetch.authRequired", `{"requestId":"auth"}`)
	if !p.authHint || !strings.Contains(fmt.Sprint(d.params[len(d.params)-1]), "CancelAuth") {
		t.Fatal("auth was not sent back to the user")
	}
	event("page", "Fetch.requestPaused", `{"requestId":"attachment","frameId":"frame","request":{"method":"GET","url":"https://one.test/download"},"responseStatusCode":200,"responseHeaders":[{"name":"Content-Disposition","value":"attachment; filename=\"../note.txt\""}]}`)
	files, err := os.ReadDir(p.downloadDir)
	if err != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name(), "-note.txt") {
		t.Fatalf("files %v, %v", files, err)
	}
	content, err := os.ReadFile(filepath.Join(p.downloadDir, files[0].Name()))
	if string(content) != "hello" || err != nil {
		t.Fatalf("download %q %v", content, err)
	}
	event("page", "Fetch.requestPaused", `{"requestId":"redirect","frameId":"frame","resourceType":"Document","request":{"method":"GET","url":"https://two.test/"}}`)
	event("worker", "Fetch.requestPaused", `{"requestId":"2","request":{"method":"POST","url":"https://one.test/api"}}`)
	if d.calls[len(d.calls)-1] != "worker Fetch.failRequest" || p.authorized != "" {
		t.Fatal("worker retained previous site's grant")
	}
}
