package parts

type PlanChoiceLabels struct {
	Title        string
	Auto         string
	AutoHint     string
	ChatGPT      string
	Claude       string
	InEffect     string
	NotConnected string
	LastAnswered string
	Running      string
	Reading      string
	Keys         string
	Changed      string
	ChangedAuto  string
	Unchanged    string
	SignInNeeded string
	PlanStopped  string
	Unavailable  string
	Failed       string
	Connected    string
}

var koPlanChoice = PlanChoiceLabels{
	Title:        "이 대화에서 쓸 구독",
	Auto:         "Biv가 알아서 고르기 (추천)",
	AutoHint:     "하는 일에 맞춰 고르고, 한쪽이 부족하면 다른 쪽으로 이어 가요",
	ChatGPT:      "ChatGPT 구독",
	Claude:       "Claude 구독",
	InEffect:     "사용 중",
	NotConnected: "연결 안 됨 · Enter로 연결",
	LastAnswered: "마지막 답: %s",
	Running:      "진행 중인 작업은 그대로 두고, 다음 메시지부터 바뀌어요.",
	Reading:      "현재 설정을 확인하는 중…",
	Keys:         "Enter 고르기 · ↑↓ 이동 · Esc 닫기",
	Changed:      "다음 메시지부터 이 대화는 %s 구독으로 이어 갈게요.",
	ChangedAuto:  "다음 메시지부터 다시 Biv가 알맞은 구독을 골라요.",
	Unchanged:    "이 대화는 이미 그렇게 설정되어 있어요.",
	SignInNeeded: "%s 구독이 아직 연결되지 않았어요. /login으로 연결해 주세요.",
	PlanStopped:  "%s 구독 사용량을 거의 다 써서 그대로 둘게요.",
	Unavailable:  "자리를 비운 사이에 하는 작업에서는 바꿀 수 없어요.",
	Failed:       "구독을 바꾸지 못했어요. 다시 시도해 주세요.",
	Connected:    "%s 구독도 연결했어요. 일에 맞춰 Biv가 골라요 · 직접 고르려면 /model",
}

var enPlanChoice = PlanChoiceLabels{
	Title:        "Which plan answers this conversation",
	Auto:         "Let Biv choose (recommended)",
	AutoHint:     "Picks by the kind of work and switches when a plan runs low",
	ChatGPT:      "ChatGPT plan",
	Claude:       "Claude plan",
	InEffect:     "In use",
	NotConnected: "Not connected · Enter to sign in",
	LastAnswered: "Last reply: %s",
	Running:      "Current work stays as it is; this applies from your next message.",
	Reading:      "Checking current setting…",
	Keys:         "Enter Choose · ↑↓ Move · Esc Close",
	Changed:      "From your next message, %s answers this conversation.",
	ChangedAuto:  "From your next message, Biv chooses the plan again.",
	Unchanged:    "This conversation already uses that.",
	SignInNeeded: "%s isn't connected yet. Type /login to connect it.",
	PlanStopped:  "%s plan is nearly used up, so nothing changed.",
	Unavailable:  "Can't change the plan for work running while you're away.",
	Failed:       "Couldn't change the plan. Please try again.",
	Connected:    "%s connected too. Biv picks by task; use /model or ask to choose.",
}
