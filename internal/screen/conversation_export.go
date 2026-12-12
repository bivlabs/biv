package screen

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	p "github.com/bivlabs/biv/core/protocol"
)

func exportConversation(ctx context.Context, c conversationPeer, id p.ThreadID, folder string) (string, *p.ExportMasked, error) {
	result, err := c.ExportThread(ctx, p.ThreadExportParams{Thread: id, Format: p.ExportReadable})
	if err != nil {
		return "", nil, err
	}
	if result.Blob == "" {
		return "", nil, errors.New("missing conversation export")
	}
	if folder == "" {
		folder = "."
	}
	f, err := os.CreateTemp(folder, "conversation-*.md")
	if err != nil {
		return "", nil, err
	}
	if err := errors.Join(c.ReadBlob(ctx, result.Blob, f), f.Close()); err != nil {
		return "", nil, errors.Join(err, os.Remove(f.Name()))
	}
	return filepath.Base(f.Name()), result.Masked, nil
}
