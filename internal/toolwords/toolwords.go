package toolwords

import (
	"slices"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
)

type Limit struct {
	Off     []string
	None    bool
	Unknown string
}

const noTools = "none"

func Read(text string) Limit {
	var l Limit
	for _, clause := range clauses(text) {
		key := phraseKey(clause)
		group, ok := phrases[key]
		if !ok {
			var name string
			if name, group = namedTool(clause, key); name != "" && group == "" && l.Unknown == "" {
				l.Unknown = name
			}
		}
		switch {
		case group == noTools:
			l.None = true
		case group != "" && !slices.Contains(l.Off, group):
			l.Off = append(l.Off, group)
		}
	}
	if l.None {
		l.Off = nil
	}
	return l
}

func clauses(text string) []string {
	var out []string
	for _, piece := range skillOnlyRawClauses(text) {
		if piece = trimFillers(piece); piece != "" {
			out = append(out, piece)
		}
	}
	return out
}

func skillOnlyRawClauses(text string) []string {
	text = strings.ToLower(strings.NewReplacer("’", "'", "‘", "'").Replace(text))
	parts := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(".,;:!?\n\r…。~", r) })
	var out []string
	for _, part := range parts {
		part = " " + strings.Join(strings.Fields(part), " ") + " "
		for _, sep := range []string{" and ", " but ", " then "} {
			part = strings.ReplaceAll(part, sep, "\x00")
		}
		for _, piece := range strings.Split(part, "\x00") {
			if piece = strings.TrimSpace(piece); piece != "" {
				out = append(out, piece)
			}
		}
	}
	return out
}

var (
	leadFillers = []string{"please ", "so ", "ok ", "okay ", "now ", "also ", "for now ", "for this one ", "for this request ",
		"this time ", "for this ", "here ", "do this ", "do it ", "do that "}
	tailFillers = []string{" please", " thanks", " for now", " for this one", " for this request", " this time", " for this", " here"}
	koFillers   = []string{"이번요청에서는", "이번요청은", "이번에는", "이번엔", "이번건", "이번것은", "이것은", "이거는", "이건",
		"여기서는", "지금은", "일단", "우선", "그냥", "제발"}
)

func trimFillers(s string) string {
	for again := true; again; {
		again = false
		for _, f := range leadFillers {
			if strings.HasPrefix(s, f) {
				s, again = s[len(f):], true
			}
		}
		for _, f := range tailFillers {
			if strings.HasSuffix(s, f) {
				s, again = s[:len(s)-len(f)], true
			}
		}
	}
	return s
}

func phraseKey(clause string) string {
	key := strings.NewReplacer(" ", "", "'", "").Replace(clause)
	for again := true; again; {
		again = false
		for _, f := range koFillers {
			if rest, ok := strings.CutPrefix(key, f); ok && rest != "" {
				key, again = rest, true
			}
		}
	}
	return key
}

func namedTool(clause, key string) (name, group string) {
	clause = strings.ReplaceAll(clause, "'", "")
	for _, lead := range []string{"without using the ", "without using ", "without the ", "without ", "dont use the ",
		"dont use ", "do not use the ", "do not use "} {
		rest, ok := strings.CutPrefix(clause, lead)
		if !ok {
			continue
		}
		for _, tail := range []string{" tools", " tool"} {
			if n, ok := strings.CutSuffix(rest, tail); ok && n != "" && len(strings.Fields(n)) <= 3 {
				name = n
			}
		}
		break
	}
	if i := strings.Index(key, "도구"); name == "" && i > 0 && toolTails[key[i+len("도구"):]] {
		name = key[:i]
	}
	if name == "" || len(name) > 40 {
		return "", ""
	}
	return name, namedGroups[strings.ReplaceAll(name, " ", "")]
}

var namedGroups = map[string]string{
	"browser": p.ToolGroupBrowser, "브라우저": p.ToolGroupBrowser,
	"web": p.ToolGroupWeb, "websearch": p.ToolGroupWeb, "search": p.ToolGroupWeb, "internet": p.ToolGroupWeb,
	"웹": p.ToolGroupWeb, "웹검색": p.ToolGroupWeb, "검색": p.ToolGroupWeb, "인터넷": p.ToolGroupWeb, "인터넷검색": p.ToolGroupWeb,
	"outside": p.ToolGroupOutside, "external": p.ToolGroupOutside, "plugin": p.ToolGroupOutside, "extension": p.ToolGroupOutside,
	"외부": p.ToolGroupOutside, "플러그인": p.ToolGroupOutside, "확장": p.ToolGroupOutside,
}
