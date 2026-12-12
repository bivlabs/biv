package parts

type QuietLineLabels struct {
	RouteAsked      string
	RouteLimit      string
	RouteLimitShort string
	RouteDefault    string
	AccountExpired  string
}

var koQuietLines = QuietLineLabels{
	RouteAsked:      "요청하신 대로 %s 구독으로 바꿔서 이어 갈게요.",
	RouteLimit:      "이전 구독의 남은 사용량이 적어서 %s 구독으로 이어 갈게요.",
	RouteLimitShort: "남은 사용량이 적어서 %s 구독으로 이어 갈게요.",
	RouteDefault:    "이번 작업은 %s 구독으로 이어 갈게요.",
	AccountExpired:  "다시 로그인 필요",
}

var enQuietLines = QuietLineLabels{
	RouteAsked:      "Switched to your %s plan as asked.",
	RouteLimit:      "Switched to your %s plan because the other was running low.",
	RouteLimitShort: "Switched to %s — the other plan was running low.",
	RouteDefault:    "Continuing this work on your %s plan.",
	AccountExpired:  "Sign in again",
}
