package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func routesFixture(t *testing.T, handler http.HandlerFunc) func(context.Context, string, string) (net.Conn, error) {
	t.Helper()
	dir, err := os.MkdirTemp("", "routes-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
}

func TestTheManagementConnectionReachesOnlyItsRoutes(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		ok           bool
	}{
		{http.MethodGet, "/v1/capabilities", true}, {http.MethodGet, "/v1/auth", true}, {http.MethodPost, "/v1/auth/claude-code", true},
		{http.MethodPost, "/v1/skills/reload", true}, {http.MethodPost, "/v1/skills/folders", true},
		{http.MethodGet, "/v1/skills/packs", true}, {http.MethodPost, "/v1/skills/packs", true},
		{http.MethodGet, "/v1/skills/folders", false}, {http.MethodGet, "/v1/skills/reload", false},
		{http.MethodPost, "/v1/runs", false}, {http.MethodGet, "/v1/runs", false},
	} {
		if got := managementPath(tc.method, tc.path); got != tc.ok {
			t.Errorf("%s %s: %v", tc.method, tc.path, got)
		}
	}
}

func TestARefusedKeyIsReadAgainOnce(t *testing.T) {
	var requests atomic.Int32
	dial := routesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer new" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		w.Write([]byte(`{}`))
	})
	keys := func(first, then string) func(context.Context) (string, error) {
		var calls atomic.Int32
		return func(context.Context) (string, error) {
			if calls.Add(1) == 1 {
				return first, nil
			}
			return then, nil
		}
	}
	for _, tc := range []struct {
		name         string
		client       *Client
		method, path string
		ok           bool
		sent         int32
	}{
		{"a renewed key", NewWithCapability(dial, keys("old", "new")), http.MethodPost, "/v1/runs", true, 2},
		{"the same key", NewWithCapability(dial, keys("old", "old")), http.MethodGet, "/v1/runs", false, 1},
		{"a management read", NewManagementWithCapability(dial, keys("old", "new")), http.MethodGet, "/v1/auth", true, 2},
		{"a private write", NewManagementWithCapability(dial, keys("old", "new")), http.MethodPost, "/v1/auth", false, 1},
	} {
		requests.Store(0)
		_, err := tc.client.call(t.Context(), tc.method, tc.path, []byte(`{}`))
		if (err == nil) != tc.ok || requests.Load() != tc.sent {
			t.Errorf("%s: %v after %d requests", tc.name, err, requests.Load())
		}
	}
}

func TestFolderSkillsAndPackRootsSpeakTheEngineShape(t *testing.T) {
	var bodies []string
	dial := routesFixture(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.Method+" "+r.URL.RequestURI()+" "+string(data))
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/skills/folders":
			w.Write([]byte(`{"workspace":"/w","folder":"/w","decision":"undecided","count":2,"skills":[{"id":"review","name":"review"},{"id":"deploy","name":"Deploy"}]}`))
		case "POST /v1/skills/folders":
			var in map[string]string
			json.Unmarshal(data, &in)
			decision := in["decision"]
			if in["workspace"] == "/mismatch" {
				decision = "declined"
			}
			w.Write([]byte(`{"workspace":"` + in["workspace"] + `","folder":"` + in["workspace"] + `","decision":"` + decision + `","count":2,"skills":[]}`))
		case "GET /v1/skills/packs", "POST /v1/skills/packs":
			w.Write([]byte(`{"packs":["/p/one"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	key := func(context.Context) (string, error) { return "k", nil }
	task, manage := NewWithCapability(dial, key), NewManagementWithCapability(dial, key)
	status, err := task.FolderSkills(t.Context(), "/w")
	if err != nil || status.Decision != protocol.FolderSkillsUndecided || status.Count != 2 || status.Names(8) != "review, Deploy" {
		t.Fatalf("%+v %v", status, err)
	}
	if status, err := manage.DecideFolderSkills(t.Context(), "/w", protocol.FolderSkillsAllowed); err != nil || status.Decision != protocol.FolderSkillsAllowed {
		t.Fatalf("decide: %+v %v", status, err)
	}
	if _, err := manage.DecideFolderSkills(t.Context(), "/mismatch", protocol.FolderSkillsAllowed); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("another decision was taken: %v", err)
	}
	if _, err := manage.DecideFolderSkills(t.Context(), "/w", protocol.FolderSkillsUndecided); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("an undecided decision: %v", err)
	}
	if _, err := task.FolderSkills(t.Context(), "w"); err == nil {
		t.Fatal("a relative folder was asked")
	}
	if packs, err := manage.SkillPacks(t.Context()); err != nil || len(packs) != 1 || packs[0] != "/p/one" {
		t.Fatalf("packs: %v %v", packs, err)
	}
	if _, err := manage.ChangeSkillPack(t.Context(), "remove", "/p/two"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{{"drop", "/p"}, {"add", "p"}, {"add", "/p/../q"}} {
		if _, err := manage.ChangeSkillPack(t.Context(), bad[0], bad[1]); !errors.Is(err, protocol.ErrInvalid) {
			t.Errorf("%v was sent: %v", bad, err)
		}
	}
	want := []string{
		"GET /v1/skills/folders?workspace=%2Fw ",
		`POST /v1/skills/folders {"decision":"allowed","workspace":"/w"}`,
		`POST /v1/skills/folders {"decision":"allowed","workspace":"/mismatch"}`,
		"GET /v1/skills/packs ",
		`POST /v1/skills/packs {"action":"remove","path":"/p/two"}`,
	}
	if strings.Join(bodies, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s", strings.Join(bodies, "\n"))
	}
}
