package parts

type MentionLabels struct {
	Title                        string
	FolderMark, FileMark         string
	Loading, TinyLoading         string
	EmptyQuery, EmptyMatch       string
	TinyEmpty                    string
	MoreAbove, MoreBelow         [2]string
	MoveHint, PickHint, CloseEsc string
	TinyPickHint                 string
}

type ClipboardLabels struct {
	CopiedAnswer  string
	CopiedRequest string
	CopyFailed    string
}

var koMention = MentionLabels{
	Title:        "파일·폴더 선택",
	FolderMark:   "폴더",
	FileMark:     "파일",
	Loading:      "이 폴더의 파일 목록을 살펴보는 중…",
	TinyLoading:  "파일 목록 불러오는 중…",
	EmptyQuery:   "이 폴더에 보여 줄 파일이나 폴더가 없어요.",
	EmptyMatch:   "“%s” 이름과 맞는 파일이나 폴더가 이 폴더에 없어요.",
	TinyEmpty:    "맞는 파일 없음",
	MoreAbove:    [2]string{"위에 %d개 더 있어요"},
	MoreBelow:    [2]string{"외 %d개 더 있어요"},
	MoveHint:     "↑↓ 이동",
	PickHint:     "Enter·Tab 넣기",
	CloseEsc:     "Esc 닫기",
	TinyPickHint: "Enter·Tab 넣기",
}

var enMention = MentionLabels{
	Title:        "Files and folders",
	FolderMark:   "folder",
	FileMark:     "file",
	Loading:      "Looking through files in this folder…",
	TinyLoading:  "Reading files…",
	EmptyQuery:   "No files or folders to pick in this folder.",
	EmptyMatch:   "No files or folders in this folder matched “%s”.",
	TinyEmpty:    "No matches",
	MoreAbove:    [2]string{"%d more above"},
	MoreBelow:    [2]string{"+%d more"},
	MoveHint:     "↑↓ Move",
	PickHint:     "Enter/Tab Insert",
	CloseEsc:     "Esc Close",
	TinyPickHint: "Enter/Tab Pick",
}

var koClipboard = ClipboardLabels{
	CopiedAnswer:  "Biv의 답변을 복사했어요.",
	CopiedRequest: "보낸 요청을 복사했어요.",
	CopyFailed:    "클립보드에 복사하지 못했어요.",
}

var enClipboard = ClipboardLabels{
	CopiedAnswer:  "Copied Biv's answer.",
	CopiedRequest: "Copied your request.",
	CopyFailed:    "Couldn't copy to the clipboard.",
}
