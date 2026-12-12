package processes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestProcessJournalRetainsUnknownBytesAndFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "process.jsonl")
	line := `{"sequence":1,"process_id":"P1","kind":"future","data":"/wAB","native":{"integer":9007199254740993},"cursor":"opaque"}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	session, err := openSession(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.file.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, read := range []func(uint64) (View, <-chan struct{}, error){session.snapshot, session.batch} {
		view, _, err := read(0)
		if err != nil || len(view.Events) != 1 {
			t.Fatalf("replay failed: %+v %v", view, err)
		}
		raw, err := json.Marshal(view.Events[0])
		if err != nil || string(raw) != line {
			t.Fatalf("process payload changed: %s %v", raw, err)
		}
	}
}
