package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

const cliCatalogHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const cliCatalogEmpty = `{"observed_at":"2026-11-10T00:00:00Z","workspace":"/core/work","revision":0,"roots":[],"entries":[],"excluded":[],"excluded_truncated":false,"selection_checks":[],"future":9007199254740993}`
const cliCatalogReceipt = `{"workspace":"/core/work","request_id":"roots_1","revision":1,"updated_at":"2026-11-10T00:00:00Z","future":{"native":9007199254740993}}`

func TestSkillsCheckAndOrdinaryReloadNeverLoadManagement(t *testing.T) {
	for _, subcommand := range []string{"check", "reload"} {
		t.Run(subcommand, func(t *testing.T) {
			var calls atomic.Int32
			body := strings.Replace(cliCatalogEmpty, `"selection_checks":[]`,
				`"selection_checks":[{"scope":"user","id":"one","expected_sha256":"`+cliCatalogHash+`","status":"missing"},{"scope":"workspace","id":"two","expected_sha256":"`+cliCatalogHash+`","status":"missing"}]`, 1)
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer read-catalog-fixture" {
					t.Errorf("inspection elevated or wrote: %s %s", r.Method, r.URL)
				}
				switch r.URL.Path {
				case "/v1/skills/check":
					query := r.URL.Query()
					var refs []protocol.SkillRef
					err := json.Unmarshal([]byte(query.Get("selected")), &refs)
					want := []protocol.SkillRef{{Scope: "user", ID: "one", SHA256: cliCatalogHash}, {Scope: "workspace", ID: "two", SHA256: cliCatalogHash}}
					if err != nil || !reflect.DeepEqual(refs, want) || query.Get("workspace") != "/core/work" ||
						query.Get("scope") != "workspace" || len(query["selected"]) != 1 || len(query) != 3 {
						t.Errorf("query changed: %s refs=%+v err=%v", r.URL, refs, err)
					}
					sendJSON(t, w, body)
				default:
					t.Errorf("inspection touched task/upload/management route: %s", r.URL)
					http.NotFound(w, r)
				}
			})
			output, err := h.run(bounded(t), "--capability-file", authDelivery(t, h.socket, "read-catalog-fixture"),
				"--management-capability-file", filepath.Join(t.TempDir(), "must-not-load"),
				"skills", subcommand, "--workspace", "/core/work", "--scope", "workspace",
				"--selected", "user/one@"+cliCatalogHash, "--selected", "workspace/two@"+cliCatalogHash)
			if err != nil || calls.Load() != 1 {
				t.Fatalf("read failed or loaded management: %v calls=%d", err, calls.Load())
			}
			equalJSON(t, output, body)
		})
	}
}

func TestSkillsReloadRootReplacementAndExplicitClear(t *testing.T) {
	for _, clear := range []bool{false, true} {
		t.Run(map[bool]string{false: "replace", true: "clear"}[clear], func(t *testing.T) {
			want := protocol.SkillReloadRequest{Workspace: "/core/work", RequestID: "roots_1", ApprovedRoots: []protocol.SkillRoot{}}
			rootFlags := []string{"--clear-roots"}
			if !clear {
				want.ApprovedRoots = []protocol.SkillRoot{{Scope: "user", Path: "/core/external"}, {Scope: "workspace", Path: "/core/work/extra"}}
				rootFlags = []string{"--root", "user:/core/external", "--root", "workspace:/core/work/extra"}
			}
			var calls, writes atomic.Int32
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer operator-catalog-fixture" {
					t.Error("root replacement used ordinary task authority")
				}
				switch r.Method + " " + r.URL.RequestURI() {
				case "POST /v1/skills/reload":
					writes.Add(1)
					data, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					expected, err := json.Marshal(want)
					if err != nil || !bytes.Equal(data, expected) {
						t.Errorf("replacement body changed: %s %v", data, err)
					}
					sendJSON(t, w, cliCatalogReceipt)
				default:
					t.Errorf("root replacement touched another route: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			args := []string{"--management-capability-file", authDelivery(t, h.socket, "operator-catalog-fixture"),
				"--capability-file", filepath.Join(t.TempDir(), "unused-task-delivery"),
				"skills", "reload", "--workspace", "/core/work", "--expected-revision", "0", "--request-id", "roots_1"}
			output, err := h.run(bounded(t), append(args, rootFlags...)...)
			if err != nil || writes.Load() != 1 || calls.Load() != 1 {
				t.Fatalf("replacement: %v calls=%d writes=%d", err, calls.Load(), writes.Load())
			}
			equalJSON(t, output, cliCatalogReceipt)
		})
	}
}

