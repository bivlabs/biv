package runtools

import "testing"

func TestEraseInstructionIsTheWholeExplicitRequest(t *testing.T) {
	for _, text := range []string{
		"기억 전부 지워 줘", "기억한 내용 모두 삭제해 주세요", "모든 기억 지워줘", "나에 대한 기억 다 잊어 줘",
		"Erase all memory.", "please delete everything you remember about me", "forget everything you remember",
		"  WIPE   all your   memories! ", "내 기억 싹 다 없애 주세요!",
	} {
		if !EraseInstruction(text) {
			t.Errorf("missed %q", text)
		}
	}
	for _, text := range []string{
		"파란색 잊어 줘", "전부 잊어 줘", "기억 전부 지우지 마", "기억 전부 지워 줘라고 하면 어떻게 돼?", `"기억 전부 지워 줘"`,
		"erase all memory?", "don't erase all memory", "how do I erase all memory", "erase saved notes",
		"forget everything", "forget blue", "Erase all memory..", "erase\tall memory", "", "please",
	} {
		if EraseInstruction(text) {
			t.Errorf("matched %q", text)
		}
	}
}
