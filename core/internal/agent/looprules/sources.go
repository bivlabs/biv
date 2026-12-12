package looprules

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/research"
)

type ReadReference struct {
	Sequence uint64 `json:"sequence"`
	URL      string `json:"url"`
	research.Publication
}

type SourceObservation struct {
	ReadReference
	Body         string
	BodySequence uint64
}

type SourceSpan struct {
	Sequence uint64 `json:"sequence"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
}

type SourceClaim struct {
	Status     string         `json:"status"`
	Answer     SourceSpan     `json:"answer"`
	Reference  string         `json:"reference"`
	Read       *ReadReference `json:"read,omitempty"`
	Quotes     []SourceSpan   `json:"quotes,omitempty"`
	Annotation bool           `json:"annotation,omitempty"`
}

var (
	sourceLink  = regexp.MustCompile(`(?i)(?:\[[^\]\n]*\]\(\s*<?)?(https?://[^\s<>"“”` + "`" + `]+)`)
	sourceQuote = regexp.MustCompile(`"([^"]+)"|“([^”]+)”`)
)

func CheckSources(answer string, final uint64, reads []SourceObservation, citations []research.AnswerCitation) []SourceClaim {
	var claims []SourceClaim
	offset := 0
	for line := range strings.SplitSeq(answer, "\n") {
		begin, chars := 0, offset
		for begin < len(line) {
			match := sourceLink.FindStringSubmatchIndex(line[begin:])
			if match == nil {
				break
			}
			linkStart := begin + match[2]
			raw := line[linkStart : begin+match[3]]
			if match[2] != match[0] || linkStart > 0 && line[linkStart-1] == '(' {
				depth := 0
				for i, r := range raw {
					if r == '(' {
						depth++
					}
					if r == ')' {
						depth--
					}
					if depth < 0 {
						raw = raw[:i]
						break
					}
				}
			}
			end := linkStart + len(raw)
			claim := SourceClaim{Status: "unsupported", Reference: raw,
				Answer: SourceSpan{final, chars, chars + utf8.RuneCountInString(line[begin:end])}}
			prefix := line[begin:linkStart]
			claims = append(claims, bindSource(claim, prefix, reads))
			chars = claim.Answer.End
			begin = end
		}
		offset += utf8.RuneCountInString(line) + 1
	}
	seen := make(map[research.AnswerCitation]bool)
	for _, note := range citations {
		if seen[note] || note.URL == "" {
			continue
		}
		seen[note] = true
		claim := SourceClaim{Status: "unsupported", Reference: note.URL, Annotation: true, Answer: SourceSpan{Sequence: final}}
		if at := strings.Index(answer, note.Text); note.Text != "" && at >= 0 && !strings.Contains(answer[at+len(note.Text):], note.Text) {
			claim.Answer.Start = utf8.RuneCountInString(answer[:at])
			claim.Answer.End = claim.Answer.Start + utf8.RuneCountInString(note.Text)
			claim = bindSource(claim, note.Text, reads)
		}
		claims = append(claims, claim)
	}
	slices.SortStableFunc(claims, func(a, b SourceClaim) int { return cmp.Compare(a.Answer.End, b.Answer.End) })
	return claims
}

func bindSource(claim SourceClaim, text string, reads []SourceObservation) SourceClaim {
	url := research.SourceURL(claim.Reference)
	quotes := sourceQuote.FindAllStringSubmatch(text, -1)
nextRead:
	for i := len(reads) - 1; i >= 0; i-- {
		read := &reads[i]
		if read.URL != url {
			continue
		}
		var spans []SourceSpan
		for _, pair := range quotes {
			quote := pair[1] + pair[2]
			begin := strings.Index(read.Body, quote)
			if begin < 0 || read.BodySequence == 0 {
				continue nextRead
			}
			start := utf8.RuneCountInString(read.Body[:begin])
			spans = append(spans, SourceSpan{read.BodySequence, start, start + utf8.RuneCountInString(quote)})
		}
		claim.Status, claim.Read, claim.Quotes = "supported", &read.ReadReference, spans
		break
	}
	return claim
}
