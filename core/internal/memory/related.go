package memory

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const (
	RelatedEntries  = 12
	RelatedBytes    = 16 << 10
	RelatedStrategy = "typed-lexical-v1"
)

type RelatedSelection struct {
	Entries   []Entry
	Excluded  []Exclusion
	Selection *Selection
}

func basisRank(kind string) int {
	switch kind {
	case "explicit":
		return 0
	case "observed":
		return 1
	}
	return 2
}

func recallIndex(entry Entry) string {
	parts := []string{entry.ID, entry.Content}
	if entry.Metadata != nil {
		for _, source := range entry.Metadata.Sources {
			parts = append(parts, source.Quote)
		}
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

func normalized(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func RelatedRecall(entries []Entry, task string, named []Key) (RelatedSelection, error) {
	result := RelatedSelection{Entries: []Entry{}, Selection: &Selection{Strategy: RelatedStrategy, Purpose: "related",
		Query: task, Limit: RelatedEntries, ByteLimit: RelatedBytes, Bytes: 2}}
	terms := RecallTerms(task)
	phrase := normalized(task)
	type candidate struct {
		entry Entry
		named int
		score int
		size  int
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		exclude := func(reason string) {
			result.Excluded = append(result.Excluded, Exclusion{Key: entry.Key, Revision: entry.Revision, Reason: reason})
		}
		named := slices.Index(named, entry.Key)
		if entry.Metadata.Kind == "inferred" && !entry.Metadata.Presumed() && !entry.Metadata.SelfLesson() {
			exclude("presumed")
			continue
		}
		score := 0
		if named < 0 {
			index := recallIndex(entry)
			for _, term := range terms {
				if strings.Contains(index, term) {
					score++
				}
			}
			if phrase != "" && strings.Contains(normalized(index), phrase) {
				score += len(terms) + 1
			}
			if score == 0 {
				exclude("not_matched")
				continue
			}
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return RelatedSelection{}, err
		}
		candidates = append(candidates, candidate{entry: entry, named: named, score: score, size: len(raw)})
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if (a.named >= 0) != (b.named >= 0) {
			return a.named >= 0
		}
		if a.named != b.named {
			return a.named < b.named
		}
		if a.score != b.score {
			return a.score > b.score
		}
		if ra, rb := basisRank(a.entry.Metadata.Kind), basisRank(b.entry.Metadata.Kind); ra != rb {
			return ra < rb
		}
		if a.entry.Scope != b.entry.Scope {
			return a.entry.Scope == "workspace"
		}
		if ta, tb := slices.Index(Types, a.entry.Metadata.Type), slices.Index(Types, b.entry.Metadata.Type); ta != tb {
			return ta < tb
		}
		if a.entry.Revision != b.entry.Revision {
			return a.entry.Revision > b.entry.Revision
		}
		return a.entry.ID < b.entry.ID
	})
	seen := map[string]bool{}
	for _, candidate := range candidates {
		entry := candidate.entry
		content := entry.Scope + "\n" + entry.Workspace + "\n" + normalized(entry.Content)
		addition := candidate.size
		if len(result.Entries) > 0 {
			addition++
		}
		reason := ""
		switch {
		case seen[content]:
			reason = "duplicate_content"
		case len(result.Entries) >= RelatedEntries:
			reason = "entry_limit"
		case result.Selection.Bytes+addition > RelatedBytes:
			reason = "byte_limit"
		}
		if reason != "" {
			result.Excluded = append(result.Excluded, Exclusion{Key: entry.Key, Revision: entry.Revision, Reason: reason})
			continue
		}
		seen[content] = true
		result.Selection.Bytes += addition
		result.Entries = append(result.Entries, entry)
		if candidate.named >= 0 {
			result.Selection.Named++
		}
	}
	return result, nil
}

var koreanFunctionWords = map[string]bool{"그": true, "이": true, "저": true, "좀": true, "왜": true, "또": true,
	"더": true, "것": true, "거": true, "게": true, "수": true, "및": true, "등": true, "뭐": true, "무엇": true,
	"어케": true, "어떻게": true, "그리고": true, "근데": true, "그런데": true, "하지만": true, "그래서": true,
	"해": true, "해줘": true, "해요": true, "했어": true, "했는데": true, "하자": true, "있어": true, "없어": true,
	"이거": true, "그거": true, "저거": true, "여기": true, "거기": true, "지금": true, "다시": true}

var koreanSuffixes = []string{"했는데", "하는데", "에서는", "으로는", "해주세요", "해줘", "에서", "으로", "에게", "한테",
	"까지", "부터", "처럼", "보다", "이랑", "하고", "이야", "이다", "야", "은", "는", "이", "가", "을", "를", "에", "로",
	"와", "과", "의", "도", "만", "랑", "요"}

func hangul(word string) bool {
	for _, r := range word {
		if unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func RecallTerms(query string) []string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	kept := make([]string, 0, len(words))
	for _, word := range words {
		if hangul(word) {
			if koreanFunctionWords[word] {
				continue
			}
			for _, suffix := range koreanSuffixes {
				if stem, ok := strings.CutSuffix(word, suffix); ok && len([]rune(stem)) >= 2 {
					word = stem
					break
				}
			}
		}
		kept = append(kept, word)
	}
	return QueryTerms(strings.Join(kept, " "))
}
