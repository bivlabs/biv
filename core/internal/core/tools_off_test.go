package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

var toolsOffWriters = []string{"write_file", "append_file", "edit_file", "run_command", "process_start"}

func TestToolsOffChangesOffersOnlyReadingAndRefusesAForcedWrite(t *testing.T) {
	r := request(t)
	r.AllowWrite, r.AllowExec, r.MaxTurns = true, true, 3
	r.ToolsOff = &core.ToolsOff{Groups: []string{protocol.ToolGroupChanges}}
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if seen.record(in) == 1 {
			return leadCall("forced", "write_file", `{"path":"made.txt","content":"x"}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run := offerRun(t, e, r)
	calls := seen.of(run.ID)
	if run.State != core.Completed || len(calls) != 2 {
		t.Fatalf("%s after %d calls: %s", run.State, len(calls), run.Error)
	}
	for _, in := range calls {
		names := maskNames(in.Tools)
		if !slices.Contains(names, "read_file") || in.ImageGeneration ||
			slices.ContainsFunc(names, func(n string) bool { return slices.Contains(toolsOffWriters, n) }) {
			t.Fatalf("a request that only reads was offered %v (images %t)", names, in.ImageGeneration)
		}
	}
	result := calls[1].Messages[len(calls[1].Messages)-1]
	if result.Role != provider.ToolRole || result.ToolCallID != "forced" || !result.IsError {
		t.Fatalf("forced write was not refused: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(r.Workspace, "made.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused write made a file: %v", err)
	}
}

func TestToolsOffChangesKeepsTheLoopRecordTools(t *testing.T) {
	r := request(t)
	r.Loop, r.AllowWrite, r.AllowExec, r.MaxTurns = core.LoopRequest{Version: 1}, true, true, 3
	r.ToolsOff = &core.ToolsOff{Groups: []string{protocol.ToolGroupChanges}}
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if seen.record(in) == 1 {
			return leadCall("brief", "set_brief", `{"kind":"plan_only","scale":"small_change","goal":"plan the page","for_whom":"owner","done_when":["a plan"],"files_estimate":1}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run := offerRun(t, e, r)
	calls := seen.of(run.ID)
	if run.State != core.Completed || len(calls) != 2 {
		t.Fatalf("%s after %d calls: %s", run.State, len(calls), run.Error)
	}
	names := maskNames(calls[0].Tools)
	if !slices.Contains(names, "set_brief") || !slices.Contains(names, "set_todo") ||
		slices.ContainsFunc(names, func(n string) bool { return slices.Contains(toolsOffWriters, n) }) {
		t.Fatalf("a loop turn that only reads was offered %v", names)
	}
	if result := calls[1].Messages[len(calls[1].Messages)-1]; result.Role != provider.ToolRole || result.ToolCallID != "brief" || result.IsError {
		t.Fatalf("set_brief was refused: %+v", result)
	}
	if ev := runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.Brief != nil }); ev.Brief.Kind != looprules.PlanOnly {
		t.Fatalf("recorded brief %+v", ev.Brief)
	}
}

func TestToolsOffJustReadOffersExactlyTheReadingTools(t *testing.T) {
	offer := func(off *core.ToolsOff) []string {
		r := request(t)
		r.Mode, r.AllowWrite, r.AllowExec, r.Research, r.ToolsOff = "work", true, true, true, off
		r.Browser = &browser.Policy{Caller: "work", Modes: []string{"search", "fresh", "local"}, MaxReads: 2, Priority: "interactive"}
		var seen maskSeen
		e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			seen.record(in)
			return provider.Turn{Text: "done"}, nil
		}})
		run := offerRun(t, e, r)
		if calls := seen.of(run.ID); run.State == core.Completed && len(calls) == 1 {
			return maskNames(calls[0].Tools)
		}
		t.Fatalf("%s: %s", run.State, run.Error)
		return nil
	}
	all, kept := offer(nil), offer(&core.ToolsOff{Groups: []string{protocol.ToolGroupChanges}})
	if want := []string{"ask_user", "list_files", "process_read", "process_wait", "read_command_output", "read_evidence_manifest",
		"read_file", "read_input", "read_page", "read_source", "route_map", "search", "search_web"}; !slices.Equal(kept, want) {
		t.Fatalf("just read offered %q", kept)
	}
	left := slices.DeleteFunc(all, func(name string) bool { return slices.Contains(kept, name) })
	if want := []string{"append_file", "browser_find", "browser_open", "browser_screenshot", "browser_snapshot", "browser_text",
		"browser_wait", "edit_file", "observe_html", "process_cancel", "process_input", "process_start", "resolve_command",
		"run_command", "write_file"}; !slices.Equal(left, want) {
		t.Fatalf("just read left out %q", left)
	}
}

