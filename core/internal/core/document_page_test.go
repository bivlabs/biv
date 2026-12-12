package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/research"
)

func TestMissedDocumentTellsAPageChromiumCouldNotShow(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		text string
		want bool
	}{
		{"a download", errors.New("browser navigation: net::ERR_ABORTED"), "", true},
		{"a PDF viewer", nil, " \n", true},
		{"a page", nil, "Hello", false},
		{"another failure", errors.New("browser page did not settle"), "", false},
	} {
		if got := missedDocument(tc.err, browser.Result{Text: tc.text}); got != tc.want {
			t.Errorf("%s: missedDocument = %t", tc.name, got)
		}
	}
}

func TestReadFetchedReadsADocumentTheWayReadFileDoes(t *testing.T) {
	var docx bytes.Buffer
	writer := zip.NewWriter(&docx)
	part, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Hello from the web</w:t></w:r></w:p></w:body></w:document>`); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	tools := runTools{run: Run{ID: "run-1"}}
	result := research.Result{FinalURL: "https://example.com/files/brief.docx", Document: docx.Bytes(), Complete: true}
	if err := tools.readFetched(t.Context(), "call", &result, "", false); err != nil || result.Text != "Word document.\n\nHello from the web\n" ||
		result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text))) || !result.Complete {
		t.Fatalf("a Word document from the web: %+v %v", result, err)
	}
	notebook := research.Result{FinalURL: "https://example.com/n/analysis.ipynb?raw=1", Document: []byte(`{"cells":[{"cell_type":"markdown","source":"# Hi"}]}`)}
	if err := tools.readFetched(t.Context(), "call", &notebook, "", false); err != nil || !strings.HasPrefix(notebook.Text, "Jupyter notebook, 1 cell. Cell 1 follows.\n") {
		t.Fatalf("a notebook named by its URL path: %q %v", notebook.Text, err)
	}
	broken := research.Result{FinalURL: "https://example.com/paper.pdf", Document: []byte("%PDF-1.4\nnot really a PDF"), Complete: true}
	if err := tools.readFetched(t.Context(), "call", &broken, "", false); !errors.Is(err, documents.ErrDocument) || broken.Complete || broken.Text != "" {
		t.Fatalf("a damaged PDF from the web: %+v %v", broken, err)
	}
	text := research.Result{FinalURL: "https://example.com/notes", Text: "plain", Complete: true}
	if err := tools.readFetched(t.Context(), "call", &text, "", false); err != nil || text.Text != "plain" {
		t.Fatalf("a text source: %+v %v", text, err)
	}
	if err := tools.readFetched(t.Context(), "call", &text, "2", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("pages on a text source: %v", err)
	}
}
