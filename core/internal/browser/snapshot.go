package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxTreeBytes   = 48 << 10
	maxFindMatches = 20
	maxNameRunes   = 200
	maxTargetRunes = 80
)

var refPattern = regexp.MustCompile(`^s([0-9]{1,9})e[0-9]{1,9}$`)

var interactiveRoles = map[string]bool{
	"link": true, "button": true, "textbox": true, "searchbox": true, "checkbox": true, "radio": true,
	"combobox": true, "listbox": true, "option": true, "menuitem": true, "menuitemcheckbox": true,
	"menuitemradio": true, "tab": true, "switch": true, "slider": true, "spinbutton": true, "treeitem": true,
}

type axValue struct {
	Value json.RawMessage `json:"value"`
}

func (v *axValue) text() string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(v.Value, &s) == nil {
		return s
	}
	return string(v.Value)
}

type axNode struct {
	secret     bool
	NodeID     string   `json:"nodeId"`
	Ignored    bool     `json:"ignored"`
	Role       *axValue `json:"role"`
	Name       *axValue `json:"name"`
	Value      *axValue `json:"value"`
	ParentID   string   `json:"parentId"`
	ChildIDs   []string `json:"childIds"`
	Backend    int      `json:"backendDOMNodeId"`
	Properties []struct {
		Name  string  `json:"name"`
		Value axValue `json:"value"`
	} `json:"properties"`
}

type frameDoc struct {
	session string
	label   string
	nodes   map[string]*axNode
	root    string
	owner   *refTarget
}

func newFrameDoc(session string, nodes []axNode) frameDoc {
	doc := frameDoc{session: session, nodes: make(map[string]*axNode, len(nodes))}
	for i := range nodes {
		doc.nodes[nodes[i].NodeID] = &nodes[i]
		if doc.root == "" && nodes[i].ParentID == "" {
			doc.root = nodes[i].NodeID
		}
	}
	return doc
}

type refTarget struct {
	secret  bool
	Session string
	Backend int
	Frame   string
	Owner   *refTarget
}

type entry struct {
	Ref   string `json:"ref"`
	Role  string `json:"role"`
	Name  string `json:"name,omitempty"`
	Frame string `json:"frame,omitempty"`
	Line  string `json:"line"`
}

type snapshotState struct {
	gen     int
	refs    map[string]refTarget
	entries []entry
}

type Target struct {
	Role string `json:"role"`
	Name string `json:"name,omitempty"`
}

func (s *snapshotState) target(ref string) *Target {
	if s == nil || ref == "" {
		return nil
	}
	for _, e := range s.entries {
		if e.Ref == ref {
			name := e.Name
			if utf8.RuneCountInString(name) > maxTargetRunes {
				name = string([]rune(name)[:maxTargetRunes-1]) + "…"
			}
			return &Target{Role: e.Role, Name: name}
		}
	}
	return nil
}

func (s *snapshotState) nearest(doc frameDoc, backend int) *Target {
	if s == nil || backend == 0 {
		return nil
	}
	refs := make(map[int]string, len(s.refs))
	for ref, target := range s.refs {
		if target.Session == doc.session {
			refs[target.Backend] = ref
		}
	}
	var start *axNode
	for _, n := range doc.nodes {
		if n.Backend == backend {
			start = n
			break
		}
	}
	for n, steps := start, 0; n != nil && steps <= len(doc.nodes); n, steps = doc.nodes[n.ParentID], steps+1 {
		if ref, ok := refs[n.Backend]; ok && n.Backend != 0 {
			return s.target(ref)
		}
	}
	return nil
}

type FrameInfo struct {
	Frame  string `json:"frame"`
	URL    string `json:"url,omitempty"`
	Merged bool   `json:"merged"`
	Reason string `json:"reason,omitempty"`
}

type SnapshotRequest struct {
	Interactive bool
	Depth       int
	Ref         string
}

type Snapshot struct {
	Hint        string      `json:"hint,omitempty"`
	URL         string      `json:"url"`
	Title       string      `json:"title,omitempty"`
	Generation  int         `json:"generation"`
	Interactive bool        `json:"interactive,omitempty"`
	Depth       int         `json:"depth,omitempty"`
	Root        string      `json:"root,omitempty"`
	Tree        string      `json:"tree"`
	Lines       int         `json:"lines"`
	Refs        int         `json:"refs"`
	Truncated   bool        `json:"truncated"`
	Frames      []FrameInfo `json:"frames,omitempty"`
	SHA256      string      `json:"sha256"`
}

