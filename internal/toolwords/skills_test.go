package toolwords

import "testing"

func TestReadSkillOnlyReadsTheFrameAroundOneName(t *testing.T) {
	for _, c := range []struct {
		text string
		want SkillOnly
	}{
		{"only use the slides one this time", SkillOnly{Name: "slides", Marked: true}},
		{"Just use the office-make skill.", SkillOnly{Name: "office-make", Marked: true}},
		{"use only git this time, then fix the build", SkillOnly{Name: "git"}},
		{"이번엔 발표 자료 만드는 것만 써", SkillOnly{Name: "발표 자료 만드는", Marked: true}},
		{"이번엔 엑셀만 사용해 줘. 분기 매출 정리해 줘", SkillOnly{Name: "엑셀"}},
		{"이번엔 발표 자료만 사용해 줘", SkillOnly{Name: "발표 자료"}},
		{"이번엔 보고서 스킬만 써 줘", SkillOnly{Name: "보고서", Marked: true}},
		{"이번엔 보고서만 써 줘", SkillOnly{}},
		{"이번엔 리뷰만 써 줘", SkillOnly{}},
		{"이번에는 차트만 써 줘", SkillOnly{}},
		{"보안 점검 스킬만 사용해 주세요", SkillOnly{Name: "보안 점검", Marked: true}},
		{"이번엔 foo 스킬만 써", SkillOnly{Name: "foo", Marked: true}},
		{"only use the slides one, and only use the git one", SkillOnly{Name: "slides", Marked: true, Several: true}},
		{"just use git to revert it", SkillOnly{}},
		{"파이썬만 써 줘", SkillOnly{}},
		{"add a slides-only mode to the page", SkillOnly{}},
		{"만드는 법 알려 줘", SkillOnly{}},
		{"only use the one with the longest name you can find here", SkillOnly{}},
	} {
		if got := ReadSkillOnly(c.text); got != c.want {
			t.Errorf("ReadSkillOnly(%q) = %+v, want %+v", c.text, got, c.want)
		}
	}
}

func TestReadSkillAskIsTheWholeQuestionOnly(t *testing.T) {
	for _, c := range []struct {
		text string
		want SkillAsk
	}{
		{"뭘 할 수 있어?", SkillAsk{Asked: true}},
		{"What can you do here?", SkillAsk{Asked: true}},
		{"여기서는 뭐 할 수 있어요?", SkillAsk{Asked: true}},
		{"Biv는 뭘 할 수 있어?", SkillAsk{Asked: true, AboutBiv: true}},
		{"스킬 뭐 있어?", SkillAsk{Asked: true, AboutBiv: true}},
		{"what skills do you have?", SkillAsk{Asked: true, AboutBiv: true}},
		{"what can you do about this?", SkillAsk{}},
		{"뭘 할 수 있어? 이 버그 고쳐 줘", SkillAsk{}},
		{"write a page about what you can do", SkillAsk{}},
	} {
		if got := ReadSkillAsk(c.text); got != c.want {
			t.Errorf("ReadSkillAsk(%q) = %+v, want %+v", c.text, got, c.want)
		}
	}
}

func TestSkillFrameCombinesWithTheOtherFrames(t *testing.T) {
	text := "이번만 테스트도 돌려 줘. 이번엔 발표 자료만 사용해, 브라우저 없이. 계획부터 세워 줘"
	once := ReadOnce(text)
	if once.Instruction != "테스트도 돌려 줘" {
		t.Fatalf("once %+v", once)
	}
	limit, plan, skill := Read(once.Rest), ReadPlan(once.Rest), ReadSkillOnly(once.Rest)
	if len(limit.Off) != 1 || limit.Off[0] != "browser" || !plan.Plan || skill.Name != "발표 자료" {
		t.Fatalf("limit %+v plan %+v skill %+v", limit, plan, skill)
	}
	once = ReadOnce("Just this time, also only use the slides one. Make the deck.")
	if once.Instruction != "" || ReadSkillOnly(once.Rest).Name != "slides" {
		t.Fatalf("the one-skill words went as a once-instruction: %+v", once)
	}
}
