package present

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/vcs"
	"github.com/bivlabs/biv/core/protocol"
)

func TestTrialNoticesCarryTheirWays(t *testing.T) {
	ways := briefWaysFixture("biv")
	ways.Trial = true
	child := core.Run{ID: "child", State: core.Running, TaskRequest: &core.TaskRequest{RequestID: "static", TrialOf: "static", OwnCopy: true}}
	events := journal(loopStart(), briefWaysEvents(ways)[1],
		core.Event{Kind: "task_spawned", TaskResult: &core.TaskResult{Run: child}},
		core.Event{Kind: "trial_opened", Text: "static"},
		core.Event{Kind: "trials_settled", Trials: &core.TrialsSettled{Way: "app", Combined: true, Moved: []vcs.Removed{{Branch: "biv/static"}, {Branch: "biv/sheet"}}}},
		core.Event{Kind: "trials_settled", Trials: &core.TrialsSettled{Way: "sheet"}})
	turn, _, _ := Convert(English, events, nil)
	var trials, opened, picks []protocol.Item
	for _, i := range turn.Items {
		switch d := i.Detail; {
		case d == nil:
		case i.Kind == protocol.ItemPart && d.Trial != nil:
			trials = append(trials, i)
		case i.Kind == protocol.ItemNotice && d.Trial != nil:
			opened = append(opened, i)
		case i.Kind == protocol.ItemNotice && d.TrialPick != nil:
			picks = append(picks, i)
		}
	}
	if len(trials) != 1 || trials[0].Detail.Trial.Way != "One static page" || trials[0].Detail.Trial.Opened {
		t.Fatalf("trial parts %+v", trials)
	}
	if len(opened) != 1 || *opened[0].Detail.Trial != (protocol.TrialDetail{Way: "One static page", Opened: true}) || opened[0].State != protocol.ItemCompleted {
		t.Fatalf("opened notices %+v", opened)
	}
	if len(picks) != 1 || *picks[0].Detail.TrialPick != (protocol.TrialPickDetail{Kept: "A small web app", PutAway: 2}) {
		t.Fatalf("pick receipts %+v", picks)
	}
}
