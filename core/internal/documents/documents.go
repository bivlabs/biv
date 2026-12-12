package documents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/korean"
)

var (
	ErrRequest     = errors.New("invalid read request")
	ErrUnsupported = errors.New("unsupported file type")
	ErrDocument    = errors.New("unreadable document")
)

const (
	MaxBytes        = 64 << 20
	MaxTextBytes    = 1 << 20
	MaxPages        = 20
	MaxPictures     = 3
	PictureEdge     = 2000
	maxPictureBytes = 6 << 20
)

type Request struct {
	Name   string
	Pages  string
	Images bool
}

type Picture struct {
	Name      string
	MediaType string
	Data      []byte
}

type Result struct {
	Kind     string
	Text     string
	Pictures []Picture
}

func Read(ctx context.Context, data []byte, request Request) (Result, error) {
	if len(data) > MaxBytes {
		return Result{}, fmt.Errorf("%w: files up to %d MiB", ErrRequest, MaxBytes>>20)
	}
	switch {
	case isPDF(data):
		return readPDF(ctx, data, request)
	case isZip(data):
		return readZip(data, request)
	case isHWP(data):
		text, err := readHWP(data)
		if err != nil {
			return Result{}, err
		}
		return whole("hwp", "HWP document", text, request)
	}
	if format := pictureFormat(data); format != "" {
		if format == "avif" {
			return Result{}, fmt.Errorf("%w: an AVIF picture, %d bytes", ErrUnsupported, len(data))
		}
		if request.Pages != "" {
			return Result{}, fmt.Errorf("%w: pages do not apply to pictures", ErrRequest)
		}
		return readPicture(data, format)
	}
	if file, ok := notebook(request.Name, data); ok {
		return readNotebook(file, request)
	}
	if text, encoding, ok := decodeText(data); ok {
		if request.Pages != "" || request.Images {
			return Result{}, fmt.Errorf("%w: pages and images do not apply to text files", ErrRequest)
		}
		if encoding != "" {
			text += "\n\n[This file is " + encoding + " text, decoded for reading; edit_file and write_file work on UTF-8 files.]"
		}
		if len(text) > MaxTextBytes {
			return Result{}, fmt.Errorf("%w: text exceeds 1 MiB; use read_file with offset_bytes:0 or search", ErrRequest)
		}
		return Result{Kind: "text", Text: text}, nil
	}
	return Result{}, unsupportedText(data)
}

func PlainText(name string, data []byte) (string, string, error) {
	if len(data) > MaxBytes {
		return "", "", fmt.Errorf("%w: source_too_large", ErrRequest)
	}
	if isPDF(data) || isZip(data) || isHWP(data) || pictureFormat(data) != "" {
		return "", "", fmt.Errorf("%w: unsupported_type", ErrUnsupported)
	}
	if _, ok := notebook(name, data); ok {
		return "", "", fmt.Errorf("%w: unsupported_type: notebook", ErrUnsupported)
	}
	if text, enc, ok := decodeText(data); ok {
		if enc == "" {
			enc = "UTF-8"
		}
		return text, enc, nil
	}
	return "", "", unsupportedText(data)
}

var ErrEncoding = fmt.Errorf("%w: unsupported_encoding", ErrUnsupported)

func unsupportedText(data []byte) error {
	kind := http.DetectContentType(data)
	switch {
	case bytes.HasPrefix(data, cfbSignature):
		kind = "an OLE compound file (a Word, Excel or PowerPoint 97-2003 document, a password-protected Office file or a damaged HWP file)"
	case strings.HasPrefix(kind, "text/"):
		return fmt.Errorf("%w: text in an encoding other than UTF-8, UTF-16 and CP949", ErrEncoding)
	}
	return fmt.Errorf("%w: unsupported_type: %s, %d bytes", ErrUnsupported, kind, len(data))
}

func decodeText(data []byte) (text, encoding string, ok bool) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xfe")):
		return decodeUTF16(data[2:], false)
	case bytes.HasPrefix(data, []byte("\xfe\xff")):
		return decodeUTF16(data[2:], true)
	case bytes.IndexByte(data, 0) >= 0:
		return "", "", false
	case utf8.Valid(data):
		return string(data), "", true
	}
	decoded, err := korean.EUCKR.NewDecoder().Bytes(data)
	if err != nil || bytes.ContainsRune(decoded, utf8.RuneError) || !strings.ContainsFunc(string(decoded), isHangul) {
		return "", "", false
	}
	return string(decoded), "CP949", true
}

func decodeUTF16(data []byte, bigEndian bool) (string, string, bool) {
	if len(data)%2 != 0 {
		return "", "", false
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		if bigEndian {
			units[i] = uint16(data[2*i])<<8 | uint16(data[2*i+1])
		} else {
			units[i] = uint16(data[2*i+1])<<8 | uint16(data[2*i])
		}
	}
	text := string(utf16.Decode(units))
	if strings.ContainsRune(text, 0) {
		return "", "", false
	}
	return text, "UTF-16", true
}

func isHangul(r rune) bool { return r >= 0xac00 && r <= 0xd7a3 }

func pageRange(pages string) (first, last int, given bool, err error) {
	pages = strings.TrimSpace(pages)
	if pages == "" {
		return 1, MaxPages, false, nil
	}
	from, to, isRange := strings.Cut(pages, "-")
	if !isRange {
		to = from
	}
	first, errFirst := strconv.Atoi(strings.TrimSpace(from))
	last, errLast := strconv.Atoi(strings.TrimSpace(to))
	switch {
	case errFirst != nil || errLast != nil || first < 1 || last < first:
		return 0, 0, true, fmt.Errorf("%w: pages is a page such as \"5\" or a range such as \"2-7\"", ErrRequest)
	case last-first+1 > MaxPages:
		return 0, 0, true, fmt.Errorf("%w: at most %d pages per read", ErrRequest, MaxPages)
	}
	return first, last, true, nil
}

func pageList(pages []int) string {
	words := make([]string, len(pages))
	for i, page := range pages {
		words[i] = strconv.Itoa(page)
	}
	if len(words) == 1 {
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
