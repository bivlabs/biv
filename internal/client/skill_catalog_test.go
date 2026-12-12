package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

const skillCheckHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const skillCheckEmpty = `{"observed_at":"2026-11-10T00:00:00Z","workspace":"/core/work","revision":0,"roots":[],"entries":[],"excluded":[],"excluded_truncated":false,"selection_checks":[],"future":9007199254740993}`
const skillReloadReceipt = `{"workspace":"/core/work","request_id":"reload_1","revision":1,"updated_at":"2026-11-10T00:00:00Z","future":9007199254740993}`

func TestSkillClientDecodesAdvisoryEmptyNamesWithDirectoryDisplayFallback(t *testing.T) {
	for _, quote := range []string{`""`, `''`} {
		t.Run(quote, func(t *testing.T) {
			content := "---\r\nname: " + quote + "\r\ndescription: text\r\n---\r\noriginal body"
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
			descriptor := fmt.Sprintf(`{"scope":"workspace","id":"example","name":"example","description":"text","path":"/core/work/.agents/skills/example/SKILL.md","sha256":%q,"bytes":%d,"available":true}`, hash, len(content))
			report := strings.Replace(skillCheckEmpty, `"entries":[]`, `"entries":[{"descriptor":`+descriptor+
				`,"sources":["/core/work/.agents/skills/example/SKILL.md"],"findings":[{"code":"missing_field","field":"name","message":"A non-empty name is required."}],"declared_tools":[],"compatibility":""}]`, 1)
			document := strings.TrimSuffix(descriptor, "}") + fmt.Sprintf(`,"content":%q}`, content)
			c := skillCatalogClient(t, false, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/skills/check":
					authJSON(t, w, report)
				case "/v1/skills/workspace/example":
					authJSON(t, w, document)
				default:
					t.Errorf("unexpected route: %s", r.URL)
					http.NotFound(w, r)
				}
			})
			check, err := c.CheckSkills(t.Context(), "/core/work", "workspace", nil)
			if err != nil || len(check.Entries) != 1 || check.Entries[0].Descriptor.Name != "example" ||
				!check.Entries[0].Descriptor.Available || len(check.Entries[0].Findings) != 1 {
				t.Fatalf("advisory metadata blocked the catalog: %+v %v", check, err)
			}
			doc, err := c.Skill(t.Context(), "/core/work", "workspace", "example")
			if err != nil || doc.Content == nil || *doc.Content != content || doc.Name != "example" || doc.SHA256 != hash {
				t.Fatalf("client changed the source or display fallback: %+v %v", doc, err)
			}
		})
	}
}

func skillCatalogClient(t *testing.T, management bool, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}
	if management {
		return NewManagementWithCapability(dial, func(context.Context) (string, error) { return "catalog-operator-fixture", nil })
	}
	return NewWithCapability(dial, func(context.Context) (string, error) { return "catalog-reader-fixture", nil })
}

