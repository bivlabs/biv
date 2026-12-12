package present

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func TestKeepOnBranchNotice(t *testing.T) {
	for _, tc := range []struct {
		name  string
		span  core.TurnRange
		title phrase
		paths []string
	}{
		{"kept", core.TurnRange{Branch: "biv/page", Files: []string{"page"}, LeftOut: []string{"out"}}, keptOnBranch, []string{"page"}},
		{"refused", core.TurnRange{Branch: "biv/page", Notice: "nothing kept", LeftOut: []string{"page"}}, keepFailed, nil},
	} {
		for _, lang := range []struct {
			lang  Lang
			words phrases
		}{{English, en}, {Korean, ko}} {
			turn, _ := checked(t, lang.lang, journal(loopStart(), core.Event{Kind: "turn_range", TurnRange: &tc.span}, state(core.Completed)))
			i := slices.IndexFunc(turn.Items, func(item protocol.Item) bool { return item.Kind == protocol.ItemNotice })
			if i < 0 {
				t.Fatalf("%s/%s: no notice in %+v", tc.name, lang.lang, turn.Items)
			}
			item := turn.Items[i]
			if !reflect.DeepEqual(item.Display, lang.words[tc.title]) || !slices.Equal(item.Detail.Paths, tc.paths) ||
				item.Detail.Notice.Kind != "save_point" || !slices.Equal(item.Detail.Notice.LeftOut, tc.span.LeftOut) ||
				!strings.Contains(item.Text, tc.span.LeftOut[0]) || (tc.title == keptOnBranch) != strings.Contains(item.Text, "biv/page") {
				t.Fatalf("%s/%s: %+v", tc.name, lang.lang, item)
			}
		}
	}
}
