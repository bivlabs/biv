package rpc

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func readExportBlob(t *testing.T, c viewPeer, ref p.BlobRef) []byte {
	t.Helper()
	var data []byte
	for {
		part := invoke[p.BlobReadResult](t, c, "blob/read", p.BlobReadParams{Blob: ref, Offset: int64(len(data)), Length: 4096})
		data = append(data, part.Data...)
		if part.EOF {
			return data
		}
	}
}

func TestThreadExportReadableMasksAndKeepsJSONL(t *testing.T) {
	token := "ghp" + "_" + strings.Repeat("a1B2", 9)
	f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "Pushed with " + token}, nil
	}})
	home := filepath.Dir(f.workspace)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{RequestKey: "root", Workspace: f.workspace}).Thread
	turn := invoke[p.TurnResult](t, c, "turn/start", p.TurnStartParams{RequestKey: "one", Text: "Look in " + f.workspace, Thread: th.ID})
	waitTurn(t, f.engine, turn.Turn.ID)

	readable := invoke[p.ThreadExportResult](t, c, "thread/export", p.ThreadExportParams{Thread: th.ID, Format: p.ExportReadable})
	data := readExportBlob(t, c, readable.Blob)
	if readable.Masked == nil || readable.Masked.Secrets != 1 || readable.Masked.HomePaths < 2 ||
		bytes.Contains(data, []byte(token)) || bytes.Contains(data, []byte(home)) ||
		!bytes.Contains(data, []byte("Look in ~/"+filepath.Base(f.workspace))) || !bytes.Contains(data, []byte("Pushed with [secret]")) {
		t.Fatalf("masked %+v:\n%s", readable.Masked, data)
	}

	plain := invoke[p.ThreadExportResult](t, c, "thread/export", p.ThreadExportParams{Thread: th.ID})
	if plain.Masked != nil || !bytes.Contains(readExportBlob(t, c, plain.Blob), []byte(token)) {
		t.Fatal("the JSONL export was masked")
	}
	expectFault(t, c, "thread/export", p.ThreadExportParams{Thread: th.ID, Format: "pdf"}, p.CodeInvalidParams, "")
}
