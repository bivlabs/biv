package documents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	pdfiumerrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

const (
	pageEdge   = 1600
	readerWait = 60 * time.Second
)

var pdfReader struct {
	sync.Mutex
	pool     pdfium.Pool
	starting *pdfStart
}

type pdfStart struct {
	done chan struct{}
	pool pdfium.Pool
	err  error
}

func pdfPool(ctx context.Context) (pdfium.Pool, error) {
	pdfReader.Lock()
	if pool := pdfReader.pool; pool != nil {
		pdfReader.Unlock()
		return pool, nil
	}
	start := pdfReader.starting
	if start == nil {
		start = &pdfStart{done: make(chan struct{})}
		pdfReader.starting = start
		go func() {
			start.pool, start.err = startPDFium()
			pdfReader.Lock()
			if start.err == nil {
				pdfReader.pool = start.pool
			}
			pdfReader.starting = nil
			pdfReader.Unlock()
			close(start.done)
		}()
	}
	pdfReader.Unlock()
	select {
	case <-start.done:
		return start.pool, start.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var startPDFium = func() (pdfium.Pool, error) {
	runtime := wazero.NewRuntimeConfigInterpreter().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling)
	pool, err := webassembly.Init(webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 2, RuntimeConfig: runtime,
		FSConfig: wazero.NewFSConfig(), Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		return nil, fmt.Errorf("%w: the PDF reader did not start: %v", ErrDocument, err)
	}
	return pool, nil
}

func isPDF(data []byte) bool {
	return bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-"))
}

func readPDF(ctx context.Context, data []byte, request Request) (Result, error) {
	return readPDFText(ctx, data, request, nil)
}

func PDFPageContains(ctx context.Context, data []byte, page int, expected string) (bool, error) {
	found := false
	_, err := readPDFText(ctx, data, Request{Pages: strconv.Itoa(page)}, func(text string) {
		found = strings.Contains(text, expected)
	})
	return found, err
}

func readPDFText(ctx context.Context, data []byte, request Request, observe func(string)) (Result, error) {
	first, last, given, err := pageRange(request.Pages)
	if err != nil {
		return Result{}, err
	}
	pool, err := pdfPool(ctx)
	if err != nil {
		return Result{}, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, readerWait)
	defer cancel()
	reader, err := pool.GetInstanceWithContext(waitCtx)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, fmt.Errorf("%w: the PDF reader stayed busy for %s", ErrDocument, readerWait)
	}
	defer reader.Close()
	opened, err := reader.OpenDocument(&requests.OpenDocument{File: &data})
	switch {
	case errors.Is(err, pdfiumerrors.ErrPassword):
		return Result{}, fmt.Errorf("%w: a password-protected PDF", ErrDocument)
	case err != nil:
		return Result{}, fmt.Errorf("%w: not a readable PDF", ErrDocument)
	}
	document := opened.Document
	defer reader.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: document})
	pages, err := reader.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: document})
	if err != nil {
		return Result{}, fmt.Errorf("%w: not a readable PDF", ErrDocument)
	}
	total := pages.PageCount
	if first > total {
		return Result{}, fmt.Errorf("%w: the PDF has %s", ErrRequest, count(total, "page"))
	}
	sections := make([]section, 0, min(last, total)-first+1)
	for n := first; n <= min(last, total); n++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		page, err := reader.GetPageText(&requests.GetPageText{Page: pageAt(document, n)})
		if err != nil {
			return Result{}, fmt.Errorf("%w: page %d has text this reader cannot read", ErrDocument, n)
		}
		sections = append(sections, section{text: cleanPage(page.Text)})
		if observe != nil {
			observe(sections[len(sections)-1].text)
		}
	}
	text, shown, notes := layout("PDF", "page", total, first, given, sections)
	pictured := 0
	if request.Images {
		pictured = min(shown, MaxPictures)
	}
	var unseen, seen []int
	for i, page := range sections[:shown] {
		if !strings.ContainsFunc(page.text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			if i < pictured {
				seen = append(seen, first+i)
			} else {
				unseen = append(unseen, first+i)
			}
		}
	}
	notes = append(textless(unseen, seen), notes...)
	result := Result{Kind: "pdf"}
	if pictured > 0 {
		for n := first; n < first+pictured; n++ {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			picture, err := renderPage(reader, document, n)
			if err != nil {
				return Result{}, err
			}
			result.Pictures = append(result.Pictures, Picture{Name: "page-" + strconv.Itoa(n) + ".png", MediaType: "image/png", Data: picture})
		}
		note := fmt.Sprintf("Pictures of pages %s are attached", span(first, first+pictured-1))
		if pictured == 1 {
			note = fmt.Sprintf("A picture of page %d is attached", first)
		}
		if shown > pictured {
			note += "; ask for the others with pages and images:true"
		}
		notes = append(notes, note+".")
	}
	result.Text = withNotes(text, notes)
	return result, nil
}

func pageAt(document references.FPDF_DOCUMENT, n int) requests.Page {
	return requests.Page{ByIndex: &requests.PageByIndex{Document: document, Index: n - 1}}
}

func renderPage(reader pdfium.Pdfium, document references.FPDF_DOCUMENT, n int) ([]byte, error) {
	rendered, err := reader.RenderPageInPixels(&requests.RenderPageInPixels{Page: pageAt(document, n), Width: pageEdge, Height: pageEdge})
	if err != nil {
		return nil, fmt.Errorf("%w: page %d cannot be drawn", ErrDocument, n)
	}
	defer rendered.Cleanup()
	picture := rendered.Result.RenderedImage
	if rendered.Result.HasTransparency {
		picture = onWhite(picture)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil {
		return nil, err
	}
	if out.Len() > maxPictureBytes {
		return nil, fmt.Errorf("%w: a picture of page %d is over 6 MiB", ErrDocument, n)
	}
	return out.Bytes(), nil
}

func textless(unseen, seen []int) []string {
	var notes []string
	switch {
	case len(unseen) == 1:
		notes = append(notes, fmt.Sprintf("Page %d has no text layer (a scan or a figure); read it with images:true to see it.", unseen[0]))
	case len(unseen) > 1:
		notes = append(notes, fmt.Sprintf("Pages %s have no text layer (scans or figures); read them with images:true to see them.", pageList(unseen)))
	}
	switch {
	case len(seen) == 1:
		notes = append(notes, fmt.Sprintf("Page %d has no text layer (a scan or a figure); its picture is attached.", seen[0]))
	case len(seen) > 1:
		notes = append(notes, fmt.Sprintf("Pages %s have no text layer (scans or figures); their pictures are attached.", pageList(seen)))
	}
	return notes
}

func cleanPage(text string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) && r != '\ufffc' {
			return r
		}
		return -1
	}, text))
}
