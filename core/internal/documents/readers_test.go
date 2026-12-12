package documents_test

import (
	"errors"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/documents"
)

func TestReadersRunNoOutsideProgram(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("package files: %v %v", files, err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			if path, _ := strconv.Unquote(spec.Path.Value); path == "os/exec" {
				t.Errorf("%s imports os/exec: no reader may depend on an outside program such as osascript, sips or iconv", file)
			}
		}
	}
}

func TestReadRefusesAnAVIFPictureByName(t *testing.T) {
	data := append([]byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf"), make([]byte, 64)...)
	_, err := documents.Read(t.Context(), data, documents.Request{Name: "photo.avif"})
	if !errors.Is(err, documents.ErrUnsupported) || !strings.Contains(err.Error(), "AVIF") {
		t.Fatalf("an AVIF picture: %v", err)
	}
}
