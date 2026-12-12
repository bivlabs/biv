package present

import (
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func briefCheckQuestion(p *Run, spec core.QuestionSpec) (core.QuestionSpec, protocol.Display) {
	l, w := p.loop, p.words
	if l.plan.Goal == "" {
		return spec, protocol.Display{Title: spec.Title, Doing: spec.Prompt}
	}
	var lines, approach []string
	ways, chosen := l.briefWays, briefCheckChosen(p)
	switch {
	case ways.taken == "":
	case ways.label() == briefChosen:
		chosen = append([]string{ways.taken}, chosen...)
	default:
		approach = []string{ways.taken, ways.why}
	}
	for _, part := range []struct {
		label phrase
		items []string
	}{
		{briefMake, []string{l.plan.Goal}}, {briefFor, []string{l.plan.ForWhom}}, {briefDone, l.plan.DoneWhen},
		{briefApproach, approach}, {briefOthers, ways.others}, {briefTrials, ways.trialNote(w)},
		{briefLater, l.briefCheckLater}, {briefChosen, chosen}, {briefDecided, l.briefCheckDecided},
	} {
		var items []string
		for _, item := range part.items {
			if text := strings.Join(strings.Fields(item), " "); text != "" {
				items = append(items, text)
			}
		}
		if len(items) != 0 {
			lines = append(lines, w[part.label].Title+": "+strings.Join(items, " · "))
		}
	}
	spec.Title, spec.Prompt = w[briefCheckTitle].Title, strings.Join(lines, "\n")
	spec.Options = []core.QuestionOption{{ID: protocol.BriefConfirmChoice, Label: w[briefCheckYes].Title}}
	return spec, protocol.Display{Title: spec.Title, Doing: spec.Prompt}
}

type briefCheckWays struct {
	taken, why    string
	others        []string
	person, trial bool
}

func (w briefCheckWays) trialNote(words *phrases) []string {
	if !w.trial {
		return nil
	}
	return []string{words[briefTrials].Doing}
}

func (w *briefCheckWays) add(taken bool, approach, tradeOff string) {
	way := approach + " (" + tradeOff + ")"
	if taken {
		w.taken = way
	} else {
		w.others = append(w.others, way)
	}
}

func (w briefCheckWays) label() phrase {
	if w.person {
		return briefChosen
	}
	return briefApproach
}

func briefCheckChosen(p *Run) []string {
	var chosen []string
	for _, q := range p.questions {
		if q.Interview == 0 || q.Answer == nil {
			continue
		}
		var picked []string
		for _, c := range q.Choices {
			if !slices.Contains(q.Answer.Choices, c.ID) || slices.Contains(delegateLabels, c.Label) {
				continue
			}
			label := strings.TrimSpace(c.Label)
			for _, mark := range []string{"(Recommended)", "(추천)"} {
				label = strings.TrimSpace(strings.TrimSuffix(label, mark))
			}
			picked = append(picked, label)
		}
		if q.Answer.Text != "" {
			picked = append(picked, q.Answer.Text)
		}
		if len(picked) != 0 {
			chosen = append(chosen, q.Display.Title+": "+strings.Join(picked, ", "))
		}
	}
	return chosen
}
