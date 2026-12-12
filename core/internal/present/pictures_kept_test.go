package present

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func TestPicturesKeptNoticeAndSendCard(t *testing.T) {
	for _, tc := range []struct {
		lang  Lang
		words *phrases
		count int
		key   phrase
	}{
		{English, &en, 1, picturesKeptOne}, {English, &en, 3, picturesKeptMany},
		{Korean, &ko, 1, picturesKeptOne}, {Korean, &ko, 3, picturesKeptMany},
	} {
		turn, _ := checked(t, tc.lang, journal(state(core.Running),
			core.Event{Kind: "pictures_kept", PicturesKept: &protocol.PicturesKept{Count: tc.count}}, state(core.Completed)))
		var kept []protocol.Item
		for _, item := range turn.Items {
			if item.Detail != nil && item.Detail.PicturesKept != nil {
				kept = append(kept, item)
			}
		}
		want := strings.ReplaceAll(tc.words[tc.key].Done, "#1", strconv.Itoa(tc.count))
		if len(kept) != 1 || kept[0].Kind != protocol.ItemNotice || kept[0].State != protocol.ItemCompleted ||
			kept[0].Detail.PicturesKept.Count != tc.count || kept[0].Display.Done != want || tc.words[tc.key].Done == want {
			t.Fatalf("%s %d: %+v", tc.lang, tc.count, kept)
		}
	}
	r := core.ApprovalRequest{ID: "off", SHA256: strings.Repeat("cd", 32), Workspace: "/work",
		ToolCall: provider.ToolCall{ID: "off", Name: "pictures_local", Arguments: []byte(`{"local":false}`)},
		Danger:   &tools.Danger{Action: tools.Action{Class: tools.PicturesSend, Summary: "Send pictures to the model again", Sends: true}}}
	_, a := checked(t, English, journal(state(core.Running), core.Event{Kind: "approval_requested", Approval: &r}))
	if len(a) != 1 || a[0].Display.Title != en[picturesSendAsk].Title || a[0].Display.Next != en[picturesSendAsk].Next || a[0].Effect != protocol.EffectOutbound {
		t.Fatalf("card %+v", a)
	}
	if ko[picturesSendAsk].Title == "" || ko[picturesSendAsk].Next == "" || ko[picturesKeptOne].Done == "" || en[picturesKeptOne].Done == en[picturesKeptMany].Done {
		t.Fatal("a language has no words for the picture setting")
	}
}

func TestPicturesHeldNotice(t *testing.T) {
	for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
		turn, _ := checked(t, lang, journal(state(core.Running), core.Event{Kind: "pictures_held"}, state(core.Completed)))
		var held []protocol.Item
		for _, item := range turn.Items {
			if item.Kind == protocol.ItemNotice && item.Display.Done == words[picturesHeldEarlier].Done {
				held = append(held, item)
			}
		}
		if len(held) != 1 || held[0].State != protocol.ItemCompleted || held[0].Display.Done == "" {
			t.Fatalf("%s: %+v", lang, turn.Items)
		}
	}
}
