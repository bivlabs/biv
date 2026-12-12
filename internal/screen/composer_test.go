package screen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

type composerPeer struct {
	start  []p.TurnStartParams
	steer  []p.TurnSteerParams
	chunks []p.BlobUploadParams
	fail   bool

	steerFault    error
	picturesLocal bool
}

func (c *composerPeer) Initialized() p.InitializeResult {
	return p.InitializeResult{PicturesLocal: c.picturesLocal}
}
func (c *composerPeer) StartTurn(_ context.Context, q p.TurnStartParams) (p.TurnResult, error) {
	c.start = append(c.start, q)
	return p.TurnResult{}, nil
}
func (c *composerPeer) SteerTurn(_ context.Context, q p.TurnSteerParams) error {
	c.steer = append(c.steer, q)
	return c.steerFault
}
func (c *composerPeer) UploadBlobChunk(_ context.Context, q p.BlobUploadParams) (p.BlobUploadResult, error) {
	c.chunks = append(c.chunks, q)
	if c.fail || len(c.chunks) == 2 {
		return p.BlobUploadResult{}, errors.New("lost reply")
	}
	r := p.BlobUploadResult{Received: q.Offset + int64(len(q.Data))}
	if q.Last {
		r.Ref = "blob:returned"
	}
	return r, nil
}

func composeScreen(t *testing.T) (*Model, *composerPeer) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	c := &composerPeer{}
	m := New(Options{Thread: "../opaque/thread", DraftDir: t.TempDir()}, nil)
	m.peer = c
	m.now = func() time.Time { return time.Unix(3600, 0).UTC() }
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m, c
}

func TestComposerKeysAndDraftLifetime(t *testing.T) {
	synctest.Test(t, composerKeysAndDraftLifetime)
}

func composerKeysAndDraftLifetime(t *testing.T) {
	m, c := composeScreen(t)
	check := func(text string, x, y int) {
		t.Helper()
		v := m.View()
		if m.input.text != text || v.Cursor == nil || v.Cursor.X != x || v.Cursor.Y != y {
			t.Fatalf("text %q, cursor %+v; want %q at %d,%d", m.input.text, v.Cursor, text, x, y)
		}
	}
	check("", 6, 21)
	m.Update(tea.PasteMsg{Content: "A👩‍💻B\r\n둘"})
	press(m, tea.KeyHome, false)
	press(m, tea.KeyLeft, false)
	press(m, tea.KeyLeft, false)
	m.Update(tea.KeyPressMsg{Text: "한글", Code: tea.KeyExtended})
	check("A👩‍💻한글B\n둘", 13, 20)
	press(m, tea.KeyLeft, false)
	press(m, tea.KeyDelete, false)
	press(m, tea.KeyLeft, false)
	press(m, tea.KeyBackspace, false)
	check("A한B\n둘", 7, 20)
	for _, mod := range []tea.KeyMod{tea.ModShift, tea.ModAlt} {
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: mod})
	}
	check("A\n\n한B\n둘", 6, 20)
	if len(c.start)+len(c.steer) != 0 {
		t.Fatal("paste or newline submitted a turn")
	}
	if entries, err := os.ReadDir(m.options.DraftDir); err != nil || len(entries) != 1 || filepath.Dir(m.draftPath) != m.options.DraftDir {
		t.Fatalf("unexpected draft files %v: %v", entries, err)
	}
	info, err := os.Stat(m.draftPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("draft permissions: %v %v", info, err)
	}
	fresh := New(m.options, nil)
	if fresh.input != (editor{text: m.input.text, pos: len(m.input.text)}) {
		t.Fatalf("did not restore at end: %+v", fresh.input)
	}
	opts := m.options
	opts.Thread = "different"
	if other := New(opts, nil); other.input.text != "" {
		t.Fatal("draft crossed threads")
	}
	text := m.input.text
	send := press(m, tea.KeyEnter, false)
	if send == nil || press(m, tea.KeyEnter, false) != nil {
		t.Fatal("expected exactly one in-flight submit")
	}
	m.Update(send())
	if len(c.start) != 1 || c.start[0].Text != text || c.start[0].Thread != m.options.Thread || c.start[0].RequestKey == "" {
		t.Fatalf("wrong start: %+v", c.start)
	}
	wire, err := json.Marshal(c.start[0])
	if err != nil || bytes.Contains(wire, []byte(`"loop"`)) {
		t.Fatalf("unexpected loop: %s, %v", wire, err)
	}
	if _, err := os.Stat(m.draftPath); !errors.Is(err, os.ErrNotExist) || New(m.options, nil).input.text != "" {
		t.Fatal("sent draft reappeared")
	}
	m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{
		"here": {ID: "here", Thread: m.options.Thread}, "elsewhere": {ID: "elsewhere", Thread: "other"},
	}})
	m.Update(tea.PasteMsg{Content: "다른 방향"})
	m.Update(press(m, tea.KeyEnter, false)())
	if len(c.steer) != 1 || c.steer[0].Turn != "here" || c.steer[0].Text != "다른 방향" || c.steer[0].RequestKey == "" || len(c.start) != 1 {
		t.Fatalf("wrong steer: %+v", c.steer)
	}
}

