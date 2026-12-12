package screen

import (
	"cmp"
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/skillsoff"
	"github.com/bivlabs/biv/internal/toolwords"
	skillpack "github.com/bivlabs/biv/skills"
)

type PackSkill struct {
	ID, Name string
}

func init() {
	register(feature{name: "skills-ask", rank: 31, message: skillsAskMessage})
}

type skillsAskSlot struct {
	shown, titles []string
	thread        p.ThreadID
	after         p.ItemID
	on, printed   bool
}

type skillsAskReply struct {
	text   string
	skills []PackSkill
	err    error
}

func skillsAskSubmit(m *Model, text string) (tea.Cmd, bool) {
	ask := toolwords.ReadSkillAsk(text)
	if !ask.Asked || len(m.images) > 0 {
		return nil, false
	}
	if !ask.AboutBiv && (m.activeTurn() != nil || len(m.state.Order) > 0 || m.state.Threads[m.options.Thread].Turns > 0) {
		return nil, false
	}
	list := m.options.Skills
	if list == nil {
		m.notice = skillsAskUnread(m)
		return nil, true
	}
	workspace := skillsAskWorkspace(m)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		skills, err := list(ctx, workspace)
		return skillsAskReply{text: text, skills: skills, err: err}
	}, true
}

func skillsAskUnread(m *Model) string {
	return m.words("Couldn't read Biv's skills right now.", "지금은 Biv의 스킬 목록을 읽지 못했어요.")
}

func skillsAskMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(skillsAskReply)
	if !ok {
		return false, nil
	}
	if r.err != nil {
		m.notice = skillsAskUnread(m)
		return true, nil
	}
	if m.input.text == r.text {
		m.input, m.images = editor{}, nil
		m.changed()
	}
	var off []string
	if options, _ := skillsOffOptions(m); options != nil {
		off = options.SkillsOff
	}
	ids, titles := []string{}, []string{}
	ko := m.options.Language == "ko"
	for _, s := range r.skills {
		if !slices.Contains(off, "pack/"+s.ID) {
			ids, titles = append(ids, s.ID), append(titles, skillsAskTitle(s, ko))
		}
	}
	var after p.ItemID
	if n := len(m.state.Order); n > 0 {
		after = m.state.Order[n-1]
	}
	*slot[skillsAskSlot](m) = skillsAskSlot{shown: ids, titles: titles, thread: m.options.Thread, after: after, on: true}
	return true, m.commitFinished()
}

func skillsAskOpen(m *Model) bool {
	s := slot[skillsAskSlot](m)
	return s.on && s.thread == m.options.Thread
}

func skillsAskRows(m *Model, f parts.Frame, at int) []string {
	s := slot[skillsAskSlot](m)
	if !skillsAskOpen(m) || s.printed {
		return nil
	}
	if s.after != "" {
		if i := slices.Index(m.state.Order, s.after); i < 0 || i+1 != at {
			return nil
		}
	} else if at != 0 {
		return nil
	}
	return parts.SkillsAnswer(f, s.titles)
}

func skillsAskPrint(m *Model, at int) []string {
	rows := skillsAskRows(m, m.frame, at)
	if rows != nil {
		slot[skillsAskSlot](m).printed = true
	}
	return rows
}

func skillsOnlyFor(m *Model, text string) func(context.Context, *p.TurnOptions) (*p.TurnOptions, string) {
	said := toolwords.ReadSkillOnly(text)
	if said.Name == "" {
		return nil
	}
	list, workspace, ko := m.options.Skills, skillsAskWorkspace(m), m.options.Language == "ko"
	return func(ctx context.Context, options *p.TurnOptions) (*p.TurnOptions, string) {
		if said.Several {
			return options, skillsOnlySay(ko, "Only one skill can be picked at a time, so nothing was changed.",
				"한 요청에는 스킬을 하나만 고를 수 있어서 아무것도 바꾸지 않았어요.")
		}
		unread := skillsOnlySay(ko, "Couldn't read Biv's skills, so nothing was changed.",
			"Biv의 스킬 목록을 읽지 못해서 아무것도 바꾸지 않았어요.")
		if list == nil {
			return options, unread
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		listed, err := list(ctx, workspace)
		if err != nil {
			return options, unread
		}
		return skillsOnlyApply(said, listed, options, ko)
	}
}

func skillsOnlyApply(said toolwords.SkillOnly, listed []PackSkill, options *p.TurnOptions, ko bool) (*p.TurnOptions, string) {
	catalog := map[string]string{}
	for _, s := range listed {
		catalog[s.ID] = s.Name
	}
	found := skillpack.Find(said.Name, catalog)
	switch {
	case len(found) == 0 && !said.Marked:
		return options, ""
	case len(found) == 0:
		return options, skillsOnlySay(ko, `Biv has no skill called "`+said.Name+`", so nothing was changed.`,
			`Biv에는 "`+said.Name+`" 스킬이 없어서 아무것도 바꾸지 않았어요.`)
	case len(found) > 1:
		return options, skillsOnlySay(ko, `"`+said.Name+`" matches more than one skill, so nothing was changed.`,
			`"`+said.Name+`"에 맞는 스킬이 여럿이라 아무것도 바꾸지 않았어요.`)
	}
	var limited p.TurnOptions
	if options != nil {
		limited = *options
	}
	chosen := found[0]
	title := skillsAskTitle(PackSkill{ID: chosen, Name: catalog[chosen]}, ko)
	if slices.Contains(limited.SkillsOff, "pack/"+chosen) {
		return options, skillsOnlySay(ko, `The "`+title+`" skill is switched off, so nothing was changed.`,
			`"`+title+`" 스킬은 꺼 두셔서 아무것도 바꾸지 않았어요.`)
	}
	off := slices.Clone(limited.SkillsOff)
	for id := range catalog {
		if id != chosen {
			off = append(off, "pack/"+id)
		}
	}
	slices.Sort(off)
	if off = slices.Compact(off); len(off) > skillsoff.MaxSent {
		return options, skillsOnlySay(ko, "Too many skills to leave out at once, so nothing was changed.",
			"한 번에 뺄 스킬이 너무 많아서 아무것도 바꾸지 않았어요.")
	}
	limited.SkillsOff = off
	return &limited, skillsOnlySay(ko, `Using only the "`+title+`" skill this time.`, `이번 요청에는 "`+title+`" 스킬만 쓸게요.`)
}

func skillsAskTitle(s PackSkill, ko bool) string {
	if w, ok := skillpack.WordsFor(s.ID); ok {
		return skillsOnlySay(ko, w.En, w.Ko)
	}
	return cmp.Or(s.Name, s.ID)
}

func skillsOnlySay(ko bool, en, kor string) string {
	if ko {
		return kor
	}
	return en
}

func skillsAskWorkspace(m *Model) string {
	return cmp.Or(m.state.Threads[m.options.Thread].Workspace, m.options.Workspace)
}
