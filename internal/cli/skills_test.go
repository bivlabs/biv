package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestSkillCLIInspectAndSubmitPreserveHashScopeAndUnknownFields(t *testing.T) {
	content := "한글 skill\nopaque body"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	body := fmt.Sprintf(`{"scope":"workspace","id":"sample","name":"Sample","description":"sample","path":"/work/.agents/skills/sample/SKILL.md","sha256":%q,"bytes":%d,"available":true,"content":%q,"future":{"native":9007199254740993}}`, hash, len(content), content)
	submitted := make(chan protocol.Request, 1)
	var skillReads atomic.Int32
	h := newHarnessAnswering(t, []string{"/v1/skills"}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/skills/workspace/sample":
			skillReads.Add(1)
			if r.URL.Query().Get("workspace") != "/work" {
				t.Errorf("workspace changed: %s", r.URL)
			}
			sendJSON(t, w, body)
		case r.Method == "GET" && r.URL.Path == "/v1/skills":
			skillReads.Add(1)
			sendJSON(t, w, "["+body+"]")
		case r.Method == "POST" && r.URL.Path == "/v1/runs":
			var input protocol.Request
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			submitted <- input
			sendJSON(t, w, `{"id":"R","state":"running","sequence":1}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	})
	output, err := h.run(bounded(t), "skills", "get", "--workspace", "/work", "--scope", "workspace", "sample")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, body)
	output, err = h.run(bounded(t), "skills", "list", "--workspace", "/work")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, "["+body+"]")
	_, err = h.run(bounded(t), "plan", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--prompt", "inspect", "--workspace", "/work", "--skill", "workspace/sample@"+hash, "--allow-exec=false", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	if got := skillReads.Load(); got != 3 {
		t.Fatalf("exact pin submission performed skill reads: got %d; want the two inspections and the offer's catalog", got)
	}
	select {
	case input := <-submitted:
		if len(input.Skills) != 1 || input.Skills[0] != (protocol.SkillRef{Scope: "workspace", ID: "sample", SHA256: hash}) ||
			input.AllowWrite || input.AllowExec {
			t.Fatalf("selected refs or grants changed: %+v", input)
		}
	default:
		t.Fatal("selected skill submission never reached core")
	}
}

func TestSkillClientRejectsChangedContentAndCrossScopeResponses(t *testing.T) {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("body")))
	for _, tc := range []struct {
		name, scope, hash, content string
	}{
		{"wrong scope", "user", hash, "body"},
		{"changed content", "workspace", hash, "changed"},
		{"invalid digest", "workspace", strings.Repeat("x", 64), "body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"scope":%q,"id":"sample","name":"sample","path":"/work/skill","sha256":%q,"bytes":%d,"available":true,"content":%q}`, tc.scope, tc.hash, len(tc.content), tc.content)
			h := newHarnessAnswering(t, []string{"/v1/skills"}, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, body) })
			_, err := client.New(h.socket).Skill(bounded(t), "/work", "workspace", "sample")
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("invalid document accepted: %v", err)
			}
		})
	}
}
