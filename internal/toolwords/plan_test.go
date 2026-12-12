package toolwords

import "testing"

func TestReadPlanSwitchesOnlyOnOneKindOfWholePhrase(t *testing.T) {
	plan, build, stop := PlanWords{Plan: true}, PlanWords{Go: true}, PlanWords{Stop: true}
	for text, want := range map[string]PlanWords{
		"plan this first":                        plan,
		"Plan this first: a todo app with login": plan,
		"Don't build yet, just plan.":            plan,
		"계획부터 세워 줘":                              plan,
		"먼저 계획만 세워 줘":                            plan,
		"일단 계획부터 세워 주세요":                         plan,
		"아직 만들지 마":                               plan,
		"now build it":                           build,
		"Looks good. Go ahead and build it.":     build,
		"이제 만들어 줘":                               build,
		"좋아, 계획대로 만들어 줘":                         build,
		"stop planning":                          stop,
		"never mind the plan, don't build it":    stop,
		"계획 그만":                                  stop,
		"계획은 됐어요":                                stop,
		"plan this first, then build it":         {},
		"계획부터 세워 줘. 이제 만들어 줘":                    {},
		"add a plan page":                        {},
		"build the plan view":                    {},
		"plan the database schema first":         {},
		"make a plan page for the app":           {},
		"계획 화면 만들어 줘":                            {},
		"계획표를 만들어 줘":                             {},
		"fix the bug":                            {},
		"":                                       {},
	} {
		if got := ReadPlan(text); got != want {
			t.Errorf("%q: got %+v, want %+v", text, got, want)
		}
	}
}