func TestToolsOffBrowserLeavesTheRestOfTheOffer(t *testing.T) {
	offer := func(off *core.ToolsOff) []string {
		r := searchRequest(t, provider.OAuth, "search")
		r.ToolsOff = off
		var seen maskSeen
		e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			seen.record(in)
			return provider.Turn{Text: "done"}, nil
		}})
		run := offerRun(t, e, r)
		if calls := seen.of(run.ID); run.State == core.Completed && len(calls) == 1 {
			return maskNames(calls[0].Tools)
		}
		t.Fatalf("%s: %s", run.State, run.Error)
		return nil
	}
	all, limited := offer(nil), offer(&core.ToolsOff{Groups: []string{protocol.ToolGroupBrowser}})
	if !slices.Contains(all, "search_web") || slices.Contains(limited, "search_web") || !slices.Contains(limited, "read_file") {
		t.Fatalf("unlimited %v, without the browser %v", all, limited)
	}
	for _, name := range limited {
		if !slices.Contains(all, name) {
			t.Fatalf("leaving the browser out offered %s", name)
		}
	}
}

func TestToolsOffNeverWidensAMask(t *testing.T) {
	for _, c := range []struct {
		mask *core.ToolMask
		want []string
	}{
		{&core.ToolMask{Tools: []string{"read_file", "write_file"}}, []string{"read_file"}},
		{&core.ToolMask{}, nil},
	} {
		r := request(t)
		r.AllowWrite, r.AllowExec = true, true
		r.ToolMask, r.ToolsOff = c.mask, &core.ToolsOff{Groups: []string{protocol.ToolGroupChanges, protocol.ToolGroupBrowser}}
		var seen maskSeen
		e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			seen.record(in)
			return provider.Turn{Text: "done"}, nil
		}})
		run := offerRun(t, e, r)
		calls := seen.of(run.ID)
		if run.State != core.Completed || len(calls) != 1 || !slices.Equal(maskNames(calls[0].Tools), c.want) ||
			calls[0].WebSearch != nil || calls[0].ImageGeneration {
			t.Fatalf("mask %v: %s, offered %v", c.mask.Tools, run.State, calls)
		}
	}
}

func TestToolsOffHelperInheritsIt(t *testing.T) {
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen.record(in)
		if len(in.Messages) == 1 && in.Messages[0].Content == "delegate" {
			return leadCall("spawn", "task_spawn", `{"request_id":"child","prompt":"read only","mode":"plan","max_turns":1,"timeout_seconds":5}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.Prompt, r.MaxTurns, r.MaxTasks, r.TaskTurns = "delegate", 4, 1, 2
	r.AllowWrite, r.AllowExec = true, true
	r.ToolsOff = &core.ToolsOff{Groups: []string{protocol.ToolGroupWeb, protocol.ToolGroupOutside}}
	parent := offerRun(t, e, r)
	children := slotChildren(e, parent.ID)
	if parent.State != core.Completed || len(children) != 1 {
		t.Fatalf("delegation: %s, %d children", parent.State, len(children))
	}
	child := children[0]
	if child.Request.ToolsOff == nil || !slices.Equal(child.Request.ToolsOff.Groups, r.ToolsOff.Groups) {
		t.Fatalf("child left out %+v", child.Request.ToolsOff)
	}
	calls := seen.of(child.ID)
	if len(calls) == 0 {
		t.Fatal("child made no model call")
	}
	for _, in := range calls {
		if in.WebSearch != nil || slices.ContainsFunc(maskNames(in.Tools), func(n string) bool {
			return n == "search_web" || n == "read_page" || n == "read_source"
		}) {
			t.Fatalf("child offered the web: %v", maskNames(in.Tools))
		}
	}
}

func TestToolsOffParseRefusesUnknownEmptyOrRepeatedGroups(t *testing.T) {
	r := request(t)
	for _, groups := range [][]string{nil, {}, {"nope"}, {protocol.ToolGroupWeb, protocol.ToolGroupWeb}, {"Changes"}} {
		r.ToolsOff = &core.ToolsOff{Groups: groups}
		if _, err := core.ParseRequest(r); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%v accepted: %v", groups, err)
		}
	}
	all := []string{protocol.ToolGroupChanges, protocol.ToolGroupBrowser, protocol.ToolGroupWeb, protocol.ToolGroupOutside}
	r.ToolsOff = &core.ToolsOff{Groups: all}
	parsed, err := core.ParseRequest(r)
	if err != nil || parsed.ToolsOff == nil || !slices.Equal(parsed.ToolsOff.Groups, all) {
		t.Fatalf("%+v %v", parsed.ToolsOff, err)
	}
	r.ToolsOff = nil
	if parsed, err := core.ParseRequest(r); err != nil || parsed.ToolsOff != nil {
		t.Fatalf("without groups: %+v %v", parsed.ToolsOff, err)
	}
}
