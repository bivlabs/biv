package present

import (
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

var stages = []string{"understand", "research", "plan", "build", "check", "result"}

func writeTool(name string) bool {
	return name == "write_file" || name == "append_file" || name == "edit_file"
}

func checkTool(name string) bool {
	return name == "run_command" || name == "read_file" || name == "process_read" || strings.HasPrefix(name, "browser_")
}

func quietPhrase(name string) (phrase, bool) {
	switch name {
	case "process_read":
		return programChecked, true
	case "search_web", "web_search":
		return lookingUp, true
	case "read_source", "read_page":
		return readingSource, true
	}
	return 0, false
}

func (p *Run) observeStage(e core.Event) {
	l := p.loop
	if l == nil {
		return
	}
	switch e.Kind {
	case "brief":
		p.enter("research", false)
	case "todo":
		if len(e.Todo) > 0 {
			p.work("plan", false)
		}
	case "research_read", "research_notice":
		p.work("research", true)
	case "file_write_finished":
		l.wrote = l.wrote || e.File != nil && e.File.Outcome == "applied"
	case "turn_undo":
		l.wrote = l.wrote || e.TurnUndo != nil && e.TurnUndo.Commit != ""
	case "turn_range":
		l.wrote = l.wrote || e.TurnRange != nil && len(e.TurnRange.Files) > 0
	case "tool_call_preview":
		if v := e.ToolPreview; v != nil && writeTool(v.Name) {
			p.work("build", true)
		}
	case "tool_started":
		if e.ToolCall == nil {
			return
		}
		name := e.ToolCall.Name
		l.askCall = ""
		if name == "ask_user" {
			l.askCall = e.ToolCall.ID
		}
		_, looksUp := quietPhrase(name)
		switch {
		case writeTool(name):
			p.work("build", true)
		case looksUp && name != "process_read":
			p.work("research", true)
		case l.wrote && checkTool(name):
			p.work("check", true)
		}
	case "message":
		if m := e.Message; m != nil && m.Role == provider.Assistant && m.Content != "" && len(m.ToolCalls) == 0 {
			p.work("result", true)
		}
	case "completion_verdict":
		if v := e.CompletionVerdict; v != nil && v.Repair {
			p.setStage("check", true)
		}
	}
}

func (p *Run) work(stage string, emit bool) {
	p.loop.worked |= 1 << slices.Index(stages, stage)
	p.enter(stage, emit)
}

func (p *Run) enter(stage string, emit bool) {
	if slices.Index(stages, stage) < slices.Index(stages, p.loop.plan.Stage) {
		stage = p.loop.plan.Stage
	}
	p.setStage(stage, emit)
}

func (p *Run) setStage(stage string, emit bool) {
	l := p.loop
	var skipped []string
	for i := 1; i < slices.Index(stages, stage); i++ {
		if l.worked&(1<<i) == 0 {
			skipped = append(skipped, stages[i])
		}
	}
	if l.plan.Stage == stage && slices.Equal(l.plan.Skipped, skipped) {
		return
	}
	l.plan.Stage, l.plan.Skipped = stage, skipped
	if !emit || !l.hasPlan {
		return
	}
	item := &p.turn.Items[l.index]
	item.Detail = &protocol.ItemDetail{Plan: new(l.plan)}
	p.itemChange(ItemUpdated, *item)
}