func TestCheckSkillsOnlyScopedGETAndExactJSONSelections(t *testing.T) {
	selected := []protocol.SkillRef{{Scope: "user", ID: "external", SHA256: skillCheckHash}}
	reportBody := strings.Replace(skillCheckEmpty, `"selection_checks":[]`,
		`"selection_checks":[{"scope":"user","id":"external","expected_sha256":"`+skillCheckHash+`","status":"missing"}]`, 1)
	var calls atomic.Int32
	c := skillCatalogClient(t, false, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer catalog-reader-fixture" {
			t.Errorf("read authority or method changed: %s %s", r.Method, r.URL)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 {
			t.Error("GET carried a body")
		}
		switch r.URL.Path {
		case "/v1/skills/check":
			refs, err := json.Marshal(selected)
			if err != nil {
				t.Error(err)
			}
			expected := url.Values{"workspace": {"/core/work"}, "scope": {"workspace"}, "selected": {string(refs)}}
			if r.URL.RawQuery != expected.Encode() {
				t.Errorf("wire query changed: %s", r.URL.RawQuery)
			}
			authJSON(t, w, reportBody)
		default:
			t.Errorf("inspection reached unexpected route: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	report, err := c.CheckSkills(t.Context(), "/core/work", "workspace", selected)
	if err != nil || calls.Load() != 1 {
		t.Fatalf("check: calls=%d err=%v", calls.Load(), err)
	}
	data, err := json.Marshal(report)
	if err != nil || string(data) != reportBody {
		t.Fatalf("native report changed: %s %v", data, err)
	}
}

func TestCheckSkillsRejectsForeignOrMalformedResponses(t *testing.T) {
	for name, body := range map[string]string{
		"foreign workspace":      strings.Replace(skillCheckEmpty, "/core/work", "/other", 1),
		"foreign root scope":     strings.Replace(skillCheckEmpty, `"roots":[]`, `"roots":[{"scope":"user","path":"/user","default":true,"accessible":true}]`, 1),
		"foreign excluded scope": strings.Replace(skillCheckEmpty, `"excluded":[]`, `"excluded":[{"scope":"user","path":"/user/README","reason":"not a skill"}]`, 1),
		"unexpected selection":   strings.Replace(skillCheckEmpty, `"selection_checks":[]`, `"selection_checks":[{"scope":"user","id":"external","expected_sha256":"`+skillCheckHash+`","status":"missing"}]`, 1),
		"missing required field": strings.Replace(skillCheckEmpty, `"revision":0,`, "", 1),
		"unknown status":         strings.Replace(skillCheckEmpty, `"selection_checks":[]`, `"selection_checks":[{"scope":"user","id":"external","expected_sha256":"`+skillCheckHash+`","status":"future"}]`, 1),
		"trailing JSON":          skillCheckEmpty + `{}`,
		"invalid JSON":           `{`,
	} {
		t.Run(name, func(t *testing.T) {
			c := skillCatalogClient(t, false, func(w http.ResponseWriter, r *http.Request) {
				authJSON(t, w, body)
			})
			if _, err := c.CheckSkills(t.Context(), "/core/work", "workspace", nil); !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("bad report accepted: %v", err)
			}
		})
	}
}

func TestSkillCatalogRejectsWrongChannelAndInvalidInputBeforeAuthority(t *testing.T) {
	var loads, dials atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("must not dial")
	}
	token := func(context.Context) (string, error) {
		loads.Add(1)
		return "synthetic-fixture", nil
	}
	reader := NewWithCapability(dial, token)
	operator := NewManagementWithCapability(dial, token)
	request := protocol.SkillReloadRequest{Workspace: "/core/work", RequestID: "reload_1", ApprovedRoots: []protocol.SkillRoot{}}
	if _, err := reader.ReloadSkills(t.Context(), request); !errors.Is(err, ErrManagement) {
		t.Fatalf("ordinary channel accepted write: %v", err)
	}
	if _, err := operator.CheckSkills(t.Context(), "/core/work", "all", nil); !errors.Is(err, ErrManagement) {
		t.Fatalf("operator channel accepted inspection: %v", err)
	}
	for _, selected := range [][]protocol.SkillRef{
		{{Scope: "user", ID: "sample", SHA256: "bad"}},
		{{Scope: "user", ID: "sample", SHA256: skillCheckHash}, {Scope: "user", ID: "sample", SHA256: skillCheckHash}},
		make([]protocol.SkillRef, 9),
	} {
		if _, err := reader.CheckSkills(t.Context(), "/core/work", "all", selected); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("invalid selections accepted: %v", err)
		}
	}
	for _, workspace := range []string{"relative", "/work/../other", ""} {
		if _, err := reader.CheckSkills(t.Context(), workspace, "all", nil); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatal("invalid workspace accepted")
		}
	}
	if _, err := reader.CheckSkills(t.Context(), "/core/work", "foreign", nil); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatal("invalid scope accepted")
	}
	request.ApprovedRoots = nil
	if _, err := operator.ReloadSkills(t.Context(), request); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatal("implicit roots accepted")
	}
	if loads.Load() != 0 || dials.Load() != 0 {
		t.Fatalf("invalid input loaded authority: loads=%d dials=%d", loads.Load(), dials.Load())
	}
}

