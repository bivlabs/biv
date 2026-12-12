package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func uploadEngine(t *testing.T) viewEngine {
	t.Helper()
	f := engineView(t, viewModel{})
	threads := service.NewThreads(f.engine, present.English)
	storagecheck.OK(t, RegisterThreads(f.server, f.view, threads))
	ops, err := service.NewUploads(t.Context(), threads, storagecheck.ProfileDB(t, t.TempDir()))
	storagecheck.OK(t, err)
	storagecheck.OK(t, RegisterUpload(f.server, ops))
	return f
}

func uploadPNG(t *testing.T, f viewEngine, peer viewPeer) p.BlobUploadParams {
	t.Helper()
	thread := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{RequestKey: "new", Workspace: f.workspace})
	var buf bytes.Buffer
	storagecheck.OK(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))))
	return p.BlobUploadParams{Thread: thread.Thread.ID, RequestKey: "put", Data: buf.Bytes(), Type: "image/png",
		SHA256: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), Size: int64(buf.Len()), Last: true}
}

func TestUploadRefusesInvalidImagesBeforePublishing(t *testing.T) {
	f := uploadEngine(t)
	peer := f.dial(t, nil)
	base := uploadPNG(t, f, peer)
	var wide bytes.Buffer
	storagecheck.OK(t, png.Encode(&wide, image.NewGray(image.Rect(0, 0, images.MaxDimension+1, 1))))
	for _, tc := range []struct {
		name string
		edit func(*p.BlobUploadParams)
	}{
		{"hash", func(q *p.BlobUploadParams) { q.SHA256 = strings.Repeat("0", 64) }},
		{"type", func(q *p.BlobUploadParams) { q.Type = "image/jpeg" }},
		{"bad image", func(q *p.BlobUploadParams) {
			q.Data = make([]byte, q.Size)
			q.SHA256 = fmt.Sprintf("%x", sha256.Sum256(q.Data))
		}},
		{"pixel dimensions", func(q *p.BlobUploadParams) {
			q.Data, q.Size = wide.Bytes(), int64(wide.Len())
			q.SHA256 = fmt.Sprintf("%x", sha256.Sum256(q.Data))
		}},
		{"truncated final", func(q *p.BlobUploadParams) { q.Size++ }},
		{"overflow offset", func(q *p.BlobUploadParams) { q.Offset = 1<<63 - 1 }},
		{"more than declared", func(q *p.BlobUploadParams) { q.Size-- }},
		{"oversized image", func(q *p.BlobUploadParams) { q.Size, q.Last = images.MaxBytes+1, false }},
		{"oversized decoded chunk", func(q *p.BlobUploadParams) { q.Data = make([]byte, uploadChunk+1); q.Size = int64(len(q.Data)) }},
		{"missing prefix", func(q *p.BlobUploadParams) { q.Data, q.Offset = q.Data[1:], 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := base
			tc.edit(&q)
			expectFault(t, peer, "blob/upload", q, p.CodeInvalidParams, "")
			owns, err := f.engine.Images.Owns(t.Context(), f.workspace, fmt.Sprintf("%x", sha256.Sum256(q.Data)))
			if err != nil || owns {
				t.Fatalf("invalid upload created an image claim: %v, %v", owns, err)
			}
		})
	}
	missing := base
	missing.Thread = "absent"
	expectFault(t, peer, "blob/upload", missing, p.CodeBiv, p.ErrNotFound)
}

func TestUploadRetryAndOrderingAcrossConnections(t *testing.T) {
	f := uploadEngine(t)
	peer := f.dial(t, nil)
	all := uploadPNG(t, f, peer)
	first, last := all, all
	first.Data, first.Last = all.Data[:12], false
	last.Data, last.Offset, last.RequestKey = all.Data[12:], 12, "last"
	put := func(peer viewPeer, q p.BlobUploadParams) p.BlobUploadResult {
		return invoke[p.BlobUploadResult](t, peer, "blob/upload", q)
	}
	ack := put(peer, first)
	if ack.Received != 12 || ack.Ref != "" || put(peer, first) != ack {
		t.Fatalf("prefix retry: %+v", ack)
	}
	changed := first
	changed.Data = all.Data[:11]
	expectFault(t, peer, "blob/upload", changed, p.CodeBiv, p.ErrConflict)
	for _, offset := range []int64{11, 13} {
		bad := last
		bad.Offset, bad.Data = offset, all.Data[offset:]
		expectFault(t, peer, "blob/upload", bad, p.CodeInvalidParams, "")
	}
	other := f.dial(t, nil)
	expectFault(t, other, "blob/upload", changed, p.CodeBiv, p.ErrConflict)
	expectFault(t, other, "blob/upload", last, p.CodeInvalidParams, "")
	final := put(peer, last)
	if final.Received != all.Size || final.Ref != p.BlobRef("blob:"+all.SHA256) {
		t.Fatal(final)
	}
	storagecheck.OK(t, peer.Close())
	<-peer.done
	if put(other, last) != final || put(other, first) != ack {
		t.Fatal("lost-response retry did not return the original receipt")
	}
	changed = last
	changed.Type = "image/jpeg"
	expectFault(t, other, "blob/upload", changed, p.CodeBiv, p.ErrConflict)
}