func TestComposerWrapScrollAndHelp(t *testing.T) {
	m, _ := composeScreen(t)
	m.Update(tea.PasteMsg{Content: strings.Repeat("한", 40) + "\n2\n3\n4\n5\n6"})
	v := m.View()
	plain := ansi.Strip(v.Content)
	if v.Cursor == nil || v.Cursor.X != 7 || v.Cursor.Y != 21 || strings.Join(dockText(plain), "\n") != "› 2\n3\n4\n5\n6" {
		t.Fatalf("five visible rows did not follow cursor: %+v\n%s", v.Cursor, plain)
	}
	press(m, tea.KeyEscape, false)
	m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	if !m.help || m.View().Cursor != nil {
		t.Fatal("empty input did not open help")
	}
	press(m, tea.KeyEscape, false)
	m.Update(tea.PasteMsg{Content: "한글 word"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt})
	if v = m.View(); v.Cursor == nil || v.Cursor.X != 11 {
		t.Fatalf("word move cursor: %+v", v.Cursor)
	}
	m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	if m.input.text != "한글 ?word" || m.help {
		t.Fatal("question mark inside a request is text")
	}
}

func TestClipboardUploadAndRetry(t *testing.T) {
	synctest.Test(t, clipboardUploadAndRetry)
}

func clipboardUploadAndRetry(t *testing.T) {
	m, c := composeScreen(t)
	data := bytes.Repeat([]byte{0xab}, (256<<10)+17)
	m.readClipboard = func(context.Context) ([]byte, string, error) { return data, "", nil }
	m.Update(tea.PasteMsg{Content: "check picture"})
	clip := press(m, 'v', true)
	if clip == nil || press(m, tea.KeyEnter, false) != nil {
		t.Fatal("Enter raced a pending clipboard read")
	}
	m.Update(clip())
	if !strings.Contains(ansi.Strip(m.View().Content), "[image-1.png · 256.0 KiB]") {
		t.Fatal("missing attachment chip")
	}
	m.Update(press(m, tea.KeyEnter, false)())
	if len(c.chunks) != 3 || !reflect.DeepEqual(c.chunks[1], c.chunks[2]) || c.chunks[0].RequestKey == "" || c.chunks[1].RequestKey == "" || c.chunks[0].RequestKey == c.chunks[1].RequestKey {
		t.Fatal("chunk retry did not reuse exactly one key")
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, q := range c.chunks {
		if q.SHA256 != hash || q.Size != int64(len(data)) || q.Thread != m.options.Thread || q.Type != "image/png" {
			t.Fatalf("wrong image metadata, offset %d", q.Offset)
		}
	}
	a, b := c.chunks[0], c.chunks[1]
	if a.Offset != 0 || a.Last || len(a.Data) != 256<<10 || b.Offset != 256<<10 || !b.Last || !bytes.Equal(append(bytes.Clone(a.Data), b.Data...), data) {
		t.Fatal("image payload changed")
	}
	if len(c.start) != 1 || c.start[0].Text != "check picture" || !reflect.DeepEqual(c.start[0].Attachments, []p.BlobRef{"blob:returned"}) || len(m.images) != 0 {
		t.Fatal("turn did not use returned ref")
	}
}

func TestClipboardFailureNeverSendsTextAlone(t *testing.T) {
	synctest.Test(t, clipboardFailureNeverSendsTextAlone)
}

func clipboardFailureNeverSendsTextAlone(t *testing.T) {
	m, c := composeScreen(t)
	m.readClipboard = func(context.Context) ([]byte, string, error) { return []byte("png"), "", nil }
	paste := func() { m.Update(press(m, 'v', true)()) }
	m.peer = nil
	paste()
	if len(m.images) != 0 || !strings.Contains(m.View().Content, "aren't available") {
		t.Fatal("an attachment without a connection was not explained")
	}
	m.peer = c
	paste()
	m.Update(tea.PasteMsg{Content: "keep this"})
	c.fail = true
	m.Update(press(m, tea.KeyEnter, false)())
	if len(c.start) != 0 || len(m.images) != 1 || !strings.Contains(m.View().Content, "wasn't sent") || New(m.options, nil).input.text != "keep this" {
		t.Fatal("upload failure discarded or sent the draft")
	}
	m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"running": {ID: "running", Thread: m.options.Thread}}})
	if press(m, tea.KeyEnter, false) != nil || len(c.steer) != 0 || !strings.Contains(m.View().Content, "when this work finishes") {
		t.Fatal("steering silently dropped the attachment")
	}
}

