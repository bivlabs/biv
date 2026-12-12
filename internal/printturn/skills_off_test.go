package printturn

import (
	"encoding/json"
	"slices"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestTurnStartCarriesTheOptionsOnlyWhenGiven(t *testing.T) {
	plain := turnStart("th", Request{Text: "hi"})
	if plain.Options != nil {
		t.Fatalf("options without a list: %+v", plain.Options)
	}
	var wire map[string]json.RawMessage
	data, _ := json.Marshal(plain)
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire["options"]; ok {
		t.Fatalf("the bytes grew an options field: %s", data)
	}
	with := turnStart("th", Request{Text: "hi", Options: &p.TurnOptions{SkillsOff: []string{"pack/a", "pack/b"}}})
	if with.Options == nil || !slices.Equal(with.Options.SkillsOff, []string{"pack/a", "pack/b"}) || with.Thread != "th" || with.Text != "hi" || with.Attendance != p.Unattended {
		t.Fatalf("%+v", with)
	}
	data, _ = json.Marshal(with)
	if err := json.Unmarshal(data, &wire); err != nil || string(wire["options"]) != `{"skills_off":["pack/a","pack/b"]}` {
		t.Fatalf("%s %v", data, err)
	}
}
