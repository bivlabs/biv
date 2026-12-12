package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type PreferenceHistory struct {
	terms        map[byte][]string
	active       map[string]bool
	oldRevisions map[uint64]bool
	oldSources   map[string]bool
	shortErased  map[int]map[[sha256.Size]byte]bool
}

func (h *PreferenceHistory) Observe(entry Entry, rows []Record, copyThreshold int) {
	if h.active == nil {
		h.active = map[string]bool{}
		h.oldRevisions = map[uint64]bool{}
		h.oldSources = map[string]bool{}
	}
	for _, row := range rows {
		current := row.Revision == entry.Revision
		if !current {
			h.oldRevisions[row.Revision] = true
		}
		if entry.Erased {
			if m := row.Change.Metadata; m != nil {
				for _, s := range m.Sources {
					h.oldSources[s.SHA256] = true
				}
			}
			n := utf8.RuneCountInString(row.Change.Content)
			if row.Redacted != nil && n > 0 && n < copyThreshold {
				digest, err := hex.DecodeString(row.Redacted.Fields["/change/content"])
				if err == nil && len(digest) == sha256.Size {
					if h.shortErased == nil {
						h.shortErased = map[int]map[[sha256.Size]byte]bool{}
					}
					if h.shortErased[n] == nil {
						h.shortErased[n] = map[[sha256.Size]byte]bool{}
					}
					h.shortErased[n][[sha256.Size]byte(digest)] = true
				}
			}
			continue
		}
		if v := row.Change.Content; v != "" {
			h.active[v] = h.active[v] || current
		}
		if m := row.Change.Metadata; m != nil {
			for _, s := range m.Sources {
				if s.Quote != "" {
					h.active[s.Quote] = h.active[s.Quote] || current
				}
				if wasOld, seen := h.oldSources[s.SHA256]; !seen || wasOld {
					h.oldSources[s.SHA256] = !current
				}
			}
		}
	}
}

func (h PreferenceHistory) ErasedEcho(text string) string {
	if len(h.shortErased) == 0 {
		return text
	}
	rs := []rune(text)
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	for i := 0; i < len(rs); i++ {
		if i > 0 && word(rs[i-1]) && word(rs[i]) {
			continue
		}
		end := i
		for n, hashes := range h.shortErased {
			j := i + n
			if j > len(rs) || j < len(rs) && word(rs[j-1]) && word(rs[j]) {
				continue
			}
			v := string(rs[i:j])
			if !h.active[v] && hashes[sha256.Sum256([]byte(v))] {
				end = max(end, j)
			}
		}
		if end > i {
			for k := i; k < end; k++ {
				rs[k] = MaskRune
			}
			i = end - 1
		}
	}
	return string(rs)
}

func (h *PreferenceHistory) Prepare() {
	if len(h.oldRevisions) == 0 {
		return
	}
	h.terms = map[byte][]string{}
	keys := slices.Sorted(maps.Keys(h.active))
	slices.SortStableFunc(keys, func(a, b string) int { return len(b) - len(a) })
	for _, k := range keys {
		h.terms[k[0]] = append(h.terms[k[0]], k)
	}
}

func (h PreferenceHistory) Revised() bool { return len(h.oldRevisions) != 0 }

func (h PreferenceHistory) SupersededSource(digest string) bool { return h.oldSources[digest] }

func (h PreferenceHistory) ObsoleteReceipt(text string) bool {
	if !h.Revised() {
		return false
	}
	var receipt struct {
		Revision uint64  `json:"revision"`
		Earlier  string  `json:"earlier_choice"`
		ID       string  `json:"id"`
		Entries  []Entry `json:"entries"`
		Source   *Source `json:"source"`
		Input    *Source `json:"source_ref"`
	}
	if json.Unmarshal([]byte(text), &receipt) != nil {
		return false
	}
	return h.oldRevisions[receipt.Revision] && (receipt.Earlier != "" || strings.HasPrefix(receipt.ID, "preference-")) ||
		receipt.Source != nil && h.oldSources[receipt.Source.SHA256] ||
		receipt.Input != nil && h.oldSources[receipt.Input.SHA256] ||
		slices.ContainsFunc(receipt.Entries, func(e Entry) bool { return h.oldRevisions[e.Revision] })
}

func (h PreferenceHistory) Prose(text string) string {
	if len(h.terms) == 0 {
		return text
	}
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	var out strings.Builder
	for i := 0; i < len(text); {
		start := i
		prev, _ := utf8.DecodeLastRuneInString(text[:i])
		for _, term := range h.terms[text[i]] {
			if !strings.HasPrefix(text[i:], term) {
				continue
			}
			first, _ := utf8.DecodeRuneInString(term)
			last, _ := utf8.DecodeLastRuneInString(term)
			next, _ := utf8.DecodeRuneInString(text[i+len(term):])
			if word(prev) && word(first) || word(last) && word(next) {
				continue
			}
			if h.active[term] {
				out.WriteString(term)
			} else {
				out.WriteRune(MaskRune)
			}
			i += len(term)
			break
		}
		if start == i {
			_, n := utf8.DecodeRuneInString(text[i:])
			out.WriteString(text[i : i+n])
			i += n
		}
	}
	return out.String()
}
