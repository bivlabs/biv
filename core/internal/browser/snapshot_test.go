package browser

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func node(id, parent, role, name string, backend int, children ...string) axNode {
	n := axNode{NodeID: id, ParentID: parent, Backend: backend, ChildIDs: children}
	if role != "" {
		n.Role = &axValue{Value: json.RawMessage(`"` + role + `"`)}
	}
	if name != "" {
		data, _ := json.Marshal(name)
		n.Name = &axValue{Value: data}
	}
	return n
}

func mainDoc() frameDoc {
	heading := node("2", "1", "heading", "Title", 11, "3")
	heading.Properties = append(heading.Properties, struct {
		Name  string  `json:"name"`
		Value axValue `json:"value"`
	}{"level", axValue{Value: json.RawMessage(`1`)}})
	return newFrameDoc("main", []axNode{
		node("1", "", "RootWebArea", "Doc", 10, "2", "4", "6", "8"),
		heading,
		node("3", "2", "StaticText", "Title", 0),
		node("4", "1", "generic", "", 12, "5"),
		node("5", "4", "button", "Send", 13),
		node("6", "1", "paragraph", "", 14, "7"),
		node("7", "6", "StaticText", "Body text", 0),
		node("8", "1", "Iframe", "Embedded", 15),
	})
}

func childFrame(session string) frameDoc {
	return newFrameDoc(session, []axNode{
		node("1", "", "RootWebArea", "Child", 20, "2"),
		node("2", "1", "button", "Inside", 21),
	})
}

func build(t *testing.T, gen int, interactive bool, depth int, focus *refTarget, load childLoader) treeBuilder {
	t.Helper()
	b := treeBuilder{state: &snapshotState{gen: gen, refs: make(map[string]refTarget)},
		interactive: interactive, depth: depth, focus: focus, load: load}
	b.document(mainDoc())
	return b
}

func TestSnapshotIssuesRefsAndMergesFramesWithTheirLabel(t *testing.T) {
	load := func(parent frameDoc, owner *axNode) (frameDoc, string, error) {
		if parent.session != "main" || owner.Backend != 15 {
			t.Fatalf("loaded the frame of %s/%d", parent.session, owner.Backend)
		}
		return childFrame("child"), "http://localhost/frame", nil
	}
	b := build(t, 3, false, 0, nil, load)
	want := `- heading "Title" [level=1] [ref=s3e1]
- button "Send" [ref=s3e2]
- paragraph [ref=s3e3]
  - text: "Body text"
- Iframe "Embedded" [frame=f1 "http://localhost/frame"] [ref=s3e4]
  - button "Inside" [ref=s3e5]
`
	if got := b.out.String(); got != want {
		t.Fatalf("tree:\n%s\nwant:\n%s", got, want)
	}
	inside := b.state.refs["s3e5"]
	if inside.Session != "child" || inside.Backend != 21 || inside.Frame != "f1" ||
		inside.Owner == nil || inside.Owner.Session != "main" || inside.Owner.Backend != 15 {
		t.Fatalf("a cross-process frame ref lost its session or owner: %+v", inside)
	}
	if len(b.frames) != 1 || !b.frames[0].Merged || b.frames[0].Frame != "f1" {
		t.Fatalf("frames %+v", b.frames)
	}
}

func TestSnapshotNamesAFrameItCouldNotReadAndFiltersAndCollapses(t *testing.T) {
	missing := func(frameDoc, *axNode) (frameDoc, string, error) { return frameDoc{}, "", errors.New("blocked") }
	b := build(t, 1, true, 0, nil, missing)
	want := "- button \"Send\" [ref=s1e1]\n- Iframe \"Embedded\" [frame=f1 not read: blocked] [ref=s1e2]\n"
	if got := b.out.String(); got != want || b.frames[0].Merged || b.frames[0].Reason != "blocked" {
		t.Fatalf("interactive tree %q frames %+v", got, b.frames)
	}
	b = build(t, 1, false, 1, nil, missing)
	if got := b.out.String(); !strings.Contains(got, "- paragraph [collapsed] [ref=s1e3]\n") || strings.Contains(got, "Body text") {
		t.Fatalf("depth 1 tree %q", got)
	}
}

func TestSnapshotOfOneRefReadsOnlyThatSubtree(t *testing.T) {
	load := func(frameDoc, *axNode) (frameDoc, string, error) { return childFrame("child"), "http://x/", nil }
	b := build(t, 2, false, 0, &refTarget{Session: "main", Backend: 14}, load)
	if got := b.out.String(); got != "- paragraph [ref=s2e1]\n  - text: \"Body text\"\n" || !b.found {
		t.Fatalf("subtree %q found=%t", got, b.found)
	}
	b = build(t, 2, false, 0, &refTarget{Session: "main", Backend: 99}, load)
	if b.found || b.out.Len() != 0 {
		t.Fatal("a gone subtree root was reported as found")
	}
}

func TestATreeOverItsLimitIsMarkedTruncated(t *testing.T) {
	nodes := []axNode{node("r", "", "RootWebArea", "", 1)}
	for i := range 2000 {
		id := "n" + strings.Repeat("x", 1) + string(rune('a'+i%26)) + strings.Repeat("y", i/26)
		nodes[0].ChildIDs = append(nodes[0].ChildIDs, id)
		nodes = append(nodes, node(id, "r", "link", strings.Repeat("long name ", 6), 100+i))
	}
	b := treeBuilder{state: &snapshotState{gen: 1, refs: make(map[string]refTarget)}}
	b.document(newFrameDoc("main", nodes))
	if !b.truncated || b.out.Len() > maxTreeBytes || len(b.state.refs) != b.lines {
		t.Fatalf("truncated=%t bytes=%d refs=%d lines=%d", b.truncated, b.out.Len(), len(b.state.refs), b.lines)
	}
}

