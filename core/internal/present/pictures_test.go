package present

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestPersonsPicturesBecomeReferencesInOrder(t *testing.T) {
	first, second := strings.Repeat("b", 64), strings.Repeat("a", 64)
	pictures := []images.Ref{{ID: first, MediaType: "image/png"}, {ID: second, MediaType: "image/jpeg"}}
	events := journal(state(core.Running),
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: "Compare these.", Images: pictures}},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: "And this."}},
		state(core.Completed))
	turn, _ := checked(t, English, events)
	if len(turn.Items) != 2 {
		t.Fatalf("items %+v", turn.Items)
	}
	with, without := turn.Items[0], turn.Items[1]
	want := []protocol.BlobRef{protocol.BlobRef("blob:" + first), protocol.BlobRef("blob:" + second)}
	if with.Detail == nil || !slices.Equal(with.Detail.Blobs, want) {
		t.Fatalf("pictures %+v", with.Detail)
	}
	got, err := json.Marshal(without)
	if err != nil {
		t.Fatal(err)
	}
	before := fmt.Sprintf(`{"id":%q,"turn":"run1","kind":"message","state":"completed","role":"user","text":"And this.","display":{"title":"Your message"}}`, without.ID)
	if string(got) != before {
		t.Fatalf("bytes changed:\n%s\n%s", got, before)
	}
}