func TestReloadSkillsExactOperatorBodyAndNativeReceipt(t *testing.T) {
	input := protocol.SkillReloadRequest{
		Workspace: "/core/work", RequestID: "reload_1",
		ApprovedRoots: []protocol.SkillRoot{{Scope: "user", Path: "/core/shared"}, {Scope: "workspace", Path: "/core/work/approved"}},
	}
	var writes atomic.Int32
	c := skillCatalogClient(t, true, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer catalog-operator-fixture" {
			t.Error("reload did not use operator channel")
		}
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/skills/reload" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected write: %s %s", r.Method, r.URL)
		}
		writes.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		expected, err := json.Marshal(input)
		if err != nil || string(body) != string(expected) {
			t.Errorf("exact body changed: %s %v", body, err)
		}
		var decoded protocol.SkillReloadRequest
		if err := json.Unmarshal(body, &decoded); err != nil || !reflect.DeepEqual(input, decoded) {
			t.Errorf("body differs: %+v %v", decoded, err)
		}
		authJSON(t, w, skillReloadReceipt)
	})
	receipt, err := c.ReloadSkills(t.Context(), input)
	if err != nil || writes.Load() != 1 {
		t.Fatalf("reload: %+v %v writes=%d", receipt, err, writes.Load())
	}
	data, err := json.Marshal(receipt)
	if err != nil || string(data) != skillReloadReceipt {
		t.Fatalf("native receipt changed: %s %v", data, err)
	}
}

func TestReloadSkillsRejectsMismatchedReceiptWithoutRetry(t *testing.T) {
	for name, body := range map[string]string{
		"workspace":     strings.Replace(skillReloadReceipt, "/core/work", "/other", 1),
		"request ID":    strings.Replace(skillReloadReceipt, "reload_1", "reload_other", 1),
		"revision":      strings.Replace(skillReloadReceipt, `"revision":1`, `"revision":2`, 1),
		"zero revision": strings.Replace(skillReloadReceipt, `"revision":1`, `"revision":0`, 1),
		"missing time":  strings.Replace(skillReloadReceipt, `"updated_at":"2026-11-10T00:00:00Z",`, "", 1),
		"null time":     strings.Replace(skillReloadReceipt, `"2026-11-10T00:00:00Z"`, `null`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			var writes atomic.Int32
			c := skillCatalogClient(t, true, func(w http.ResponseWriter, r *http.Request) {
				writes.Add(1)
				authJSON(t, w, body)
			})
			_, err := c.ReloadSkills(t.Context(), protocol.SkillReloadRequest{Workspace: "/core/work", RequestID: "reload_1", ApprovedRoots: []protocol.SkillRoot{}})
			if !errors.Is(err, protocol.ErrProtocol) || writes.Load() != 1 {
				t.Fatalf("bad receipt accepted or replayed: %v writes=%d", err, writes.Load())
			}
		})
	}
}

func TestReloadSkillsConflictAndLostResponseNeverReplay(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "conflict", true: "lost response"}[lost], func(t *testing.T) {
			var writes atomic.Int32
			c := skillCatalogClient(t, true, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/skills/reload" {
					t.Errorf("write error invoked another route: %s %s", r.Method, r.URL)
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
				authJSON(t, w, `{"error":"stale revision","code":"skill_revision_conflict"}`)
			})
			_, err := c.ReloadSkills(t.Context(), protocol.SkillReloadRequest{Workspace: "/core/work", RequestID: "reload_1", ApprovedRoots: []protocol.SkillRoot{}})
			if err == nil || writes.Load() != 1 {
				t.Fatalf("uncertain mutation accepted or retried: %v writes=%d", err, writes.Load())
			}
			var conflict *HTTPError
			var connection *ConnectionError
			if lost && !errors.As(err, &connection) || !lost && (!errors.As(err, &conflict) || conflict.Status != 409) {
				t.Fatalf("failure class lost: %v", err)
			}
		})
	}
}