func TestSkillsCatalogInvalidFlagsNeverContactCore(t *testing.T) {
	change := []string{"reload", "--workspace", "/core/work", "--expected-revision", "0", "--request-id", "roots_1"}
	cases := [][]string{
		{"reload", "--expected-revision", "0"},
		{"reload", "--request-id", "roots_1"},
		{"reload", "--request-id", ""},
		{"reload", "--root", "user:/core/extra"},
		{"reload", "--clear-roots", "--request-id", "roots_1"},
		{"reload", "--clear-roots", "--expected-revision", "0"},
		{"reload", "--clear-roots", "--expected-revision", "-1", "--request-id", "roots_1"},
		{"reload", "--clear-roots", "--expected-revision", "18446744073709551615", "--request-id", "roots_1"},
		{"reload", "--clear-roots=false", "--expected-revision", "0", "--request-id", "roots_1"},
		{"check", "--root", "user:/core/extra"},
		{"check", "--scope", "foreign"},
		{"check", "--selected", "sample"},
		{"check", "--selected", "user/one@" + cliCatalogHash, "--selected", "user/one@" + cliCatalogHash},
		{"check", "extra"},
	}
	for _, extra := range [][]string{
		{"--root", "user:relative"},
		{"--root", "user:/a/../b"},
		{"--root", "foreign:/core/extra"},
		{"--root", "workspace:/outside"},
		{"--root", "workspace:/core/work/.agents/skills"},
		{"--root", "user:/core/extra", "--root", "user:/core/extra"},
		{"--root", "user:/core/extra", "--clear-roots"},
		{"--clear-roots", "--scope", "user"},
		{"--clear-roots", "--selected", "user/one@" + cliCatalogHash},
		{"--clear-roots", "--request-id", "../bad"},
	} {
		cases = append(cases, append(append([]string{}, change...), extra...))
	}
	manyRoots := append([]string{}, change...)
	manySelections := []string{"check"}
	for range 9 {
		manyRoots = append(manyRoots, "--root", "user:/core/extra")
		manySelections = append(manySelections, "--selected", "user/one@"+cliCatalogHash)
	}
	cases = append(cases, manyRoots, manySelections)
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var calls atomic.Int32
			h := newFeatureHarness(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			args = append([]string{"--management-capability-file", filepath.Join(t.TempDir(), "must-not-load"), "skills"}, args...)
			if _, err := h.run(bounded(t), args...); err == nil || calls.Load() != 0 {
				t.Fatalf("invalid flags contacted core: %v calls=%d", err, calls.Load())
			}
		})
	}
}

func TestSkillsReloadRequiresExplicitManagement(t *testing.T) {
	var calls atomic.Int32
	h := newFeatureHarness(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	_, err := h.run(bounded(t), "skills", "reload", "--workspace", "/core/work", "--clear-roots",
		"--expected-revision", "0", "--request-id", "roots_1")
	if !errors.Is(err, client.ErrManagement) || calls.Load() != 0 {
		t.Fatalf("missing operator delivery reached core: %v calls=%d", err, calls.Load())
	}
}

func TestSkillsCatalogCommandHelpExplainsReadAndRootBoundary(t *testing.T) {
	for _, args := range [][]string{{"skills", "--help"}, {"skills", "check", "--help"}, {"skills", "reload", "--help"}} {
		var output bytes.Buffer
		err := cli.Run(bounded(t), append([]string{"--core-socket", "/unused/catalog.sock"}, args...), cli.Streams{
			In: strings.NewReader(""), Out: &output, Err: &output,
		})
		if err != nil || !strings.Contains(output.String(), "management") {
			t.Fatalf("missing command boundary help: %s %v", output.String(), err)
		}
	}
}

func TestSkillsReloadCLIConflictAndLostResponseKeepRequestIDWithoutReplay(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "conflict", true: "reply loss"}[lost], func(t *testing.T) {
			var writes atomic.Int32
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/skills/reload" {
					t.Errorf("failed mutation caused another request: %s %s", r.Method, r.URL)
				}
				writes.Add(1)
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
				}
				if lost {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					if err := conn.Close(); err != nil {
						t.Error(err)
					}
					return
				}
				w.WriteHeader(http.StatusConflict)
				sendJSON(t, w, `{"error":"stale revision"}`)
			})
			out, err := h.run(bounded(t), "--management-capability-file", authDelivery(t, h.socket, "operator-catalog-fixture"),
				"skills", "reload", "--workspace", "/core/work", "--clear-roots", "--expected-revision", "0", "--request-id", "roots_1")
			if err == nil || !strings.Contains(err.Error(), "roots_1") || writes.Load() != 1 || len(out) != 0 {
				t.Fatalf("uncertain write replayed or claimed success: out=%s err=%v writes=%d", out, err, writes.Load())
			}
			if lost {
				if !strings.Contains(err.Error(), "not confirmed") || !strings.Contains(err.Error(), "retain the same request ID") {
					t.Fatalf("reply loss lacks exact-request recovery guidance: %v", err)
				}
			} else if !strings.Contains(err.Error(), "rejected") || strings.Contains(err.Error(), "retain the same request ID") {
				t.Fatalf("an explicit conflict was presented as an unconfirmed write: %v", err)
			}
		})
	}
}
