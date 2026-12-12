package present

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func renameCallEvent(id string) core.Event {
	return core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: renameTool,
		Arguments: []byte(`{"name":"fetchUser","new_name":"loadUser"}`)}}
}

func renameReplyEvent(t *testing.T, id string, reply map[string]any, bad bool) core.Event {
	t.Helper()
	if bad {
		reply["tool_error"] = "nothing was renamed"
	}
	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: string(data), IsError: bad}}
}

func renameWrites(id string, files []string) []core.Event {
	var events []core.Event
	for _, f := range files {
		events = append(events, core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{ToolCallID: id, Path: f, Outcome: "applied",
			Before: &evidence.Entry{Size: 10}, After: &evidence.Entry{Size: 2400}}})
	}
	return events
}

func renameItem(t *testing.T, lang Lang, events ...core.Event) protocol.Item {
	t.Helper()
	turn, _ := checked(t, lang, journal(append(append([]core.Event{loopStart()}, events...), state(core.Completed))...))
	for _, item := range turn.Items {
		if item.Detail != nil && item.Detail.Tool == renameTool {
			return item
		}
	}
	t.Fatalf("no rename row: %+v", turn.Items)
	return protocol.Item{}
}

func renameWant(words *phrases, k phrase, files int) string {
	return strings.NewReplacer("#1", "fetchUser", "#2", "loadUser", "#3", strconv.Itoa(files)).Replace(words[k].Done)
}

var renameLanguages = map[Lang]*phrases{English: &en, Korean: &ko}

func TestRenameRowNamesTheChangeAndItsFiles(t *testing.T) {
	for _, files := range [][]string{{"api/user.go"}, {"api/user.go", "api/user_test.go", "cmd/main.go"}} {
		k := renameMany
		if len(files) == 1 {
			k = renameOne
		}
		for lang, words := range renameLanguages {
			events := append([]core.Event{renameCallEvent("r")}, renameWrites("r", files)...)
			item := renameItem(t, lang, append(events, renameReplyEvent(t, "r",
				map[string]any{"state": "renamed", "files_changed": len(files), "files": files}, false))...)
			d := item.Detail
			if item.Kind != protocol.ItemTool || item.State != protocol.ItemCompleted || d.Edit == nil ||
				d.Edit.Old != "fetchUser" || d.Edit.New != "loadUser" || !slices.Equal(d.Paths, files) ||
				item.Display.Done != renameWant(words, k, len(files)) || item.Display.Title != words[k].Title || item.Display.Doing != "" {
				t.Fatalf("%s, %d files: %+v %+v", lang, len(files), item, d)
			}
		}
	}
}

func TestRenameThatChangedNothingIsACompletedRowWithNoFiles(t *testing.T) {
	for _, tc := range []struct {
		reply map[string]any
		bad   bool
		words phrase
	}{
		{map[string]any{"state": "not_found", "files": []string{}}, true, renameNotFound},
		{map[string]any{"state": "not_found", "fallback": "rename_by_text", "files": []string{}}, true, renameByText},
		{map[string]any{"state": "ambiguous", "files": []string{}, "declarations": []string{"a/user.go:3", "b/user.go:5"}}, true, renameAmbiguous},
		{map[string]any{"state": "refused", "files": []string{}, "reason": "protected"}, true, renameRefused},
		{map[string]any{"state": "renamed", "files": []string{}}, false, renameNothing},
	} {
		for lang, words := range renameLanguages {
			item := renameItem(t, lang, renameCallEvent("r"), renameReplyEvent(t, "r", tc.reply, tc.bad))
			if item.State != protocol.ItemCompleted || len(item.Detail.Paths) != 0 ||
				item.Display.Done != renameWant(words, tc.words, 0) || item.Display.Next != "" {
				t.Errorf("%s %v: %+v", lang, tc.reply, item)
			}
		}
	}
}

func TestRenameStoppedPartwayNamesTheFilesThatChanged(t *testing.T) {
	changed := []string{"api/user.go"}
	for lang, words := range renameLanguages {
		events := append([]core.Event{renameCallEvent("r")}, renameWrites("r", changed)...)
		item := renameItem(t, lang, append(events, renameReplyEvent(t, "r",
			map[string]any{"state": "partial", "files_changed": 1, "files": changed}, true))...)
		if item.State != protocol.ItemFailed || !slices.Equal(item.Detail.Paths, changed) ||
			item.Display.Done != renameWant(words, renamePartial, 1) || item.Display.Next != "" || item.Display.Doing != "" {
			t.Errorf("%s: %+v", lang, item)
		}
	}
}

