package present

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/videolook"
	"github.com/bivlabs/biv/core/protocol"
)

func TestVideoLookRowsNameTheFileTheMomentsAndEachRefusal(t *testing.T) {
	tool := func(id string) core.Event {
		return core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: "look_at_video", Arguments: []byte(`{"path":"movies/clip.mov"}`)}}
	}
	result := func(id, content string, bad bool) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: content, IsError: bad}}
	}
	events := []core.Event{tool("ok"), result("ok", `{"path":"movies/clip.mov","moments":[{"at":"0:01.0"},{"at":"0:20.0"},{"at":"0:40.0"}]}`, false),
		tool("one"), result("one", `{"path":"movies/clip.mov","moments":[{"at":"0:00.2"}]}`, false)}
	kinds := []videolook.Kind{videolook.UnsupportedFormat, videolook.Damaged, videolook.Protected, videolook.NoVideo,
		videolook.OutsideClip, videolook.TooSlow, videolook.ReaderFailed, videolook.ReaderMissing}
	for i, kind := range kinds {
		id := strconv.Itoa(i)
		events = append(events, tool(id), result(id, "\nTool error: look_at_video "+string(kind)+": why", true))
	}
	for _, lang := range []Lang{English, Korean} {
		words := &en
		if lang == Korean {
			words = &ko
		}
		p := NewRun(lang, nil)
		for _, e := range journal(loopStart(), tool("running")) {
			p.Apply(e)
		}
		if len(p.turn.Items) == 0 {
			t.Fatalf("%s: no row while looking", lang)
		}
		running := p.turn.Items[len(p.turn.Items)-1]
		if running.Detail == nil || running.Detail.Tool != "look_at_video" || running.State != protocol.ItemRunning || running.Display.Doing != strings.Replace(words[videoLooked].Doing, "#1", "clip.mov", 1) {
			t.Fatalf("%s: the row while looking: %+v", lang, running.Display)
		}
		turn, _ := checked(t, lang, journal(append([]core.Event{loopStart()}, append(events, state(core.Completed))...)...))
		var steps []protocol.Item
		for _, item := range turn.Items {
			if item.Detail != nil && item.Detail.Tool == "look_at_video" {
				steps = append(steps, item)
			}
		}
		if len(steps) != 2+len(kinds) {
			t.Fatalf("%s: %d look rows", lang, len(steps))
		}
		for i, want := range []string{
			strings.NewReplacer("#1", "3", "#2", "clip.mov").Replace(words[videoLooked].Done),
			strings.NewReplacer("#1", "1", "#2", "clip.mov").Replace(words[videoLookedOne].Done),
		} {
			if steps[i].State != protocol.ItemCompleted || steps[i].Display.Done != want {
				t.Errorf("%s: the row when done: %+v", lang, steps[i].Display)
			}
		}
		for i, kind := range kinds {
			row := steps[i+2]
			k, ok := videoFailures[string(kind)]
			if !ok || row.State != protocol.ItemFailed || row.Display.Done != words[k].Done || row.Display.Next != "" {
				t.Errorf("%s %s: %+v", lang, kind, row.Display)
			}
		}
	}
}

func TestVideoWordsExistInBothLanguages(t *testing.T) {
	for _, words := range []*phrases{&en, &ko} {
		for _, look := range []protocol.Display{words[videoLooked], words[videoLookedOne]} {
			if look.Title == "" || !strings.Contains(look.Doing, "#1") || !strings.Contains(look.Done, "#1") || !strings.Contains(look.Done, "#2") {
				t.Fatalf("look words: %+v", look)
			}
		}
		for kind, k := range videoFailures {
			if words[k].Done == "" {
				t.Fatalf("no words for %s", kind)
			}
		}
	}
}
