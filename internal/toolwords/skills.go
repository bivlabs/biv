package toolwords

import (
	"strings"
	"unicode"
)

type SkillOnly struct {
	Name    string
	Marked  bool
	Several bool
}

func ReadSkillOnly(text string) SkillOnly {
	var out SkillOnly
	for _, raw := range skillOnlyRawClauses(text) {
		clause := trimFillers(raw)
		name, marked := skillOnlyEnglish(clause)
		if name == "" {
			name, marked = skillOnlyKorean(clause)
		}
		if name == "" || !marked && !skillOnlyThisTime(raw) || len(name) > 40 || len(strings.Fields(name)) > 4 ||
			strings.IndexFunc(name, unicode.IsControl) >= 0 {
			continue
		}
		switch {
		case out.Name == "":
			out.Name, out.Marked = name, marked
		case out.Name != name:
			out.Several = true
		}
	}
	return out
}

var (
	skillOnlyLeadsEn = []string{"only use ", "just use ", "use only ", "use just "}
	skillOnlyEndsKo  = map[string]bool{"써": true, "써줘": true, "써주세요": true, "써요": true, "써줄래": true, "쓰자": true, "써봐": true,
		"사용해": false, "사용해줘": false, "사용해주세요": false, "사용해요": false, "사용하자": false,
		"이용해": false, "이용해줘": false, "이용해주세요": false, "이용해요": false}
	skillOnlyLeadsKo = []string{"이번 요청에서는 ", "이번 요청에는 ", "이번 요청은 ", "이번 작업에서는 ", "이번 작업은 ", "이번에는 ", "이번엔 ",
		"이번에만 ", "이번만 ", "일단 ", "그냥 "}
	skillOnlyThisTimeWords = []string{" this time ", " for this request ", " for this one ", " just this once ", "이번"}
)

func skillOnlyThisTime(raw string) bool {
	raw = " " + raw + " "
	for _, w := range skillOnlyThisTimeWords {
		if strings.Contains(raw, w) {
			return true
		}
	}
	return false
}

func skillOnlyEnglish(clause string) (string, bool) {
	for _, lead := range skillOnlyLeadsEn {
		rest, ok := strings.CutPrefix(clause, lead)
		if !ok {
			continue
		}
		for _, article := range []string{"the ", "your ", "my "} {
			rest = strings.TrimPrefix(rest, article)
		}
		for _, mark := range []string{" one", " skill"} {
			if name, ok := strings.CutSuffix(rest, mark); ok {
				return strings.TrimSpace(name), true
			}
		}
		return rest, false
	}
	return "", false
}

func skillOnlyKorean(clause string) (string, bool) {
	for i := 0; i < len(clause); {
		at := strings.Index(clause[i:], "만")
		if at < 0 {
			return "", false
		}
		at += i
		write, ending := skillOnlyEndsKo[strings.ReplaceAll(clause[at+len("만"):], " ", "")]
		if !ending {
			i = at + len("만")
			continue
		}
		name := strings.TrimSpace(clause[:at])
		for again := true; again; {
			again = false
			for _, lead := range skillOnlyLeadsKo {
				if rest, ok := strings.CutPrefix(name, lead); ok {
					name, again = strings.TrimSpace(rest), true
				}
			}
		}
		for _, mark := range []string{"스킬", "것", "거"} {
			if rest, ok := strings.CutSuffix(name, mark); ok && strings.TrimSpace(rest) != "" {
				return strings.TrimSpace(rest), true
			}
		}
		if write {
			return "", false
		}
		return name, false
	}
	return "", false
}

type SkillAsk struct {
	Asked, AboutBiv bool
}

func ReadSkillAsk(text string) SkillAsk {
	c := clauses(text)
	if len(c) != 1 {
		return SkillAsk{}
	}
	about, ok := skillAskPhrases[phraseKey(c[0])]
	return SkillAsk{Asked: ok, AboutBiv: about}
}

var skillAskPhrases = skillAskTable()

func skillAskTable() map[string]bool {
	out := map[string]bool{}
	add := func(about bool, forms ...[]string) {
		for _, list := range forms {
			for _, f := range list {
				out[strings.NewReplacer(" ", "", "'", "").Replace(f)] = about
			}
		}
	}
	can := join([]string{"뭘", "뭐", "무엇을", "어떤 걸", "어떤 일을", "무슨 일을"},
		[]string{"할 수 있어", "할 수 있어요", "할 수 있나요", "할 수 있니", "도와줄 수 있어", "도와줄 수 있어요", "도와줄 수 있나요"})
	can = append(can, join([]string{"할 수 있는 게", "할 수 있는 거", "할 수 있는 일이"}, []string{"뭐야", "뭐예요", "뭐 있어", "뭐 있어요"})...)
	add(false, can, []string{"what can you do", "what can you do for me", "what can you help with", "what can you help me with",
		"what do you do", "what are you able to do", "what all can you do"})
	add(true, join([]string{"biv는", "biv가"}, can),
		join([]string{"스킬", "스킬은", "어떤 스킬", "무슨 스킬", "어떤 스킬이", "무슨 스킬이", "켜진 스킬", "쓸 수 있는 스킬"},
			[]string{"뭐 있어", "뭐 있어요", "뭐가 있어", "뭐가 있어요", "있어", "있어요", "있나요", "뭐야", "뭐예요", "보여 줘", "보여 주세요", "알려 줘", "알려 주세요"}),
		[]string{"스킬 목록 보여 줘", "스킬 목록 보여 주세요", "스킬 목록 알려 줘", "스킬 목록 알려 주세요",
			"what can biv do", "what can biv do for me", "what can biv help with", "what skills do you have", "what skills does biv have",
			"which skills do you have", "what skills are there", "what skills are on", "what are your skills", "what are biv's skills",
			"show me your skills", "list your skills"})
	return out
}
