package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeAcceptsRequestsNotificationsAndResponses(t *testing.T) {
	for _, c := range []struct {
		line string
		kind MessageKind
	}{
		{`{"jsonrpc":"2.0","id":"r1","method":"thread/start","params":{"x":1}}`, KindRequest},
		{`{"jsonrpc":"2.0","method":"item/delta","params":{}}`, KindNotification},
		{`{"jsonrpc":"2.0","id":"r1","result":{}}` + "\r\n", KindResponse},
		{`{"jsonrpc":"2.0","id":"r1","result":null}`, KindResponse},
		{`{"jsonrpc":"2.0","id":"r1","error":{"code":-32001,"message":"gone","data":{"kind":"not_found"}}}`, KindResponse},
	} {
		m, err := Decode([]byte(c.line))
		if err != nil {
			t.Fatalf("%s: %v", c.line, err)
		}
		if m.Kind() != c.kind {
			t.Fatalf("%s: kind %v, want %v", c.line, m.Kind(), c.kind)
		}
	}
}

func TestDecodeRefusesWhatBivDoesNotAccept(t *testing.T) {
	for _, c := range []struct {
		name, line string
		code       int
	}{
		{"not json", `{"jsonrpc":`, CodeParse},
		{"batch", ` [{"jsonrpc":"2.0","method":"a"}]`, CodeInvalidRequest},
		{"old version", `{"jsonrpc":"1.0","method":"a"}`, CodeInvalidRequest},
		{"numeric id", `{"jsonrpc":"2.0","id":7,"method":"a"}`, CodeInvalidRequest},
		{"null id", `{"jsonrpc":"2.0","id":null,"result":{}}`, CodeInvalidRequest},
		{"empty id", `{"jsonrpc":"2.0","id":"","result":{}}`, CodeInvalidRequest},
		{"reserved method", `{"jsonrpc":"2.0","method":"rpc.discover"}`, CodeInvalidRequest},
		{"response without id", `{"jsonrpc":"2.0","result":{}}`, CodeInvalidRequest},
		{"result and error", `{"jsonrpc":"2.0","id":"r","result":{},"error":{"code":1,"message":"x"}}`, CodeInvalidRequest},
		{"neither result nor error", `{"jsonrpc":"2.0","id":"r"}`, CodeInvalidRequest},
		{"request with result", `{"jsonrpc":"2.0","id":"r","method":"a","result":{}}`, CodeInvalidRequest},
		{"too large", `{"jsonrpc":"2.0","method":"a","params":"` + strings.Repeat("x", MaxMessageBytes) + `"}`, CodeInvalidRequest},
	} {
		if _, err := Decode([]byte(c.line)); err == nil || err.Code != c.code {
			t.Fatalf("%s: got %v, want code %d", c.name, err, c.code)
		}
	}
}

func TestEncodeWritesOneLineThatDecodesBack(t *testing.T) {
	m := Message{ID: "r1", Method: "turn/start", Params: json.RawMessage(`{"text":"줄\n바꿈"}`)}
	line, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(line, []byte("\n")) != 1 || line[len(line)-1] != '\n' {
		t.Fatalf("not one line: %q", line)
	}
	back, derr := Decode(line)
	if derr != nil || back.ID != "r1" || back.Method != "turn/start" || back.JSONRPC != "2.0" {
		t.Fatalf("round trip: %+v %v", back, derr)
	}
	if _, err := Encode(Message{Method: "a", Params: json.RawMessage(`"` + strings.Repeat("x", MaxMessageBytes) + `"`)}); err == nil {
		t.Fatal("an oversized message was encoded")
	}
}

func TestCommonFeaturesKeepsTheEngineOrderOnce(t *testing.T) {
	got := CommonFeatures(
		[]Feature{"first", "second", "third"},
		[]Feature{"third", "first", "first", "future"},
	)
	if len(got) != 2 || got[0] != "first" || got[1] != "third" {
		t.Fatalf("common = %v", got)
	}
	if got := CommonFeatures(Features, []Feature{"future"}); got == nil || len(got) != 0 {
		t.Fatalf("common with an unknown feature = %#v; want an empty list", got)
	}
	data, err := json.Marshal(InitializeParams{Protocol: Version, Features: Features})
	if err != nil || !bytes.Contains(data, []byte(`"features":[]`)) {
		t.Fatalf("biv/1 offers %s, %v; want no feature", data, err)
	}
}
