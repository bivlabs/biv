package present

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func commandText(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		if arg == "" || strings.ContainsAny(arg, `"'\\`) || strings.ContainsFunc(arg, unicode.IsSpace) {
			arg = strconv.Quote(arg)
		}
		parts[i] = arg
	}
	return strings.Join(parts, " ")
}

func callDetail(call provider.ToolCall) *protocol.ItemDetail {
	d := &protocol.ItemDetail{Tool: call.Name}
	var args struct {
		Argv  []string `json:"argv"`
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
	}
	if json.Unmarshal(call.Arguments, &args) == nil {
		d.Command = commandText(args.Argv)
		if args.Path != "" {
			d.Paths = append(d.Paths, args.Path)
		}
		d.Paths = append(d.Paths, args.Paths...)
	}
	return d
}

func toolPhrase(name string) phrase {
	switch name {
	case "read_file":
		return fileRead
	case "write_file", "append_file", "edit_file":
		return fileChange
	case "list_files", "find_files", "search":
		return fileSearch
	case "run_command":
		return program
	default:
		return otherTool
	}
}

type toolCall struct {
	receipt             core.Event
	index               int
	check               bool
	sequence            uint64
	output              strings.Builder
	lines               int
	size                int64
	rewrote             bool
	checking            bool
	browserAction       string
	drag                bool
	interpreterFile     string
	interpreterNotFound bool
	rename              *renameReply
}

func (p *Run) toolStarted(e core.Event) {
	call := e.ToolCall
	if call == nil {
		return
	}
	p.endPreview(call.ID)
	detail := callDetail(*call)
	d, kind := p.words[toolPhrase(call.Name)], p.itemKind(call.Name)
	checking := p.loop != nil && p.loop.plan.Stage == "check"
	var action string
	if p.loop != nil {
		k, ok := loopPhrase(call.Name)
		if computerDrag(*call) {
			k = screenDragged
		}
		switch {
		case ok:
			if checking {
				k = checkPhrase(k)
			}
			if k == pageOpened || k == pageUsed || k == pageLooked {
				var args struct{ Size, Action string }
				_ = json.Unmarshal(call.Arguments, &args)
				if call.Name == "browser_open" || call.Name == "browser_screenshot" && args.Size != "" {
					p.loop.browserSize = knownSize(args.Size)
				}
				p.loop.browserSeen = true
				detail.Check = &protocol.CheckDetail{Size: p.loop.browserSize, Again: p.loop.browserAgain, Kind: checkKind(args.Action)}
				action = args.Action
				d = browserWords(p.words, detail, action, nil)
			} else {
				d = p.stepWords(k, detail)
			}
		default:
			quiet, shown := quietPhrase(call.Name)
			if p.planPage(e.Sequence, *call) || !shown {
				return
			}
			d, kind = p.words[quiet], protocol.ItemNotice
		}
	}
	d.Done = ""
	if p.loop != nil && call.Name == "edit_file" {
		var edit struct{ Old, New *string }
		if json.Unmarshal(call.Arguments, &edit) == nil && edit.Old != nil && edit.New != nil {
			detail.Edit = &protocol.EditDetail{Old: *edit.Old, New: *edit.New}
		}
	}
	if p.loop != nil && call.Name == renameTool {
		d = renameStarted(p.words, *call, detail)
	}
	i := p.start(e.Sequence, protocol.Item{
		Kind: kind, State: protocol.ItemRunning, Detail: detail, Display: d,
	})
	p.callItems = append(p.callItems, i)
	p.tools[call.ID] = &toolCall{index: i, sequence: e.Sequence, checking: checking, browserAction: action, drag: computerDrag(*call)}
	if p.loop != nil && call.Name == "run_command" {
		var args struct{ Argv []string }
		if json.Unmarshal(call.Arguments, &args) == nil {
			p.tools[call.ID].check = core.IsCheckCommand(args.Argv)
		}
	}
	if p.loop != nil && call.Name == "write_file" {
		var args struct{ Content string }
		if json.Unmarshal(call.Arguments, &args) == nil && args.Content != "" {
			p.tools[call.ID].lines = strings.Count(strings.TrimRight(args.Content, "\n"), "\n") + 1
		}
	}
}

