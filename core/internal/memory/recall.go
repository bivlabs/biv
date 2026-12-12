package memory

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const RecallEntries = 12
const RecallBytes = 32 << 10

type Selection struct {
	Strategy       string `json:"strategy"`
	Purpose        string `json:"purpose"`
	Query          string `json:"query"`
	Limit          int    `json:"limit"`
	ByteLimit      int    `json:"byte_limit"`
	Bytes          int    `json:"bytes"`
	ProfileEntries int    `json:"profile_entries"`
	Named          int    `json:"named,omitempty"`
}

func SelectRelated(snapshot Snapshot, query string) (Snapshot, error) {
	if strings.TrimSpace(query) == "" || len(query) > 4096 || !utf8.ValidString(query) || strings.ContainsRune(query, 0) {
		return Snapshot{}, fmt.Errorf("%w: related recall needs a bounded nonempty query", ErrInvalid)
	}
	snapshot.Excluded = slices.Clone(snapshot.Excluded)
	terms := QueryTerms(query)
	type candidate struct {
		entry   Entry
		score   int
		profile bool
		size    int
	}
	candidates := make([]candidate, 0, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		profile := entry.Scope == "user" && entry.Metadata != nil && entry.Metadata.Profile
		text := strings.ToLower(entry.ID + "\n" + entry.Content)
		score := 0
		for _, term := range terms {
			if strings.Contains(text, term) {
				score++
			}
		}
		if strings.Contains(strings.Join(strings.Fields(text), " "), strings.ToLower(strings.Join(strings.Fields(query), " "))) {
			score += len(terms) + 1
		}
		if !profile && score == 0 {
			snapshot.Excluded = append(snapshot.Excluded, Exclusion{Key: entry.Key, Revision: entry.Revision, Reason: "not_relevant"})
			continue
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return Snapshot{}, err
		}
		candidates = append(candidates, candidate{entry: entry, score: score, profile: profile, size: len(raw)})
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.profile != b.profile {
			return a.profile
		}
		if a.score != b.score {
			return a.score > b.score
		}
		if !a.entry.UpdatedAt.Equal(b.entry.UpdatedAt) {
			return a.entry.UpdatedAt.After(b.entry.UpdatedAt)
		}
		if a.entry.Scope != b.entry.Scope {
			return a.entry.Scope < b.entry.Scope
		}
		return a.entry.ID < b.entry.ID
	})
	snapshot.Entries = []Entry{}
	snapshot.Selection = &Selection{Strategy: "lexical-v2", Purpose: "recall", Query: query, Limit: RecallEntries, ByteLimit: RecallBytes, Bytes: 2}
	profileBytes := 0
	seen := map[string]bool{}
	for _, candidate := range candidates {
		reason := ""
		content := candidate.entry.Scope + "\n" + candidate.entry.Workspace + "\n" +
			strings.ToLower(strings.Join(strings.Fields(candidate.entry.Content), " "))
		addition := candidate.size
		if len(snapshot.Entries) > 0 {
			addition++
		}
		switch {
		case seen[content]:
			reason = "duplicate_content"
		case candidate.profile && (snapshot.Selection.ProfileEntries >= 8 || profileBytes+candidate.size > 8<<10):
			reason = "profile_limit"
		case len(snapshot.Entries) >= RecallEntries:
			reason = "entry_limit"
		case snapshot.Selection.Bytes+addition > RecallBytes:
			reason = "byte_limit"
		}
		if reason != "" {
			snapshot.Excluded = append(snapshot.Excluded, Exclusion{Key: candidate.entry.Key, Revision: candidate.entry.Revision, Reason: reason})
			continue
		}
		snapshot.Selection.Bytes += addition
		seen[content] = true
		snapshot.Entries = append(snapshot.Entries, candidate.entry)
		if candidate.profile {
			snapshot.Selection.ProfileEntries++
			profileBytes += candidate.size
		}
	}
	sort.Slice(snapshot.Excluded, func(i, j int) bool {
		a, b := snapshot.Excluded[i], snapshot.Excluded[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Reason < b.Reason
	})
	return snapshot, nil
}

func QueryTerms(query string) []string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	seen := map[string]bool{}
	terms := []string{}
	add := func(word string) {
		if len(terms) < 64 && !seen[word] {
			seen[word] = true
			terms = append(terms, word)
		}
	}
	for _, word := range words {
		switch word {
		case "the", "and", "for", "with", "this", "that", "from", "please":
			continue
		}
		runes := []rune(word)
		if len(runes) < 2 {
			continue
		}
		add(word)
		cjk := false
		for _, r := range runes {
			cjk = cjk || unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)
		}
		if cjk && len(runes) > 2 {
			for i := 0; i+1 < len(runes); i++ {
				add(string(runes[i : i+2]))
			}
		}
	}
	return terms
}
