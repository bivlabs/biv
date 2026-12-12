package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

type AAR struct {
	Intended       string `json:"intended"`
	Happened       string `json:"happened"`
	Why            string `json:"why"`
	SustainImprove string `json:"sustain_improve"`
}

type AARError struct {
	Detail  string
	Section string
	Check   string
}

func (e *AARError) Error() string { return "A1: aar_invalid: " + e.Detail }
func (e *AARError) Unwrap() error { return ErrInvalid }

func ParseReflectionExtraction(data []byte) ([]ExtractionItem, *AAR, error) {
	if len(data) > MaxProposalBytes {
		return nil, nil, ErrInvalid
	}
	keys := json.NewDecoder(bytes.NewReader(data))
	keys.UseNumber()
	if err := proposalKeys(keys); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	raw, found := envelope["aar"]
	if !found {
		items, err := ParseExtraction(data)
		return items, nil, err
	}
	delete(envelope, "aar")
	rest, err := json.Marshal(envelope)
	if err != nil {
		return nil, nil, err
	}
	items, err := ParseExtraction(rest)
	if err != nil {
		return items, nil, err
	}
	var aar *AAR
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&aar); err != nil {
		return items, nil, &AARError{Check: "decode", Detail: err.Error()}
	}
	if aar == nil {
		return items, nil, &AARError{Check: "decode", Detail: "aar requires an object"}
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sections); err != nil {
		return items, nil, &AARError{Check: "decode", Detail: err.Error()}
	}
	for _, section := range []struct{ name, text string }{
		{"intended", aar.Intended}, {"happened", aar.Happened}, {"why", aar.Why}, {"sustain_improve", aar.SustainImprove},
	} {
		check := ""
		switch {
		case strings.TrimSpace(section.text) == "":
			check = "empty"
		case len(section.text) > 1024:
			check = "too_long"
		case !utf8.Valid(sections[section.name]) || !utf8.ValidString(section.text):
			check = "invalid_utf8"
		case strings.ContainsRune(section.text, 0) || HasInvisible(section.text):
			check = "invisible"
		case HasCJK(section.text):
			check = "cjk"
		case SecretShaped(section.text):
			check = "secret"
		}
		if check != "" {
			return items, nil, &AARError{Section: section.name, Check: check,
				Detail: "each section requires 1..1024 bytes of English without secrets or hidden characters"}
		}
	}
	return items, aar, nil
}
