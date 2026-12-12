package toolwords

import (
	"strings"
	"testing"
)

func TestReadOnceCutsTheSentenceThatAsksForThisRequestAlone(t *testing.T) {
	for _, tc := range []struct{ text, instruction, rest string }{
		{"Fix the login. Just for this task, also run the linter.", "run the linter", "Fix the login."},
		{"fix the login\njust for this request also add a changelog line", "add a changelog line", "fix the login"},
		{"Only this time, please also keep the old file. Fix the login.", "keep the old file", "Fix the login."},
		{"Fix the login. For this task only, also add a test! Then push it.", "add a test", "Fix the login. Then push it."},
		{"로그인 고쳐 줘. 이번만 테스트도 돌려 줘.", "테스트도 돌려 줘", "로그인 고쳐 줘."},
		{"이번에만, 변경 기록도 남겨 주세요! 로그인 고쳐 줘", "변경 기록도 남겨 주세요", "로그인 고쳐 줘"},
		{"로그인 고쳐 줘. 이번 작업에만 README도 고쳐 줘", "README도 고쳐 줘", "로그인 고쳐 줘."},
	} {
		got := ReadOnce(tc.text)
		if got.Instruction != tc.instruction || got.Rest != tc.rest || got.TooLong {
			t.Errorf("%q: %+v, want %q and %q", tc.text, got, tc.instruction, tc.rest)
		}
	}
}

func TestReadOnceDescribingWordsSayNothing(t *testing.T) {
	for _, text := range []string{
		"Just for this task, also run the linter.",
		"Add a banner that says just for this task, also run the linter.",
		"Fix the login. Fix it just for this task.",
		"Fix the login. Just for this task, also change nothing.",
		"Fix the login. Just for this task, also plan it first.",
		"로그인 고쳐 줘. 이번만 속도 좀 올려 줘.",
		"로그인 고쳐 줘. 이번만큼은 테스트도 돌려 줘.",
		"로그인 고쳐 줘. 이번만 테스트도 돌렸어.",
		"",
	} {
		if got := ReadOnce(text); got != (Once{Rest: text}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestReadOnceTooLongStaysInTheRequest(t *testing.T) {
	text := "Fix the login. Just for this task, also " + strings.Repeat("check ", 200)
	if got := ReadOnce(text); got != (Once{Rest: text, TooLong: true}) {
		t.Fatalf("%+v", got)
	}
}
