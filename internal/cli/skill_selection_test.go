package cli_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func selectionSkillJSON(scope, id, name, content, problem string, full bool) string {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	body := fmt.Sprintf(`{"scope":%q,"id":%q,"name":%q,"path":%q,"sha256":%q,"bytes":%d,"available":%t`,
		scope, id, name, "/fixture/"+scope+"/"+id+"/SKILL.md", hash, len(content), problem == "")
	if problem != "" {
		body += fmt.Sprintf(`,"problem":%q`, problem)
	}
	if full {
		body += fmt.Sprintf(`,"content":%q`, content)
	}
	return body + `,"future":{"native":9007199254740993}}`
}

func TestNamedSkillsSubmitExactRefsAndPromptOnceWithoutGrants(t *testing.T) {
	const name = "\ud55c\uae00 Skill"
	const prompt = "  \uc870\uc0ac  \ud55c \ubc88\nkeep spaces  "
	for _, mode := range []string{"run", "plan"} {
		for _, stdin := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stdin=%t", mode, stdin), func(t *testing.T) {
				hash := fmt.Sprintf("%x", sha256.Sum256([]byte("workspace body")))
				userHash := fmt.Sprintf("%x", sha256.Sum256([]byte("user body")))
				pinHash := strings.Repeat("AB", 32)
				selector := name
				catalog := "[" + selectionSkillJSON("workspace", "local", name, "workspace body", "", false) + "," +
					selectionSkillJSON("user", "shared", "Other", "user body", "", false)
				if mode == "plan" {
					selector = "workspace/local"
					catalog += "," + selectionSkillJSON("user", "local", name, "", "invalid_metadata", false)
				}
				catalog += "]"
				workspace, err := filepath.Abs("relative skill workspace")
				if err != nil {
					t.Fatal(err)
				}
				var mu sync.Mutex
				var operations []string
				submitted := make(chan protocol.Request, 1)
				admitted := make(chan string, 1)
				h := newHarnessAnswering(t, []string{"/v1/skills"}, func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					operations = append(operations, r.Method+" "+r.URL.Path)
					mu.Unlock()
					if r.Method == "GET" && r.URL.Query().Get("workspace") != workspace {
						t.Errorf("lookup workspace = %q; want %q", r.URL.Query().Get("workspace"), workspace)
					}
					switch r.Method + " " + r.URL.Path {
					case "GET /v1/skills":
						if r.URL.Query().Get("scope") != "all" {
							t.Errorf("catalog scope = %q", r.URL.Query().Get("scope"))
						}
						sendJSON(t, w, catalog)
					case "GET /v1/skills/workspace/local":
						sendJSON(t, w, selectionSkillJSON("workspace", "local", name, "workspace body", "", true))
					case "GET /v1/skills/user/shared":
						sendJSON(t, w, selectionSkillJSON("user", "shared", "Other", "user body", "", true))
					case "POST /v1/runs":
						body, err := io.ReadAll(r.Body)
						var request protocol.Request
						if err != nil || json.Unmarshal(body, &request) != nil {
							t.Error(err)
						}
						submitted <- request
						receipt := `{"id":"R","state":"running","sequence":1,"native":9007199254740993,"request":` + string(body) + `}`
						admitted <- receipt
						sendJSON(t, w, receipt)
					default:
						t.Errorf("unexpected operation: %s %s", r.Method, r.URL)
						w.WriteHeader(http.StatusNotFound)
					}
				})
				args := []string{"--core-socket", h.socket, mode, "--provider", "openai", "--auth", "api-key",
					"--model", "fixture", "--workspace", "relative skill workspace", "--skill", selector,
					"--skill", "shared", "--skill", "user/pinned@" + pinHash,
					"--allow-write=false", "--allow-exec=false", "--detach"}
				if stdin {
					args = append(args, "--prompt-stdin")
				} else {
					args = append(args, "--prompt", prompt)
				}
				var output bytes.Buffer
				err = cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(prompt), Out: &output, Err: io.Discard})
				if err != nil {
					t.Fatal(err)
				}
				select {
				case request := <-submitted:
					want := []protocol.SkillRef{{Scope: "workspace", ID: "local", SHA256: hash},
						{Scope: "user", ID: "shared", SHA256: userHash}, {Scope: "user", ID: "pinned", SHA256: pinHash}}
					if !slices.Equal(request.Skills, want) || request.Prompt != prompt || request.Workspace != workspace ||
						request.AllowWrite || request.AllowExec || request.AllowMemoryWrite || request.Research ||
						!reflect.DeepEqual(request.Browser, protocol.DefaultBrowser(request.Mode, false)) {
						t.Fatalf("resolved request changed refs, prompt, workspace or grants: %+v", request)
					}
				default:
					t.Fatal("no run was submitted")
				}
				mu.Lock()
				got := slices.Clone(operations)
				mu.Unlock()
				want := []string{"GET /v1/skills", "GET /v1/skills/workspace/local", "GET /v1/skills/user/shared", "GET /v1/skills", "POST /v1/runs"}
				if !slices.Equal(got, want) {
					t.Fatalf("unexpected wire operations: %v; want %v", got, want)
				}
				equalJSON(t, output.Bytes(), <-admitted)
			})
		}
	}
}