type childLoader func(parent frameDoc, owner *axNode) (frameDoc, string, error)

type treeBuilder struct {
	state       *snapshotState
	interactive bool
	depth       int
	focus       *refTarget
	load        childLoader
	out         strings.Builder
	lines       int
	truncated   bool
	frames      []FrameInfo
	inside      bool
	found       bool
	base        int
}

func (b *treeBuilder) document(doc frameDoc) {
	if root := doc.nodes[doc.root]; root != nil {
		for _, child := range root.ChildIDs {
			b.emit(doc, child, 0, false)
		}
	}
}

func (b *treeBuilder) writing() bool { return b.focus == nil || b.inside }

func (b *treeBuilder) emit(doc frameDoc, id string, level int, parentNamed bool) {
	node := doc.nodes[id]
	if node == nil || b.truncated || b.found && !b.inside {
		return
	}
	entered := false
	if b.focus != nil && !b.inside && node.Backend == b.focus.Backend && doc.session == b.focus.Session {
		b.inside, entered, b.base = true, true, level
		defer func() { b.inside, b.found = false, true }()
	}
	role, name := node.Role.text(), clip(strings.TrimSpace(node.Name.text()), maxNameRunes)
	switch {
	case role == "InlineTextBox" || role == "LineBreak":
		return
	case role == "StaticText":
		if !parentNamed && name != "" && !b.interactive {
			b.line(level, "- text: "+strconv.Quote(name))
		}
		return
	case !entered && (node.Ignored || role == "none" || role == "presentation" || role == "generic" && name == ""):
		for _, child := range node.ChildIDs {
			b.emit(doc, child, level, parentNamed)
		}
		return
	}
	shown := !b.interactive || interactiveRoles[role] || role == "Iframe" || entered
	next := level
	var frame frameDoc
	frameNote, frameLoaded := "", false
	if role == "Iframe" {
		label := fmt.Sprintf("f%d", len(b.frames)+1)
		child, url, err := b.load(doc, node)
		info := FrameInfo{Frame: label, URL: url, Merged: err == nil}
		if err != nil {
			info.Reason = err.Error()
			frameNote = fmt.Sprintf(" [frame=%s not read: %s]", label, clip(info.Reason, 120))
		} else {
			child.label, child.owner = label, doc.owner
			if child.session != doc.session {
				child.owner = &refTarget{Session: doc.session, Backend: node.Backend, Frame: doc.label, Owner: doc.owner}
			}
			frame, frameLoaded = child, true
			frameNote = fmt.Sprintf(" [frame=%s %s]", label, strconv.Quote(clip(url, 300)))
		}
		b.frames = append(b.frames, info)
	}
	if shown && b.writing() {
		text := "- " + role
		if name != "" {
			text += " " + strconv.Quote(name)
		}
		text += properties(node, role) + frameNote
		collapsed := b.depth > 0 && level-b.base+1 >= b.depth && (len(node.ChildIDs) > 0 || frameLoaded)
		if collapsed {
			text += " [collapsed]"
		}
		ref := ""
		if node.Backend != 0 && role != "RootWebArea" {
			ref = fmt.Sprintf("s%de%d", b.state.gen, len(b.state.refs)+1)
			text += " [ref=" + ref + "]"
		}
		if b.line(level, text) && ref != "" {
			b.state.refs[ref] = refTarget{Session: doc.session, Backend: node.Backend, Frame: doc.label, Owner: doc.owner, secret: node.secret}
			b.state.entries = append(b.state.entries, entry{Ref: ref, Role: role, Name: name, Frame: doc.label, Line: text})
		}
		if collapsed {
			return
		}
		next = level + 1
	}
	if frameLoaded {
		if root := frame.nodes[frame.root]; root != nil {
			for _, child := range root.ChildIDs {
				b.emit(frame, child, next, false)
			}
		}
		return
	}
	for _, child := range node.ChildIDs {
		b.emit(doc, child, next, name != "")
	}
}

func (b *treeBuilder) line(level int, text string) bool {
	if !b.writing() || b.truncated {
		return false
	}
	text = strings.Repeat("  ", level-b.base) + text + "\n"
	if b.out.Len()+len(text) > maxTreeBytes {
		b.truncated = true
		return false
	}
	b.out.WriteString(text)
	b.lines++
	return true
}

