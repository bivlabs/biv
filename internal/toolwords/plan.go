package toolwords

import "strings"

type PlanWords struct {
	Plan, Go, Stop bool
}

type planKind int

const (
	planFirst planKind = iota + 1
	planGo
	planStop
)

var planPhrases = planTable()

func ReadPlan(text string) PlanWords {
	var w PlanWords
	for _, clause := range clauses(text) {
		switch planPhrases[phraseKey(clause)] {
		case planFirst:
			w.Plan = true
		case planGo:
			w.Go = true
		case planStop:
			w.Stop = true
		}
	}
	said := 0
	for _, kind := range []bool{w.Plan, w.Go, w.Stop} {
		if kind {
			said++
		}
	}
	if said != 1 {
		return PlanWords{}
	}
	return w
}

func planTable() map[string]planKind {
	out := map[string]planKind{}
	add := func(kind planKind, forms ...[]string) {
		for _, list := range forms {
			for _, f := range list {
				key := strings.NewReplacer(" ", "", "'", "").Replace(f)
				if old, ok := out[key]; ok && old != kind {
					panic("toolwords: " + f + " says two things about planning")
				}
				out[key] = kind
			}
		}
	}
	koEnd := []string{"", "줘", "주세요", "줄래", "요"}
	add(planFirst,
		[]string{"plan this first", "plan it first", "plan that first", "plan first", "plan this out first", "plan it out first",
			"make a plan first", "make a plan", "just make a plan", "write a plan first", "give me a plan first", "just give me a plan",
			"show me the plan first", "tell me the plan first", "just tell me the plan", "just plan", "just plan it", "plan only",
			"let's plan first", "let's plan it first", "plan before building", "plan it before building", "plan before you build",
			"plan before you build it", "plan before changing anything", "don't build yet", "do not build yet", "don't build it yet",
			"do not build it yet", "don't build anything yet", "don't start building yet", "don't change anything yet",
			"do not change anything yet"},
		join(join([]string{"계획부터", "계획 먼저", "먼저 계획", "먼저 계획부터", "먼저 계획만", "계획만", "계획을 먼저", "먼저 계획을", "만들기 전에 계획부터"},
			[]string{"세워", "짜", "잡아", "만들어", "세워 봐", "짜 봐"}), koEnd),
		join([]string{"계획부터", "계획 먼저", "먼저 계획", "계획만"}, []string{"", "세우자", "짜자", "세워 보자"}),
		join([]string{"아직 만들지", "아직 만들지는", "아직 바꾸지"}, []string{"마", "마세요", "말아 줘", "말아 주세요", "말아요"}),
	)
	add(planGo,
		[]string{"build it", "build it now", "go ahead", "go ahead and build it", "start building", "start building it",
			"let's build it", "let's build", "build from the plan", "build it from the plan", "build from that plan", "build the plan",
			"go build it", "you can build it", "you can build it now", "proceed", "go", "let's go", "do it"},
		join([]string{"", "이제", "그럼", "그럼 이제", "계획대로", "이제 계획대로", "그 계획대로", "그대로", "이제 그대로"},
			[]string{"만들어", "만들어 줘", "만들어 주세요", "만들자", "만들어요", "시작해", "시작해 줘", "시작해 주세요", "시작하자",
				"진행해", "진행해 줘", "진행해 주세요", "진행하자", "만들기 시작해", "만들기 시작해 줘", "구현해", "구현해 줘",
				"구현해 주세요", "구현하자", "해 줘", "해 주세요"}),
	)
	add(planStop,
		[]string{"stop planning", "stop the planning", "no more planning", "quit planning", "leave planning", "end planning",
			"cancel planning", "cancel the plan", "forget the plan", "drop the plan", "skip the plan", "never mind the plan",
			"nevermind the plan", "don't build it", "do not build it", "don't build anything", "do not build anything"},
		join([]string{"계획", "계획은", "계획 세우기", "계획 세우는 건", "계획 짜기"},
			[]string{"그만", "그만해", "그만해 줘", "그만해요", "그만하자", "그만둘래", "취소", "취소해", "취소해 줘", "취소해 주세요",
				"됐어", "됐어요", "안 해도 돼", "필요 없어", "필요 없어요"}),
		[]string{"만들지 마", "만들지 마세요", "만들지 말아 줘", "안 만들래", "안 만들어도 돼"},
	)
	return out
}
