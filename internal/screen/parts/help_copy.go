package parts

type HelpLabels struct {
	TryHeading      string
	Examples        []string
	KeysHeading     string
	KeyGroups       []HelpKeyGroup
	MentionKey      HelpKeyRow
	SayHeading      string
	SayItems        []HelpSayRow
	CommandsHeading string
}

type HelpKeyGroup struct {
	Title string
	Rows  []HelpKeyRow
}

type HelpKeyRow struct {
	Key     string
	Desc    string
	EscHint bool
}

type HelpSayRow struct {
	Phrase string
	Desc   string
}

var koHelp = HelpLabels{
	TryHeading: "이렇게 부탁해 보세요",
	Examples: []string{
		"이 폴더의 사진들을 날짜별 폴더로 정리해 줘",
		"우리 가게 영업시간과 오시는 길 안내 페이지를 만들어 줘",
		"이번 달 지출 표에서 항목별 합계를 정리해 줘",
		"어제 이후 이 폴더에서 바뀐 내용을 쉽게 요약해 줘",
	},
	KeysHeading: "주요 키",
	KeyGroups: []HelpKeyGroup{
		{
			Title: "보내기와 입력",
			Rows: []HelpKeyRow{
				{Key: "Enter", Desc: "보내기 · 작업 중엔 바로 방향 바꾸기"},
				{Key: "Tab", Desc: "작업 중 다음 요청 저장 · 빈 칸에서 다시 꺼내기"},
				{Key: "Shift+Enter", Desc: "줄바꿈 (Ctrl+J, Alt+Enter도 같아요)"},
				{Key: "Ctrl+V", Desc: "글이나 사진 붙여넣기"},
				{Key: "Ctrl+Z", Desc: "방금 고친 글·Esc로 비운 글 되돌리기"},
			},
		},
		{
			Title: "긴 글 다듬기",
			Rows: []HelpKeyRow{
				{Key: "Home / Ctrl+A", Desc: "줄 맨 앞으로 이동"},
				{Key: "End / Ctrl+E", Desc: "줄 맨 끝으로 이동"},
				{Key: "Alt+← / Alt+→", Desc: "단어 단위로 이동"},
				{Key: "↑ ↓", Desc: "줄 위아래로 이동"},
				{Key: "Ctrl+K", Desc: "줄 끝까지 지우기"},
				{Key: "Ctrl+U", Desc: "줄 처음까지 지우기"},
				{Key: "Ctrl+W", Desc: "앞 단어 지우기 (Alt+Backspace도 같아요)"},
			},
		},
		{
			Title: "대화 살펴보기",
			Rows: []HelpKeyRow{
				{Key: "↑ ↓", Desc: "빈 칸에서 대화 위아래로 이동"},
				{Key: "Alt+↑ / Alt+↓", Desc: "내가 보낸 요청 사이로 이동"},
				{Key: "Ctrl+O", Desc: "선택한 작업 자세히 보기"},
				{Key: "Ctrl+P", Desc: "결과 바로 열기"},
				{Key: "Ctrl+F", Desc: "이 대화에서 단어 찾기"},
				{Key: "Ctrl+Y", Desc: "선택한 답변이나 요청 복사"},
				{Key: "Esc (두 번)", Desc: "빈 칸에서 이전 요청 돌아가기·다시 보내기"},
			},
		},
		{
			Title: "대화·멈추기·화면",
			Rows: []HelpKeyRow{
				{Key: "Ctrl+R", Desc: "이전 대화 목록 열기"},
				{Key: "Ctrl+N", Desc: "새 대화 시작"},
				{Key: "Esc", Desc: "돌아가기, 취소 또는 작업 멈추기", EscHint: true},
				{Key: "Ctrl+C (두 번)", Desc: "진행 중인 작업을 멈추고 Biv 나가기"},
				{Key: "Ctrl+L", Desc: "화면이 깨져 보일 때 다시 그리기"},
				{Key: "?", Desc: "빈 칸에서 이 도움말 열기"},
			},
		},
	},
	MentionKey: HelpKeyRow{
		Key:  "@",
		Desc: "글자를 이어 써 이 폴더의 파일·폴더 고르기",
	},
	SayHeading: "키 대신 말로 해도 돼요",
	SayItems: []HelpSayRow{
		{Phrase: "뭘 기억하고 있어?", Desc: "Biv가 기억해 둔 목록 보기"},
		{Phrase: "앞으로는 표로 정리해 줘", Desc: "앞으로 계속 지킬 취향 기억해 두기"},
		{Phrase: "표로 정리하는 건 잊어 줘", Desc: "기억해 둔 내용 중 하나 잊기"},
		{Phrase: "기억 전부 지워 줘", Desc: "확인한 뒤 기억한 내용 모두 지우기"},
		{Phrase: "이 대화는 Claude로 해 줘", Desc: "이 대화에서 쓸 구독 바꾸기 (/model과 같아요)"},
	},
	CommandsHeading: "명령",
}

