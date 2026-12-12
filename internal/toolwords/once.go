package toolwords

import (
	"strings"
	"unicode"
	"unicode/utf8"

	p "github.com/bivlabs/biv/core/protocol"
)

type Once struct {
	Instruction string
	Rest        string
	TooLong     bool
}

func ReadOnce(text string) Once {
	var asked, rest []string
	for _, sentence := range onceSentences(text) {
		if x := onceInstruction(sentence); x != "" {
			asked = append(asked, x)
		} else {
			rest = append(rest, sentence)
		}
	}
	left := strings.TrimSpace(strings.Join(rest, ""))
	if len(asked) == 0 || left == "" {
		return Once{Rest: text}
	}
	instruction := strings.Join(asked, " ")
	if utf8.RuneCountInString(instruction) > p.MaxTurnInstruction {
		return Once{Rest: text, TooLong: true}
	}
	return Once{Instruction: instruction, Rest: left}
}

func onceSentences(text string) []string {
	var out []string
	start, ended := 0, false
	for i, r := range text {
		mark := strings.ContainsRune(".!?\n。…", r)
		if ended && !mark && !unicode.IsSpace(r) {
			out, start = append(out, text[start:i]), i
		}
		ended = ended && (mark || unicode.IsSpace(r)) || mark
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

var (
	onceLeadsEn = []string{"just for this task", "just for this request", "just for this time", "just this time",
		"only for this task", "only for this request", "for this task only", "for this request only", "this time only",
		"only this time"}
	onceLeadsKo = []string{"이번 작업에만", "이번 작업만", "이번 요청에만", "이번 요청만", "이번에만", "이번만"}
	onceEndsKo  = []string{"줘", "주세요", "줄래", "줘요", "해요"}
	onceNotAlso = map[string]bool{"정도": true, "속도": true, "온도": true, "시도": true, "의도": true, "태도": true,
		"각도": true, "강도": true, "빈도": true, "용도": true, "난이도": true, "지도": true, "제도": true}
)

func onceInstruction(sentence string) string {
	s := strings.TrimSpace(sentence)
	x := onceEnglish(s)
	if x == "" {
		x = onceKorean(s)
	}
	x = strings.TrimSpace(strings.TrimRight(x, ".!?。… \t"))
	if x == "" || strings.IndexFunc(x, unicode.IsControl) >= 0 {
		return ""
	}
	if l := Read(x); l.None || len(l.Off) != 0 || l.Unknown != "" || ReadPlan(x) != (PlanWords{}) || ReadSkillOnly(x).Name != "" {
		return ""
	}
	return x
}

func onceEnglish(s string) string {
	for _, lead := range onceLeadsEn {
		if len(s) <= len(lead) || !strings.EqualFold(s[:len(lead)], lead) {
			continue
		}
		rest := strings.TrimLeft(strings.TrimSpace(s[len(lead):]), ",")
		rest = strings.TrimSpace(rest)
		for _, also := range []string{"also ", "please also "} {
			if len(rest) > len(also) && strings.EqualFold(rest[:len(also)], also) {
				return rest[len(also):]
			}
		}
		return ""
	}
	return ""
}

func onceKorean(s string) string {
	for _, lead := range onceLeadsKo {
		rest, ok := strings.CutPrefix(s, lead)
		if !ok || rest == "" || !strings.ContainsRune(" ,", []rune(rest)[0]) {
			continue
		}
		rest = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rest), ","))
		ended := strings.TrimRight(rest, ".!?。…~ ")
		also := false
		for _, word := range strings.Fields(ended) {
			also = also || strings.HasSuffix(word, "도") && !onceNotAlso[word]
		}
		for _, end := range onceEndsKo {
			if also && strings.HasSuffix(ended, end) {
				return rest
			}
		}
		return ""
	}
	return ""
}