func (p *Run) commandFinished(e core.Event) {
	if e.Command == nil {
		return
	}
	r := e.Command.Receipt
	call := p.tools[r.ToolCallID]
	if p.loop != nil && core.IsCheckCommand(r.Argv) {
		confirmed := r.Outcome == "exited" && r.OutputState == "complete" && r.DroppedBytes == 0
		p.recordCheck(commandText(r.Argv), r.ExitCode, confirmed, r.ExitCode != nil && *r.ExitCode != 0)
	}
	if call == nil || e.Command.StartedSequence != 0 && e.Command.StartedSequence < call.sequence {
		return
	}
	delete(p.tools, r.ToolCallID)
	item := &p.turn.Items[call.index]
	if len(r.Argv) != 0 {
		item.Detail.Command = commandText(r.Argv)
	}
	if r.CWD != "" {
		item.Detail.Paths = []string{r.CWD}
	}
	if r.ExitCode != nil {
		item.Detail.ExitCode = new(*r.ExitCode)
	}
	item.Detail.Output = string(r.Output)
	if p.loop != nil && r.Interpreter != "" {
		file := interpreterFile(r.Argv)
		if r.Outcome == "exited" && r.ExitCode != nil && *r.ExitCode == 0 && file != "" {
			item.Detail.Interpreter, call.interpreterFile = r.Interpreter, file
		}
		call.interpreterNotFound = r.Outcome == "launch_failed" && r.Executable == ""
	}
	p.finishTool(call, r.Outcome != "exited" || r.ExitCode == nil || *r.ExitCode != 0)
}

func MadeResult(tool string) bool {
	switch tool {
	case "write_file", "edit_file", "append_file", "image_generation", "browser_open", "process_read":
		return true
	}
	return false
}

func (p *Run) toolResult(m *provider.Message) {
	call := p.tools[m.ToolCallID]
	if call == nil {
		return
	}
	delete(p.tools, m.ToolCallID)
	item := &p.turn.Items[call.index]
	d := item.Detail
	d.Output = m.Content
	if d.Tool == "run_command" {
		var result struct {
			ExitCode *int    `json:"exit_code"`
			Output   *string `json:"output"`
		}
		parsed := json.Unmarshal([]byte(m.Content), &result) == nil
		if call.check && parsed {
			p.recordCheck(d.Command, result.ExitCode, !m.IsError, m.IsError || result.ExitCode != nil && *result.ExitCode != 0)
		}
		if parsed && result.Output != nil {
			d.ExitCode, d.Output = result.ExitCode, *result.Output
			if m.IsError && d.Output == "" {
				d.Output = m.Content
			}
		}
	}
	bad := m.IsError || d.ExitCode != nil && *d.ExitCode != 0
	if p.loop != nil && d.Tool == renameTool {
		if call.rename = renameResult(m.Content, d); call.rename != nil {
			bad = call.rename.State == "partial"
		}
	}
	if !bad && p.loop != nil && p.Preview != nil && call.rename == nil {
		if kind := p.Preview(*item, call.receipt); kind != "" {
			item.Open = &protocol.ItemOpen{Kind: kind}
			if item.Detail != nil && MadeResult(item.Detail.Tool) {
				p.loop.open = kind
			}
		}
	}
	p.finishTool(call, bad)
}

func (p *Run) finishTool(call *toolCall, bad bool) {
	i := call.index
	item := &p.turn.Items[i]
	state := protocol.ItemCompleted
	item.Display = p.words[toolPhrase(item.Detail.Tool)]
	if p.loop != nil {
		item.Display = p.stepDone(call, item)
	}
	if bad {
		state = protocol.ItemFailed
		item.Display.Done = p.words[toolFailure].Done
		item.Display.Next = p.words[toolFailure].Next
		if p.loop != nil {
			k := calmFailure(item.Detail.Output)
			if call.interpreterNotFound {
				k = interpreterMissing
			}
			item.Display.Done, item.Display.Next = p.words[k].Done, ""
		}
		switch item.Detail.Tool {
		case "computer_apps", "computer_observe", "computer_act":
			if k, ok := desktopFailure(item.Detail.Output); ok {
				item.Display.Done, item.Display.Next = p.words[k].Done, p.words[k].Next
			}
		case "look_at_video":
			if k, ok := videoFailure(item.Detail.Output); ok {
				item.Display.Done, item.Display.Next = p.words[k].Done, ""
			}
		}
		if call.rename != nil {
			item.Display = renameDone(p.words, *call.rename, item.Detail)
		}
	}
	if call.checking && !bad && item.Detail.Tool == "run_command" {
		p.loop.tried = true
	}
	if item.Detail.Check == nil || bad {
		item.Display.Doing = ""
	}
	p.finish(i, state)
}

func desktopFailure(output string) (phrase, bool) {
	var record struct {
		Error string `json:"tool_error"`
	}
	if json.Unmarshal([]byte(output), &record) == nil && record.Error != "" {
		output = record.Error
	} else if _, reason, ok := strings.Cut(output, "\nTool error: "); ok {
		output = reason
	}
	switch strings.TrimPrefix(output, "-32001: ") {
	case "That window has closed.":
		return windowClosed, true
	case "That app is not running.":
		return appNotRunning, true
	case "Allow Accessibility access so Biv can use this Mac.":
		return accessMissing, true
	case "Allow Screen Recording so Biv can see the window.":
		return recordingMissing, true
	case "You stopped Biv. It will continue after your next message.":
		return skippedStopped, true
	case "Biv can't drag on this Mac yet, so nothing moved.":
		return dragUnavailable, true
	}
	return 0, false
}
