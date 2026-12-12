package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func questionFixture(t *testing.T) (string, string) {
	t.Helper()
	spec := `{"title":"Format","prompt":"Choose an output","options":[{"id":"html","label":"HTML","description":"Keeps layout; needs a browser."}],"multi_select":false,"required":true,"native":{"integer":9007199254740993}}`
	bound := `{"run_id":"run_1","tool_call_id":"call_1","spec":` + spec + `}`
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(bound)))
	event := `{"sequence":3,"run_id":"run_1","kind":"question_requested","time":"2026-11-07T12:00:00Z","question":{"id":"question_1","tool_call_id":"call_1","spec":` +
		spec + `,"sha256":"` + hash + `"},"unknown_event":{"value":9007199254740993}}`
	return `{"id":"question_1","run_id":"run_1","state":"pending","requested":` + event + `,"unknown_record":true}`, hash
}

func TestQuestionsCLIExposesOriginalsAndSubmitsExactAnswer(t *testing.T) {
	raw, hash := questionFixture(t)
	want := protocol.QuestionAnswer{RequestID: "once", QuestionID: "question_1", RequestedSequence: 3,
		SHA256: hash, Choices: []string{"html"}, Text: "Include sources."}
	var receipt string
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/run_1/questions":
			sendJSON(t, w, "["+raw+"]")
		case "/v1/runs/run_1/answers":
			var got protocol.QuestionAnswer
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("answer differs: %+v %v", got, err)
			}
			body, err := json.Marshal(got)
			if err != nil {
				t.Error(err)
				return
			}
			receipt = `{"sequence":4,"run_id":"run_1","kind":"question_answered","time":"2026-11-07T12:00:01Z","answer":` +
				string(body) + `,"unknown":{"integer":9007199254740993}}`
			sendJSON(t, w, receipt)
		default:
			t.Errorf("unexpected operation: %s", r.URL)
			w.WriteHeader(404)
		}
	})
	output, err := h.run(bounded(t), "questions", "list", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, "["+raw+"]")
	output, err = h.run(bounded(t), "questions", "answer", "--request-id", "once", "--question", "question_1",
		"--sequence", "3", "--sha256", hash, "--choice", "html", "--text", want.Text, "run_1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, receipt)
}

func TestQuestionClientRejectsChangedDigestAndAnswer(t *testing.T) {
	raw, hash := questionFixture(t)
	for _, change := range []string{"question", "answer"} {
		t.Run(change, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if change == "question" {
					sendJSON(t, w, "["+strings.Replace(raw, `"Choose an output"`, `"Different question"`, 1)+"]")
					return
				}
				var input protocol.QuestionAnswer
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					return
				}
				input.Text = "changed by the core"
				body, err := json.Marshal(input)
				if err != nil {
					t.Error(err)
					return
				}
				sendJSON(t, w, `{"sequence":4,"run_id":"run_1","kind":"question_answered","time":"2026-11-07T12:00:01Z","answer":`+string(body)+`}`)
			})
			c := client.New(h.socket)
			var err error
			if change == "question" {
				_, err = c.Questions(bounded(t), "run_1")
			} else {
				_, err = c.AnswerQuestion(bounded(t), "run_1", protocol.QuestionAnswer{
					RequestID: "once", QuestionID: "question_1", RequestedSequence: 3, SHA256: hash, Text: "original"})
			}
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("changed %s accepted: %v", change, err)
			}
		})
	}
}
