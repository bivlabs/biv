package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/core/testdata/storagefixture"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/testdata/indexfixture"
	"github.com/bivlabs/biv/core/internal/service/threadindex"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func storageHTTP(t *testing.T, caught bool) (*capabilityFixture, *indexfixture.Reader) {
	t.Helper()
	dir := storagefixture.Threads(t, "../core/testdata")
	store, token := fixtureAuthority(t)
	e, err := activefixture.New(t, t.Context(), fixtureConfig(t, core.Config{Directory: dir, Control: store}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: e, store: store, operator: token}
	srv := &server.Server{Engine: e, Control: store}
	index := indexfixture.New(t, e, caught)
	_, srv.ConversationIndex = service.NewHistoryReaders(e, present.English, index)
	f.host = httptest.NewServer(srv.Handler())
	t.Cleanup(f.host.Close)
	return f, index
}

func TestStorageCharacterizationHTTPSessionList(t *testing.T) {
	withHTTPIndex(t, checkHTTPSessionList)
}

func withHTTPIndex(t *testing.T, check func(*testing.T, *capabilityFixture)) {
	for _, caught := range []bool{false, true} {
		t.Run(fmt.Sprintf("caught=%t", caught), func(t *testing.T) {
			f, _ := storageHTTP(t, caught)
			check(t, f)
		})
	}
}

func checkHTTPSessionList(t *testing.T, f *capabilityFixture) {
	scoped := f.register(t, storagefixture.Workspace, "read")
	type row struct {
		ID        core.RunID          `json:"run"`
		Session   core.SessionID      `json:"session"`
		Index     int                 `json:"session_index"`
		Workspace string              `json:"workspace"`
		Fork      *core.ForkReference `json:"fork,omitempty"`
		Created   time.Time           `json:"created_at"`
		Updated   time.Time           `json:"updated_at"`
	}
	list := func(token string) []row {
		t.Helper()
		var runs []core.Run
		if err := json.Unmarshal(f.call(t, token, "GET", "/v1/runs", nil, 200), &runs); err != nil {
			t.Fatal(err)
		}
		var rows []row
		for _, r := range runs {
			rows = append(rows, row{r.ID, r.SessionID, r.SessionIndex, r.Request.Workspace, r.Request.Fork, r.CreatedAt, r.UpdatedAt})
		}
		return rows
	}
	storagefixture.Golden(t, "http-sessions", struct {
		Operator []row           `json:"operator"`
		Scoped   []row           `json:"workspace-read-only"`
		Labels   json.RawMessage `json:"workspace-labels"`
	}{list(f.operator), list(scoped.Token), f.call(t, scoped.Token, "GET", "/v1/sessions/labels?workspace=/work/notes", nil, 200)})
}

func TestStorageCharacterizationHTTPJournalHistory(t *testing.T) {
	withHTTPIndex(t, checkHTTPHistory)
}

func checkHTTPHistory(t *testing.T, f *capabilityFixture) {
	history := func(path string) []json.RawMessage {
		t.Helper()
		raw := f.call(t, f.operator, "GET", path, nil, 200)
		var events []json.RawMessage
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			events = append(events, json.RawMessage(line))
		}
		return events
	}
	storagefixture.Golden(t, "http-history", map[string][]json.RawMessage{
		"parent":                           history("/v1/runs/tool-compat/events"),
		"branch-export-with-unknown-event": history("/v1/sessions/branch/export?format=jsonl"),
	})
}

func TestStorageCharacterizationHTTPConversationSearchGrant(t *testing.T) {
	for _, caught := range []bool{false, true} {
		t.Run(fmt.Sprintf("caught=%t", caught), func(t *testing.T) {
			f, index := storageHTTP(t, caught)
			checkHTTPGrants(t, f)
			index.Verify(t)
		})
	}
}

func checkHTTPGrants(t *testing.T, f *capabilityFixture) {
	reader := f.register(t, storagefixture.Workspace, "read", "memory.workspace.read")
	const query = "/v1/memory/conversations?scope=workspace&q=foreign-only&workspace="
	responses := map[string]json.RawMessage{
		"permitted-source":                   f.call(t, f.operator, "GET", query+"/work/other", nil, 200),
		"permitted-workspace-without-source": f.call(t, reader.Token, "GET", query+storagefixture.Workspace, nil, 200),
		"ungranted-workspace":                f.call(t, reader.Token, "GET", query+"/work/other", nil, 403),
	}
	storagefixture.Golden(t, "http-search-grant", responses)

	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	idx, err := threadindex.Rebuild(t.Context(), f.engine, filepath.Join(dir, "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	for name, runs := range map[string][]threadindex.RunCandidate{
		"permitted-source":                   {{ID: "foreign", SessionID: "foreign", State: core.Completed}},
		"permitted-workspace-without-source": nil,
	} {
		got, err := threadindex.NewSearcher(idx).Search(t.Context(), "foreign-only", 12,
			time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), runs, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(got)
		if err != nil || !bytes.Equal(b, bytes.TrimSpace(responses[name])) {
			t.Fatalf("%s: shadow %s, HTTP %s, error %v", name, b, responses[name], err)
		}
	}
}
