package modelroster

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

type Fact struct {
	Value  string `json:"value"`
	Source string `json:"source,omitempty"`
}

const (
	FactYes     = "yes"
	FactNo      = "no"
	FactUnknown = "unknown"
)

type Facts struct {
	Fast   Fact `json:"fast"`
	Deep   Fact `json:"deep"`
	Vision Fact `json:"vision"`
}

var curatedFacts = []struct {
	provider, word string
	fast, deep     bool
}{
	{"openai", "mini", true, false},
	{"anthropic", "haiku", true, false},
	{"anthropic", "opus", false, true},
}

func Capabilities(provider, model string, record json.RawMessage) Facts {
	unknown := Fact{Value: FactUnknown}
	facts := Facts{Fast: unknown, Deep: unknown, Vision: unknown}
	words := strings.FieldsFunc(strings.ToLower(model), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, row := range curatedFacts {
		if row.provider != provider || !slices.Contains(words, row.word) {
			continue
		}
		if row.fast {
			facts.Fast = Fact{Value: FactYes, Source: "curated"}
		}
		if row.deep {
			facts.Deep = Fact{Value: FactYes, Source: "curated"}
		}
	}
	var declared struct {
		Modalities *[]string `json:"input_modalities"`
	}
	if len(record) != 0 && json.Unmarshal(record, &declared) == nil && declared.Modalities != nil {
		facts.Vision = Fact{Value: FactNo, Source: "catalog"}
		if slices.Contains(*declared.Modalities, "image") {
			facts.Vision.Value = FactYes
		}
	}
	return facts
}

type Candidate struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Facts    Facts  `json:"facts"`
}

func (c Candidate) has(profile string) bool {
	switch profile {
	case "fast":
		return c.Facts.Fast.Value == FactYes
	case "deep":
		return c.Facts.Deep.Value == FactYes
	case "vision":
		return c.Facts.Vision.Value == FactYes
	}
	return false
}

func chooseProfile(profile, current string, candidates []Candidate) (Candidate, bool) {
	for _, same := range []bool{true, false} {
		for _, c := range candidates {
			if (c.Provider == current) == same && c.has(profile) {
				return c, true
			}
		}
	}
	return Candidate{}, false
}