func TestInlineCursorAtWrappedHardBreak(t *testing.T) {
	m, _ := composeScreen(t)
	m.frame.Full = false
	m.readClipboard = func(context.Context) ([]byte, string, error) {
		return nil, strings.Repeat("한", 35) + "\n끝", nil
	}
	m.Update(press(m, 'v', true)())
	press(m, tea.KeyHome, false)
	press(m, tea.KeyLeft, false)
	v := m.View()
	rows := strings.Split(ansi.Strip(v.Content), "\n")
	if v.Cursor == nil || v.Cursor.X != 6 || v.Cursor.Y >= len(rows)-1 || strings.Trim(rows[v.Cursor.Y], " │") != "" || strings.Trim(rows[v.Cursor.Y+1], " │") != "끝" {
		t.Fatalf("caret before the newline has no free cell: %+v\n%s", v.Cursor, v.Content)
	}
	m.Update(tea.KeyPressMsg{Text: "가", Code: tea.KeyExtended})
	v = m.View()
	if v.Cursor == nil || v.Cursor.X != 8 || !strings.HasSuffix(strings.Join(dockText(ansi.Strip(v.Content)), "\n"), "\n가\n끝") {
		t.Fatal("composed text did not land at the inline terminal cursor")
	}
}

func TestStageStripWaitsForWork(t *testing.T) {
	s := view.State{Items: map[p.ItemID]p.Item{}}
	add := func(i p.Item) {
		i.Turn = "t"
		s.Order = append(s.Order, i.ID)
		s.Items[i.ID] = i
	}
	add(p.Item{ID: "u", Kind: p.ItemMessage, Role: p.RoleUser, State: p.ItemCompleted})
	add(p.Item{ID: "think", Kind: p.ItemThinking, State: p.ItemRunning})
	add(p.Item{ID: "a", Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemRunning})
	if workStarted(s, "t") {
		t.Fatal("a plain answer shows the stage strip")
	}
	add(p.Item{ID: "w", Kind: p.ItemNotice, State: p.ItemRunning, Detail: &p.ItemDetail{Tool: "write_file"}})
	if !workStarted(s, "t") || workStarted(s, "other") {
		t.Fatal("the strip does not follow the turn's work")
	}
}

func TestComposerInputSourceOnWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := composeScreen(t)
		peer, wire := detailPeerWithTimes(t, nil, nil, true)
		legacy, oldWire := detailPeer(t, nil)
		m.peer = peer
		for _, method := range []string{"turn/start", "turn/steer"} {
			if method == "turn/steer" {
				m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"run": {ID: "run", Thread: m.options.Thread}}})
			}
			for _, tc := range []struct {
				kind string
				want p.InputSource
			}{
				{"keys", p.InputTyped}, {"paste", p.InputPasted}, {"clipboard", p.InputPasted},
				{"mixed", p.InputPasted}, {"restored", p.InputPasted},
			} {
				key := tea.KeyPressMsg{Text: "한", Code: tea.KeyExtended}
				switch tc.kind {
				case "keys":
					m.Update(key)
				case "paste":
					m.Update(tea.PasteMsg{Content: "한"})
				case "clipboard":
					m.readClipboard = func(context.Context) ([]byte, string, error) { return nil, "한", nil }
					m.Update(press(m, 'v', true)())
				case "mixed":
					m.Update(tea.PasteMsg{Content: "붙"})
					m.Update(key)
				case "restored":
					m.Update(key)
					m.input = editor{}
					m.restoreDraft()
				}
				m.Update(press(m, tea.KeyEnter, false)())
				msg := <-wire
				var got struct {
					Source p.InputSource `json:"input_source"`
				}
				if err := json.Unmarshal(msg.Params, &got); err != nil || msg.Method != method || got.Source != tc.want {
					t.Fatalf("%s/%s: %s %s: %v", method, tc.kind, msg.Method, msg.Params, err)
				}
			}
			m.peer = legacy
			m.Update(tea.KeyPressMsg{Text: "x", Code: 'x'})
			m.submitKey = "stable"
			m.Update(press(m, tea.KeyEnter, false)())
			old := <-oldWire
			want := `{"request_key":"stable","thread":"../opaque/thread","text":"x"}`
			if method == "turn/steer" {
				want = `{"request_key":"stable","turn":"run","text":"x"}`
			}
			if string(old.Params) != want || old.Method != method {
				t.Fatalf("legacy %s: %s", old.Method, old.Params)
			}
			m.peer = peer
		}
	})
}

func picturePathFiles(t *testing.T) (dir, pngPath, jpgPath string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var pngBytes, jpgBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewNRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgBytes, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	pngPath, jpgPath = filepath.Join(dir, "My Shot.png"), filepath.Join(dir, "b.jpg")
	for path, data := range map[string][]byte{pngPath: pngBytes.Bytes(), jpgPath: jpgBytes.Bytes()} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, pngPath, jpgPath
}

func picturePathRun(m *Model, cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		ran := false
		for _, c := range msg {
			ran = picturePathRun(m, c) || ran
		}
		return ran
	case picturePathResult:
		m.Update(msg)
		return true
	}
	return false
}

func picturePathDrive(m *Model, paste string) bool {
	_, cmd := m.Update(tea.PasteMsg{Content: paste})
	return picturePathRun(m, cmd)
}

func TestPicturePathPasteAttaches(t *testing.T) {
	synctest.Test(t, picturePathPasteAttaches)
}

