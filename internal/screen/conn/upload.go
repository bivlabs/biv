package conn

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	p "github.com/bivlabs/biv/core/protocol"
)

type Uploader interface {
	UploadBlobChunk(context.Context, p.BlobUploadParams) (p.BlobUploadResult, error)
}

func UploadImage(ctx context.Context, c Uploader, key string, thread p.ThreadID, mediaType string, data []byte) (p.BlobRef, error) {
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	const chunk = 256 << 10
	for offset := 0; offset < len(data); offset += chunk {
		end := min(offset+chunk, len(data))
		q := p.BlobUploadParams{
			RequestKey: fmt.Sprintf("%s-%d", key, offset), Thread: thread,
			Type: mediaType, Size: int64(len(data)), SHA256: hash,
			Offset: int64(offset), Data: data[offset:end], Last: end == len(data),
		}
		r, err := c.UploadBlobChunk(ctx, q)
		var rejected *p.Error
		if err != nil && ctx.Err() == nil && !errors.As(err, &rejected) {
			r, err = c.UploadBlobChunk(ctx, q)
		}
		if err != nil {
			return "", err
		}
		if r.Received != int64(end) || q.Last != (r.Ref != "") {
			return "", errors.New("unexpected upload acknowledgement")
		}
		if q.Last {
			return r.Ref, nil
		}
	}
	return "", errors.New("empty image")
}
