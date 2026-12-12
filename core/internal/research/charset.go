package research

import (
	"bytes"
	"errors"
	"fmt"
	"mime"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

const metaWindow = 1024

func decode(body []byte, label string, page, partial bool) (text string, cut bool, err error) {
	var chosen encoding.Encoding
	switch {
	case bytes.HasPrefix(body, []byte("\xEF\xBB\xBF")):
		body, label = body[3:], "utf-8"
	case bytes.HasPrefix(body, []byte("\xFE\xFF")):
		body, label = body[2:], "utf-16be"
	case bytes.HasPrefix(body, []byte("\xFF\xFE")):
		body, label = body[2:], "utf-16le"
	case label == "" && page:
		label = metaCharset(body[:min(len(body), metaWindow)])
	}
	name := "utf-8"
	if label != "" {
		if chosen, err = htmlindex.Get(label); err != nil || chosen == encoding.Replacement {
			return "", false, fmt.Errorf("%w: charset %q", ErrEncoding, label)
		}
		name, _ = htmlindex.Name(chosen)
	}
	if name != "utf-8" && !strings.HasPrefix(name, "utf-16") && mislabelledUTF8(body, partial) {
		name = "utf-8"
	}
	if name == "utf-8" {
		end := len(body)
		if partial {
			end = completeUTF8(body)
		}
		return string(body[:end]), end < len(body), nil
	}
	out := make([]byte, 4*len(body)+utf8.UTFMax)
	n, read, err := chosen.NewDecoder().Transform(out, body, !partial)
	if err != nil && !(partial && errors.Is(err, transform.ErrShortSrc)) {
		return "", false, fmt.Errorf("%w: charset %q: %v", ErrEncoding, label, err)
	}
	text = string(out[:n])
	if invalid := strings.IndexRune(text, utf8.RuneError); invalid >= 0 {
		return text[:invalid], true, fmt.Errorf("%w: bytes undefined in charset %q", ErrEncoding, label)
	}
	return text, read < len(body), nil
}

func mislabelledUTF8(body []byte, partial bool) bool {
	if partial {
		body = body[:completeUTF8(body)]
	}
	return utf8.Valid(body) && bytes.ContainsFunc(body, func(r rune) bool { return r >= utf8.RuneSelf })
}

func completeUTF8(body []byte) int {
	for back := 1; back <= min(utf8.UTFMax, len(body)); back++ {
		if start := len(body) - back; utf8.RuneStart(body[start]) {
			if utf8.FullRune(body[start:]) {
				return len(body)
			}
			return start
		}
	}
	return len(body)
}

func metaCharset(head []byte) string {
	tokens := html.NewTokenizer(bytes.NewReader(head))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			name, more := tokens.TagName()
			if string(name) != "meta" {
				continue
			}
			var charset, equiv, content string
			for more {
				var key, value []byte
				key, value, more = tokens.TagAttr()
				switch string(key) {
				case "charset":
					charset = string(value)
				case "http-equiv":
					equiv = string(value)
				case "content":
					content = string(value)
				}
			}
			if charset = strings.TrimSpace(charset); charset != "" {
				return charset
			}
			if strings.EqualFold(strings.TrimSpace(equiv), "content-type") {
				if _, params, err := mime.ParseMediaType(content); err == nil && params["charset"] != "" {
					return params["charset"]
				}
			}
		}
	}
}
