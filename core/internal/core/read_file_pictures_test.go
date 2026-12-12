package core_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func startPDFReader(t *testing.T) {
	t.Helper()
	if _, err := documents.Read(t.Context(), pdfPages("start"), documents.Request{}); err != nil {
		t.Fatal(err)
	}
}

func pdfPages(texts ...string) []byte {
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	var kids []string
	for _, text := range texts {
		var stream bytes.Buffer
		writer := zlib.NewWriter(&stream)
		fmt.Fprintf(writer, "BT /F1 18 Tf 72 720 Td <%x> Tj ET", text)
		if err := writer.Close(); err != nil {
			panic(err)
		}
		objects = append(objects, fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", stream.Len(), stream.String()))
		objects = append(objects, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", len(objects)))
		kids = append(kids, fmt.Sprintf("%d 0 R", len(objects)))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(texts))
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

func TestAReadPictureGoesWithTheNextModelCall(t *testing.T) {
	startPDFReader(t)
	var mu sync.Mutex
	var seen provider.Message
	var data []byte
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "look", Name: "read_file",
				Arguments: json.RawMessage(`{"path":"paper.pdf","images":true}`)}}}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		seen = in.Messages[len(in.Messages)-1]
		if len(seen.ResultImages) == 1 {
			data = in.ImageData[seen.ResultImages[0].ID]
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.MaxTurns = 2
	if err := os.WriteFile(filepath.Join(input.Workspace, "paper.pdf"), pdfPages("A chart of results"), 0600); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	run = completed(t, engine, run.ID)
	mu.Lock()
	defer mu.Unlock()
	if run.State != core.Completed || seen.ToolCallID != "look" || !strings.Contains(seen.Content, "A chart of results") ||
		!strings.Contains(seen.Content, "A picture of page 1 is attached.") || len(seen.ResultImages) != 1 ||
		seen.ResultImages[0].MediaType != "image/png" || len(data) == 0 || len(data) != seen.ResultImages[0].Bytes {
		t.Fatalf("the read's picture did not reach the next model call: %s %+v %d", run.State, seen, len(data))
	}
}
