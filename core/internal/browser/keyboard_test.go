package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type keyboardDriver struct {
	*windowDriver
	tree    []axNode
	order   []int
	works   map[int]bool
	ring    bool
	pos     int
	armed   int
	clicked bool
	keys    []string
}

func (d *keyboardDriver) focused() int {
	if d.pos < 0 || d.pos >= len(d.order) {
		return 0
	}
	return d.order[d.pos]
}

func (d *keyboardDriver) call(ctx context.Context, session, method string, params, out any) error {
	switch method {
	case "Accessibility.getFullAXTree":
		return remarshal(map[string]any{"nodes": d.tree}, out)
	case "DOM.resolveNode":
		id := params.(map[string]any)["backendNodeId"].(int)
		return remarshal(map[string]any{"object": map[string]any{"objectId": fmt.Sprint(id)}}, out)
	case "Input.dispatchKeyEvent":
		event := params.(map[string]any)
		if event["type"] == "keyUp" {
			return nil
		}
		code := event["code"].(string)
		d.keys = append(d.keys, code)
		switch code {
		case "Tab":
			d.pos = (d.pos+2)%(len(d.order)+1) - 1
		case "Enter", "Space":
			d.clicked = d.clicked || d.works[d.focused()] && d.armed == d.focused()
		}
		return nil
	case "Runtime.callFunctionOn":
		call := params.(map[string]any)
		var this int
		fmt.Sscan(call["objectId"].(string), &this)
		var value any
		switch call["functionDeclaration"] {
		case keyboardStart:
			d.pos = -1
			value = map[string]any{"style": "unfocused"}
		case keyboardFocus:
			on := this != 0 && d.focused() == this
			label := ""
			if d.focused() != 0 {
				label = fmt.Sprintf("node %d", d.focused())
			}
			value = map[string]any{"on": on, "visible": on && d.ring, "label": label}
		case keyboardArm:
			d.armed, d.clicked = this, false
		case keyboardRead:
			value = map[string]any{"clicked": d.clicked, "mutations": 0}
		default:
			return d.windowDriver.call(ctx, session, method, params, out)
		}
		return remarshal(map[string]any{"result": map[string]any{"value": value}}, out)
	}
	return d.windowDriver.call(ctx, session, method, params, out)
}

func keyboardPage(t *testing.T, d *keyboardDriver) (*Manager, context.Context, map[string]string) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	m, _ := windowManager(t, t.TempDir())
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		inner, err := launch(ctx, exe, args)
		d.windowDriver = inner.(*windowDriver)
		return d, err
	}
	d.tree = []axNode{node("root", "", "RootWebArea", "", 99, "a", "b", "c"),
		node("a", "root", "link", "Docs", 21), node("b", "root", "button", "Send", 22), node("c", "root", "button", "Fake", 23)}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	if _, err := m.Open(ctx, OpenRequest{Workspace: "ws", RunID: "run", Dev: true, URL: "http://localhost:8000/form"}); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Snapshot(ctx, "ws", "run", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	refs := refsOf(t, snap.Tree)
	if refs["Docs"] == "" || refs["Send"] == "" || refs["Fake"] == "" {
		t.Fatalf("refs %v in:\n%s", refs, snap.Tree)
	}
	return m, ctx, refs
}

