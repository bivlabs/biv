package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestFramingEnforcesByteLengthAndBounds(t *testing.T) {
	body := `{"jsonrpc":"2.0","result":"한😀","id":1}`
	valid := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	for _, tc := range []struct {
		name  string
		frame string
		valid bool
	}{
		{"UTF-8 byte length", valid + valid, true},
		{"LF only", "Content-Length: 2\n\n{}", false},
		{"non ASCII header", "X: 한\r\nContent-Length: 2\r\n\r\n{}", false},
		{"duplicate length", "Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}", false},
		{"missing length", "X: y\r\n\r\n{}", false},
		{"negative length", "Content-Length: -1\r\n\r\n", false},
		{"signed length", "Content-Length: +2\r\n\r\n{}", false},
		{"header cap", "X: " + strings.Repeat("x", maxHeader) + "\r\n\r\n", false},
		{"body cap", fmt.Sprintf("Content-Length: %d\r\n\r\n", maxBody+1), false},
		{"invalid UTF-8", "Content-Length: 1\r\n\r\n\xff", false},
		{"truncated", "Content-Length: 10\r\n\r\n{}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bufio.NewReaderSize(strings.NewReader(tc.frame), maxHeader)
			got, err := readFrame(reader)
			if tc.valid {
				if err != nil || string(got) != body {
					t.Fatalf("frame: %s %v", got, err)
				}
				next, err := readFrame(reader)
				if err != nil || string(next) != body {
					t.Fatalf("framing lost stream boundary: %s %v", next, err)
				}
			} else if err == nil {
				t.Fatal("invalid frame accepted")
			}
		})
	}
}

func TestUTF16PositionsRespectUnicodeAndLineBoundaries(t *testing.T) {
	for _, tc := range []struct {
		pos    position
		offset int
		valid  bool
	}{
		{position{0, 0}, 0, true},
		{position{0, 1}, 1, true},
		{position{0, 2}, 0, false},
		{position{0, 3}, 5, true},
		{position{0, 9}, 11, true},
		{position{0, 10}, 0, false},
		{position{1, 0}, 13, true},
		{position{2, 0}, 18, true},
		{position{3, 0}, 0, false},
		{position{-1, 0}, 0, false},
	} {
		t.Run(fmt.Sprint(tc.pos), func(t *testing.T) {
			got, err := positionOffset(originalText, tc.pos)
			if tc.valid && (err != nil || got != tc.offset) || !tc.valid && err == nil {
				t.Fatalf("offset=%d error=%v", got, err)
			}
		})
	}
}

func TestQueriesRejectEscapesSpecialFilesLargeAndInvalidDocuments(t *testing.T) {
	f := startFixture(t, "full")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "outside.go"), []byte(originalText), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "outside.go"), filepath.Join(f.dir, "escape.go")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.dir, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../outside.go", "./main.go", "/tmp/outside.go", ".", "escape.go", "fifo"} {
		request := definitionRequest()
		request.Path = path
		if _, err := f.m.Query(boundedTestContext(t), f.server.ID, request); err == nil {
			t.Fatalf("accepted unsafe path %s", path)
		}
	}
	for _, data := range []string{strings.Repeat("x", maxDocument+1), "\xff"} {
		writeTestDocument(t, f.dir, data)
		if _, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest()); err == nil {
			t.Fatal("accepted invalid document")
		}
	}
}

func TestServerAndDocumentLimits(t *testing.T) {
	f := startFixture(t, "full")
	for i := 0; i < maxDocuments; i++ {
		name := fmt.Sprintf("document%d.go", i)
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(originalText), 0600); err != nil {
			t.Fatal(err)
		}
		request := definitionRequest()
		request.Path = name
		if _, err := f.m.Query(boundedTestContext(t), f.server.ID, request); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"document0.go", "main.go", "document1.go"} {
		request := definitionRequest()
		request.Path = name
		if _, err := f.m.Query(boundedTestContext(t), f.server.ID, request); err != nil {
			t.Fatalf("%s past the document limit: %v", name, err)
		}
		if name != "main.go" {
			continue
		}
		s, err := f.m.find(f.server.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		_, kept := s.docs[fileURI(filepath.Join(s.workspace, "document0.go"))]
		_, stayed := s.docs[fileURI(filepath.Join(s.workspace, "document1.go"))]
		open := len(s.docs)
		s.mu.Unlock()
		if open != maxDocuments || !kept || stayed {
			t.Fatalf("open %d, document0 kept %t, document1 kept %t", open, kept, stayed)
		}
	}
	for i := 1; i < maxServers; i++ {
		r := f.server.Request
		r.RequestID = fmt.Sprintf("server%d", i)
		r.Argv = helperArgv("full", "-")
		if _, err := f.m.Start(boundedTestContext(t), r); err != nil {
			t.Fatal(err)
		}
	}
	r := f.server.Request
	r.RequestID = "ninth"
	if _, err := f.m.Start(boundedTestContext(t), r); !errors.Is(err, ErrLimit) {
		t.Fatalf("server limit: %v", err)
	}
}

func TestUnsupportedEncodingAndCapabilities(t *testing.T) {
	t.Run("encoding", func(t *testing.T) {
		m := New(t.Context())
		defer m.Close()
		server, err := m.Start(boundedTestContext(t), StartRequest{RequestID: "utf8", Workspace: t.TempDir(),
			Argv: helperArgv("utf8", "-"), LanguageID: "go"})
		if !errors.Is(err, ErrUnsupported) || server.State != "failed" {
			t.Fatalf("unsupported encoding accepted: %+v %v", server, err)
		}
	})
	t.Run("capability", func(t *testing.T) {
		f := startFixture(t, "no-capability")
		if _, err := f.m.Query(context.Background(), f.server.ID, definitionRequest()); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("unadvertised definition accepted: %v", err)
		}
	})
}