func picturePathPasteAttaches(t *testing.T) {
	_, pngPath, jpgPath := picturePathFiles(t)
	escaped := strings.ReplaceAll(pngPath, " ", `\ `)
	for _, paste := range []string{jpgPath, escaped, "'" + pngPath + "'", `"` + pngPath + `"`,
		"file://" + strings.ReplaceAll(pngPath, " ", "%20"), `~/My\ Shot.png`, jpgPath + "\n"} {
		m, _ := composeScreen(t)
		m.insert("draft")
		_, cmd := m.Update(tea.PasteMsg{Content: paste})
		if !m.reading || press(m, tea.KeyEnter, false) != nil {
			t.Fatalf("%q: Enter raced the picture read", paste)
		}
		if !picturePathRun(m, cmd) || len(m.images) != 1 || m.input.text != "draft" || m.notice != "" || m.reading {
			t.Fatalf("%q: %d images, box %q", paste, len(m.images), m.input.text)
		}
	}
	m, c := composeScreen(t)
	if !picturePathDrive(m, escaped+" "+jpgPath) || len(m.images) != 2 || m.input.text != "" {
		t.Fatalf("two paths: %d images, box %q", len(m.images), m.input.text)
	}
	m.Update(press(m, tea.KeyEnter, false)())
	if len(c.start) != 1 || len(c.start[0].Attachments) != 2 || c.chunks[0].Type != "image/png" || c.chunks[len(c.chunks)-1].Type != "image/jpeg" {
		t.Fatalf("uploads %d, types %q..%q", len(c.start), c.chunks[0].Type, c.chunks[len(c.chunks)-1].Type)
	}
}

func TestPicturePathOtherPastesUnchanged(t *testing.T) {
	synctest.Test(t, picturePathOtherPastesUnchanged)
}

func picturePathOtherPastesUnchanged(t *testing.T) {
	dir, pngPath, _ := picturePathFiles(t)
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.png")
	for _, running := range []bool{false, true} {
		for _, paste := range []string{notes, "look at " + pngPath, pngPath + "\nwhat is this?",
			"first line\r\nsecond\tline\n", "한글 word", "~/notes.txt", pngPath, missing} {
			m, _ := composeScreen(t)
			today, _ := composeScreen(t)
			for _, s := range []*Model{m, today} {
				s.insert("draft ")
				if running {
					s.state.ActiveTurns = map[p.TurnID]p.Turn{"t": {ID: "t", Thread: s.options.Thread, State: p.TurnRunning}}
				}
			}
			today.insert(paste)
			ran := picturePathDrive(m, paste)
			if ran != (paste == missing) || m.input != today.input || m.notice != today.notice || len(m.images) != 0 || m.reading {
				t.Fatalf("running %v, %q: box %q, want %q", running, paste, m.input.text, today.input.text)
			}
		}
	}
}

func TestPicturePathTypedAttachesNothing(t *testing.T) {
	synctest.Test(t, picturePathTypedAttachesNothing)
}

func picturePathTypedAttachesNothing(t *testing.T) {
	_, _, jpgPath := picturePathFiles(t)
	m, _ := composeScreen(t)
	typeKeys(m, jpgPath)
	if m.input.text != jpgPath || len(m.images) != 0 || m.reading {
		t.Fatalf("typed path: box %q, %d images", m.input.text, len(m.images))
	}
}

func TestPicturePathRefusalsStayText(t *testing.T) {
	synctest.Test(t, picturePathRefusalsStayText)
}