func TestSkillSelectionFailuresPreventUploadsAndRuns(t *testing.T) {
	const name = "Review"
	local := selectionSkillJSON("workspace", "sample", name, "body", "", false)
	user := selectionSkillJSON("user", "sample", name, "other", "", false)
	unavailable := selectionSkillJSON("user", "sample", name, "", "invalid_metadata", false)
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("body")))
	for _, tc := range []struct {
		name, catalog, document, errorText string
		selectors                          []string
		localInvalid                       bool
		wantReads                          int
	}{
		{"ambiguous scopes", "[" + user + "," + local + "]", "", "ambiguous", []string{name}, false, 1},
		{"unavailable still ambiguous", "[" + unavailable + "," + local + "]", "", "ambiguous", []string{name}, false, 1},
		{"name ID collision", "[" + local + "," + selectionSkillJSON("user", "other", "sample", "other", "", false) + "]", "", "ambiguous", []string{"sample"}, false, 1},
		{"unavailable", "[" + unavailable + "]", "", "unavailable", []string{name}, false, 1},
		{"unknown", "[" + local + "]", "", "not found", []string{"Absent"}, false, 1},
		{"case sensitive", "[" + local + "]", "", "not found", []string{"review"}, false, 1},
		{"canonical ID only", "[" + local + "]", "", "not found", []string{"workspace/Review"}, false, 1},
		{"hash changed", "[" + local + "]", selectionSkillJSON("workspace", "sample", name, "changed", "", true), "hash_changed", []string{name}, false, 2},
		{"duplicate aliases", "[" + local + "]", "", "duplicate", []string{name, "workspace/sample"}, false, 1},
		{"duplicate pin and name", "[" + local + "]", "", "duplicate", []string{"workspace/sample@" + hash, name}, false, 1},
		{"malformed pin", "", "", "invalid", []string{"Review@bad"}, false, 0},
		{"empty", "", "", "invalid", []string{""}, false, 0},
		{"over limit", "", "", "eight", slices.Repeat([]string{name}, 9), false, 0},
		{"local validation first", "", "", "provider", []string{name}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, image := imageFixture(t)
			path := filepath.Join(t.TempDir(), image.Name)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var operations []string
			h := newHarnessAnswering(t, []string{"/v1/skills"}, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				operations = append(operations, r.Method+" "+r.URL.Path)
				mu.Unlock()
				switch {
				case r.Method == "GET" && r.URL.Path == "/v1/skills":
					sendJSON(t, w, tc.catalog)
				case r.Method == "GET" && r.URL.Path == "/v1/skills/workspace/sample":
					sendJSON(t, w, tc.document)
				default:
					t.Errorf("unexpected side effect: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			provider := "openai"
			if tc.localInvalid {
				provider = "invalid"
			}
			args := []string{"run", "--provider", provider, "--auth", "api-key", "--model", "fixture",
				"--prompt", "inspect", "--workspace", "/work", "--image", path, "--detach"}
			for _, selector := range tc.selectors {
				args = append(args, "--skill", selector)
			}
			_, err := h.run(bounded(t), args...)
			if !errors.Is(err, protocol.ErrInvalid) || !strings.Contains(err.Error(), tc.errorText) {
				t.Fatalf("got %v; want invalid %q", err, tc.errorText)
			}
			if tc.errorText == "ambiguous" {
				if !strings.Contains(err.Error(), "workspace/sample") || !strings.Contains(err.Error(), "user/") {
					t.Fatalf("ambiguity lacks canonical choices: %v", err)
				}
			}
			mu.Lock()
			got := slices.Clone(operations)
			mu.Unlock()
			if len(got) != tc.wantReads {
				t.Fatalf("wire operations = %v; want %d reads and no writes", got, tc.wantReads)
			}
		})
	}
}
