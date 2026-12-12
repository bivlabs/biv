package memory

import (
	"testing"
	"time"
)

func TestCorrectionWordsExemptionUsesOnlyTheNewestVerifiedSpan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	key := Key{Scope: "workspace", ID: "preference-summary"}
	const summary = "Reports start with totals."
	older := Source{Speaker: "owner", Quote: "합계부터", End: 4}
	newer := Source{Speaker: "owner", Quote: " 합계부터 써 줘! ", End: len([]rune(" 합계부터 써 줘! "))}
	pasted := Source{Speaker: "pasted", Quote: "번역", End: 2}
	m := &Metadata{V: TypedVersion, Type: "preference", Kind: "inferred", Reason: CorrectionLimitReason,
		Sources: []Source{older, pasted, newer}}
	OrderSources(m.Sources, map[Source]time.Time{older: time.Unix(1, 0), newer: time.Unix(2, 0), pasted: time.Unix(3, 0)})
	c := Change{Key: key, Content: summary, Metadata: m}
	if r := c.UseCorrectionWords(); r != nil || c.Content != newer.Quote || m.Detail != summary {
		t.Fatalf("content=%q detail=%q rejection=%+v", c.Content, m.Detail, r)
	}
	other := ExtractionChange{Type: m.Type, Kind: m.Kind, Reason: m.Reason, Content: "다른 문장이다"}
	if r := CheckTypedText(key, other); r == nil || r.Reason != "text_not_english" {
		t.Fatalf("unquoted text: %+v", r)
	}
	for _, source := range []Source{pasted, {Speaker: "owner", Quote: newer.Quote}} {
		m.Sources = []Source{source}
		if r := c.UseCorrectionWords(); r == nil || r.Rule != "C3" {
			t.Fatalf("non-user or unspanned source: %+v", r)
		}
	}
}

func TestKeepOwnerWordsExemptsOnlyTheOwnersTypedPreference(t *testing.T) {
	key := Key{Scope: "user", ID: "preference-report-table"}
	token := "ghp" + "_abcdefghijklmnopqrstuvwxyz0123"
	change := func(typ, kind, content string) ExtractionChange {
		return ExtractionChange{Op: "add", Type: typ, Name: typ + "-report-table", Kind: kind, Content: content, Reason: "Owner-stated preference"}
	}
	for _, tc := range []struct {
		name   string
		change ExtractionChange
		reason string
	}{
		{"typed korean", KeepOwnerWords(change("preference", "explicit", "보고서는 표로 정리해 줘"), true), ""},
		{"typed english imperative", KeepOwnerWords(change("preference", "explicit", "put reports in a table"), true), ""},
		{"unmarked korean", KeepOwnerWords(change("preference", "explicit", "보고서는 표로 정리해 줘"), false), "instruction_text"},
		{"worked out", KeepOwnerWords(change("preference", "inferred", "보고서는 표로 정리해 줘"), true), "instruction_text"},
		{"korean fact", KeepOwnerWords(change("fact", "explicit", "보고서는 표로 정리한다"), true), "text_not_english"},
		{"secret", KeepOwnerWords(change("preference", "explicit", "토큰은 "+token+" 로 써 줘"), true), "secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			if r := CheckTypedText(key, tc.change); r != nil {
				got = r.Reason
			}
			if got != tc.reason {
				t.Fatalf("reason %q, want %q", got, tc.reason)
			}
		})
	}
}
