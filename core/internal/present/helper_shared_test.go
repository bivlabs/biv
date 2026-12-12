package present

import (
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func TestHelperPagesJoinTheLeadsSourcesNotice(t *testing.T) {
	read := func(kind, address string) core.Event {
		return core.Event{Kind: kind, ResearchRead: &core.ResearchRead{URLs: []string{address}}}
	}
	alone := journal(loopStart(), read("research_read", "https://docs.example/a"), state(core.Failed))
	shared := journal(loopStart(), core.Event{Kind: "research_lent", ReadsLent: 18}, read("research_read", "https://docs.example/a"),
		read("research_shared", "https://cups.example/b"), read("research_shared", "https://docs.example/a"), state(core.Failed))
	notices := func(turn protocol.Turn) []protocol.Item {
		return slices.DeleteFunc(slices.Clone(turn.Items), func(i protocol.Item) bool { return i.Kind != protocol.ItemNotice })
	}
	for _, lang := range []Lang{English, Korean} {
		one, _ := checked(t, lang, alone)
		both, _ := checked(t, lang, shared)
		before, after := notices(one), notices(both)
		if len(one.Items) != len(both.Items) || len(before) != 1 || len(after) != 1 || after[0].Detail.Notice.Kind != "sources" ||
			!strings.Contains(after[0].Text, "cups.example") || after[0].Text == before[0].Text {
			t.Fatalf("%s: alone %+v, shared %+v", lang, one.Items, both.Items)
		}
	}
}
