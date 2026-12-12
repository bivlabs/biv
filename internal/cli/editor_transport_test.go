package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func editorDocument() string {
	return fmt.Sprintf(`{"id":"E1","created_at":"2026-11-07T00:00:00Z",
"request":{"workspace":"/work","session_id":"S1","request_id":"start","expected_revision":3,"argv":["vi"],"cols":80,"rows":24,"timeout_seconds":60},
"process":{"id":"P1","owner":{"run_id":"editor-E1","session_id":"S1","workspace":"/work"},"request":{"request_id":"start","argv":["vi","/data/draft.txt"],"timeout_seconds":60,"pty":true,"cols":80,"rows":24},"state":"completed","exit_code":0,"sequence":7,"cols":80,"rows":24},
"text":"edited","content_sha256":"%x","discarded":false,"future":{"native":9007199254740993}}`, sha256.Sum256([]byte("edited")))
}

func TestEditorClientBindsAdmissionCandidateAndSaveScope(t *testing.T) {
	body := editorDocument()
	finishReceipt := `{"editor_id":"E1","request_id":"finish","draft":{"workspace":"/work","session_id":"S1","request_id":"core-deduplication-id","revision":4,"updated_at":"2026-11-07T00:00:01Z"},"future":9007199254740993}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/editors":
			var input protocol.EditorRequest
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.RequestID != "start" ||
				input.ExpectedRevision != 3 || input.Workspace != "/work" || input.SessionID != "S1" ||
				len(input.Argv) != 1 || input.Argv[0] != "vi" {
				t.Errorf("editor request changed: %+v %v", input, err)
			}
			sendJSON(t, w, body)
		case "GET /v1/editors/E1":
			sendJSON(t, w, body)
		case "POST /v1/editors/E1/finish":
			var input protocol.EditorFinish
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.RequestID != "finish" ||
				input.ExpectedRevision != 3 || input.ContentSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("edited"))) {
				t.Errorf("finish request changed: %+v %v", input, err)
			}
			sendJSON(t, w, finishReceipt)
		default:
			t.Errorf("unexpected editor request: %s %s", r.Method, r.URL)
		}
	})
	c := client.New(h.socket)
	key := protocol.DraftKey{Workspace: "/work", SessionID: "S1"}
	editor, err := c.StartEditor(bounded(t), protocol.EditorRequest{DraftKey: key, RequestID: "start",
		ExpectedRevision: 3, Argv: []string{"vi"}, Cols: 80, Rows: 24, Timeout: 60})
	if err != nil || editor.Text == nil || *editor.Text != "edited" || editor.Process.ID != "P1" {
		t.Fatalf("editor admission: %+v %v", editor, err)
	}
	raw, err := json.Marshal(editor)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, raw, body)
	editor, err = c.Editor(bounded(t), "E1")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := c.FinishEditor(bounded(t), editor.ID, key, protocol.EditorFinish{
		RequestID: "finish", ExpectedRevision: 3, ContentSHA256: editor.ContentSHA256})
	if err != nil || receipt.Draft.Revision != 4 {
		t.Fatalf("editor save: %+v %v", receipt, err)
	}
	raw, err = json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, raw, finishReceipt)
}

func TestEditorClientRejectsChangedCandidateAndProcessIdentity(t *testing.T) {
	base := editorDocument()
	for _, tc := range []struct{ old, replacement string }{
		{`"text":"edited"`, `"text":"changed"`},
		{`"run_id":"editor-E1"`, `"run_id":"other"`},
		{`"argv":["vi","/data/draft.txt"]`, `"argv":["sh","/data/draft.txt"]`},
		{`"argv":["vi","/data/draft.txt"]`, `"argv":[]`},
	} {
		h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
			sendJSON(t, w, strings.Replace(base, tc.old, tc.replacement, 1))
		})
		if _, err := client.New(h.socket).Editor(bounded(t), "E1"); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("unbound editor accepted: %v", err)
		}
	}
}

func TestProcessEventsRetainRawBytesAndOnlyAdvanceAppliedCursor(t *testing.T) {
	event := `{"process_id":"P1","sequence":5,"kind":"output","stream":"pty","data":"/wAbWzJK","future":9007199254740993}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/processes/P1/events" || r.URL.Query().Get("after") != "4" {
			t.Errorf("process cursor changed: %s", r.URL)
		}
		sendJSON(t, w, event)
	})
	c := client.New(h.socket)
	var captured protocol.ProcessEvent
	cursor, err := c.ProcessEvents(bounded(t), "P1", 4, func(e protocol.ProcessEvent) error {
		captured = e
		return nil
	})
	if err != nil || cursor != 5 || string(captured.Data) != string([]byte{0xff, 0, 0x1b, '[', '2', 'J'}) {
		t.Fatalf("process bytes or cursor changed: %x %d %v", captured.Data, cursor, err)
	}
	raw, err := json.Marshal(captured)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, raw, event)
	refused := errors.New("display failed")
	cursor, err = c.ProcessEvents(bounded(t), "P1", 4, func(protocol.ProcessEvent) error { return refused })
	if cursor != 4 || !errors.Is(err, refused) {
		t.Fatalf("unapplied process output advanced cursor: %d %v", cursor, err)
	}
}