var enHelp = HelpLabels{
	TryHeading: "What you can ask",
	Examples: []string{
		"Sort the photos in this folder by date",
		"Make a page with our shop hours and directions",
		"Add up this month's expenses by category",
		"Summarize what changed in this folder since yesterday",
	},
	KeysHeading: "Keys",
	KeyGroups: []HelpKeyGroup{
		{
			Title: "Writing a message",
			Rows: []HelpKeyRow{
				{Key: "Enter", Desc: "Send · while working, tell Biv now"},
				{Key: "Tab", Desc: "While working: save for next · Empty box: take newest back"},
				{Key: "Shift+Enter", Desc: "New line (also Ctrl+J, Alt+Enter)"},
				{Key: "Ctrl+V", Desc: "Paste text or a picture"},
				{Key: "Ctrl+Z", Desc: "Undo last edit or a draft cleared with Esc"},
			},
		},
		{
			Title: "Editing a longer message",
			Rows: []HelpKeyRow{
				{Key: "Home / Ctrl+A", Desc: "Go to start of line"},
				{Key: "End / Ctrl+E", Desc: "Go to end of line"},
				{Key: "Alt+← / Alt+→", Desc: "Move by word"},
				{Key: "↑ ↓", Desc: "Move up or down by line"},
				{Key: "Ctrl+K", Desc: "Delete to end of line"},
				{Key: "Ctrl+U", Desc: "Delete to start of line"},
				{Key: "Ctrl+W", Desc: "Delete a word (also Alt+Backspace)"},
			},
		},
		{
			Title: "Looking back",
			Rows: []HelpKeyRow{
				{Key: "↑ ↓", Desc: "Empty box: move through conversation"},
				{Key: "Alt+↑ / Alt+↓", Desc: "Jump between your own requests"},
				{Key: "Ctrl+O", Desc: "See details of the focused step"},
				{Key: "Ctrl+P", Desc: "Open the result"},
				{Key: "Ctrl+F", Desc: "Find words in this conversation"},
				{Key: "Ctrl+Y", Desc: "Copy the focused answer or request"},
				{Key: "Esc twice", Desc: "Empty box: go back or try last again"},
			},
		},
		{
			Title: "Conversations, stopping & screen",
			Rows: []HelpKeyRow{
				{Key: "Ctrl+R", Desc: "Open past conversations"},
				{Key: "Ctrl+N", Desc: "Start a new conversation"},
				{Key: "Esc", Desc: "Go back, cancel, or stop work", EscHint: true},
				{Key: "Ctrl+C twice", Desc: "Stop the work and leave Biv"},
				{Key: "Ctrl+L", Desc: "Redraw the screen if it looks broken"},
				{Key: "?", Desc: "Open this help on an empty box"},
			},
		},
	},
	MentionKey: HelpKeyRow{
		Key:  "@",
		Desc: "Type a few letters to pick a file or folder here",
	},
	SayHeading: "Things you can simply say",
	SayItems: []HelpSayRow{
		{Phrase: "What do you remember?", Desc: "See the list of what Biv remembers"},
		{Phrase: "Remember that I like tables", Desc: "Save a preference for Biv to keep"},
		{Phrase: "Forget that I like tables", Desc: "Forget one remembered note"},
		{Phrase: "Erase everything you remember", Desc: "Erase all remembered notes (asks first)"},
		{Phrase: "Use Claude for this conversation", Desc: "Choose a plan for this chat (same as /model)"},
	},
	CommandsHeading: "Commands",
}
