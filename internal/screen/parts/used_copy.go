package parts

type UsedLabels struct {
	Heading, EstimateNote            string
	Empty, TinyEmpty                 string
	NotMeasured, TinyNotMeasured     string
	Conversation, ThisWeek, LastWeek string
	SpanNone, SpanNotMeasured        string
	NoWeekly                         string
	Partial, TinyPartial             string
	AboutPercent, UnderOne           string
	Elsewhere                        string
}

var koUsed = UsedLabels{
	Heading:         "Biv 사용량 추정",
	EstimateNote:    "Biv가 쓴 양만 어림잡은 값이며 청구서가 아니에요.",
	Empty:           "아직 기록된 Biv 사용량이 없어요. 작업을 마치면 어림값을 보여 드려요.",
	TinyEmpty:       "아직 기록 없음",
	NotMeasured:     "구독 사용량을 비교할 수 없어 아직 어림값을 계산하지 못했어요.",
	TinyNotMeasured: "아직 측정 안 됨",
	Conversation:    "이번 대화",
	ThisWeek:        "이번 주",
	LastWeek:        "지난주",
	SpanNone:        "기록 없음",
	SpanNotMeasured: "측정 안 됨",
	NoWeekly:        "주간 수치 없음",
	Partial:         "일부만 측정됨 (%d건 중 %d건)",
	TinyPartial:     "일부",
	AboutPercent:    "약 %d%%",
	UnderOne:        "1% 미만",
	Elsewhere:       "같은 계정의 다른 곳에서 쓴 사용량은 제외했어요.",
}

var enUsed = UsedLabels{
	Heading:         "Estimated Biv use",
	EstimateNote:    "Estimates from Biv's own work only — not a bill.",
	Empty:           "No Biv work recorded yet. Estimates appear once a request finishes.",
	TinyEmpty:       "nothing recorded yet",
	NotMeasured:     "Plan readings couldn't be compared yet, so no estimate can be shown.",
	TinyNotMeasured: "not measured yet",
	Conversation:    "This conversation",
	ThisWeek:        "This week",
	LastWeek:        "Last week",
	SpanNone:        "no work",
	SpanNotMeasured: "not measured",
	NoWeekly:        "no weekly figure",
	Partial:         "partial (%d of %d)",
	TinyPartial:     "partial",
	AboutPercent:    "about %d%%",
	UnderOne:        "under 1%",
	Elsewhere:       "Other activity on this account was left out.",
}
