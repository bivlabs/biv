package protocol

import "testing"

func TestAnImportSaysWhatCameInAndWhatDidNot(t *testing.T) {
	for _, tc := range []struct {
		in   SessionImport
		want string
	}{
		{SessionImport{File: "old.jsonl", Messages: 47, DroppedProviderState: 2}, "imported old.jsonl · 47 messages · 2 provider records dropped"},
		{SessionImport{File: "a.jsonl", Messages: 1, DroppedProviderState: 1, OmittedImages: 1}, "imported a.jsonl · 1 message · 1 provider record dropped · 1 image not imported"},
		{SessionImport{File: "a.jsonl", OmittedImages: 3}, "imported a.jsonl · 0 messages · 3 images not imported"},
	} {
		if got := tc.in.Words(); got != tc.want {
			t.Errorf("%+v says %q, want %q", tc.in, got, tc.want)
		}
	}
}
