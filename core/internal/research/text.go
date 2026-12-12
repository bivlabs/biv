package research

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

func readText(response *http.Response, result *Result, options Options) error {
	encoding := strings.TrimSpace(strings.Join(response.Header.Values("Content-Encoding"), ","))
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		return fmt.Errorf("%w: Content-Encoding %q", ErrEncoding, encoding)
	}
	mediaType, params, err := mime.ParseMediaType(strings.Join(response.Header.Values("Content-Type"), ","))
	if err == nil && isDocument(mediaType) {
		return readDocument(response, result)
	}
	if err != nil || !(strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" ||
		mediaType == "application/xml" || mediaType == "application/xhtml+xml" ||
		strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json")) {
		return fmt.Errorf("%w: %q", ErrMediaType, result.ContentType)
	}
	page := mediaType == "text/html" || mediaType == "application/xhtml+xml"
	data, readErr := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if len(data) > MaxResponseBytes {
		result.Truncated = true
		data = data[:MaxResponseBytes]
	}
	text, cut, textErr := decode(data, params["charset"], page, result.Truncated || readErr != nil)
	if textErr == nil {
		var end int
		end, textErr = validText(text)
		text = text[:end]
	}
	result.Truncated = result.Truncated || cut || textErr != nil
	if options.Publication {
		publication := publicationOf(text, page)
		result.Publication = &publication
	}
	if page && !options.Markup && text != "" {
		converted, err := markdown(text, result.FinalURL)
		if err != nil {
			return errors.Join(err, readErr)
		}
		text = converted
	}
	if len(text) > MaxBytes {
		result.Truncated = true
		text = text[:runeStart(text, MaxBytes)]
	}
	result.Text = text
	if textErr != nil {
		return errors.Join(textErr, readErr)
	}
	if readErr != nil {
		return fmt.Errorf("read source body: %w", readErr)
	}
	result.Complete = !result.Truncated
	return nil
}

func validText(text string) (int, error) {
	for end, r := range text {
		if r == utf8.RuneError && !strings.HasPrefix(text[end:], "\uFFFD") ||
			unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return end, ErrEncoding
		}
	}
	return len(text), nil
}

func runeStart(text string, limit int) int {
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return limit
}

func isDocument(mediaType string) bool {
	switch mediaType {
	case "application/pdf", "application/zip", "application/octet-stream", "application/epub+zip", "application/msword",
		"application/x-hwp", "application/haansofthwp", "application/x-ipynb+json":
		return true
	}
	return strings.HasPrefix(mediaType, "image/") ||
		strings.HasPrefix(mediaType, "application/vnd.") && !strings.HasSuffix(mediaType, "+json") && !strings.HasSuffix(mediaType, "+xml")
}

func readDocument(response *http.Response, result *Result) error {
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxDocumentBytes+1))
	switch {
	case err != nil:
		return fmt.Errorf("read source body: %w", err)
	case len(data) > MaxDocumentBytes:
		result.Truncated = true
		return fmt.Errorf("%w: documents up to %d MiB", ErrTooLarge, MaxDocumentBytes>>20)
	}
	result.Document, result.Complete = data, true
	return nil
}
