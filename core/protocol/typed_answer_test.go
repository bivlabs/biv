package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestQuestionAnswerInputSourceWire(t *testing.T) {
	legacy := `{"request_key":"k","id":"q","revision":3,"answer":{"text":"violet"},"sha256":"d"}`
	for _, tail := range []string{"", `,"input_source":"typed"`, `,"input_source":"pasted"`} {
		wire := legacy[:len(legacy)-1] + tail + "}"
		var q QuestionAnswerParams
		if err := json.Unmarshal([]byte(wire), &q); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(q)
		if err != nil || string(data) != wire {
			t.Fatalf("got %s, want %s, err=%v", data, wire, err)
		}
	}
	answer, _ := reflect.TypeFor[QuestionAnswerParams]().FieldByName("InputSource")
	turn, _ := reflect.TypeFor[TurnStartParams]().FieldByName("InputSource")
	if answer.Type != turn.Type || answer.Tag.Get("json") != turn.Tag.Get("json") || answer.Tag.Get("wirevalues") != turn.Tag.Get("wirevalues") {
		t.Fatalf("question/answer input_source %q differs from turn/start %q", answer.Tag, turn.Tag)
	}
}
