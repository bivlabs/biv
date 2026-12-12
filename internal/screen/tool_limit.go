package screen

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/toolwords"
)

func toolLimitOptions(m *Model, text string) (*p.TurnOptions, string, string) {
	once := toolwords.ReadOnce(text)
	text = once.Rest
	options, notice := skillsOffOptions(m)
	options = terminalPathOptions(m, options)
	limit := toolwords.Read(text)
	if limit.Unknown != "" {
		notice = toolLimitJoin(notice, m.words(`Biv has no tool called "`+limit.Unknown+`", so nothing was left out for it.`,
			`Biv에는 "`+limit.Unknown+`" 도구가 없어서 따로 제외하지 않았어요.`))
	}
	mode, modeLine := planModeFor(m, text)
	notice = toolLimitJoin(notice, modeLine)
	if !limit.None && len(limit.Off) == 0 && mode == "" && once.Instruction == "" {
		return options, toolLimitJoin(notice, onceLine(m, once)), text
	}
	var limited p.TurnOptions
	if options != nil {
		limited = *options
	}
	limited.Mode, limited.Instruction = mode, once.Instruction
	if limit.None || len(limit.Off) != 0 {
		limited.NoTools, limited.ToolsOff = limit.None, limit.Off
		if mode == p.TurnModePlan {
			limit.Off = slices.DeleteFunc(slices.Clone(limit.Off), func(g string) bool { return g == p.ToolGroupChanges })
		}
		notice = toolLimitJoin(notice, toolLimitLine(m, limit))
	}
	return &limited, toolLimitJoin(notice, onceLine(m, once)), text
}

func terminalPathOptions(m *Model, options *p.TurnOptions) *p.TurnOptions {
	if m.options.ExecutionPath == nil {
		return options
	}
	var with p.TurnOptions
	if options != nil {
		with = *options
	}
	path := *m.options.ExecutionPath
	with.ExecutionPath = &path
	return &with
}

func onceLine(m *Model, once toolwords.Once) string {
	switch {
	case once.TooLong:
		return m.words("The one-time note was too long to set apart, so Biv kept it as typed.",
			"이번 요청에만 따로 빼기에는 길어서 적어 주신 그대로 요청에 남겨 두었어요.")
	case once.Instruction != "":
		added := parts.FitText(once.Instruction, 44)
		return m.words("Added just for this request: "+added, "이번 요청에만 반영할게요: "+added)
	}
	return ""
}

func toolLimitLine(m *Model, limit toolwords.Limit) string {
	if limit.None {
		return m.words("Answering this request without tools.", "이번 요청은 도구 없이 답할게요.")
	}
	var line string
	var en, ko []string
	for _, group := range limit.Off {
		switch group {
		case p.ToolGroupChanges:
			line = m.words("Biv will only read this time and won't change anything.", "이번 요청은 읽기만 하고 아무것도 바꾸지 않을게요.")
		case p.ToolGroupBrowser:
			en, ko = append(en, "the browser"), append(ko, "브라우저")
		case p.ToolGroupWeb:
			en, ko = append(en, "the internet"), append(ko, "인터넷")
		case p.ToolGroupOutside:
			en, ko = append(en, "outside services"), append(ko, "외부 서비스")
		}
	}
	if len(en) != 0 {
		line = toolLimitJoin(line, m.words("Left out for this request: "+strings.Join(en, ", ")+".",
			"이번 요청에서는 "+strings.Join(ko, ", ")+" 없이 진행할게요."))
	}
	return line
}

func toolLimitJoin(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + " " + b
}

const planModeGoEn, planModeGoKo = "now build it", "이제 만들어 줘"

func init() {
	register(feature{name: "plan-mode", rank: 30, submitted: planModeSubmitted})
}

type planModeSlot struct {
	planning map[p.ThreadID]bool
}

func planModeOn(m *Model, thread p.ThreadID) bool {
	s := slot[planModeSlot](m)
	if on, known := s.planning[thread]; known {
		return on
	}
	on := false
	if path, err := planModePath(m, thread); err == nil {
		_, err = os.Stat(path)
		on = !errors.Is(err, fs.ErrNotExist)
	}
	if s.planning == nil {
		s.planning = map[p.ThreadID]bool{}
	}
	s.planning[thread] = on
	return on
}

func planModePath(m *Model, thread p.ThreadID) (string, error) {
	path, err := draftFile(m.options.DraftDir, thread)
	return path + ".plan", err
}

func planModeKeep(m *Model, thread p.ThreadID, on bool) {
	planModeOn(m, thread)
	slot[planModeSlot](m).planning[thread] = on
	data := ""
	if on {
		data = p.TurnModePlan
	}
	if path, err := planModePath(m, thread); err != nil || storeDraft(path, data) != nil {
		m.draftWarning()
	}
}

func planModeFor(m *Model, text string) (string, string) {
	words := toolwords.ReadPlan(text)
	switch planning := planModeOn(m, m.options.Thread); {
	case planning && words.Go:
		return p.TurnModeGo, m.words("Building from the plan now.", "세운 계획대로 만들기 시작할게요.")
	case planning && words.Stop:
		return "", m.words("Stopped planning. Nothing was built.", "계획을 멈췄어요. 아무것도 만들지 않았어요.")
	case planning:
		return p.TurnModePlan, ""
	case words.Plan:
		return p.TurnModePlan, m.words(`Planning only. Biv won't change anything until you say "`+planModeGoEn+`".`,
			`계획만 진행해요. "`+planModeGoKo+`"라고 하실 때까지 아무것도 바꾸지 않아요.`)
	}
	return "", ""
}

func planModeSubmitted(m *Model, r submitResult) tea.Cmd {
	if r.err != nil || r.start == nil {
		return nil
	}
	on := r.start.Options != nil && r.start.Options.Mode == p.TurnModePlan
	if on != planModeOn(m, r.start.Thread) {
		planModeKeep(m, r.start.Thread, on)
	}
	return nil
}