func TestKeyboardButtonReachedByTabWorksWithEnter(t *testing.T) {
	d := &keyboardDriver{order: []int{21, 22}, works: map[int]bool{22: true}, ring: true}
	m, ctx, refs := keyboardPage(t, d)
	acted, err := m.Act(ctx, "ws", "run", ActRequest{Action: "keyboard", Ref: refs["Send"]})
	k := acted.Keyboard
	if err != nil || k == nil {
		t.Fatalf("act %+v: %v", acted, err)
	}
	if !k.Reached || k.Presses != 2 || k.Limit != 8 || !k.FocusVisible || k.Key != "Enter" || !k.Activated || !k.Pass ||
		!slices.Equal(d.keys, []string{"Tab", "Tab", "Enter"}) || len(k.Path) != 2 || acted.Target == nil || acted.Target.Name != "Send" {
		t.Fatalf("keyboard %+v keys %v", k, d.keys)
	}
	d.keys = nil
	acted, err = m.Act(ctx, "ws", "run", ActRequest{Action: "keyboard", Ref: refsOf(t, acted.Snapshot.Tree)["Send"], Key: "Space"})
	if err != nil || !acted.Keyboard.Pass || !slices.Equal(d.keys, []string{"Tab", "Tab", "Space"}) {
		t.Fatalf("space %+v keys %v: %v", acted.Keyboard, d.keys, err)
	}
}

func TestKeyboardUnreachableElementFailsWithinTheBound(t *testing.T) {
	d := &keyboardDriver{order: []int{21, 22}, works: map[int]bool{22: true, 23: true}, ring: true}
	m, ctx, refs := keyboardPage(t, d)
	acted, err := m.Act(ctx, "ws", "run", ActRequest{Action: "keyboard", Ref: refs["Fake"]})
	k := acted.Keyboard
	if err != nil || k == nil {
		t.Fatalf("a failed try is a result, not an error: %+v, %v", acted, err)
	}
	if k.Reached || k.Pass || k.Activated || k.Presses != k.Limit || k.Limit != 8 || slices.Contains(d.keys, "Enter") ||
		len(d.keys) != k.Limit {
		t.Fatalf("keyboard %+v keys %v", k, d.keys)
	}
}

func TestKeyboardHiddenFocusOrDeadKeyFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		ring bool
		work bool
	}{{"hidden-focus", false, true}, {"dead-key", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := &keyboardDriver{order: []int{21, 22}, works: map[int]bool{22: tc.work}, ring: tc.ring}
			m, ctx, refs := keyboardPage(t, d)
			acted, err := m.Act(ctx, "ws", "run", ActRequest{Action: "keyboard", Ref: refs["Send"]})
			k := acted.Keyboard
			if err != nil || k == nil || !k.Reached || k.FocusVisible != tc.ring || k.Activated != tc.work || k.Changed || k.Pass {
				t.Fatalf("keyboard %+v: %v", k, err)
			}
		})
	}
}

func TestKeyboardRequestsAreChecked(t *testing.T) {
	for _, request := range []ActRequest{{Action: "keyboard"}, {Action: "keyboard", Ref: "s1e1", Key: "Tab"},
		{Action: "keyboard", Ref: "s1e1", Key: "Shift+Enter"}} {
		if err := request.validate(); err == nil {
			t.Fatalf("accepted %+v", request)
		}
	}
	for _, key := range []string{"", "Enter", "Space"} {
		if err := (ActRequest{Action: "keyboard", Ref: "s1e1", Key: key}).validate(); err != nil {
			t.Fatalf("key %q: %v", key, err)
		}
	}
	for refs, want := range map[int]int{0: 8, 7: 8, 20: 21, 63: 64, 500: 64} {
		if got := keyboardLimit(refs); got != want {
			t.Fatalf("limit(%d) = %d, want %d", refs, got, want)
		}
	}
	if data, err := json.Marshal(ActResult{}); err != nil || strings.Contains(string(data), "keyboard") {
		t.Fatalf("other actions carry no keyboard result: %s, %v", data, err)
	}
}

func refsOf(t *testing.T, tree string) map[string]string {
	t.Helper()
	refs := map[string]string{}
	for row := range strings.SplitSeq(tree, "\n") {
		if _, ref, ok := strings.Cut(row, "[ref="); ok {
			if _, name, ok := strings.Cut(row, `"`); ok {
				refs[strings.SplitN(name, `"`, 2)[0]] = strings.TrimSuffix(ref, "]")
			}
		}
	}
	return refs
}
