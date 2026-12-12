package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLivePageKind(t *testing.T) {
	key := pageKey("workspace", "run")
	p := &Page{mode: "dev", ctx: t.Context()}
	m := &Manager{pages: map[string]*Page{key: p}}
	if m.LivePageKind("other", "run") != UnknownPage || m.LivePageKind("workspace", "other") != UnknownPage {
		t.Fatal("page from a different owner")
	}
	for _, tc := range []struct {
		mode    string
		preview bool
		want    PageKind
	}{{"dev", false, DevelopmentPage}, {"dev", true, UnknownPage}, {"fresh", false, PublicPage}, {"local", false, UnknownPage}} {
		p.mode = tc.mode
		p.preview.Store(tc.preview)
		if got := m.LivePageKind("workspace", "run"); got != tc.want {
			t.Fatalf("%s preview=%t: %d", tc.mode, tc.preview, got)
		}
	}
	delete(m.pages, key)
	if got := m.LivePageKind("workspace", "run"); got != UnknownPage {
		t.Fatalf("closed page: %d", got)
	}
}

type maskDriver struct {
	*windowDriver
	attrs  map[string]map[int][]string
	trees  map[string][]axNode
	failed int
}

func (d *maskDriver) call(ctx context.Context, session, method string, params, out any) error {
	switch method {
	case "Accessibility.getFullAXTree":
		return remarshal(map[string]any{"nodes": d.trees[session]}, out)
	case "DOM.describeNode":
		id := params.(map[string]any)["backendNodeId"].(int)
		if id == d.failed {
			return errors.New("detached")
		}
		return remarshal(map[string]any{"node": map[string]any{
			"localName": "input", "attributes": d.attrs[session][id], "frameId": "frame",
		}}, out)
	case "Page.getFrameTree":
		return json.Unmarshal([]byte(`{"frameTree":{"frame":{"id":"frame","url":"https://frame.test/form?q=private#hash"}}}`), out)
	case "Input.insertText", "DOM.focus", "Runtime.callFunctionOn":
		panic("input reached driver")
	}
	return d.windowDriver.call(ctx, session, method, params, out)
}

func TestMaskedPageObservationsAndInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := OpenRequest{Workspace: "ws", RunID: "run", Masked: true, URL: "https://example.test/a%2Fb?q=private#hash"}
	t.Setenv("TMPDIR", t.TempDir())
	m, _ := windowManager(t, t.TempDir())
	m.allowLocal = true
	d := &maskDriver{attrs: map[string]map[int][]string{"s1": {}, "child": {1: {"autocomplete", "cc-exp-month"}}},
		trees: map[string][]axNode{}}
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		inner, err := launch(ctx, exe, args)
		d.windowDriver = inner.(*windowDriver)
		return d, err
	}
	info, err := m.Open(ctx, req)
	if err != nil || info.RequestedURL != "https://example.test/a%2Fb" || info.URL != info.RequestedURL || d.url != req.URL {
		t.Fatalf("open %+v, navigated %q: %v", info, d.url, err)
	}
	p := m.pages[pageKey("ws", "run")]
	p.ev.Lock()
	p.children["frame"] = "child"
	p.ev.Unlock()
	field := func(id int, label string) axNode {
		n := node(fmt.Sprint(id), "root", "textbox", label, id, fmt.Sprintf("value%d", id))
		n.Value = &axValue{Value: json.RawMessage(`"sensitive-fixture"`)}
		return n
	}
	root := node("root", "", "RootWebArea", "", 99, "1", "frame")
	ordinary := field(1, "Ordinary")
	ordinary.Value.Value = json.RawMessage(`"visible"`)
	fields := []axNode{ordinary, node("frame", "root", "Iframe", "", 50)}
	for i, attrs := range [][]string{{"type", "PASSWORD"}, {"autocomplete", "ONE-TIME-CODE"},
		{"autocomplete", "billing\tcc-number"}, {"autocomplete", "cc-csc"}, {"autocomplete", "cc-exp"},
		{"autocomplete", "current-password"}, {"autocomplete", "section-a new-password"}} {
		id := i + 2
		n := field(id, fmt.Sprintf("Field %d", id))
		root.ChildIDs = append(root.ChildIDs, n.NodeID)
		fields = append(fields, n, node(n.ChildIDs[0], n.NodeID, "StaticText", "sensitive-fixture", 0))
		d.attrs["s1"][id] = attrs
	}
	d.trees["s1"] = append(fields, root)
	d.trees["child"] = []axNode{node("root", "", "RootWebArea", "", 99, "1"), field(1, "Child")}
	snap, err := m.Snapshot(ctx, "ws", "run", SnapshotRequest{})
	if err != nil || strings.Contains(snap.Tree, "sensitive-fixture") || strings.Count(snap.Tree, `[value="[hidden]"]`) != 8 ||
		!strings.Contains(snap.Tree, `[value="visible"]`) || len(snap.Frames) != 1 || snap.Frames[0].URL != "https://frame.test/form" ||
		snap.URL != info.URL || strings.Contains(snap.Tree, "?q=") {
		t.Fatalf("snapshot %+v: %v", snap, err)
	}
	found, err := m.Find(ctx, "ws", "run", FindRequest{Text: "Child"})
	if err != nil || found.Total != 1 || found.Matches[0].Frame != "f1" || !strings.Contains(found.Matches[0].Line, "[hidden]") {
		t.Fatalf("find %+v: %v", found, err)
	}
	for _, action := range []string{"type", "select"} {
		_, err := m.Act(ctx, "ws", "run", ActRequest{Action: action, Ref: found.Matches[0].Ref, Text: "not-for-journal", Value: "not-for-journal"})
		if err == nil || !strings.Contains(err.Error(), "sign-in handoff") || strings.Contains(err.Error(), "not-for-journal") {
			t.Fatalf("%s: %v", action, err)
		}
	}
	d.attrs["s1"][1] = []string{"autocomplete", "cc-name"}
	_, err = m.Act(ctx, "ws", "run", ActRequest{Action: "type", Ref: "s1e1", Text: "not-for-journal"})
	if err == nil || !strings.Contains(err.Error(), "sign-in handoff") {
		t.Fatalf("changed field: %v", err)
	}
	text, err := m.Text(ctx, "ws", "run")
	if err != nil || text.URL != info.URL || strings.Count(text.Text, "[hidden]") != 8 || strings.Contains(text.Text, "sensitive-fixture") {
		t.Fatalf("text %+v: %v", text, err)
	}
	d.failed = 2
	if snap, err := m.Snapshot(ctx, "ws", "run", SnapshotRequest{}); err == nil || snap.Tree != "" {
		t.Fatalf("returned unverified frame: %+v, %v", snap, err)
	}
}

func TestMaskOptInNeverAppliesToDevOrLocal(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for _, req := range []OpenRequest{{Dev: true, Masked: true, URL: "http://localhost:8080/login?q=visible#hash"},
		{HTML: "<input type=password>", Masked: true}, {URL: "https://example.test/login?q=visible#hash"}} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		m, drivers := windowManager(t, t.TempDir())
		m.allowLocal = true
		info, err := m.Open(ctx, req)
		if err != nil || info.RequestedURL != req.URL || req.URL != "" && info.URL != req.URL || m.PageMasked("", "") ||
			slices.Contains((*drivers)[0].methods, "Page.addScriptToEvaluateOnNewDocument") {
			t.Fatalf("unmasked open %+v: %+v, %v", req, info, err)
		}
		cancel()
	}
}
