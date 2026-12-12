package parts

type MemoryListLabels struct {
	Title, Loading, LoadingShort              string
	Count, ForgottenCount                     [2]string
	EmptyTitle, EmptyBody                     string
	OriginSaid, OriginWorkedOut, OriginSeen   string
	OriginOther                               string
	ScopeUser, ScopeFolder                    string
	WhenRelevant, MayBeOutdated, Forgotten    string
	EvidenceLabel                             string
	MoreEvidence                              [2]string
	StaleNewerLabel, StaleNewerPlain          string
	StaleFileChanged, StaleFileChangedPlain   string
	StaleFileGone, StaleFileGonePlain         string
	UntitledNote                              string
	Today, Yesterday                          string
	MoreAbove, MoreBelow                      [2]string
	ActionChange, ActionForget                string
	ActionKeep, ActionBringBack               string
	MoveHint, ActionsHint                     string
	SwitchActionHint, RunActionHint           string
	CloseEsc, BackEsc                         string
	StatusList, StatusLoading                 string
	ForgotNotice                              string
	ForgotCascade                             [2]string
	BroughtBackNotice                         string
	BroughtBackCascade                        [2]string
	ChangeNotice, KeptNotice, UnavailableNote string
	Korean                                    bool
}

func (c MemoryListLabels) OriginLabel(origin string) string {
	switch origin {
	case "said":
		return c.OriginSaid
	case "worked_out":
		return c.OriginWorkedOut
	case "seen":
		return c.OriginSeen
	default:
		return c.OriginOther
	}
}

func (c MemoryListLabels) ScopeLabel(scope string) string {
	switch scope {
	case "user":
		return c.ScopeUser
	case "workspace":
		return c.ScopeFolder
	default:
		return ""
	}
}

func (c MemoryListLabels) ForgotSummary(cascaded int) string {
	if cascaded > 0 {
		return formatCount(c.ForgotCascade, cascaded)
	}
	return c.ForgotNotice
}

func (c MemoryListLabels) BroughtBackSummary(cascaded int) string {
	if cascaded > 0 {
		return formatCount(c.BroughtBackCascade, cascaded)
	}
	return c.BroughtBackNotice
}

type HandoffLabels struct {
	LastTime, NextWas string
}

var koMemoryList = MemoryListLabels{
	Title:                 "기억하고 있는 내용",
	Loading:               "기억하고 있는 내용을 불러오는 중…",
	LoadingShort:          "불러오는 중…",
	Count:                 [2]string{"%d개"},
	ForgottenCount:        [2]string{"잊음 %d개"},
	EmptyTitle:            "아직 따로 기억해 둔 내용이 없어요.",
	EmptyBody:             "대화 중에 원하는 방식이나 약속을 편하게 말씀해 주시면 다음부터 여기에 모아 두고 기억해요.",
	OriginSaid:            "직접 말함",
	OriginWorkedOut:       "Biv가 익힘",
	OriginSeen:            "폴더에서 확인",
	OriginOther:           "기억한 내용",
	ScopeUser:             "어디서나",
	ScopeFolder:           "이 폴더",
	WhenRelevant:          "필요할 때 참고",
	MayBeOutdated:         "오래됐을 수 있음",
	Forgotten:             "잊음",
	EvidenceLabel:         "이 말씀에서:",
	MoreEvidence:          [2]string{"외 %d건 더"},
	StaleNewerLabel:       "최근 기억:",
	StaleNewerPlain:       "최근에 반대되는 새 기억이 생겼어요.",
	StaleFileChanged:      "참고한 파일이 바뀌었어요:",
	StaleFileChangedPlain: "참고한 파일 내용이 바뀌었어요.",
	StaleFileGone:         "참고한 파일이 사라졌어요:",
	StaleFileGonePlain:    "참고한 파일이 이제 없어요.",
	UntitledNote:          "저장된 기억 (내용 없음)",
	Today:                 "오늘",
	Yesterday:             "어제",
	MoreAbove:             [2]string{"위에 %d개 더 있어요"},
	MoreBelow:             [2]string{"아래에 %d개 더 있어요"},
	ActionChange:          "바꾸기",
	ActionForget:          "잊기",
	ActionKeep:            "그대로 두기",
	ActionBringBack:       "다시 기억하기",
	MoveHint:              "↑↓ 이동",
	ActionsHint:           "Enter 관리",
	SwitchActionHint:      "←→ 선택",
	RunActionHint:         "Enter 실행",
	CloseEsc:              "Esc 닫기",
	BackEsc:               "Esc 돌아가기",
	StatusList:            "기억 목록",
	StatusLoading:         "기억 불러오는 중",
	ForgotNotice:          "이 기억을 잊었어요. 언제든 다시 기억하게 할 수 있어요.",
	ForgotCascade:         [2]string{"잊었어요 · 여기서 Biv가 익힌 습관 %d건도 이제 쓰지 않아요."},
	BroughtBackNotice:     "다시 기억하도록 되돌렸어요.",
	BroughtBackCascade:    [2]string{"다시 기억해요 · 여기서 Biv가 익힌 습관 %d건도 다시 써요."},
	ChangeNotice:          "바꿀 내용을 대화창에 편하게 말씀해 주세요.",
	KeptNotice:            "그대로 두었어요. 이 기억을 계속 참고할게요.",
	UnavailableNote:       "지금은 기억 목록을 불러오지 못했어요. 잠시 뒤 다시 열어 주세요.",
	Korean:                true,
}

