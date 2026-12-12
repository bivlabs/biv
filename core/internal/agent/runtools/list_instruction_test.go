package runtools

import "testing"

func TestListInstructionIsTheWholeRequestToSeeMemory(t *testing.T) {
	for _, text := range []string{
		"what do you remember?", "What do you remember about me?", "show me what you remember", "뭘 기억하고 있어?",
		"나에 대해 뭘 기억해?", "기억하는 거 보여 줘", "기억 목록 보여 줘", "  Please show me   your memories. ",
		"can you show me what you remember?", "what's in your memory", "기억한 걸 보여 주세요", "나에 대해 뭘 알고 있어?",
		"너 뭘 기억하고 있어?", "넌 나에 대해 뭘 기억해?", "너는 기억 목록 보여 줘", "기억하는 거 다 보여 줘", "기억하고 있는 거 전부 알려 줘",
		"뭘 기억하고 있는지 다 보여 줘", "기억 목록을 모두 보여 줘", "너 기억한 거 전부 다 보여 줘",
		"show me all you remember", "show me all your memories", "list all your memories", "Could you show me all you remember about me?",
	} {
		if !ListInstruction(text) {
			t.Errorf("missed %q", text)
		}
	}
	for _, text := range []string{
		"do you remember the bug from yesterday?", "지난번에 고친 거 기억해?", "remember that I like tables",
		"기억해 줘", "Correct short paragraphs to numbered paragraphs", "forget what you remember", "기억 전부 지워 줘",
		`"what do you remember?"`, "「뭘 기억하고 있어?」", "fix the login bug and show me what you remember",
		"what do you remember about the login bug?", "기억하는 거 보여 줘 그리고 테스트 돌려", "뭘 알고 있어?", "what do you know?", "", "?",
		"너 어제 고친 버그 기억해?", "너 기억해?", "기억하는 거 다 보여 주고 테스트 돌려", "기억하는 거 다 지워 줘", "너 그 버그 다 보여 줘",
		"show me all you remember about the bug", "list all your memories and fix the build", "show me all the files",
	} {
		if ListInstruction(text) {
			t.Errorf("matched %q", text)
		}
	}
}
