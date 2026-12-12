package present

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

var partStarted = time.Unix(900, 0).UTC()

func partChild(id, line string, state core.State) core.Run {
	return core.Run{ID: core.RunID(id), State: state, CreatedAt: partStarted, ParentRunID: "run1",
		TaskRequest: &core.TaskRequest{RequestID: id, Prompt: "model prompt " + id, Line: line}}
}

func partSpawn(run core.Run) core.Event {
	return core.Event{Kind: "task_spawned", TaskResult: &core.TaskResult{Run: run}}
}

func partAdopt(run core.Run, output string) core.Event {
	return core.Event{Kind: "task_result", TaskResult: &core.TaskResult{Run: run, Output: output}}
}

func partItems(turn protocol.Turn) []protocol.Item {
	var out []protocol.Item
	for _, i := range turn.Items {
		if i.Kind == protocol.ItemPart {
			out = append(out, i)
		}
	}
	return out
}

func TestPartsFollowStartOrderAndCarryResults(t *testing.T) {
	first, second := partChild("child-a", "Check the login page", core.Running), partChild("child-b", "", core.Running)
	doneA, doneB := first, second
	doneA.State, doneB.State = core.Completed, core.Completed
	events := journal(loopStart(), partSpawn(first), partSpawn(second),
		partAdopt(doneB, "found two problems"), partAdopt(doneA, "found three problems"), state(core.Completed))
	for _, lang := range []Lang{English, Korean} {
		turn, _ := checked(t, lang, events)
		parts := partItems(turn)
		if len(parts) != 2 || parts[0].ID != "run1:2" || parts[1].ID != "run1:3" {
			t.Fatalf("%s: parts %+v", lang, parts)
		}
		untitled := strings.Replace((map[Lang]*phrases{English: &en, Korean: &ko}[lang])[partUntitled].Title, "#1", "2", 1)
		if parts[0].Display.Title != "Check the login page" || parts[1].Display.Title != untitled {
			t.Fatalf("%s: titles %q %q", lang, parts[0].Display.Title, parts[1].Display.Title)
		}
		for k, want := range []string{"found three problems", "found two problems"} {
			p := parts[k]
			if p.State != protocol.ItemCompleted || p.Detail == nil || p.Detail.Output != want || p.Detail.Part == nil || !p.Detail.Part.Started.Equal(partStarted) {
				t.Fatalf("%s: part %d %+v", lang, k, p)
			}
		}
	}
}

func TestPartsFailedAndStoppedStates(t *testing.T) {
	failed := partChild("failed", "Build the page", core.Failed)
	failed.Failure = &core.RunFailure{Category: "deadline"}
	planOut := partChild("plan-out", "Check the menu", core.Failed)
	planOut.Failure = &core.RunFailure{Category: "rate_limit"}
	cancelled := partChild("cancelled", "Read the guide", core.Cancelled)
	open := partChild("open", "Try the form", core.Running)
	events := []core.Event{loopStart()}
	for _, run := range []core.Run{failed, planOut, cancelled, open} {
		spawned := run
		spawned.State, spawned.Failure = core.Running, nil
		events = append(events, partSpawn(spawned))
	}
	events = append(events, partAdopt(failed, ""), partAdopt(planOut, ""), partAdopt(cancelled, ""), state(core.Cancelled))
	turn, _ := checked(t, English, journal(events...))
	var got []protocol.ItemState
	for _, p := range partItems(turn) {
		got = append(got, p.State)
	}
	want := []protocol.ItemState{protocol.ItemFailed, protocol.ItemResultUnknown, protocol.ItemResultUnknown, protocol.ItemResultUnknown}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("states %v, want %v", got, want)
	}
}

