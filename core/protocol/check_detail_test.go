package protocol

import (
	"encoding/json"
	"testing"
)

func TestCheckDetailKindIsAdditive(t *testing.T) {
	for _, tc := range []struct {
		detail CheckDetail
		want   string
	}{
		{CheckDetail{Size: "desktop", Again: true}, `{"size":"desktop","again":true}`},
		{CheckDetail{Size: "mobile", Kind: "keyboard"}, `{"size":"mobile","kind":"keyboard"}`},
		{CheckDetail{Size: "desktop", Kind: "keyboard", Missed: true}, `{"size":"desktop","kind":"keyboard","missed":true}`},
	} {
		data, err := json.Marshal(tc.detail)
		if err != nil || string(data) != tc.want {
			t.Fatalf("%+v: %s, %v", tc.detail, data, err)
		}
		var back CheckDetail
		if err := json.Unmarshal(data, &back); err != nil || back != tc.detail {
			t.Fatalf("round trip %+v: %v", back, err)
		}
	}
}
