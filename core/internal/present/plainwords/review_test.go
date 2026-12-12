package plainwords

import (
	"strings"
	"testing"
)

func TestReleasePreservesUnrelatedSentences(t *testing.T) {
	p := Policy{}
	p.Artifact("index.html")
	reopen := Unknown()
	reopen.Reopen = Observed{"retained", "check-1"}
	known := reopen
	known.Storage = Observed{"browser", "check-2"}
	const before = "Choose a color. "
	const after = "Then press Done."
	const claim = "Your entries are stored in imaginary-place. "
	for _, tc := range []struct {
		name, body string
		facts      Facts
		middle     bool
	}{
		{"work_report", "index.html 파일을 만들어 저장했어요. 색도 바꿨어요.", Unknown(), false},
		{"unused_reopen", "I saved the page as index.html. " + after, reopen, false},
		{"question_and_quote", "Are my entries stored on this computer? “Your entries are stored in the browser.”", known, false},
		{"instructions_not_loss", "After clearing your entries, press Next.", known, false},
		{"unknown_location", before + claim + after, reopen, false},
		{"known_location", before + claim + after, known, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := p.Release(tc.body, nil, tc.facts)
			if !strings.Contains(tc.body, claim) {
				if got != tc.body {
					t.Fatalf("changed unrelated bytes: %q", got)
				}
				return
			}
			if !strings.HasPrefix(got, before) || !strings.HasSuffix(got, after) || strings.Contains(got, "imaginary-place") {
				t.Fatalf("neighbors or fact: %q", got)
			}
			middle := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(got, before), after))
			if (middle != "") != tc.middle {
				t.Fatalf("replacement for %+v: %q", tc.facts, middle)
			}
			if tc.middle {
				storage := Unknown()
				storage.Storage = known.Storage
				if middle != strings.Join(storage.sentences(false), "") {
					t.Fatal("replacement is not the independently sourced storage fact")
				}
			}
		})
	}
}

func TestReleaseKoreanParticle(t *testing.T) {
	for _, tc := range []struct{ term, from, to string }{
		{"브랜치", "는", "은"}, {"컨텍스트", "은", "는"},
		{"브랜치", "가", "이"}, {"컨텍스트", "이", "가"},
		{"스크립트", "를", "을"}, {"컨텍스트", "을", "를"},
		{"브랜치", "와", "과"}, {"컨텍스트", "과", "와"},
		{"브랜치", "나", "이나"}, {"컨텍스트", "이나", "나"},
		{"브랜치", "랑", "이랑"}, {"컨텍스트", "이랑", "랑"},
		{"스크립트", "로", "으로"}, {"프레임워크", "으로", "로"}, {"컨텍스트", "으로", "로"},
	} {
		t.Run(tc.term+tc.from, func(t *testing.T) {
			opts := Choices([]string{tc.term}, true)[tc.term]
			choice := opts[0]
			term := tc.term
			got := (Policy{}).Release(term+tc.from+" 표시", map[string]string{term: choice}, Unknown())
			if tail, ok := strings.CutPrefix(got, choice); !ok || tail != tc.to+" 표시" {
				t.Fatalf("particle after %q: %q", choice, got)
			}
		})
	}
}

func TestFailedRewriteKeepsSurroundingProse(t *testing.T) {
	p := Policy{}
	const input = "먼저 스크립트를 확인해요. `/tmp/스크립트` “브랜치”도 보여요. 그다음 브랜치를 적용해요."
	opts := Choices([]string{"스크립트", "브랜치"}, true)
	want := strings.NewReplacer("스크립트를 확인", opts["스크립트"][0]+"을 확인", "브랜치를 적용", opts["브랜치"][0]+"을 적용").Replace(input)
	for _, bad := range []map[string]string{nil, {"브랜치": "unexpected", "스크립트": "server"}} {
		if got := p.Release(input, bad, Unknown()); got != want {
			t.Fatalf("non-finding bytes or default choice changed: %q", got)
		}
	}
}
