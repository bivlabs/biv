package rpc

import (
	"encoding/json"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestInitializeAnswersNoFeature(t *testing.T) {
	f := newScreens(t)
	for _, offered := range [][]p.Feature{nil, p.Features, {"threads", "attendance", "future"}} {
		raw, err := json.Marshal(p.InitializeParams{Protocol: p.Version, Credential: f.token, Features: offered})
		if err != nil {
			t.Fatal(err)
		}
		_, _, reply := f.server.initialize(t.Context(), p.Message{ID: "init", Method: "session/initialize", Params: raw})
		var hello p.InitializeResult
		if reply.Error != nil || json.Unmarshal(reply.Result, &hello) != nil || hello.Features == nil || len(hello.Features) != 0 {
			t.Fatalf("offered %v: %s %v", offered, reply.Result, reply.Error)
		}
	}
}