func TestPartsOfTeamAndGraph(t *testing.T) {
	one, two := partChild("member-1", "Write the text", core.Running), partChild("member-2", "Draw the icon", core.Running)
	team := core.Event{Kind: "team_created", Team: &core.TeamReceipt{ID: "team", Members: []core.Run{one, two}}}
	graph := core.Event{Kind: "graph_submitted", Graph: &core.GraphView{ID: "g", Request: core.GraphRequest{Nodes: []core.GraphNode{
		{Task: core.TaskRequest{RequestID: "first", Line: "Gather the photos"}}, {Task: core.TaskRequest{RequestID: "second", Line: "Sort the photos"}, After: []string{"first"}}}},
		Nodes: []core.GraphNodeView{{ID: "first", TaskRequestID: "first", RunID: "node-1", State: core.GraphWaiting}, {ID: "second", TaskRequestID: "second", RunID: "node-2", State: core.GraphWaiting}}}}
	running := core.Event{Kind: "graph_progress", GraphProgress: &core.GraphProgress{GraphID: "g", NodeID: "first", RunID: "node-1", State: core.GraphRunning}}
	blocked := partChild("node-2", "Sort the photos", core.Cancelled)
	turn, _ := checked(t, English, journal(loopStart(), team, graph, running, partAdopt(blocked, ""), state(core.Completed)))
	parts := partItems(turn)
	var ids, titles []string
	for _, p := range parts {
		ids, titles = append(ids, string(p.ID)), append(titles, p.Display.Title)
	}
	if !reflect.DeepEqual(ids, []string{"run1:2", "run1:2.2", "run1:4", "run1:5"}) ||
		!reflect.DeepEqual(titles, []string{"Write the text", "Draw the icon", "Gather the photos", "Sort the photos"}) {
		t.Fatalf("ids %v titles %v", ids, titles)
	}
	if parts[2].State != protocol.ItemResultUnknown || parts[3].State != protocol.ItemResultUnknown || !parts[2].Detail.Part.Started.Equal(time.Unix(1003, 0).UTC()) {
		t.Fatalf("graph parts %+v", parts[2:])
	}
}

func TestPartLineKeepsOneBoundedLine(t *testing.T) {
	long := strings.Repeat("가", partLineMax+5)
	if got := partLine("  first line \nsecond"); got != "first line" {
		t.Fatalf("%q", got)
	}
	if got := partLine(long); utf8.RuneCountInString(got) != partLineMax || !strings.HasSuffix(got, "…") {
		t.Fatalf("%q", got)
	}
}

func TestPartsResumeWithoutDuplicates(t *testing.T) {
	child := partChild("child-a", "Check the login page", core.Running)
	done := child
	done.State = core.Completed
	events := journal(loopStart(), partSpawn(child), partAdopt(done, "ok"))
	kinds := func(string) protocol.ItemKind { return protocol.ItemTool }
	starts := ResumeItems("run1", ItemCursor{}, kinds)
	var first []protocol.ItemID
	for _, e := range events[:2] {
		starts.Apply(e, func(id protocol.ItemID, _ protocol.ItemKind) { first = append(first, id) })
	}
	data, err := json.Marshal(starts.Cursor())
	if err != nil {
		t.Fatal(err)
	}
	var cursor ItemCursor
	if err := json.Unmarshal(data, &cursor); err != nil {
		t.Fatal(err)
	}
	resumed := ResumeItems("run1", cursor, kinds)
	var again []protocol.ItemID
	resumed.Apply(events[2], func(id protocol.ItemID, _ protocol.ItemKind) { again = append(again, id) })
	if len(first) != 1 || first[0] != "run1:2" || len(again) != 0 {
		t.Fatalf("first %v, after resume %v", first, again)
	}
}

func TestPartsLeaveOtherRequestsUnchanged(t *testing.T) {
	child := partChild("child-a", "Check the login page", core.Running)
	done := child
	done.State = core.Completed
	with := journal(state(core.Running), partSpawn(child), partAdopt(done, "ok"), state(core.Completed))
	without := journal(state(core.Running), core.Event{Kind: "usage"}, core.Event{Kind: "usage"}, state(core.Completed))
	got, _, _ := Convert(English, with, nil)
	want, _, _ := Convert(English, without, nil)
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("non-loop turn changed:\n%s\n%s", gotJSON, wantJSON)
	}
}
