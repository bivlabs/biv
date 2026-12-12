package rpc

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestTypedAnswerField(t *testing.T) {
	f, _, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "end"}, nil
	}}}})
	keys := setupDecisionKeys(t, f, "typed")
	c := decisionPeer(t, f, keys.Task.Token)
	var faults []*p.Error
	for _, source := range []string{"", `,"input_source":"typed"`, `,"input_source":"pasted"`} {
		c.send(t, "answer", "question/answer", json.RawMessage(`{"request_key":"k","id":"missing","revision":1,"sha256":"d","answer":{"text":"violet"}`+source+"}"))
		reply := c.recv(t)
		if reply.Error == nil {
			t.Fatalf("%q: answered a missing question", source)
		}
		faults = append(faults, reply.Error)
	}
	if faults[0].Code == p.CodeInvalidParams || !reflect.DeepEqual(faults[0], faults[1]) || !reflect.DeepEqual(faults[0], faults[2]) {
		t.Fatalf("faults %+v %+v %+v", faults[0], faults[1], faults[2])
	}
}
