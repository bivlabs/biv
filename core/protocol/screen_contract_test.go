package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestScreenPayloadRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  any
		wire string
	}{
		{"evidence", new(EvidenceDetail), `{"lines":[{"text":"ran","mark":"checked"},{"text":"skipped","mark":"unchecked"},{"text":"broken","mark":"failed"}]}`},
		{"open", new(ItemOpen), `{"kind":"page"}`},
		{"snapshot", new(Snapshot), `{
			"threads":[{"id":"t","workspace":"w","turns":2,"last_state":"waiting",
				"created_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z"}],
			"running":[{"id":"u","thread":"t","provider":"one","state":"waiting","display":{"title":""},
				"started_at":"0001-01-01T00:00:00Z","items":[{"id":"i","turn":"u","kind":"tool",
				"state":"completed","open":{"kind":"pdf"},"display":{"title":""}}]}],
			"approvals":[],"questions":[],"provider":"one",
			"computer":{"available":false,"active":false,"paused":false,"display":{"title":""}},
			"auth":[{"provider":"one","state":"signed_out","installed":true,"terms_accepted":true,"display":{"title":""}}],
			"quota":[{"provider":"one","window":"weekly","used_percent":0,"display":{"title":""}}]
		}`},
		{"terms", new(AuthLoginParams), `{"request_key":"k","provider":"one","accept_terms":true}`},
		{"cancel", new(AuthCancelParams), `{"request_key":"k","login":"transaction"}`},
		{"chunk", new(BlobUploadParams), `{"request_key":"k","thread":"t","type":"image/png","size":12,"sha256":"digest","offset":0,"data":"AAEC","last":false}`},
		{"partial", new(BlobUploadResult), `{"received":3}`},
		{"final", new(BlobUploadResult), `{"received":12,"ref":"blob:1"}`},
		{"preview", new(PreviewOpenParams), `{"item":"i"}`},
		{"initialize", new(InitializeResult), `{"features":[],"engine":{"version":"1"},"protocol":"biv/1","language":"ko"}`},
		{"set language", new(SettingsLanguageParams), `{"request_key":"k","language":"en"}`},
		{"updated language", new(SettingsUpdated), `{"seq":1,"language":"en"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.wire), tc.out); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(tc.out)
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal([]byte(tc.wire), &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(want, got) {
				t.Fatalf("round trip: %s; want %s (%v)", data, tc.wire, err)
			}
		})
	}
}

func TestAbsentScreenStateIsOmitted(t *testing.T) {
	for _, tc := range []struct {
		value any
		keys  []string
	}{
		{EvidenceDetail{}, []string{"lines"}},
		{Item{}, []string{"open"}},
		{Turn{}, []string{"provider"}},
		{Thread{}, []string{"last_state"}},
		{Snapshot{}, []string{"provider", "auth", "quota", "computer"}},
		{AuthState{}, []string{"installed", "terms_accepted"}},
		{AuthLoginParams{}, []string{"accept_terms"}},
		{InitializeResult{}, []string{"language"}},
	} {
		data, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, k := range tc.keys {
			if _, exists := fields[k]; exists {
				t.Errorf("%T unexpectedly includes %q: %s", tc.value, k, data)
			}
		}
	}
}

func TestScreenMethodSpecs(t *testing.T) {
	for _, want := range []Spec{
		req("auth/cancel", GroupAccount, AuthCancelParams{}, Empty{}),
		req("blob/upload", GroupSession, BlobUploadParams{}, BlobUploadResult{}),
		req("settings/language", GroupSession, SettingsLanguageParams{}, Empty{}),
		req("quota/usage", GroupAccount, UsageReadParams{}, UsageReadResult{}),
		req("thread/reminders", GroupThread, ThreadRemindersParams{}, ThreadRemindersResult{}),
		note("settings/updated", GroupSession, SettingsUpdated{}),
	} {
		got, ok := Lookup(want.Name)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v; want %+v", want.Name, got, want)
		}
	}
}