func properties(node *axNode, role string) string {
	var out strings.Builder
	for _, property := range node.Properties {
		value := property.Value.text()
		switch property.Name {
		case "level":
			out.WriteString(" [level=" + value + "]")
		case "checked", "pressed", "expanded", "selected":
			if value != "false" {
				out.WriteString(" [" + property.Name + "=" + value + "]")
			}
		case "disabled", "required", "readonly", "invalid":
			if value == "true" {
				out.WriteString(" [" + property.Name + "]")
			}
		case "url":
			if role == "link" && value != "" {
				out.WriteString(" [url=" + strconv.Quote(clip(value, 300)) + "]")
			}
		}
	}
	if node.secret {
		return out.String() + ` [value="[hidden]"]`
	}
	switch role {
	case "textbox", "searchbox", "combobox", "slider", "spinbutton":
		if value := clip(node.Value.text(), maxNameRunes); value != "" {
			out.WriteString(" [value=" + strconv.Quote(value) + "]")
		}
	}
	return out.String()
}

func clip(text string, runes int) string {
	if utf8.RuneCountInString(text) <= runes {
		return text
	}
	return string([]rune(text)[:runes]) + "…"
}

func (p *Page) axTree(ctx context.Context, session string, params map[string]any) (frameDoc, error) {
	var tree struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := p.conn.call(ctx, session, "Accessibility.getFullAXTree", params, &tree); err != nil {
		return frameDoc{}, err
	}
	doc := newFrameDoc(session, tree.Nodes)
	if p.Masked {
		return doc, maskDocument(ctx, p.conn, doc)
	}
	return doc, nil
}

func (p *Page) loader(ctx context.Context) childLoader {
	return func(parent frameDoc, owner *axNode) (frameDoc, string, error) {
		var described struct {
			Node struct {
				FrameID string `json:"frameId"`
			} `json:"node"`
		}
		if err := p.conn.call(ctx, parent.session, "DOM.describeNode", map[string]any{"backendNodeId": owner.Backend}, &described); err != nil {
			return frameDoc{}, "", err
		}
		frameID := described.Node.FrameID
		if frameID == "" {
			return frameDoc{}, "", errors.New("the frame has no document")
		}
		session, params := parent.session, map[string]any{"frameId": frameID}
		p.ev.Lock()
		child, crossProcess := p.children[frameID]
		p.ev.Unlock()
		if crossProcess {
			session, params = child, map[string]any{}
		}
		url, err := p.frameURL(ctx, session, frameID)
		if err != nil {
			return frameDoc{}, "", err
		}
		doc, err := p.axTree(ctx, session, params)
		return doc, url, err
	}
}

