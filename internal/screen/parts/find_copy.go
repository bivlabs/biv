package parts

type FindLabels struct {
	Title, QueryLabel, Placeholder string
	CountPosition, NoMatchesShort  string
	EmptyHint, NoMatches           string
	WhoYou, WhoBiv, WhoStep        string
	WhoOther                       string
	MoreAbove, MoreBelow           [2]string
	MoveHint, OpenHint, BackEsc    string
	Status                         string
}

func (c FindLabels) WhoLabel(who string) string {
	switch who {
	case "you":
		return c.WhoYou
	case "biv":
		return c.WhoBiv
	case "step":
		return c.WhoStep
	default:
		return c.WhoOther
	}
}

var koFind = FindLabels{
	Title:          "대화에서 찾기",
	QueryLabel:     "찾을 말:",
	Placeholder:    "찾을 단어를 입력해 주세요",
	CountPosition:  "%d / %d",
	NoMatchesShort: "일치 없음",
	EmptyHint:      "이 대화에서 내가 보낸 요청, Biv의 답변, 작업 과정을 찾을 수 있어요.",
	NoMatches:      "이 대화에서 “%s”에 해당하는 내용을 찾지 못했어요.",
	WhoYou:         "나",
	WhoBiv:         "Biv",
	WhoStep:        "작업",
	WhoOther:       "대화",
	MoreAbove:      [2]string{"위에 %d곳 더 있어요"},
	MoreBelow:      [2]string{"아래에 %d곳 더 있어요"},
	MoveHint:       "↑↓ 이동",
	OpenHint:       "Enter 열기",
	BackEsc:        "Esc 돌아가기",
	Status:         "대화에서 찾기",
}

var enFind = FindLabels{
	Title:          "Find in conversation",
	QueryLabel:     "Find:",
	Placeholder:    "Type words to find",
	CountPosition:  "%d / %d",
	NoMatchesShort: "0 matches",
	EmptyHint:      "Search your requests, Biv's answers, and the steps Biv took in this conversation.",
	NoMatches:      "Nothing in this conversation matched “%s”.",
	WhoYou:         "You",
	WhoBiv:         "Biv",
	WhoStep:        "Step",
	WhoOther:       "Note",
	MoreAbove:      [2]string{"%d more above"},
	MoreBelow:      [2]string{"%d more below"},
	MoveHint:       "↑↓ Move",
	OpenHint:       "Enter Open",
	BackEsc:        "Esc Back",
	Status:         "Find in conversation",
}