func TestARefResolvesOnlyOnTheSnapshotThatIssuedItBeforeNavigation(t *testing.T) {
	p := &Page{snap: &snapshotState{gen: 4, refs: map[string]refTarget{"s4e2": {Session: "main", Backend: 9}}}}
	if target, err := p.resolve("s4e2"); err != nil || target.Backend != 9 {
		t.Fatalf("current ref: %+v %v", target, err)
	}
	if _, err := p.resolve("s3e2"); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref from snapshot 3 resolved on snapshot 4: %v", err)
	}
	if _, err := p.resolve("s4e7"); err == nil || errors.Is(err, ErrStaleRef) {
		t.Fatalf("an unknown ref of the current snapshot: %v", err)
	}
	if _, err := p.resolve("e2"); err == nil {
		t.Fatal("a malformed ref resolved")
	}
	p.navigated = true
	if _, err := p.resolve("s4e2"); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref resolved after the page navigated: %v", err)
	}
}

func TestBrowserRecordNamesARefsElementByRoleAndNameFromItsSnapshot(t *testing.T) {
	b := build(t, 1, false, 0, nil, func(frameDoc, *axNode) (frameDoc, string, error) { return childFrame("child"), "http://x/", nil })
	if got := b.state.target("s1e2"); got == nil || *got != (Target{Role: "button", Name: "Send"}) {
		t.Fatalf("s1e2 named %+v, want button Send", got)
	}
	if got := b.state.target("s1e5"); got == nil || *got != (Target{Role: "button", Name: "Inside"}) {
		t.Fatalf("a framed ref named %+v", got)
	}
	if b.state.target("s1e9") != nil || b.state.target("") != nil || (*snapshotState)(nil).target("s1e2") != nil {
		t.Fatal("a ref the snapshot did not issue was named")
	}

	long := strings.Repeat("ä", 120)
	b = treeBuilder{state: &snapshotState{gen: 1, refs: make(map[string]refTarget)}}
	b.document(newFrameDoc("main", []axNode{node("1", "", "RootWebArea", "", 1, "2"), node("2", "1", "link", long, 2)}))
	got := b.state.target("s1e1")
	if got == nil || got.Role != "link" || utf8.RuneCountInString(got.Name) != maxTargetRunes ||
		got.Name != strings.Repeat("ä", maxTargetRunes-1)+"…" {
		t.Fatalf("a long name was not cut to %d characters: %+v", maxTargetRunes, got)
	}
}

func TestBrowserCoverIsNamedByItsNearestAncestorWithARef(t *testing.T) {
	b := build(t, 1, false, 0, nil, func(frameDoc, *axNode) (frameDoc, string, error) { return childFrame("child"), "http://x/", nil })
	nodes := []axNode{
		node("1", "", "RootWebArea", "Doc", 10, "6"),
		node("6", "1", "button", "Changed since", 13, "7"),
		node("7", "6", "StaticText", "Changed since", 30),
	}
	hit := newFrameDoc("main", nodes)
	if got := b.state.nearest(hit, 30); got == nil || *got != (Target{Role: "button", Name: "Send"}) {
		t.Fatalf("the hit text's button was not named: %+v", got)
	}
	if got := b.state.nearest(hit, 13); got == nil || got.Role != "button" {
		t.Fatalf("the hit button itself was not named: %+v", got)
	}
	unnamed := newFrameDoc("main", []axNode{node("1", "", "RootWebArea", "Doc", 10, "4"), node("4", "1", "generic", "", 12)})
	if got := b.state.nearest(unnamed, 12); got != nil {
		t.Fatalf("a cover without a ref on it or above it was named %+v", got)
	}
	if got := b.state.nearest(newFrameDoc("other", nodes), 30); got != nil {
		t.Fatalf("a node of another session was named %+v", got)
	}
}

func TestScreenshotRequestsAndViewsAreValidated(t *testing.T) {
	for _, bad := range []ShotRequest{{Kind: "page"}, {Kind: "element"}, {Kind: "region"},
		{Kind: "viewport", Scale: 2}, {Kind: "region", Region: &Rect{Width: 0, Height: 5}},
		{Kind: "element", Ref: "s1e1", Scale: 5}} {
		if _, err := bad.normalized(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if request, err := (ShotRequest{Kind: "region", Region: &Rect{Width: 10, Height: 10}}).normalized(); err != nil || request.Scale != 2 {
		t.Fatalf("a region zooms at scale 2 by default: %+v %v", request, err)
	}
	base := Sizes["desktop"]
	base.Theme = "light"
	if view, err := base.with("mobile", "dark"); err != nil || view.Width != 390 || view.Scale != 2 || !view.Mobile || view.Theme != "dark" {
		t.Fatalf("mobile dark view %+v %v", view, err)
	}
	if _, err := base.with("tablet", ""); err == nil {
		t.Fatal("an unset size was accepted")
	}
}

func TestACaptureIsCutToTheImageLimitsNotSentOverThem(t *testing.T) {
	clip, cut, err := fit(Rect{Width: 1280, Height: 20000}, 1)
	if err != nil || !cut || clip.Height != 8000 {
		t.Fatalf("a long page at scale 1: %+v cut=%t %v", clip, cut, err)
	}
	clip, cut, err = fit(Rect{Width: 1280, Height: 20000}, 2)
	if err != nil || !cut || clip.Height*2*1280*2 > 20_000_000 {
		t.Fatalf("a long page at scale 2: %+v cut=%t %v", clip, cut, err)
	}
	if _, _, err := fit(Rect{Width: 3000, Height: 10}, 4); err == nil {
		t.Fatal("a capture wider than 8000 pixels was accepted")
	}
}
