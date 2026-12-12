package core_test

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
)

func TestUnattendedReadsButCannotActPublicly(t *testing.T) {
	flow := core.UnattendedBrowserQA(t)
	if t.Failed() {
		return
	}
	body, err := json.MarshalIndent(flow, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	characterizationGolden(t, "unattended-browser/qa.json", append(body, '\n'))
}

func TestNonLoopBrowserOffers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reads int
		write bool
		exec  bool
	}{
		{"no-budget", 0, true, true},
		{"read", 4, false, false},
		{"local", 4, true, false},
		{"dev", 4, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := request(t)
			q.AllowWrite, q.AllowExec = tc.write, tc.exec
			selected := turnpolicy.Interactive(turnpolicy.Grants{Write: tc.write, Exec: tc.exec}, false, tc.reads)
			q.Browser, q.Research = selected.Browser, selected.Research
			body, err := json.Marshal(core.CharacterizationOffer(t, q))
			if err != nil {
				t.Fatal(err)
			}
			characterizationGolden(t, "non-loop-browser/"+tc.name+".json", append(body, '\n'))
		})
	}
}
