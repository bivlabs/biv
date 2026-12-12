package plainwords

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

type Rewrite func([]string) map[string]string

type Notes struct {
	Known   Vocabulary        `json:"known,omitempty"`
	Phrases map[string]string `json:"phrases,omitempty"`
}

func (p Policy) IDs(text string) []string {
	var ids []string
	for _, h := range p.findings(text) {
		if !slices.Contains(ids, h.id) {
			ids = append(ids, h.id)
		}
	}
	return ids
}

func (p Policy) Prepare(text string, rewrite Rewrite) map[string]string {
	if ids := p.IDs(text); len(ids) != 0 && rewrite != nil {
		return rewrite(ids)
	}
	return nil
}

type Observed struct{ Value, Source string }
type Facts struct{ Reopen, Storage, Loss Observed }

func Unknown() Facts {
	u := Observed{Value: "unknown"}
	return Facts{u, u, u}
}

func (f Facts) sentences(ko bool) []string {
	var out []string
	add := func(v Observed, want, en, kr string) {
		if v.Value == want && v.Source != "" {
			if ko {
				out = append(out, kr)
			} else {
				out = append(out, en)
			}
		}
	}
	add(f.Reopen, "retained", "The value was still there when I opened it again.", "다시 열어 보니 입력한 값이 그대로 있어요.")
	add(f.Storage, "browser", "The value is kept in this browser.", "입력한 값은 이 브라우저에 남아요.")
	add(f.Loss, "clear_site_data", "Removing this site's data erases the value.", "이 사이트의 데이터를 지우면 입력한 값도 사라져요.")
	return out
}

var persistence = regexp.MustCompile(`(?i)\b(?:stor(?:e|ed|es|age|ing)|sav(?:e[ds]?|ing)|persist\w*|re-?open\w*|kept|retained|lost|erased|localstorage|sessionstorage|indexeddb|cookies?)\b|저장|보관|다시\s*열|사라[져지]|남(?:아|아요)|로컬스토리지`)

var phrase = regexp.MustCompile(`^[\pL\pM]+(?:[ \-][\pL\pM]+){0,15}$`)

func (p Policy) Release(text string, replacements map[string]string, facts Facts) string {
	ko := p.Korean
	if regexpHangul.MatchString(text) {
		ko = true
	} else if asciiWord.MatchString(text) {
		ko = false
	}
	edits := p.claimEdits(text, facts, ko)
	text, p.Labels = applyEdits(text, p.Labels, edits)
	text, p.Labels = p.replaceTerms(text, replacements, ko)
	if len(p.IDs(text)) != 0 {
		text, _ = p.replaceTerms(text, nil, ko)
	}
	return text
}

func (p Policy) replaceTerms(text string, replacements map[string]string, ko bool) (string, [][2]int) {
	hits := p.findings(text)
	if len(hits) == 0 {
		return text, p.Labels
	}
	var edits []edit
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		if !slices.Contains(ids, h.id) {
			ids = append(ids, h.id)
		}
	}
	choices := Choices(ids, ko)
	for _, h := range hits {
		s := replacements[h.id]
		if !slices.Contains(choices[h.id], s) || !phrase.MatchString(s) || len(matches(s)) != 0 || persistence.MatchString(s) {
			s = choices[h.id][0]
		}
		particle, n := inflect(s, text[h.end:])
		edits = append(edits, edit{h.start, h.end + n, s + particle})
	}
	return applyEdits(text, p.Labels, edits)
}

func applyEdits(text string, labels [][2]int, edits []edit) (string, [][2]int) {
	if len(edits) == 0 {
		return text, labels
	}
	var b strings.Builder
	at := 0
	for _, e := range edits {
		b.WriteString(text[at:e.start])
		b.WriteString(e.text)
		at = e.end
	}
	b.WriteString(text[at:])
	var shifted [][2]int
	for _, span := range labels {
		i := sort.Search(len(edits), func(i int) bool { return edits[i].end > span[0] })
		if i < len(edits) && edits[i].start < span[1] {
			continue
		}
		d := 0
		for _, e := range edits[:i] {
			d += len(e.text) - (e.end - e.start)
		}
		shifted = append(shifted, [2]int{span[0] + d, span[1] + d})
	}
	return b.String(), shifted
}

var regexpHangul = regexp.MustCompile(`\p{Hangul}`)
var asciiWord = regexp.MustCompile(`[a-zA-Z]{2}`)

func IsKorean(text string) bool { return regexpHangul.MatchString(text) }