func (p *Page) frameURL(ctx context.Context, session, frameID string) (string, error) {
	type frameNode struct {
		Frame struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"frame"`
		Children []json.RawMessage `json:"childFrames"`
	}
	var tree struct {
		Tree json.RawMessage `json:"frameTree"`
	}
	if err := p.conn.call(ctx, session, "Page.getFrameTree", map[string]any{}, &tree); err != nil {
		return "", err
	}
	pending := []json.RawMessage{tree.Tree}
	for len(pending) > 0 {
		var node frameNode
		if err := json.Unmarshal(pending[0], &node); err != nil {
			return "", err
		}
		pending = append(pending[1:], node.Children...)
		if node.Frame.ID == frameID {
			if p.Masked {
				return MaskURL(node.Frame.URL), nil
			}
			return node.Frame.URL, nil
		}
	}
	return "", errors.New("the frame is not in the page's frame tree")
}

func (p *Page) resolve(ref string) (refTarget, error) {
	match := refPattern.FindStringSubmatch(ref)
	if match == nil {
		return refTarget{}, fmt.Errorf("ref %q is not a snapshot ref such as s1e4", ref)
	}
	p.ev.Lock()
	navigated := p.navigated
	p.ev.Unlock()
	if p.snap == nil || navigated || strconv.Itoa(p.snap.gen) != match[1] {
		return refTarget{}, fmt.Errorf("%w (%s)", ErrStaleRef, ref)
	}
	target, ok := p.snap.refs[ref]
	if !ok {
		return refTarget{}, fmt.Errorf("ref %s is not in snapshot %d", ref, p.snap.gen)
	}
	return target, nil
}

func (p *Page) snapshot(ctx context.Context, request SnapshotRequest) (Snapshot, error) {
	if d := p.pendingDialog(); d.Origin != "" {
		return p.dialogSnapshot(d), nil
	}
	var focus *refTarget
	if request.Ref != "" {
		target, err := p.resolve(request.Ref)
		if err != nil {
			return Snapshot{}, err
		}
		focus = &target
	}
	gen := 1
	if p.snap != nil {
		gen = p.snap.gen + 1
	}
	p.ev.Lock()
	hint := authenticationHint(p.authHint)
	p.navigated = false
	p.ev.Unlock()
	main, err := p.axTree(ctx, p.session, map[string]any{})
	if err != nil {
		return Snapshot{}, err
	}
	b := treeBuilder{state: &snapshotState{gen: gen, refs: make(map[string]refTarget)},
		interactive: request.Interactive, depth: request.Depth, focus: focus, load: p.loader(ctx)}
	b.document(main)
	if focus != nil && !b.found {
		return Snapshot{}, fmt.Errorf("%w (%s)", ErrStaleRef, request.Ref)
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	p.snap = b.state
	where, err := p.location(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	sum := sha256.Sum256([]byte(b.out.String()))
	return Snapshot{Hint: hint, URL: where.URL, Title: where.Title, Generation: gen, Interactive: request.Interactive,
		Depth: request.Depth, Root: request.Ref, Tree: b.out.String(), Lines: b.lines, Refs: len(b.state.refs),
		Truncated: b.truncated, Frames: b.frames, SHA256: hex.EncodeToString(sum[:])}, nil
}

func (m *Manager) Snapshot(ctx context.Context, workspace, runID string, request SnapshotRequest) (result Snapshot, err error) {
	if request.Depth < 0 || request.Depth > 64 {
		return result, errors.New("depth must be 1..64, or 0 for the whole tree")
	}
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		result, err = p.snapshot(ctx, request)
		return err
	})
	return result, err
}

type FindRequest struct {
	Text string
	Role string
}

type FindResult struct {
	URL           string  `json:"url"`
	Generation    int     `json:"generation"`
	SnapshotTaken bool    `json:"snapshot_taken"`
	Matches       []entry `json:"matches"`
	Total         int     `json:"total"`
}

func (m *Manager) Find(ctx context.Context, workspace, runID string, request FindRequest) (result FindResult, err error) {
	text, role := strings.ToLower(strings.TrimSpace(request.Text)), strings.ToLower(strings.TrimSpace(request.Role))
	if text == "" && role == "" || len(text) > 512 || len(role) > 64 {
		return result, errors.New("find needs text (up to 512 bytes), role, or both")
	}
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		p.ev.Lock()
		navigated := p.navigated
		p.ev.Unlock()
		if p.snap == nil || navigated {
			if _, err := p.snapshot(ctx, SnapshotRequest{}); err != nil {
				return err
			}
			result.SnapshotTaken = true
		}
		where, err := p.location(ctx)
		if err != nil {
			return err
		}
		result.URL, result.Generation, result.Matches = where.URL, p.snap.gen, []entry{}
		for _, candidate := range p.snap.entries {
			if role != "" && strings.ToLower(candidate.Role) != role ||
				text != "" && !strings.Contains(strings.ToLower(candidate.Name), text) {
				continue
			}
			result.Total++
			if len(result.Matches) < maxFindMatches {
				result.Matches = append(result.Matches, candidate)
			}
		}
		return nil
	})
	return result, err
}

type PageText struct {
	URL       string `json:"url"`
	Title     string `json:"title,omitempty"`
	Source    string `json:"source"`
	Text      string `json:"text"`
	SHA256    string `json:"sha256"`
	Truncated bool   `json:"truncated"`
}

func (m *Manager) Text(ctx context.Context, workspace, runID string) (result PageText, err error) {
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		if p.Masked {
			var err error
			result, err = maskedText(ctx, p)
			return err
		}
		_, err := p.evaluate(ctx, `(() => {
const main = document.querySelector("main, [role=main], article");
const element = main || document.body, text = element ? element.innerText : "";
return {url: location.href, title: document.title.slice(0, 1024),
source: main ? (main.tagName === "ARTICLE" ? "article" : "main") : "body",
text: text.slice(0, 262146), truncated: text.length > 262146};
})()`, &result)
		if p.mode == "local" {
			result.URL = localDocumentURL
		}
		return err
	})
	if len(result.Text) > MaxTextBytes {
		text := result.Text[:MaxTextBytes]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		result.Text, result.Truncated = text, true
	}
	sum := sha256.Sum256([]byte(result.Text))
	result.SHA256 = hex.EncodeToString(sum[:])
	return result, err
}