func picturePathRefusalsStayText(t *testing.T) {
	dir, _, jpgPath := picturePathFiles(t)
	large, moving := filepath.Join(dir, "large.png"), filepath.Join(dir, "moving.gif")
	heic, broken := filepath.Join(dir, "a.heic"), filepath.Join(dir, "broken.png")
	var frames bytes.Buffer
	palette := color.Palette{color.Black, color.White}
	if err := gif.EncodeAll(&frames, &gif.GIF{Delay: []int{10, 10},
		Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 2, 2), palette), image.NewPaletted(image.Rect(0, 0, 2, 2), palette)}}); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string][]byte{large: nil, moving: frames.Bytes(), heic: []byte("x"), broken: []byte("not a picture")} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(large, attachments.MaxInputBytes+1); err != nil {
		t.Fatal(err)
	}
	for path, kind := range map[string]error{large: attachments.ErrTooLarge, moving: attachments.ErrAnimated, heic: picturePathKind, broken: nil} {
		m, _ := composeScreen(t)
		if !picturePathDrive(m, path) || len(m.images) != 0 || m.input.text != path || m.notice != picturePathNotice(m, kind) {
			t.Fatalf("%s: %d images, box %q", path, len(m.images), m.input.text)
		}
	}

	full, c := composeScreen(t)
	full.images = make([]attachment, picturePathMost)
	none, d := composeScreen(t)
	none.peer = nil
	for _, m := range []*Model{full, none} {
		if !picturePathDrive(m, jpgPath) || m.input.text != jpgPath || m.notice == "" {
			t.Fatalf("refused attachment: box %q", m.input.text)
		}
	}
	if len(full.images) != picturePathMost || len(none.images) != 0 || len(c.chunks)+len(d.chunks) != 0 {
		t.Fatal("a refused picture was kept or sent")
	}

	late, err := attachments.Read(t.Context(), jpgPath)
	if err != nil {
		t.Fatal(err)
	}
	slow, _ := composeScreen(t)
	release := make(chan struct{})
	slow.picturePathRead = func(context.Context, string) (attachments.File, error) {
		<-release
		return late, nil
	}
	start := time.Now()
	if !picturePathDrive(slow, jpgPath) || time.Since(start) != picturePathWait || len(slow.images) != 0 ||
		slow.input.text != jpgPath || slow.notice != picturePathNotice(slow, context.DeadlineExceeded) || slow.reading {
		t.Fatalf("slow read: held %v, box %q", time.Since(start), slow.input.text)
	}
	close(release)
	synctest.Wait()
	if len(slow.images) != 0 || slow.input.text != jpgPath || slow.reading || picturePathReading(slow) != "" {
		t.Fatal("the late picture changed the box")
	}
}

func TestPicturePathSlowReadsWithinLimit(t *testing.T) {
	synctest.Test(t, picturePathSlowReadsWithinLimit)
}

func picturePathSlowReadsWithinLimit(t *testing.T) {
	_, pngPath, jpgPath := picturePathFiles(t)
	m, _ := composeScreen(t)
	each := 10 * time.Second
	if each >= picturePathWait || 2*each <= picturePathWait {
		t.Fatalf("limit %v no longer fits a slow picture", picturePathWait)
	}
	m.picturePathRead = func(ctx context.Context, path string) (attachments.File, error) {
		<-time.After(each)
		return attachments.Read(ctx, path)
	}
	start := time.Now()
	if !picturePathDrive(m, strings.ReplaceAll(pngPath, " ", `\ `)+" "+jpgPath) || len(m.images) != 2 || m.notice != "" || time.Since(start) != 2*each {
		t.Fatalf("slow pictures: %d images after %v, notice %q", len(m.images), time.Since(start), m.notice)
	}
}

func TestPicturePathTypingDuringRead(t *testing.T) {
	synctest.Test(t, picturePathTypingDuringRead)
}

func picturePathTypingDuringRead(t *testing.T) {
	dir, _, jpgPath := picturePathFiles(t)
	heic := filepath.Join(dir, "a.heic")
	if err := os.WriteFile(heic, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	shown := func(m *Model) bool {
		note := picturePathReading(m)
		return note != "" && strings.Contains(ansi.Strip(m.View().Content), note)
	}
	for _, tc := range []struct {
		paste, box string
		images     int
	}{{jpgPath, "draft hi", 1}, {heic, "draft hi" + heic, 0}} {
		m, _ := composeScreen(t)
		m.insert("draft ")
		_, cmd := m.Update(tea.PasteMsg{Content: tc.paste})
		if !shown(m) {
			t.Fatal("no notice while the picture is read")
		}
		typeKeys(m, "hi")
		if !shown(m) || m.input.text != "draft hi" {
			t.Fatalf("typing during the read: box %q", m.input.text)
		}
		if !picturePathRun(m, cmd) || len(m.images) != tc.images || m.input.text != tc.box || shown(m) || picturePathReading(m) != "" {
			t.Fatalf("%s: %d images, box %q", tc.paste, len(m.images), m.input.text)
		}
	}
}
