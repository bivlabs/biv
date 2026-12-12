package parts

type NextLabels struct {
	NextUp, WaitingTag                 string
	Untitled                           string
	MoreSaved                          [2]string
	WaitingFailed, WaitingStopped      [2]string
	WaitingNeedsAnswer, WaitingDefault [2]string
	HintKeyEnter, HintTellNow          string
	HintKeyTab, HintSaveNext           string
	HintEditLast                       string
	TinyHintNow, TinyHintNext          string
	TinyHintEditLast                   string
	TinyNextOne, TinyNextMany          string
	TinyWaiting                        [2]string
	Started                            string
	Restored                           [2]string
}

func (c NextLabels) WaitingMessage(reason string, count int) string {
	if reason == "" || count <= 0 {
		return ""
	}
	switch reason {
	case "failed":
		return formatCount(c.WaitingFailed, count)
	case "stopped":
		return formatCount(c.WaitingStopped, count)
	case "needs_answer":
		return formatCount(c.WaitingNeedsAnswer, count)
	default:
		return formatCount(c.WaitingDefault, count)
	}
}

var koNext = NextLabels{
	NextUp:             "다음에 할 일:",
	WaitingTag:         "대기 중:",
	Untitled:           "(내용 없는 요청)",
	MoreSaved:          [2]string{"외 %d건 더 대기 중"},
	WaitingFailed:      [2]string{"앞선 작업이 실패해 저장한 요청 %d건이 기다리고 있어요."},
	WaitingStopped:     [2]string{"작업을 멈춰 저장한 요청 %d건이 기다리고 있어요."},
	WaitingNeedsAnswer: [2]string{"답변을 기다리는 중이라 저장한 요청 %d건이 기다리고 있어요."},
	WaitingDefault:     [2]string{"저장한 요청 %d건이 자동으로 시작되지 않고 기다리고 있어요."},
	HintKeyEnter:       "Enter",
	HintTellNow:        "지금 방향 바꾸기",
	HintKeyTab:         "Tab",
	HintSaveNext:       "다음 요청으로 저장",
	HintEditLast:       "최근 저장한 요청 가져오기",
	TinyHintNow:        "지금",
	TinyHintNext:       "다음",
	TinyHintEditLast:   "저장 요청 편집",
	TinyNextOne:        "다음: %s",
	TinyNextMany:       "다음 (%d건): %s",
	TinyWaiting:        [2]string{"저장한 요청 %d건 대기 중"},
	Started:            "저장해 둔 다음 요청을 자동으로 시작했어요.",
	Restored:           [2]string{"저장해 둔 요청이 입력창에 돌아왔어요. 직접 보내 주세요.", "저장해 둔 요청 %d건이 입력창에 있어요. 직접 보내 주세요."},
}

var enNext = NextLabels{
	NextUp:             "Next up:",
	WaitingTag:         "Waiting:",
	Untitled:           "(Empty request)",
	MoreSaved:          [2]string{"+%d more saved"},
	WaitingFailed:      [2]string{"Saved request is waiting — the work failed.", "%d saved requests are waiting — the work failed."},
	WaitingStopped:     [2]string{"Saved request is waiting — the work was stopped.", "%d saved requests are waiting — the work was stopped."},
	WaitingNeedsAnswer: [2]string{"Saved request is waiting until you answer above.", "%d saved requests are waiting until you answer above."},
	WaitingDefault:     [2]string{"Saved request is waiting and won't start by itself.", "%d saved requests are waiting and won't start by themselves."},
	HintKeyEnter:       "Enter",
	HintTellNow:        "Tell Biv now",
	HintKeyTab:         "Tab",
	HintSaveNext:       "Save for next",
	HintEditLast:       "Edit the last saved request",
	TinyHintNow:        "Now",
	TinyHintNext:       "Next",
	TinyHintEditLast:   "Edit saved",
	TinyNextOne:        "Next: %s",
	TinyNextMany:       "Next (%d): %s",
	TinyWaiting:        [2]string{"%d saved request waiting", "%d saved requests waiting"},
	Started:            "Started your saved next request.",
	Restored:           [2]string{"Your saved request is back in the box — not sent yet.", "Your %d saved requests are back in the box — not sent."},
}
