package cli_test

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

const usageDocument = `{"observed_at":"2026-11-07T07:00:00Z","workspace":"/workspace","scope":"retained-core-journals","billing":"unmeasured","quota":"unmeasured","sources":[{"run_id":"R1","sequence":9007199254740993}],"groups":[{"provider":"openai","auth":"oauth","model":"fixture","purpose":"generation","attempts":2,"succeeded":1,"failed":0,"outcome_unknown":1,"usage_events":1,"tokens":{"total_input":{"value":0,"reported":1,"unreported":1},"ordinary_input":{"value":null,"reported":0,"unreported":2},"cache_read":{"value":null,"reported":0,"unreported":2},"cache_write":{"value":null,"reported":0,"unreported":2},"output":{"value":3,"reported":1,"unreported":1}}}],"future":{"n":9007199254740995}}`

const resourcesDocument = `{"observed_at":"2026-11-07T07:00:00Z","completed_at":"2026-11-07T07:00:01Z","hostname":"core-machine","workspace":"/workspace","os":"darwin","arch":"arm64","logical_cpus":18,"core_pid":7,"goroutines":3,"heap_bytes":1024,"go_system_bytes":4096,"memory_bytes":51539607552,"load_average":[1,2,3],"memory_pages":{"free":0},"page_bytes":16384,"disk":null,"errors":{"disk":"not observed"},"native":9007199254740993}`

func TestObservationCLIIsReadOnlyAndKeepsOriginalJSON(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Query().Get("workspace") != "/workspace" || r.URL.Query().Has("days") {
			t.Errorf("unexpected observation request: %s %s", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/v1/usage":
			sendJSON(t, w, usageDocument)
		case "/v1/resources":
			sendJSON(t, w, resourcesDocument)
		default:
			t.Errorf("unexpected operation: %s", r.URL)
			w.WriteHeader(404)
		}
	})
	for kind, doc := range map[string]string{"usage": usageDocument, "resources": resourcesDocument} {
		out, err := h.run(bounded(t), kind, "--workspace", "/workspace")
		if err != nil {
			t.Fatal(err)
		}
		equalJSON(t, out, doc)
	}
}

func TestUsageRejectsInventedOrMismatchedTotals(t *testing.T) {
	for _, doc := range []string{
		strings.Replace(usageDocument, `"workspace":"/workspace"`, `"workspace":"/other"`, 1),
		strings.Replace(usageDocument, `"value":null`, `"value":0`, 1),
		strings.Replace(usageDocument, `"unreported":1`, `"unreported":0`, 1),
		strings.Replace(usageDocument, `"outcome_unknown":1`, `"outcome_unknown":0`, 1),
		strings.Replace(usageDocument, `"sequence":9007199254740993`, `"sequence":0`, 1),
	} {
		h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, doc) })
		if _, err := client.New(h.socket).Usage(bounded(t), "/workspace", 0); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("invalid usage accepted: %v", err)
		}
	}
}

const usageConversation = `{"thread":"T1","workspace":"/workspace","title":"Fixture","turns":1,"measured":1,` +
	`"plan":[{"provider":"openai","window":"seven_day","estimated_used_percent":2.5,"turns":1}],` +
	`"tokens":{"output":{"value":3,"reported":2,"unreported":0}},"background":{},` +
	`"split":{"lead":{"output":{"value":2,"reported":1,"unreported":0}},"helpers":{"output":{"value":1,"reported":1,"unreported":0}},` +
	`"other":{},"total":{"output":{"value":3,"reported":2,"unreported":0}},"helper_runs":1}}`

func TestUsageDaysAndSplitReachTheScript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	doc := strings.Replace(usageDocument, `"future"`, `"conversations":[`+usageConversation+`],"more_conversations":2,"future"`, 1)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/usage" || r.URL.Query().Get("days") != "7" {
			t.Errorf("unexpected usage request: %s", r.URL)
		}
		sendJSON(t, w, doc)
	})
	out, err := h.run(bounded(t), "usage", "--workspace", "/workspace", "--days", "7")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, out, doc)
	for _, bad := range []string{
		strings.Replace(doc, `"helper_runs":1`, `"helper_runs":-1`, 1),
		strings.Replace(doc, `"helpers":{"output":{"value":1,"reported":1`, `"helpers":{"output":{"value":1,"reported":0`, 1),
		strings.Replace(doc, `"thread":"T1"`, `"thread":""`, 1),
		strings.Replace(doc, `"more_conversations":2`, `"more_conversations":-1`, 1),
	} {
		h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, bad) })
		if _, err := client.New(h.socket).Usage(bounded(t), "/workspace", 7); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("invalid usage split accepted: %v", err)
		}
	}
}

func TestResourceScopeAndPreflight(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		sendJSON(t, w, strings.Replace(resourcesDocument, `"workspace":"/workspace"`, `"workspace":"/other"`, 1))
	})
	if _, err := client.New(h.socket).Resources(bounded(t), "/workspace"); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("other machine path accepted: %v", err)
	}
	var calls atomic.Int32
	h = newHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	for _, args := range [][]string{{"usage", "--workspace", "relative"}, {"resources", "--all"}, {"usage", "--all", "--workspace", "/workspace"},
		{"usage", "--days", "0"}, {"usage", "--days", "36"}, {"resources", "--days", "7", "--workspace", "/workspace"}} {
		if _, err := h.run(bounded(t), args...); err == nil {
			t.Fatalf("invalid flags accepted: %v", args)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid observation reached the runtime")
	}
}
