package parts

type GoBackLabels struct {
	Title, TinyTitle                            string
	Count                                       [2]string
	FilesStay, FilesStayShort                   string
	Empty                                       string
	RetryTitle, RetryBadge                      string
	EmptyRequest, PicturesOnlyRequest           string
	PicturesCount                               [2]string
	PicturesTextOnly                            [2]string
	MoreAbove, MoreBelow                        [2]string
	SendAgainAction, EditAction, TinyEditAction string
	MoveHint, CloseEsc                          string
	Status                                      string
	DoneEdit, DoneRetry                         string
}

var koGoBack = GoBackLabels{
	Title:               "이전 요청으로 돌아가기",
	TinyTitle:           "이전 요청",
	Count:               [2]string{"요청 %d개"},
	FilesStay:           "파일은 지금 상태 그대로 남아 있어요.",
	FilesStayShort:      "파일은 그대로 남아요",
	Empty:               "돌아갈 이전 요청이 아직 없어요.",
	RetryTitle:          "마지막 요청 다시 보내기",
	RetryBadge:          "바로 보내기",
	EmptyRequest:        "(내용 없는 요청)",
	PicturesOnlyRequest: "(사진만 보낸 요청)",
	PicturesCount:       [2]string{"사진 %d장"},
	PicturesTextOnly:    [2]string{"사진 %d장 (글만 돌아옴)"},
	MoreAbove:           [2]string{"위에 %d개 더 있어요"},
	MoreBelow:           [2]string{"아래에 %d개 더 있어요"},
	SendAgainAction:     "Enter 다시 보내기",
	EditAction:          "Enter 입력창으로 가져오기",
	TinyEditAction:      "Enter 가져오기",
	MoveHint:            "↑↓ 이동",
	CloseEsc:            "Esc 닫기",
	Status:              "이전 요청 선택",
	DoneEdit:            "이전 요청으로 돌아갔어요 · 파일은 그대로이고 이전 대화도 목록에 남아 있어요.",
	DoneRetry:           "마지막 요청을 다시 보냈어요 · 파일은 그대로이고 이전 대화도 목록에 남아 있어요.",
}

var enGoBack = GoBackLabels{
	Title:               "Go back to an earlier request",
	TinyTitle:           "Go back",
	Count:               [2]string{"%d request", "%d requests"},
	FilesStay:           "Your files stay just as they are.",
	FilesStayShort:      "Files stay as they are",
	Empty:               "No earlier requests to go back to yet.",
	RetryTitle:          "Try the last request again",
	RetryBadge:          "sends now",
	EmptyRequest:        "(Empty request)",
	PicturesOnlyRequest: "(Pictures only)",
	PicturesCount:       [2]string{"%d picture", "%d pictures"},
	PicturesTextOnly:    [2]string{"%d picture (text only)", "%d pictures (text only)"},
	MoreAbove:           [2]string{"%d more above"},
	MoreBelow:           [2]string{"%d more below"},
	SendAgainAction:     "Enter Send again",
	EditAction:          "Enter Put in box",
	TinyEditAction:      "Enter Put in box",
	MoveHint:            "↑↓ Move",
	CloseEsc:            "Esc Close",
	Status:              "Earlier requests",
	DoneEdit:            "Went back to that request · Files stay as they are; the earlier conversation is still in the list.",
	DoneRetry:           "Trying the last request again · Files stay as they are; the earlier conversation is still in the list.",
}
