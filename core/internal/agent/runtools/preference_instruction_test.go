package runtools

import (
	"strings"
	"testing"
)

func TestEverywhereWordsAreTheOwnersOwn(t *testing.T) {
	for _, tc := range []struct {
		quote string
		want  bool
	}{
		{"모든 프로젝트에서 날짜는 2026-12-07처럼 써 줘", true},
		{"다른 프로젝트에서도 그렇게 해 줘", true},
		{"어디서나 표로 정리해 줘", true},
		{"Write dates like 2026-12-07 in every project", true},
		{"use tables everywhere", true},
		{"All projects should use tabs", true},
		{"아니, 날짜는 2026-12-07처럼 써 줘", false},
		{"no, write dates like 2026-12-07", false},
		{"this project uses tabs", false},
	} {
		if got := EverywhereWords(tc.quote); got != tc.want {
			t.Errorf("EverywhereWords(%q) = %v, want %v", tc.quote, got, tc.want)
		}
	}
}

func TestPreferenceInstructionIsTheWholeExplicitRequest(t *testing.T) {
	for _, tc := range []struct{ prompt, op, value string }{
		{"remember that I use tabs", "save", "I use tabs"},
		{"Remember that I use tabs.", "save", "I use tabs."},
		{"Please remember that I use tabs", "save", "I use tabs"},
		{"Remember violet paper", "save", "violet paper"},
		{"Remember my short answers", "save", "my short answers"},
		{"I prefer violet paper", "save", "violet paper"},
		{"From now on, answer in Korean.", "save", "answer in Korean."},
		{"from now on, do the weekly report like this: summary first, then risks", "save", "do the weekly report like this: summary first, then risks"},
		{"From now on do the weekly report like this:\n1. Summary\n2. Risks", "save", "do the weekly report like this:\n1. Summary\n2. Risks"},
		{"Going forward, keep answers short", "save", "keep answers short"},
		{"Always run the tests before you finish", "save", "Always run the tests before you finish"},
		{"Never push to main!", "save", "Never push to main!"},
		{"Correct short paragraphs to numbered paragraphs", "correct", "short paragraphs to numbered paragraphs"},
		{"change my preference short answers to long answers", "correct", "short answers to long answers"},
		{"Forget violet paper", "forget", "violet paper"},
		{"forget that I use tabs", "forget", "I use tabs"},
		{"탭을 쓴다고 기억해 줘", "save", "탭을 쓴다고"},
		{"보고서는 짧게 쓴다고 기억해줘.", "save", "보고서는 짧게 쓴다고"},
		{"회의는 화요일이라고 기억해", "save", "회의는 화요일이라고"},
		{"이 순서를 기억해 둬", "save", "이 순서를"},
		{"이 순서를 기억해 주세요!", "save", "이 순서를"},
		{"보라색 종이 잊어 줘", "forget", "보라색 종이"},
		{"보라색 종이를 잊어주세요", "forget", "보라색 종이를"},
		{"앞으로 주간 보고서는 이 순서로 해 줘", "save", "주간 보고서는 이 순서로 해 줘"},
		{"앞으로는 존댓말로 말해 주세요.", "save", "존댓말로 말해 주세요."},
		{"이제부터 커밋 메시지는 한국어로 써", "save", "커밋 메시지는 한국어로 써"},
		{"앞으로, 주간 보고서는 이렇게 해 줘:\n1. 요약\n2. 위험", "save", "주간 보고서는 이렇게 해 줘:\n1. 요약\n2. 위험"},
		{"기억한 짧은 문단을 번호 문단으로 바꿔 줘", "correct", "짧은 문단을 번호 문단"},
		{"짧은 문단 대신 번호 문단으로 기억해 줘", "correct", "짧은 문단 대신 번호 문단"},
		{"Can you remember that I use tabs?", "save", "I use tabs"},
		{"could you please remember that tables are saved as CSV?", "save", "tables are saved as CSV"},
		{"Will you remember that I use tabs?", "save", "I use tabs"},
		{"Would you forget that I use tabs?", "forget", "I use tabs"},
		{"From now on, could you answer in Korean?", "save", "answer in Korean"},
		{"from now on can you please keep answers short?", "save", "keep answers short"},
		{"앞으로 존댓말로 해 줄래?", "save", "존댓말로 해 줄래"},
		{"표는 CSV로 저장한다고 기억해 줄래?", "save", "표는 CSV로 저장한다고"},
		{"이 순서를 기억해 주실래요?", "save", "이 순서를"},
		{"이 순서를 기억해 줄 수 있나요？", "save", "이 순서를"},
		{"보라색 종이 잊어 줄 수 있어?", "forget", "보라색 종이"},
		{"보라색 종이를 잊어 주시겠어요?", "forget", "보라색 종이를"},
		{"기억한 짧은 문단을 번호 문단으로 바꿔 줄래요?", "correct", "짧은 문단을 번호 문단"},
		{"짧은 문단 대신 번호 문단으로 기억해 줄 수 있어요?", "correct", "짧은 문단 대신 번호 문단"},
		{"Use tables from now on", "save", "Use tables"},
		{"Use tables from now on.", "save", "Use tables"},
		{"Please keep answers short going forward", "save", "keep answers short"},
		{"Answer in Korean from here on!", "save", "Answer in Korean"},
		{"Do the weekly report like this, From Now On", "save", "Do the weekly report like this"},
		{"항상 존댓말로 해 줘", "save", "항상 존댓말로 해 줘"},
		{"늘 표로 정리해 줘.", "save", "늘 표로 정리해 줘."},
		{"매번 테스트를 먼저 돌려 줘", "save", "매번 테스트를 먼저 돌려 줘"},
		{"언제나 짧게 답해 주세요", "save", "언제나 짧게 답해 주세요"},
		{"항상 주간 보고서는 이렇게 해 줘:\n1. 합계\n2. 변화", "save", "항상 주간 보고서는 이렇게 해 줘:\n1. 합계\n2. 변화"},
		{"항상 존댓말로 해 줄래?", "save", "항상 존댓말로 해 줄래"},
		{"앞으로도 존댓말로 해 줘", "save", "존댓말로 해 줘"},
		{"존댓말로 해 줘, 앞으로도", "save", "존댓말로 해 줘"},
		{"반말로 해 줘. 앞으로도.", "save", "반말로 해 줘"},
		{"커밋 메시지는 한국어로 써 이제부터", "save", "커밋 메시지는 한국어로 써"},

		{"반말로 해 줘", "", ""},
		{"더 짧게 말해 줘", "", ""},
		{"I'll check it myself from now on", "", ""},
		{"I’ll check it myself from now on.", "", ""},
		{"From now on, I will review the pull requests", "", ""},
		{"We'll handle the deploys going forward", "", ""},
		{"내가 앞으로 할게", "", ""},
		{"앞으로 내가 직접 확인해", "", ""},
		{"항상 제가 확인해요", "", ""},
		{"What will you do from now on?", "", ""},
		{"Will you keep the old layout going forward?", "", ""},
		{"앞으로 뭐 할 거야?", "", ""},
		{"이제부터 뭐 해?", "", ""},
		{"Don't use tables from now on", "", ""},
		{"do not add emojis going forward", "", ""},
		{"표 쓰지 마, 앞으로도", "", ""},
		{`"Use tables from now on"`, "", ""},
		{"“항상 존댓말로 해 줘”", "", ""},
		{"Run the tests from the start", "", ""},
		{"매번 실패해. 고쳐 줘", "", ""},
		{"항상 이 버튼이 안 눌려? 고쳐 줘", "", ""},
		{"늘려 줘", "", ""},
		{"버튼을 늘 보이게 만들어", "", ""},
		{"보고서 고마워, 앞으로도", "", ""},

		{"change the button color to blue", "", ""},
		{"Change the header to blue", "", ""},
		{"Change the README so it says remember that tabs are used", "", ""},
		{"Correct the typo", "", ""},
		{"색을 파란색으로 바꿔 줘", "", ""},
		{"로그인 화면 버튼 색을 파란색으로 바꿔 줘", "", ""},
		{"버튼을 빨간색으로 고쳐 줘", "", ""},
		{"영어로 바꿔 줘.", "", ""},
		{"시작 안내 파일이 있는지 확인해 줘.", "", ""},
		{"Add a remember me checkbox to the login form", "", ""},
		{"로그인 화면에 '기억해 줘' 버튼을 추가해 줘", "", ""},
		{"앞으로 3일 뒤에 출장 가", "", ""},
		{`"remember that I use tabs"`, "", ""},
		{"'Remember violet paper'", "", ""},
		{"“앞으로 존댓말로 해 줘”", "", ""},
		{"```\nremember that I use tabs\n```", "", ""},
		{"don't remember this", "", ""},
		{"Do not remember my password", "", ""},
		{"never mind, change the button color", "", ""},
		{"기억하지 마", "", ""},
		{"can you remember things?", "", ""},
		{"Could you remember my name?", "", ""},
		{"Can you remember that?", "", ""},
		{"Remember that I use tabs?", "", ""},
		{"Remember violet paper?", "", ""},
		{"Do you remember that I use tabs?", "", ""},
		{"Can you change the button color to blue?", "", ""},
		{"Can you add a remember that checkbox to the form?", "", ""},
		{"Can you explain what from now on means?", "", ""},
		{"From now on, what changes?", "", ""},
		{"기억해 줄 수 있어?", "", ""},
		{"기억해 줄래?", "", ""},
		{"색을 파란색으로 바꿔 줄래?", "", ""},
		{"로그인 화면에 기억해 줘 버튼을 추가해 줄래?", "", ""},
		{"README 파일 읽어 줄 수 있어?", "", ""},
		{"", "", ""},
		{"remember", "", ""},
		{"I prefer", "", ""},
		{"기억해 줘", "", ""},
		{"Correct the date", "", ""},
	} {
		if op, value := PreferenceInstruction(tc.prompt); op != tc.op || value != tc.value {
			t.Errorf("%q = (%q, %q), want (%q, %q)", tc.prompt, op, value, tc.op, tc.value)
		}
	}
}

func TestPreferenceInstructionKeepsTheTypedEnding(t *testing.T) {
	for _, tc := range []struct {
		prompt   string
		contents []string
	}{
		{"Remember that I use tabs.", []string{"I use tabs", "I use tabs."}},
		{"From now on, answer in Korean!", []string{"answer in Korean", "answer in Korean!"}},
		{"앞으로는 존댓말로 말해 주세요.", []string{"존댓말로 말해 주세요", "존댓말로 말해 주세요."}},
	} {
		_, value := PreferenceInstruction(tc.prompt)
		for _, content := range tc.contents {
			if !strings.Contains(value, content) {
				t.Errorf("%q gave %q, which does not contain %q", tc.prompt, value, content)
			}
		}
	}
}
