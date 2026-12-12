package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestThreadPathsIsAThreadsRequest(t *testing.T) {
	want := req("thread/paths", GroupThread, ThreadPathsParams{}, ThreadPathsResult{})
	if got, ok := Lookup(want.Name); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v; want %+v", got, ok, want)
	}
	for _, c := range []struct {
		value any
		wire  string
	}{
		{ThreadPathsParams{Thread: "t1", Query: ""}, `{"thread":"t1","query":""}`},
		{ThreadPathsParams{Thread: "t1", Query: "me", Limit: 4}, `{"thread":"t1","query":"me","limit":4}`},
		{ThreadPathsResult{Paths: []ThreadPath{{Path: "docs", Dir: true}, {Path: "menu.md"}}}, `{"paths":[{"path":"docs","dir":true},{"path":"menu.md"}]}`},
	} {
		data, err := json.Marshal(c.value)
		if err != nil || string(data) != c.wire {
			t.Fatalf("%s, %v; want %s", data, err, c.wire)
		}
	}
}