func TestUploadChecksWorkspaceAtFinalChunk(t *testing.T) {
	f := uploadEngine(t)
	operator, err := f.server.store.Authenticate(f.token)
	storagecheck.OK(t, err)
	client, err := f.server.store.SetupClient(operator, "screen")
	storagecheck.OK(t, err)
	f.token = client.Task.Token
	peer := f.dial(t, nil)
	q := uploadPNG(t, f, peer)
	noWrite, err := f.server.store.Register(operator, control.Registration{RequestID: "read", ClientName: "read",
		Workspaces: []string{"/"}, Grants: []string{"submit", "read"}, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	f.token = noWrite.Token
	expectFault(t, f.dial(t, nil), "blob/upload", q, p.CodeBiv, "")
	part := q
	part.Data, part.Last = q.Data[:1], false
	invoke[p.BlobUploadResult](t, peer, "blob/upload", part)
	ws := filepath.Join(t.TempDir(), "moved")
	storagecheck.OK(t, os.Rename(f.workspace, ws))
	storagecheck.OK(t, os.Symlink(ws, f.workspace))
	q.Data, q.RequestKey, q.Offset = q.Data[1:], "last", 1
	expectFault(t, peer, "blob/upload", q, p.CodeBiv, "")
}

func TestUploadReservationCapAndCloseCleanup(t *testing.T) {
	f := uploadEngine(t)
	captured := make(chan *uploadSession, 8)
	handler := f.server.methods["blob/upload"]
	f.server.methods["blob/upload"] = func(ctx context.Context, who control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
		captured <- ctx.Value(uploadSessionKey{}).(*uploadSession)
		return handler(ctx, who, raw)
	}
	peer := f.dial(t, nil)
	q := uploadPNG(t, f, peer)
	q.Last, q.Data = false, q.Data[:1]
	for i, size := range []int64{images.MaxBytes, images.MaxBytes, images.MaxTotalBytes - 2*images.MaxBytes} {
		q.Size, q.RequestKey, q.SHA256 = size, fmt.Sprint(i), fmt.Sprintf("%064x", i)
		invoke[p.BlobUploadResult](t, peer, "blob/upload", q)
	}
	q.RequestKey, q.SHA256, q.Size = "next", fmt.Sprintf("%064x", 3), 2
	expectFault(t, peer, "blob/upload", q, p.CodeBiv, p.ErrLimitReached)
	other := f.dial(t, nil)
	invoke[p.BlobUploadResult](t, other, "blob/upload", q)
	storagecheck.OK(t, peer.Close())
	select {
	case <-peer.done:
	case <-time.After(5 * time.Second):
		t.Fatal("connection did not close")
	}
	s := <-captured
	if s.reserved != 0 || len(s.images) != 0 || len(s.keys) != 0 || s.stop != nil {
		t.Fatal("disconnect retained upload data, retry keys or timer")
	}
}

func TestUploadExpiresOnIdleAlarmAndHonorsRecentRetry(t *testing.T) {
	now := time.Unix(1, 0)
	s := newUploadSession(func() time.Time { return now })
	var wake func()
	var due time.Time
	s.after = func(d time.Duration, fn func()) func() bool {
		due, wake = now.Add(d), fn
		return func() bool { return true }
	}
	q := p.BlobUploadParams{RequestKey: "one", Thread: "thread", SHA256: strings.Repeat("0", 64), Type: "image/png", Size: 5, Data: []byte{1}}
	put := func() {
		t.Helper()
		_, err := s.receiveLocked(t.Context(), q, core.MutationRecord{Key: q.RequestKey, Digest: "same"}, func() {}, nil)
		storagecheck.OK(t, err)
	}
	put()
	now = now.Add(9 * time.Minute)
	put()
	now = now.Add(time.Minute)
	wake()
	if s.reserved != 5 || !due.Equal(now.Add(9*time.Minute)) {
		t.Fatalf("lost active upload or wrong expiry: %d, %s", s.reserved, due)
	}
	now = due
	wake()
	if s.reserved != 0 || len(s.keys) != 0 || len(s.images) != 0 || s.stop != nil {
		t.Fatal("expiry retained upload state")
	}
	q.RequestKey, q.Offset = "two", 1
	if _, err := s.receiveLocked(t.Context(), q, core.MutationRecord{Key: q.RequestKey}, func() {}, nil); err == nil {
		t.Fatal("resumed an expired prefix")
	}
}
