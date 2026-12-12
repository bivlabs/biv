package parts

type PlanChangeLabels struct {
	Title, TitleFallback string
	Body, BodyFallback   string
	CopyPrompt           string
	Copied, CopyFailed   string
	CopyKey, CopyAgain   string
	TinyCopy, TinyCopied string
}

var koPlanChange = PlanChangeLabels{
	Title:         "%s 구독 변경 안내",
	TitleFallback: "구독 변경 안내",
	Body:          "Biv는 구독을 직접 구매하거나 변경하지 않아요. %s 공식 페이지에서 직접 변경하실 수 있어요.",
	BodyFallback:  "Biv는 구독을 직접 구매하거나 변경하지 않아요. 구독 공식 페이지에서 직접 변경하실 수 있어요.",
	CopyPrompt:    "브라우저는 자동으로 열지 않아요. Enter로 주소를 복사해 브라우저에 붙여 넣어 주세요.",
	Copied:        "주소를 복사했어요. 브라우저 주소창에 붙여 넣어 주세요.",
	CopyFailed:    "자동으로 복사하지 못했어요. 아래 주소를 브라우저에서 직접 열어 주세요.",
	CopyKey:       "Enter 주소 복사",
	CopyAgain:     "Enter 다시 복사",
	TinyCopy:      "Enter 복사",
	TinyCopied:    "복사됨",
}

var enPlanChange = PlanChangeLabels{
	Title:         "Change your %s plan",
	TitleFallback: "Change your plan",
	Body:          "Biv doesn't buy or change plans for you. You can change it yourself on the %s plan page.",
	BodyFallback:  "Biv doesn't buy or change plans for you. You can change it yourself on your provider's plan page.",
	CopyPrompt:    "Biv won't open a browser for you. Press Enter to copy the address and paste it into your browser.",
	Copied:        "Address copied. Paste it into your browser.",
	CopyFailed:    "Couldn't copy automatically. Open the address below in your browser.",
	CopyKey:       "Enter Copy address",
	CopyAgain:     "Enter Copy again",
	TinyCopy:      "Enter Copy",
	TinyCopied:    "Copied",
}
