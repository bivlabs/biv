package rpc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	uploadChunk = 256 << 10
	uploadTTL   = 10 * time.Minute
	uploadKeys  = 32768
)

var errUploadLimit = errors.New("this connection has too many pending upload bytes or chunks")

type uploadWire struct {
	p.BlobUploadParams
	Data   *string `json:"data"`
	Offset *int64  `json:"offset"`
	Last   *bool   `json:"last"`
}

func RegisterUpload(s *Server, ops *service.Uploads) error {
	if ops == nil {
		return errors.New("upload operations required")
	}
	return s.Register("blob/upload", method(func(ctx context.Context, who control.Principal, w uploadWire) (p.BlobUploadResult, error) {
		var out p.BlobUploadResult
		if w.Data == nil || w.Offset == nil || w.Last == nil || len(*w.Data) > base64.StdEncoding.EncodedLen(uploadChunk) {
			return out, core.ErrInvalid
		}
		q := w.BlobUploadParams
		data, err := base64.StdEncoding.Strict().DecodeString(*w.Data)
		if err != nil {
			return out, core.ErrInvalid
		}
		q.Data, q.Offset, q.Last = data, *w.Offset, *w.Last
		session, ok := ctx.Value(uploadSessionKey{}).(*uploadSession)
		if !ok {
			return out, errors.New("missing upload session")
		}
		ws, err := ops.Workspace(ctx, who, q.Thread)
		if err != nil {
			return out, err
		}
		session.mu.Lock()
		defer session.mu.Unlock()
		m, done, release, err := ops.Claim(ctx, who, q)
		if err != nil {
			return out, err
		}
		if done {
			return uploadReply(q), nil
		}
		return session.receiveLocked(ctx, q, m, release, func(data []byte, keys map[string]string) error {
			return ops.Finish(ctx, who, ws, q, data, keys)
		})
	}))
}

type uploadSessionKey struct{}

type uploadID struct {
	thread p.ThreadID
	hash   string
}

type partialImage struct {
	kind    string
	data    []byte
	expires time.Time
	keys    map[string]string
	release []func()
}

type uploadSession struct {
	mu       sync.Mutex
	now      func() time.Time
	after    func(time.Duration, func()) func() bool
	stop     func() bool
	next     time.Time
	images   map[uploadID]*partialImage
	keys     map[string]*partialImage
	reserved int
}

func newUploadSession(now func() time.Time) *uploadSession {
	return &uploadSession{now: now, images: make(map[uploadID]*partialImage), keys: make(map[string]*partialImage),
		after: func(d time.Duration, wake func()) func() bool { return time.AfterFunc(d, wake).Stop }}
}

func uploadReply(q p.BlobUploadParams) p.BlobUploadResult {
	r := p.BlobUploadResult{Received: q.Offset + int64(len(q.Data))}
	if q.Last {
		r.Ref = p.BlobRef("blob:" + q.SHA256)
	}
	return r
}

func (s *uploadSession) receiveLocked(ctx context.Context, q p.BlobUploadParams, m core.MutationRecord, release func(), finish func([]byte, map[string]string) error) (out p.BlobUploadResult, err error) {
	defer func() {
		if release != nil {
			release()
		}
	}()
	if s.images == nil || ctx.Err() != nil {
		return out, context.Canceled
	}
	now := s.now()
	if !s.next.IsZero() && !now.Before(s.next) {
		s.sweep(now)
	}
	if im := s.keys[m.Key]; im != nil {
		if im.keys[m.Key] != m.Digest {
			return out, core.ErrConflict
		}
		im.expires = now.Add(uploadTTL)
		return uploadReply(q), nil
	}
	n := int64(len(q.Data))
	if q.RequestKey == "" || len(q.Thread) == 0 || len(q.Thread) > 256 || len(q.Type) == 0 || len(q.Type) > 255 ||
		!images.ValidID(q.SHA256) || q.Size < 1 || q.Size > images.MaxBytes || n > uploadChunk ||
		q.Offset < 0 || q.Offset > q.Size-n || q.Last && q.Offset+n != q.Size || !q.Last && n == 0 {
		return out, core.ErrInvalid
	}
	id := uploadID{q.Thread, q.SHA256}
	im := s.images[id]
	if im != nil && (q.Type != im.kind || q.Size != int64(cap(im.data)) || q.Offset != int64(len(im.data))) ||
		im == nil && q.Offset != 0 {
		return out, fmt.Errorf("%w: expected contiguous chunks with matching metadata", core.ErrInvalid)
	}
	if len(s.keys) >= uploadKeys || im == nil && q.Size > int64(images.MaxTotalBytes-s.reserved) {
		return out, errUploadLimit
	}
	if im == nil {
		im = &partialImage{kind: q.Type, data: make([]byte, 0, int(q.Size)), keys: make(map[string]string)}
		s.images[id] = im
		s.reserved += int(q.Size)
	}
	im.keys[m.Key], s.keys[m.Key] = m.Digest, im
	im.release = append(im.release, release)
	release = nil
	im.data = append(im.data, q.Data...)
	if q.Last {
		defer s.drop(id, im)
		if err := finish(im.data, im.keys); err != nil {
			return out, err
		}
	} else {
		im.expires = now.Add(uploadTTL)
		if s.next.IsZero() {
			s.arm(now, im.expires)
		}
	}
	return uploadReply(q), nil
}

func (s *uploadSession) drop(id uploadID, im *partialImage) {
	delete(s.images, id)
	s.reserved -= cap(im.data)
	for k := range im.keys {
		delete(s.keys, k)
	}
	for _, release := range im.release {
		release()
	}
}

func (s *uploadSession) arm(now, next time.Time) {
	s.next = next
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	if !next.IsZero() {
		s.stop = s.after(next.Sub(now), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.next.IsZero() && !s.now().Before(s.next) {
				s.sweep(s.now())
			}
		})
	}
}

func (s *uploadSession) sweep(now time.Time) {
	var next time.Time
	for id, im := range s.images {
		if !now.Before(im.expires) {
			s.drop(id, im)
		} else if next.IsZero() || im.expires.Before(next) {
			next = im.expires
		}
	}
	s.arm(now, next)
}

func (s *uploadSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arm(time.Time{}, time.Time{})
	for id, im := range s.images {
		s.drop(id, im)
	}
	s.images, s.keys, s.reserved = nil, nil, 0
}
