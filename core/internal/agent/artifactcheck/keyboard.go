package artifactcheck

import (
	"cmp"
	"slices"
)

type Keyboard struct {
	results map[string]bool
	needed  map[string]bool
}

type KeyboardOutcome struct {
	Target  string `json:"target"`
	Outcome string `json:"outcome"`
}

func (k *Keyboard) Changed() { k.results = nil }

func (k *Keyboard) Result(name string, pass bool) {
	if k.results == nil {
		k.results = map[string]bool{}
	}
	k.results[name] = pass
}

func (k *Keyboard) Activated(name, size string) {
	if size == "mobile" {
		return
	}
	if k.needed == nil {
		k.needed = map[string]bool{}
	}
	k.needed[name] = true
}

func (k Keyboard) Outcomes() []KeyboardOutcome {
	var out []KeyboardOutcome
	for name, pass := range k.results {
		outcome := "fail"
		if pass {
			outcome = "pass"
		}
		out = append(out, KeyboardOutcome{name, outcome})
	}
	for name := range k.needed {
		if _, tried := k.results[name]; !tried {
			out = append(out, KeyboardOutcome{name, "unchecked"})
		}
	}
	slices.SortFunc(out, func(a, b KeyboardOutcome) int {
		return cmp.Or(cmp.Compare(a.Outcome, b.Outcome), cmp.Compare(a.Target, b.Target))
	})
	return out
}
