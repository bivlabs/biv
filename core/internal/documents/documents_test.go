package documents_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/bivlabs/biv/core/internal/documents"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func pdf(texts ...string) []byte {
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	var kids []string
	for _, text := range texts {
		stream := ""
		if text != "" {
			stream = "BT /F1 18 Tf 72 720 Td (" + text + ") Tj ET"
		}
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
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

func picture(t *testing.T, format string, width, height int) []byte {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range canvas.Pix {
		canvas.Pix[i] = byte(i * 7)
	}
	var out bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&out, canvas)
	case "jpeg":
		err = jpeg.Encode(&out, canvas, nil)
	case "gif":
		err = gif.Encode(&out, canvas, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func reencoded(t *testing.T, data []byte, encode func(io.Writer, image.Image) error) []byte {
	t.Helper()
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := encode(&out, decoded); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func redLeft(t *testing.T, width, height int) []byte {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			canvas.SetRGBA(x, y, color.RGBA{20, 20, 220, 255})
			if x < width/2 {
				canvas.SetRGBA(x, y, color.RGBA{220, 20, 20, 255})
			}
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, canvas, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func withOrientation(data []byte, orientation byte) []byte {
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	exif[25] = orientation
	segment := append([]byte{0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	return append(append(append([]byte{}, data[:2]...), segment...), data[2:]...)
}

func redSide(t *testing.T, data []byte) string {
	t.Helper()
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	bounds := decoded.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	sides := map[string]image.Rectangle{
		"top": image.Rect(0, 0, w, h/2), "bottom": image.Rect(0, h-h/2, w, h),
		"left": image.Rect(0, 0, w/2, h), "right": image.Rect(w-w/2, 0, w, h),
	}
	best, score := "", -1<<62
	for name, area := range sides {
		sum := 0
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				r, _, b, _ := decoded.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
				sum += int(r>>8) - int(b>>8)
			}
		}
		if sum > score {
			best, score = name, sum
		}
	}
	return best
}

func size(t *testing.T, data []byte) (int, int, string) {
	t.Helper()
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return config.Width, config.Height, format
}

func TestReadTakesTextAsItIsAndDecodesUTF16AndCP949(t *testing.T) {
	utf16le := func(s string) []byte {
		out := []byte{0xff, 0xfe}
		for _, unit := range utf16.Encode([]rune(s)) {
			out = append(out, byte(unit), byte(unit>>8))
		}
		return out
	}
	for _, tc := range []struct {
		name, want, encoding string
		data                 []byte
	}{
		{"UTF-8", "hello\n", "", []byte("hello\n")},
		{"UTF-8 with a byte order mark", "hello", "", []byte("\xef\xbb\xbfhello")},
		{"text that starts like a bitmap", "BMW drivers wave at one another", "", []byte("BMW drivers wave at one another")},
		{"UTF-16", "héllo 한글", "UTF-16", utf16le("héllo 한글")},
		{"CP949", "이름,값\n홍길동,3\n", "CP949", []byte("\xc0\xcc\xb8\xa7,\xb0\xaa\n\xc8\xab\xb1\xe6\xb5\xbf,3\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := documents.Read(t.Context(), tc.data, documents.Request{Name: "file.txt"})
			if err != nil || result.Kind != "text" || len(result.Pictures) != 0 || !strings.HasPrefix(result.Text, tc.want) {
				t.Fatalf("read %q: %+v %v", tc.data, result, err)
			}
			if note := strings.TrimPrefix(result.Text, tc.want); (note != "") != (tc.encoding != "") || !strings.Contains(note, tc.encoding) {
				t.Fatalf("the decoding note reads %q", note)
			}
		})
	}
	if _, err := documents.Read(t.Context(), []byte("hello"), documents.Request{Pages: "1"}); !errors.Is(err, documents.ErrRequest) {
		t.Fatalf("a text read with pages: %v", err)
	}
	if _, err := documents.Read(t.Context(), bytes.Repeat([]byte("a"), documents.MaxTextBytes+1), documents.Request{}); !errors.Is(err, documents.ErrRequest) {
		t.Fatalf("a text file over 1 MiB: %v", err)
	}
}

func TestReadRefusesOtherFilesWithTheirType(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		data       []byte
	}{
		{"binary data", "application/octet-stream", []byte{0, 1, 2, 3, 4, 5, 6, 7}},
		{"Latin-1 text", "text in an encoding other than UTF-8, UTF-16 and CP949", []byte("caf\xe9 au lait")},
		{"CP949 with a byte outside it", "text in an encoding other than UTF-8, UTF-16 and CP949", []byte("\xc0\xcc\xb8\xa7 \xff")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := documents.Read(t.Context(), tc.data, documents.Request{}); !errors.Is(err, documents.ErrUnsupported) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("read %q: %v", tc.data, err)
			}
		})
	}
}

func TestReadPDFReadsPagesAndNamesPagesWithoutText(t *testing.T) {
	doc := pdf("alpha page", "", "gamma page")
	result, err := documents.Read(t.Context(), doc, documents.Request{Name: "paper.pdf"})
	if err != nil || result.Kind != "pdf" || len(result.Pictures) != 0 ||
		!strings.Contains(result.Text, "PDF, 3 pages. Pages 1-3 follow.") ||
		!strings.Contains(result.Text, "--- page 1 ---\nalpha page\n") || !strings.Contains(result.Text, "--- page 3 ---\ngamma page\n") ||
		!strings.Contains(result.Text, "Page 2 has no text layer") {
		t.Fatalf("read a three-page PDF: %q %v", result.Text, err)
	}
	result, err = documents.Read(t.Context(), doc, documents.Request{Pages: "3"})
	if err != nil || !strings.Contains(result.Text, "gamma page") || strings.Contains(result.Text, "alpha page") || strings.Contains(result.Text, "no text layer") {
		t.Fatalf("read page 3: %q %v", result.Text, err)
	}
	for _, pages := range []string{"4", "0", "3-2", "x", "1-21"} {
		if _, err := documents.Read(t.Context(), doc, documents.Request{Pages: pages}); !errors.Is(err, documents.ErrRequest) {
			t.Fatalf("pages %q: %v", pages, err)
		}
	}
}

func TestPromisePDFUsesDecodedPage(t *testing.T) {
	for _, tc := range []struct {
		pages []string
		match bool
	}{
		{[]string{"first", "other"}, false},
		{[]string{"first", "token-73"}, true},
	} {
		got, err := documents.PDFPageContains(t.Context(), pdf(tc.pages...), 2, "token-73")
		if err != nil || got != tc.match {
			t.Fatalf("match=%v want=%v err=%v", got, tc.match, err)
		}
	}
}

func TestReadPDFReadsTheFirstTwentyPagesUnlessAsked(t *testing.T) {
	texts := make([]string, 22)
	for i := range texts {
		texts[i] = fmt.Sprintf("text of page %d", i+1)
	}
	doc := pdf(texts...)
	result, err := documents.Read(t.Context(), doc, documents.Request{})
	if err != nil || !strings.Contains(result.Text, "--- page 20 ---\ntext of page 20\n") || strings.Contains(result.Text, "page 21 ---") ||
		!strings.Contains(result.Text, `Pages 21-22 were not read; read them with pages "21-22".`) {
		t.Fatalf("a 22-page PDF read by default: %q %v", result.Text, err)
	}
	result, err = documents.Read(t.Context(), doc, documents.Request{Pages: "21-22"})
	if err != nil || !strings.Contains(result.Text, "--- page 22 ---\ntext of page 22\n") || strings.Contains(result.Text, "were not read") {
		t.Fatalf("pages 21-22: %q %v", result.Text, err)
	}
}

func TestReadPDFAttachesPicturesOfAtMostThreePages(t *testing.T) {
	doc := pdf("one", "two", "three", "four", "five")
	result, err := documents.Read(t.Context(), doc, documents.Request{Pages: "2-5", Images: true})
	if err != nil || len(result.Pictures) != 3 || !strings.Contains(result.Text, "Pictures of pages 2-4 are attached; ask for the others") {
		t.Fatalf("pictures of pages 2-5: %d %q %v", len(result.Pictures), result.Text, err)
	}
	for i, picture := range result.Pictures {
		width, height, format := size(t, picture.Data)
		if picture.Name != fmt.Sprintf("page-%d.png", i+2) || picture.MediaType != "image/png" || format != "png" || max(width, height) < 1599 || max(width, height) > 1600 {
			t.Fatalf("picture %d: %s %s %s %dx%d", i, picture.Name, picture.MediaType, format, width, height)
		}
	}
	drawn, _, err := image.Decode(bytes.NewReader(result.Pictures[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	inked := false
	for y := drawn.Bounds().Min.Y; y < drawn.Bounds().Max.Y && !inked; y++ {
		for x := drawn.Bounds().Min.X; x < drawn.Bounds().Max.X && !inked; x++ {
			r, g, b, _ := drawn.At(x, y).RGBA()
			inked = r < 0x4000 && g < 0x4000 && b < 0x4000
		}
	}
	if r, g, b, a := drawn.At(0, 0).RGBA(); r != 0xffff || g != 0xffff || b != 0xffff || a != 0xffff || !inked {
		t.Fatalf("page 2 is not drawn in black on white: corner %x %x %x %x, text drawn %v", r, g, b, a, inked)
	}
	result, err = documents.Read(t.Context(), doc, documents.Request{Pages: "5", Images: true})
	if err != nil || len(result.Pictures) != 1 || !strings.Contains(result.Text, "A picture of page 5 is attached.") {
		t.Fatalf("a picture of page 5: %d %q %v", len(result.Pictures), result.Text, err)
	}
	result, err = documents.Read(t.Context(), pdf(""), documents.Request{Images: true})
	if err != nil || len(result.Pictures) != 1 || !strings.HasPrefix(result.Text, "PDF, 1 page. Page 1 follows.\n") ||
		!strings.Contains(result.Text, "Page 1 has no text layer (a scan or a figure); its picture is attached.") || strings.Contains(result.Text, "read it with images:true") {
		t.Fatalf("a scanned page read with images: %q %v", result.Text, err)
	}
}

func TestReadPDFRefusesADamagedOrLockedPDF(t *testing.T) {
	if _, err := documents.Read(t.Context(), []byte("%PDF-1.4\nnot really a PDF"), documents.Request{}); !errors.Is(err, documents.ErrDocument) ||
		!strings.Contains(err.Error(), "not a readable PDF") {
		t.Fatalf("a damaged PDF: %v", err)
	}
	if _, err := documents.Read(t.Context(), fixture(t, "locked.pdf"), documents.Request{}); !errors.Is(err, documents.ErrDocument) ||
		!strings.Contains(err.Error(), "password-protected") {
		t.Fatalf("a locked PDF: %v", err)
	}
}

func TestReadAttachesPicturesWithinTheEdge(t *testing.T) {
	small := picture(t, "png", 40, 30)
	result, err := documents.Read(t.Context(), small, documents.Request{Name: "small.png"})
	if err != nil || result.Kind != "picture" || len(result.Pictures) != 1 || !bytes.Equal(result.Pictures[0].Data, small) ||
		result.Pictures[0].MediaType != "image/png" || result.Text != "Picture: PNG 40×30, attached." {
		t.Fatalf("a small PNG: %+v %v", result, err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, format  string
		data          []byte
		width, height int
	}{
		{"a wide PNG", "png", picture(t, "png", 3000, 1200), 2000, 800},
		{"a large JPEG", "jpeg", picture(t, "jpeg", 2400, 1800), 2000, 1500},
		{"a HEIC photo", "jpeg", fixture(t, "turned.heic"), 32, 64},
		{"a GIF", "png", picture(t, "gif", 40, 30), 40, 30},
		{"a BMP", "png", reencoded(t, small, bmp.Encode), 40, 30},
		{"a TIFF", "png", reencoded(t, small, func(w io.Writer, m image.Image) error { return tiff.Encode(w, m, nil) }), 40, 30},
		{"a WebP", "png", webp, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := documents.Read(t.Context(), tc.data, documents.Request{})
			if err != nil || len(result.Pictures) != 1 {
				t.Fatalf("read: %+v %v", result, err)
			}
			width, height, format := size(t, result.Pictures[0].Data)
			if format != tc.format || width != tc.width || height != tc.height || result.Pictures[0].MediaType != "image/"+tc.format ||
				!strings.Contains(result.Text, "attached as") {
				t.Fatalf("attached %s %dx%d as %s: %q", format, width, height, result.Pictures[0].MediaType, result.Text)
			}
		})
	}
	if _, err := documents.Read(t.Context(), small, documents.Request{Pages: "1"}); !errors.Is(err, documents.ErrRequest) {
		t.Fatalf("a picture read with pages: %v", err)
	}
}

func TestReadPDFKeepsTheWordsOfAChromePrintedMixedScriptPDF(t *testing.T) {
	result, err := documents.Read(t.Context(), fixture(t, "cjk.pdf"), documents.Request{Name: "cjk.pdf"})
	if err != nil || !strings.HasPrefix(result.Text, "PDF, 1 page. Page 1 follows.\n") {
		t.Fatalf("read cjk.pdf: %q %v", result.Text, err)
	}
	for _, phrase := range []string{"Quarterly maintenance report 2026", "点検の結果は良好です", "Reference 7f3e9c21", "残りの作業は二件です", "写真と文書をどちらも読めること"} {
		if !strings.Contains(result.Text, phrase) {
			t.Errorf("the text lacks %q:\n%s", phrase, result.Text)
		}
	}
}

func TestReadPDFServesConcurrentReads(t *testing.T) {
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := range 6 {
		wg.Go(func() {
			text := fmt.Sprintf("reader number %d", i)
			result, err := documents.Read(t.Context(), pdf(text), documents.Request{Images: i%2 == 0})
			if err == nil && (!strings.Contains(result.Text, text) || len(result.Pictures) != 1-i%2) {
				err = fmt.Errorf("read %d: %q with %d pictures", i, result.Text, len(result.Pictures))
			}
			failures <- err
		})
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestReadTurnsPicturesUpright(t *testing.T) {
	for _, tc := range []struct {
		name, text, red string
		data            []byte
	}{
		{"a HEIC photo turned a quarter", "Picture: HEIC 32×64, attached as JPEG 32×64.", "top", fixture(t, "turned.heic")},
		{"a JPEG without orientation", "Picture: JPEG 40×30, attached.", "left", redLeft(t, 40, 30)},
		{"a JPEG turned over", "Picture: JPEG 40×30, attached as JPEG 40×30.", "right", withOrientation(redLeft(t, 40, 30), 3)},
		{"a JPEG turned clockwise", "Picture: JPEG 30×40, attached as JPEG 30×40.", "top", withOrientation(redLeft(t, 40, 30), 6)},
		{"a JPEG turned counterclockwise", "Picture: JPEG 30×40, attached as JPEG 30×40.", "bottom", withOrientation(redLeft(t, 40, 30), 8)},
		{"a large JPEG turned clockwise", "Picture: JPEG 1800×2400, attached as JPEG 1500×2000.", "top", withOrientation(redLeft(t, 2400, 1800), 6)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := documents.Read(t.Context(), tc.data, documents.Request{})
			if err != nil || len(result.Pictures) != 1 || result.Text != tc.text || result.Pictures[0].MediaType != "image/jpeg" {
				t.Fatalf("read: %q %v", result.Text, err)
			}
			if side := redSide(t, result.Pictures[0].Data); side != tc.red {
				t.Fatalf("red is on the %s, want the %s", side, tc.red)
			}
		})
	}
}
