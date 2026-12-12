package diagnostics

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	scanLimit   = 16 << 10
	echoWindow  = 32
	echoMinimum = 12
	rollBase    = 1099511628211
)

var rollTop = func() uint64 {
	top := uint64(1)
	for range echoWindow - 1 {
		top *= rollBase
	}
	return top
}()

var secretShapes = []struct {
	pattern *regexp.Regexp
	replace string
}{
	{regexp.MustCompile(`(?i)((?:set-)?cookie["']?\s*[:=]\s*["']?)[^"'\r\n]*`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`), "Bearer [redacted]"},
	{regexp.MustCompile(`(?i)(["']?\b[a-z0-9_-]*(?:api[_-]?key|token|secret|password|passwd|authorization|session[_-]?id|credential)s?\b["']?\s*[:=]\s*["']?)([^"'\s,;}&]+)`), "${1}[redacted]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`), "[token]"},
	{regexp.MustCompile(`\b(?:sk|rk|pk|sess)-[A-Za-z0-9_-]{8,}`), "[key]"},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "[key]"},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), "[key]"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "[key]"},
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[email]"},
	{regexp.MustCompile(`[A-Za-z0-9+/_-]{32,}={0,2}`), "[token]"},
}

func Mask(body []byte, echoes []string) (masked string, truncated bool, redactions, dropped int) {
	if len(body) > scanLimit {
		body, truncated = body[:scanLimit], true
		if cut := bytes.LastIndexAny(body, " \t\r\n,;:\"'{}[]"); cut >= 0 {
			body = body[:cut]
		}
	}
	text := strings.ToValidUTF8(string(body), "")
	text, dropped = dropEchoes(text, echoes)
	for _, shape := range secretShapes {
		redactions += len(shape.pattern.FindAllStringIndex(text, -1))
		text = shape.pattern.ReplaceAllString(text, shape.replace)
	}
	if len(text) > MaxBody {
		cut := MaxBody
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text, truncated = text[:cut], true
	}
	return text, truncated, redactions, dropped
}

func dropEchoes(text string, echoes []string) (string, int) {
	marked := make([]bool, len(text))
	index := make(map[uint64][]int)
	windows(text, func(i int, h uint64) { index[h] = append(index[h], i) })
	for _, echo := range echoes {
		for _, form := range echoForms(echo) {
			if len(form) < echoWindow {
				if len(form) >= echoMinimum {
					for from := 0; ; {
						at := strings.Index(text[from:], form)
						if at < 0 {
							break
						}
						for k := from + at; k < from+at+len(form); k++ {
							marked[k] = true
						}
						from += at + len(form)
					}
				}
				continue
			}
			windows(form, func(j int, h uint64) {
				for _, i := range index[h] {
					if text[i:i+echoWindow] == form[j:j+echoWindow] {
						for k := i; k < i+echoWindow; k++ {
							marked[k] = true
						}
					}
				}
			})
		}
	}
	var out strings.Builder
	runs := 0
	for i := 0; i < len(text); {
		j := i
		for j < len(text) && marked[j] == marked[i] {
			j++
		}
		if marked[i] {
			runs++
			out.WriteString("[prompt echo]")
		} else {
			out.WriteString(text[i:j])
		}
		i = j
	}
	return strings.ToValidUTF8(out.String(), ""), runs
}

func windows(s string, visit func(int, uint64)) {
	if len(s) < echoWindow {
		return
	}
	var h uint64
	for i := range echoWindow {
		h = h*rollBase + uint64(s[i])
	}
	visit(0, h)
	for i := echoWindow; i < len(s); i++ {
		h = (h-uint64(s[i-echoWindow])*rollTop)*rollBase + uint64(s[i])
		visit(i-echoWindow+1, h)
	}
}

func echoForms(text string) []string {
	var plain bytes.Buffer
	encoder := json.NewEncoder(&plain)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(text) != nil {
		return []string{text}
	}
	escaped := strings.TrimSuffix(strings.TrimSuffix(plain.String(), "\n"), `"`)[1:]
	var ascii strings.Builder
	for _, r := range escaped {
		switch {
		case r < utf8.RuneSelf:
			ascii.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&ascii, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(&ascii, `\u%04x`, r)
		}
	}
	return []string{text, escaped, ascii.String()}
}