var enMemoryList = MemoryListLabels{
	Title:                 "What Biv remembers",
	Loading:               "Reading what Biv remembers…",
	LoadingShort:          "Loading…",
	Count:                 [2]string{"%d note", "%d notes"},
	ForgottenCount:        [2]string{"%d forgotten"},
	EmptyTitle:            "Nothing remembered yet.",
	EmptyBody:             "Mention a preference or agreement in conversation and Biv will keep it here for you to review or change anytime.",
	OriginSaid:            "You said",
	OriginWorkedOut:       "Biv worked out",
	OriginSeen:            "Seen in folder",
	OriginOther:           "Remembered",
	ScopeUser:             "Everywhere",
	ScopeFolder:           "This folder",
	WhenRelevant:          "when relevant",
	MayBeOutdated:         "may be outdated",
	Forgotten:             "Forgotten",
	EvidenceLabel:         "From:",
	MoreEvidence:          [2]string{"+%d more"},
	StaleNewerLabel:       "Newer note:",
	StaleNewerPlain:       "A newer note says something different.",
	StaleFileChanged:      "Quoted file changed:",
	StaleFileChangedPlain: "The file this quotes has changed.",
	StaleFileGone:         "Quoted file is gone:",
	StaleFileGonePlain:    "The file this quotes is gone.",
	UntitledNote:          "Remembered note (no text)",
	Today:                 "Today",
	Yesterday:             "Yesterday",
	MoreAbove:             [2]string{"%d more above"},
	MoreBelow:             [2]string{"%d more below"},
	ActionChange:          "Change",
	ActionForget:          "Forget",
	ActionKeep:            "Keep",
	ActionBringBack:       "Bring back",
	MoveHint:              "↑↓ Move",
	ActionsHint:           "Enter Actions",
	SwitchActionHint:      "←→ Switch",
	RunActionHint:         "Enter Confirm",
	CloseEsc:              "Esc Close",
	BackEsc:               "Esc Back",
	StatusList:            "Remembered notes",
	StatusLoading:         "Reading notes",
	ForgotNotice:          "Forgotten. You can bring it back anytime.",
	ForgotCascade:         [2]string{"Forgotten · also set aside %d thing Biv had worked out from it.", "Forgotten · also set aside %d things Biv had worked out from it."},
	BroughtBackNotice:     "Brought back — Biv remembers this again.",
	BroughtBackCascade:    [2]string{"Brought back · also using %d thing Biv had worked out from it again.", "Brought back · also using %d things Biv had worked out from it again."},
	ChangeNotice:          "Say how you'd like to change it in the conversation.",
	KeptNotice:            "Kept as is — Biv will keep remembering this.",
	UnavailableNote:       "Couldn't read remembered notes right now. Please try again in a moment.",
	Korean:                false,
}
