package tools_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func onePagePDF(text string) []byte {
	stream := "BT /F1 18 Tf 72 720 Td (" + text + ") Tj ET"
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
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

func TestReadFileReadsAFileByItsTypeAndAttachesItsPictures(t *testing.T) {
	workspace := t.TempDir()
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"note.txt": []byte("plain text\n"), "paper.pdf": onePagePDF("figure page"), "small.png": small.Bytes(),
		"broken.png": []byte("\x89PNG\r\n\x1a\nnot a picture"), "blob.bin": {0x00, 0x01, 0xfe, 0xff, 0x00, 0x02}} {
		if err := os.WriteFile(filepath.Join(workspace, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	attached := map[string][]documents.Picture{}
	executor := tools.Executor{Workspace: workspace, Pictures: func(callID string, pictures []documents.Picture) error {
		attached[callID] = pictures
		return nil
	}}
	read := func(executor tools.Executor, id, arguments string) (string, error) {
		return tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{ID: id, Name: "read_file", Arguments: json.RawMessage(arguments)})
	}
	if out, err := read(executor, "text", `{"path":"note.txt"}`); err != nil || out != "plain text\n" || attached["text"] != nil {
		t.Fatalf("a text file: %q %v", out, err)
	}
	out, err := read(executor, "pdf", `{"path":"paper.pdf","pages":"1","images":true}`)
	if err != nil || !strings.Contains(out, "--- page 1 ---\nfigure page") || len(attached["pdf"]) != 1 || attached["pdf"][0].Name != "page-1.png" {
		t.Fatalf("a PDF page with its picture: %q %v %d", out, err, len(attached["pdf"]))
	}
	out, err = read(executor, "png", `{"path":"small.png"}`)
	if err != nil || out != "Picture: PNG 8×6, attached." || len(attached["png"]) != 1 || !bytes.Equal(attached["png"][0].Data, small.Bytes()) {
		t.Fatalf("a picture file: %q %v", out, err)
	}
	if out, err := read(tools.Executor{Workspace: workspace}, "bare", `{"path":"small.png"}`); err != nil ||
		!strings.HasSuffix(out, "[The pictures cannot be attached here.]") {
		t.Fatalf("a picture with nowhere to attach it: %q %v", out, err)
	}
	for _, arguments := range []string{`{"path":"paper.pdf","pages":"2"}`, `{"path":"note.txt","images":true}`} {
		if _, err := read(executor, "bad", arguments); !errors.Is(err, tools.ErrArguments) || !errors.Is(err, documents.ErrRequest) {
			t.Fatalf("read %s: %v", arguments, err)
		}
	}
	for name, want := range map[string]error{"broken.png": documents.ErrDocument, "blob.bin": documents.ErrUnsupported} {
		if _, err := read(executor, name, fmt.Sprintf(`{"path":%q}`, name)); !errors.Is(err, want) || errors.Is(err, tools.ErrArguments) {
			t.Fatalf("read %s: %v", name, err)
		}
	}
}
