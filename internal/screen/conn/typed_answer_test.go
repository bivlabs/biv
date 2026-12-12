package conn

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestTypedAnswerSourceNeedsPairing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pairing bool
		want    string
	}{
		{"unpaired", false, ""},
		{"paired", true, `"typed"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cfg, dials, taskFile := eraseConfig(t, ctx, tc.pairing)
			open := make(chan opening, 1)
			go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
			e, _, _, _ := serveErase(t, ctx, cfg, dials)
			client := take(t, ctx, open)
			if client.err != nil {
				t.Fatal(client.err)
			}
			defer client.c.Close()
			done := make(chan error, 1)
			go func() {
				_, err := client.c.AnswerQuestion(ctx, p.QuestionAnswerParams{RequestKey: "k", ID: "q", Revision: 2, SHA256: "d",
					Answer: p.Answer{Text: "violet"}, InputSource: p.InputTyped})
				done <- err
			}()
			msg := e.read(t)
			var params map[string]json.RawMessage
			if msg.Method != "question/answer" || json.Unmarshal(msg.Params, &params) != nil {
				t.Fatalf("%s %s", msg.Method, msg.Params)
			}
			if got, sent := params["input_source"]; string(got) != tc.want || sent != (tc.want != "") {
				t.Fatalf("input_source %s sent=%t; want %q", got, sent, tc.want)
			}
			e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.QuestionResult{Question: p.Question{ID: "q"}})})
			if err := take(t, ctx, done); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPrivateValueTravelsApartFromTheAnswer(t *testing.T) {
	value := "pv" + rand.Text()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg, dials, taskFile := eraseConfig(t, ctx, true)
	open := make(chan opening, 1)
	go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
	e, _, _, _ := serveErase(t, ctx, cfg, dials)
	client := take(t, ctx, open)
	if client.err != nil {
		t.Fatal(client.err)
	}
	defer client.c.Close()
	done := make(chan error, 1)
	go func() {
		_, err := client.c.AnswerQuestion(ctx, p.QuestionAnswerParams{RequestKey: "k", ID: "q", Revision: 2, SHA256: "d", Private: value})
		done <- err
	}()
	msg := e.read(t)
	var sent map[string]json.RawMessage
	if msg.Method != "question/answer" || json.Unmarshal(msg.Params, &sent) != nil {
		t.Fatalf("%s", msg.Method)
	}
	want, _ := json.Marshal(value)
	if string(sent["private"]) != string(want) || string(sent["answer"]) != "{}" {
		t.Fatal("the value did not travel apart from the answer")
	}
	e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.QuestionResult{Question: p.Question{ID: "q"}})})
	if err := take(t, ctx, done); err != nil {
		t.Fatal(err)
	}
}
