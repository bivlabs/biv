package parts

type MovedFolderLabels struct {
	HeadingOne      string
	HeadingMany     string
	HeadingFallback string
	ContinueHint    string
	More            [2]string
	Untitled        string
	RowLabel        string
	TinySummary     [2]string
}

var koMovedFolder = MovedFolderLabels{
	HeadingOne:      "이전 폴더 %s에 있던 대화가 있어요",
	HeadingMany:     "이전 폴더 %s에 있던 대화가 있어요",
	HeadingFallback: "이전 폴더에 있던 대화가 있어요",
	ContinueHint:    "Ctrl+R로 여기서 이어 갈 수 있어요.",
	More:            [2]string{"외 %d개 더"},
	Untitled:        "이전 대화",
	RowLabel:        "이전 폴더:",
	TinySummary:     [2]string{"이전 폴더 대화 %d개"},
}

var enMovedFolder = MovedFolderLabels{
	HeadingOne:      "Earlier conversation from %s",
	HeadingMany:     "Earlier conversations from %s",
	HeadingFallback: "Earlier conversations from previous folders",
	ContinueHint:    "Press Ctrl+R to continue one here.",
	More:            [2]string{"+%d more"},
	Untitled:        "Earlier conversation",
	RowLabel:        "Moved from",
	TinySummary:     [2]string{"1 earlier conversation", "%d earlier conversations"},
}
