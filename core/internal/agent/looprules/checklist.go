package looprules

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type Effect struct {
	Run      string `json:"run"`
	Sequence uint64 `json:"sequence"`
	Step     string `json:"step,omitempty"`
	Key      string `json:"key"`
	Unknown  bool   `json:"unknown,omitempty"`
}

type Decision struct {
	ID      string        `json:"id"`
	Source  string        `json:"source"`
	Text    string        `json:"text,omitempty"`
	Choices []string      `json:"choices,omitempty"`
	Ref     *ChecklistRef `json:"ref,omitempty"`
}

type ChecklistRef struct {
	Run      string `json:"run"`
	Sequence uint64 `json:"sequence"`
}

type Checklist struct {
	BriefRef     ChecklistRef `json:"brief_ref"`
	TodoSequence uint64       `json:"todo_sequence,omitempty"`
	Excerpted    bool         `json:"excerpted,omitempty"`
	Steps        []Todo       `json:"steps,omitempty"`
	Goal         string       `json:"goal"`
	GoalID       string       `json:"goal_id,omitempty"`
	DoneWhen     []string     `json:"done_when"`
	Done         []string     `json:"done_ids"`
	Remaining    []string     `json:"remaining_ids"`
	Held         []string     `json:"held_ids,omitempty"`
	Unanswered   []string     `json:"unanswered_ids"`
	Decisions    []Decision   `json:"decisions,omitempty"`
	Effects      []Effect     `json:"effects,omitempty"`
}

func (c Checklist) Capsule() ([]byte, error) {
	excerpt := func(text string, n int) string {
		if len(text) <= n {
			return text
		}
		c.Excerpted = true
		return strings.ToValidUTF8(text[:n], "") + "…"
	}
	c.Goal = excerpt(c.Goal, 1024)
	c.DoneWhen = slices.Clone(c.DoneWhen)
	for i, v := range c.DoneWhen {
		c.DoneWhen[i] = excerpt(v, 384)
	}
	c.Decisions = slices.Clone(c.Decisions)
	for i := range c.Decisions {
		c.Decisions[i].Text = excerpt(c.Decisions[i].Text, 384)
	}
	return json.Marshal(c)
}

func RemainingFromCut(b Brief, items []Todo, effects []Effect, answers map[string]Decision, open []string) Checklist {
	c := Checklist{Goal: b.Goal, GoalID: b.GoalID, DoneWhen: b.DoneWhen, Effects: effects,
		Unanswered: open, Done: []string{}, Remaining: []string{}}
	for _, choice := range b.Choices {
		if _, answered := answers[choice.ID]; !answered && choice.Provenance != "unresolved" {
			c.Decisions = append(c.Decisions, Decision{ID: choice.ID, Source: choice.Provenance, Text: choice.Reason})
		}
	}
	for _, a := range answers {
		c.Decisions = append(c.Decisions, a)
	}
	slices.SortFunc(c.Decisions, func(a, b Decision) int { return cmp.Compare(a.ID, b.ID) })
	for _, item := range items {
		switch {
		case item.Status == Dropped:
		case slices.ContainsFunc(effects, func(e Effect) bool {
			return (e.Step == item.ID || e.Step == "") && (e.Unknown || item.Status != Done)
		}):
			c.Held = append(c.Held, item.ID)
		case item.Status == Done:
			c.Done = append(c.Done, item.ID)
		default:
			c.Remaining = append(c.Remaining, item.ID)
		}
	}
	return c
}

func CheckTodoRevision(items []Todo, completed map[string]bool, revised string) error {
	for _, step := range items {
		if completed[step.ID] && (step.Status == Doing || step.Status == Pending) && revised != step.ID {
			return fmt.Errorf("step %q already completed; request an explicit revision or use a new step ID", step.ID)
		}
	}
	return nil
}
