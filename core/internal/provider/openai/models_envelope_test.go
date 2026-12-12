package openai

import (
	"encoding/json"
	"testing"
)

func TestAnEnvelopeWithoutTheSelectedEntryStaysWhole(t *testing.T) {
	for _, body := range []string{
		`{"models":[{"slug":"other"}],"unknown":1}`,
		`{"unknown":1}`,
		`{"models":{"slug":"fixture"}}`,
		`[{"slug":"fixture"}]`,
		`not json`,
	} {
		if got := selectedEnvelope(json.RawMessage(body), "fixture"); string(got) != body {
			t.Errorf("%s became %s", body, got)
		}
	}
}
