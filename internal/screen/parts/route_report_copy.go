package parts

type RouteReportLabels struct {
	PlanLowMoved, PlanLowMovedOnly         string
	PlanLowStopped, PlanLowStoppedPlain    string
	PlanStoppedMoved, PlanStoppedMovedOnly string
	PlanStoppedHalted                      string
	PlanStoppedHaltedPlain                 string
	SignedOutMoved, SignedOutMovedOnly     string
	SignedOutAsked, SignedOutModel         string
	SignedOutNone                          string
	BothStoppedAsked, BothStoppedPlain     string
	RetriedOnceOn, RetriedManyOn           string
	RetriedOn                              string
	RetriedOnce, RetriedMany, RetriedPlain string
	FallbackRan, FallbackStopped           string
	ChoiceWaitAt, ChoiceWait               string
	ChoiceUseOther, ChoiceSignIn           string
	ChoiceChangePlan, ChoiceTryLater       string
}

var koRouteReport = RouteReportLabels{
	PlanLowMoved:           "%s 구독의 남은 사용량이 적어서 %s 구독으로 진행했어요.",
	PlanLowMovedOnly:       "남은 사용량이 적어서 %s 구독으로 진행했어요.",
	PlanLowStopped:         "%s 구독의 남은 사용량이 적어서 이 작업을 시작하지 않았어요.",
	PlanLowStoppedPlain:    "구독의 남은 사용량이 적어서 이 작업을 시작하지 않았어요.",
	PlanStoppedMoved:       "%s 구독 사용량이 다 차서 %s 구독으로 이어서 진행했어요.",
	PlanStoppedMovedOnly:   "구독 사용량이 다 차서 %s 구독으로 이어서 진행했어요.",
	PlanStoppedHalted:      "%s 구독 사용량이 다 차서 작업을 멈췄어요.",
	PlanStoppedHaltedPlain: "구독 사용량이 다 차서 작업을 멈췄어요.",
	SignedOutMoved:         "%s 구독에 다시 로그인이 필요해 %s 구독으로 진행했어요.",
	SignedOutMovedOnly:     "다시 로그인이 필요해 %s 구독으로 진행했어요.",
	SignedOutAsked:         "%s 구독에 다시 로그인해야 이 작업을 진행할 수 있어요.",
	SignedOutModel:         "연결된 구독이 없어 %s 작업을 시작하지 못했어요.",
	SignedOutNone:          "연결된 구독이 없어 이 작업을 시작하지 못했어요.",
	BothStoppedAsked:       "두 구독의 사용량이 모두 다 차서 %s 요청을 시작하지 못했어요.",
	BothStoppedPlain:       "두 구독의 사용량이 모두 다 차서 이 요청을 시작하지 못했어요.",
	RetriedOnceOn:          "%s 구독에서 한 번 다시 시도했지만 작업을 끝내지 못했어요.",
	RetriedManyOn:          "%[1]s 구독에서 %[2]d번 다시 시도했지만 작업을 끝내지 못했어요.",
	RetriedOn:              "%s 구독에서 다시 시도했지만 작업을 끝내지 못했어요.",
	RetriedOnce:            "한 번 다시 시도했지만 작업을 끝내지 못했어요.",
	RetriedMany:            "%d번 다시 시도했지만 작업을 끝내지 못했어요.",
	RetriedPlain:           "다시 시도했지만 작업을 끝내지 못했어요.",
	FallbackRan:            "%s 구독으로 작업을 진행했어요.",
	FallbackStopped:        "구독 상태 때문에 이 작업을 끝내지 못했어요.",
	ChoiceWaitAt:           "%s에 사용량이 채워진 뒤 다시 시도해 보세요.",
	ChoiceWait:             "사용량이 다시 채워진 뒤 시도해 보세요.",
	ChoiceUseOther:         "다른 구독으로 이어 가 달라고 말씀해 주세요.",
	ChoiceSignIn:           "/login으로 구독에 다시 로그인해 주세요.",
	ChoiceChangePlan:       "구독 변경을 말씀하시면 공식 페이지를 안내해 드려요.",
	ChoiceTryLater:         "잠시 뒤에 다시 시도해 보세요.",
}

var enRouteReport = RouteReportLabels{
	PlanLowMoved:           "Your %s plan was running low, so Biv used %s instead.",
	PlanLowMovedOnly:       "Your other plan was running low, so Biv used %s instead.",
	PlanLowStopped:         "Your %s plan was running low, so Biv didn't start this work.",
	PlanLowStoppedPlain:    "Your plan was running low, so Biv didn't start this work.",
	PlanStoppedMoved:       "Your %s plan is used up, so Biv moved this work to %s.",
	PlanStoppedMovedOnly:   "Your plan is used up, so Biv moved this work to %s.",
	PlanStoppedHalted:      "Your %s plan is used up, so this work stopped.",
	PlanStoppedHaltedPlain: "Your plan is used up, so this work stopped.",
	SignedOutMoved:         "Your %s plan needs signing in again, so Biv used %s instead.",
	SignedOutMovedOnly:     "A plan needed signing in again, so Biv used %s instead.",
	SignedOutAsked:         "Your %s plan needs signing in again before Biv can run this.",
	SignedOutModel:         "No subscription is signed in, so Biv couldn't start with %s.",
	SignedOutNone:          "No subscription is signed in, so Biv couldn't start this work.",
	BothStoppedAsked:       "Both plans are used up, so Biv couldn't start on %s.",
	BothStoppedPlain:       "Both plans are used up, so Biv couldn't start this request.",
	RetriedOnceOn:          "Biv retried once on %s, but the work didn't finish.",
	RetriedManyOn:          "Biv retried %[2]d times on %[1]s, but the work didn't finish.",
	RetriedOn:              "Biv retried on %s, but the work didn't finish.",
	RetriedOnce:            "Biv retried once, but the work didn't finish.",
	RetriedMany:            "Biv retried %d times, but the work didn't finish.",
	RetriedPlain:           "Biv retried, but the work didn't finish.",
	FallbackRan:            "Biv ran this work on %s.",
	FallbackStopped:        "Biv couldn't finish this work on your current plan.",
	ChoiceWaitAt:           "Wait until usage resets at %s.",
	ChoiceWait:             "Wait until usage resets.",
	ChoiceUseOther:         "Ask Biv to continue on your other plan.",
	ChoiceSignIn:           "Sign in again with /login.",
	ChoiceChangePlan:       "Ask to change your plan for the official plan page.",
	ChoiceTryLater:         "Try again in a moment.",
}