func TestRenameRowOffersNoFileToOpen(t *testing.T) {
	files := []string{"api/user.go", "cmd/main.go"}
	p := NewRun(English, nil)
	p.Preview = func(protocol.Item, core.Event) string { return "text" }
	events := append([]core.Event{loopStart(), renameCallEvent("r")}, renameWrites("r", files)...)
	for _, e := range journal(append(events, renameReplyEvent(t, "r", map[string]any{"state": "renamed", "files": files}, false), state(core.Completed))...) {
		p.Apply(e)
	}
	for _, item := range p.turn.Items {
		if item.Detail != nil && item.Detail.Tool == renameTool {
			if item.Open != nil || !slices.Equal(item.Detail.Paths, files) {
				t.Fatalf("rename row: open=%+v paths=%v", item.Open, item.Detail.Paths)
			}
			return
		}
	}
	t.Fatalf("no rename row: %+v", p.turn.Items)
}

func TestUndoAfterARenameListsTheRenamedFiles(t *testing.T) {
	files := []string{"api/user.go", "api/user_test.go"}
	for lang := range renameLanguages {
		events := append([]core.Event{renameCallEvent("r")}, renameWrites("r", files)...)
		renamed := renameItem(t, lang, append(events, renameReplyEvent(t, "r", map[string]any{"state": "renamed", "files": files}, false))...)
		undo, _ := checked(t, lang, journal(loopStart(),
			core.Event{Kind: "turn_undo", TurnUndo: &core.TurnUndo{Target: "run1", Commit: "restored", Files: append([]string{"notes.md"}, files...)}},
			state(core.Completed)))
		var restored []string
		for _, item := range undo.Items {
			if item.Detail != nil && item.Detail.Notice != nil && item.Detail.Notice.Kind == "undo" {
				restored = item.Detail.Paths
			}
		}
		for _, f := range renamed.Detail.Paths {
			if !slices.Contains(restored, f) {
				t.Errorf("%s: undo restored %v, missing renamed %s", lang, restored, f)
			}
		}
	}
}

func TestRenameLeavesOtherStepsAsTheyWere(t *testing.T) {
	call := func(id, name, args string) core.Event {
		return core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: name, Arguments: []byte(args)}}
	}
	result := func(id, content string, bad bool) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: content, IsError: bad}}
	}
	before := []core.Event{
		call("e", "edit_file", `{"path":"a.go","old":"x := 1","new":"x := 2"}`),
		core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{ToolCallID: "e", Path: "a.go", Outcome: "applied", Before: &evidence.Entry{Size: 9}, After: &evidence.Entry{Size: 9}}},
		result("e", `{"path":"a.go"}`, false),
	}
	after := []core.Event{
		call("w", "write_file", `{"path":"b.go","content":"package b\n"}`), result("w", `{"path":"b.go"}`, false),
		call("c", "run_command", `{"argv":["go","test","./..."]}`), result("c", `{"exit_code":1,"output":"FAIL"}`, true),
		call("f", "read_file", `{"path":"a.go"}`), result("f", "x := 2", false),
		call("x", "browser_open", `{"url":"http://127.0.0.1/"}`), result("x", `{"tool_error":"no browser"}`, true),
	}
	rename := []core.Event{renameCallEvent("r"), renameReplyEvent(t, "r", map[string]any{"state": "ambiguous", "files": []string{}}, true)}
	for lang := range renameLanguages {
		others := func(events []core.Event) []string {
			turn, _ := checked(t, lang, journal(append(append([]core.Event{loopStart()}, events...), state(core.Completed))...))
			var encoded []string
			for _, item := range turn.Items {
				if item.Detail != nil && item.Detail.Tool == renameTool {
					continue
				}
				if d := item.Detail; d != nil && d.Tool == "edit_file" && (d.Edit == nil || *d.Edit != protocol.EditDetail{Old: "x := 1", New: "x := 2"}) {
					t.Errorf("%s: an edit's own change was replaced: %+v", lang, d.Edit)
				}
				item.ID = ""
				data, err := json.Marshal(item)
				if err != nil {
					t.Fatal(err)
				}
				encoded = append(encoded, string(data))
			}
			return encoded
		}
		plain := others(append(slices.Clone(before), after...))
		with := others(append(append(slices.Clone(before), rename...), after...))
		if !slices.Equal(plain, with) {
			t.Errorf("%s: a rename changed other steps:\n%v\n%v", lang, plain, with)
		}
	}
}
