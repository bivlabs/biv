package screen

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func TestPicturesLocalScreenKeepsPicturesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, _, jpgPath := picturePathFiles(t)
		on, off := true, false
		m, c := composeScreen(t)
		c.picturesLocal = true
		m.acceptClipboard(clipboardResult{data: []byte("picture"), text: "words"})
		if len(m.images) != 0 || m.input.text != "words" || m.notice != m.frame.Copy.Pictures.PasteWithheld {
			t.Fatalf("paste: %d pictures, box %q, notice %q", len(m.images), m.input.text, m.notice)
		}
		m, _ = composeScreen(t)
		m.state.PicturesLocal = &on
		reads := 0
		m.picturePathRead = func(ctx context.Context, path string) (attachments.File, error) {
			reads++
			return attachments.Read(ctx, path)
		}
		if picturePathDrive(m, jpgPath) || reads != 0 || len(m.images) != 0 || m.input.text != jpgPath || m.notice != m.frame.Copy.Pictures.DropAsText {
			t.Fatalf("drop: %d reads, %d pictures, box %q", reads, len(m.images), m.input.text)
		}
		m, c = composeScreen(t)
		m.images = []attachment{{key: "k", data: []byte("picture")}, {ref: "blob:a"}}
		m.insert("print it")
		m.state.PicturesLocal = &on
		m.Update(press(m, tea.KeyEnter, false)())
		if len(c.start) != 1 || c.start[0].Text != "print it" || len(c.start[0].Attachments)+len(c.chunks) != 0 || len(m.images) != 0 || m.notice != m.frame.Copy.Pictures.SentTextOnly {
			t.Fatalf("send: %+v, %d uploads, notice %q", c.start, len(c.chunks), m.notice)
		}
		m, c = composeScreen(t)
		m.images = []attachment{{ref: "blob:a"}}
		m.state.PicturesLocal = &on
		if cmd := press(m, tea.KeyEnter, false); cmd != nil || len(c.start)+len(c.chunks) != 0 || len(m.images) != 0 || m.notice != m.frame.Copy.Pictures.NothingSent {
			t.Fatalf("pictures only: sent %d, notice %q", len(c.start), m.notice)
		}
		m, c = composeScreen(t)
		c.picturesLocal = true
		m.state.PicturesLocal = &off
		m.acceptClipboard(clipboardResult{data: []byte("picture")})
		if len(m.images) != 1 || m.notice != "" {
			t.Fatalf("turned off: %d pictures, notice %q", len(m.images), m.notice)
		}
	})
}

func TestPicturesLocalNewConnectionReseeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, _, jpgPath := picturePathFiles(t)
		m, c := composeScreen(t)
		snapshot := func(seq uint64) conn.Event {
			return conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot, Seq: seq, Incarnation: "i", Snapshot: &p.Snapshot{}}}
		}
		announce := func(seq uint64, on bool) {
			t.Helper()
			params, err := json.Marshal(p.SettingsUpdated{Change: p.Change{Seq: seq}, Language: "en", PicturesLocal: new(on)})
			if err != nil {
				t.Fatal(err)
			}
			connectionEvent(m, conn.Event{Notification: &p.Message{Method: "settings/updated", Params: params}})
		}
		reconnect := func(on bool, seq uint64) {
			m.Update(conn.Event{Disconnected: conn.ErrDisconnected})
			c.picturesLocal = on
			connectionEvent(m, snapshot(seq))
		}
		connectionEvent(m, snapshot(1))
		announce(2, true)
		if !picturesLocalOn(m) {
			t.Fatal("an announced on did not apply")
		}
		reconnect(false, 3)
		if picturesLocalOn(m) || m.offline() {
			t.Fatal("kept on after a new connection that says off")
		}
		announce(4, false)
		reconnect(true, 5)
		reads := 0
		m.picturePathRead = func(ctx context.Context, path string) (attachments.File, error) {
			reads++
			return attachments.Read(ctx, path)
		}
		if !picturesLocalOn(m) || picturePathDrive(m, jpgPath) || reads != 0 || len(m.images) != 0 || m.notice != m.frame.Copy.Pictures.DropAsText {
			t.Fatalf("after a new connection that says on: %d reads, %d pictures", reads, len(m.images))
		}
		announce(6, false)
		connectionEvent(m, snapshot(7))
		if picturesLocalOn(m) {
			t.Fatal("a snapshot on the same connection brought back its older value")
		}
	})
}

func picturedTurns() []p.Turn {
	turns := goBackTurns()
	turns[1].Items[0].Text = ""
	turns[1].Items[0].Detail = &p.ItemDetail{Blobs: []p.BlobRef{"blob:c"}}
	turns[2].Items[0].Detail = &p.ItemDetail{Blobs: []p.BlobRef{"blob:a", "blob:b"}}
	return turns
}

type refusingSender struct {
	composerPeer
	err error
}

func (c *refusingSender) StartTurn(ctx context.Context, q p.TurnStartParams) (p.TurnResult, error) {
	c.composerPeer.StartTurn(ctx, q)
	return p.TurnResult{}, c.err
}

func TestGoBackRowsCountPictures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := goBackScreen(t, picturedTurns())
		escape(m)
		escape(m)
		c := goBackState(m).card
		if c == nil {
			t.Fatal("card did not open")
		}
		var counts []int
		for _, r := range c.state.Rows {
			counts = append(counts, r.Images)
		}
		if !slices.Equal(counts, []int{2, 2, 1, 0}) || c.state.Rows[2].Text != "" {
			t.Fatalf("rows %+v", c.state.Rows)
		}
		state := c.state
		state.Now = m.now()
		if want, _ := m.frame.GoBackCard(state, goBackHeight); !slices.Equal(m.card(20), want) {
			t.Fatal("card rows differ from the look")
		}
	})
}

func TestGoBackRetrySendsTheSamePicturesWithoutUploading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, sender := goBackScreen(t, picturedTurns())
		pickRow(t, m, 0)
		if len(sender.start) != 1 || sender.start[0].Text != "print it" || sender.start[0].Thread != "fork" ||
			!slices.Equal(sender.start[0].Attachments, []p.BlobRef{"blob:a", "blob:b"}) || len(sender.chunks) != 0 {
			t.Fatalf("sends %+v uploads %d", sender.start, len(sender.chunks))
		}
	})
}

func TestGoBackOtherRowBringsBackTheWordsOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, sender := goBackScreen(t, picturedTurns())
		pickRow(t, m, 1)
		if len(sender.start)+len(sender.chunks) != 0 || m.input.text != "print it" || len(m.images) != 0 || m.options.Thread != "fork" {
			t.Fatalf("sends %v input %q pictures %d", sender.start, m.input.text, len(m.images))
		}
	})
}

func TestGoBackRefusedPictureLeavesTheWordsInTheContinuedConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := goBackScreen(t, picturedTurns())
		refusing := &refusingSender{err: &p.Error{Code: p.CodeBiv, Message: "fixture"}}
		m.peer = refusing
		pickRow(t, m, 0)
		if m.options.Thread != "fork" || m.input.text != "print it" || len(refusing.start) != 1 || m.sending || m.notice == "" {
			t.Fatalf("thread %q input %q sends %d notice %q", m.options.Thread, m.input.text, len(refusing.start), m.notice)
		}
		refs := []p.BlobRef{}
		for _, a := range m.images {
			refs = append(refs, a.ref)
		}
		if !slices.Equal(refs, []p.BlobRef{"blob:a", "blob:b"}) || len(refusing.chunks) != 0 {
			t.Fatalf("pictures left in the box %v", refs)
		}
	})
}
