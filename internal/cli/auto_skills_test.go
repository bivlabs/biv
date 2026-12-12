package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestAutomaticSkillCLIApprovesExactCandidatesWithoutSelectingThem(t *testing.T) {
	const content = "---\nname: Auto guide\ndescription: Inspect changes.\n---\nOnly read."
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	explicit := "workspace/explicit@" + strings.Repeat("a", 64)
	for _, named := range []bool{false, true} {
		t.Run(fmt.Sprintf("named=%t", named), func(t *testing.T) {
			selector := "user/auto@" + hash
			if named {
				selector = "Auto guide"
			}
			var mu sync.Mutex
			var operations []string
			submitted := make(chan protocol.Request, 1)
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				operations = append(operations, r.Method+" "+r.URL.Path)
				mu.Unlock()
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/skills":
					sendJSON(t, w, "["+selectionSkillJSON("user", "auto", "Auto guide", content, "", false)+"]")
				case "GET /v1/skills/user/auto":
					sendJSON(t, w, selectionSkillJSON("user", "auto", "Auto guide", content, "", true))
				case "GET /v1/capabilities":
					sendJSON(t, w, `{"product":"biv-core","version":1,"features":[]}`)
				case "POST /v1/runs":
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					var request protocol.Request
					if err := json.Unmarshal(body, &request); err != nil {
						t.Error(err)
					}
					submitted <- request
					sendJSON(t, w, `{"id":"R","state":"running","sequence":1,"request":`+string(body)+`,"future":9007199254740993}`)
				default:
					t.Errorf("automatic selection setup executed an unexpected operation: %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			})
			prompt := "  \ud55c\uae00  task\nunchanged  "
			out, err := h.run(bounded(t), "plan", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
				"--workspace", "/core/work", "--prompt", prompt, "--skill", explicit, "--auto-skill", selector, "--allow-exec=false", "--detach")
			if err != nil {
				t.Fatal(err)
			}
			select {
			case request := <-submitted:
				if request.Prompt != prompt || request.AutoSkills == nil || request.AutoSkills.MaxCalls != 2 ||
					request.AutoSkills.MaxBytes != 128<<10 || len(request.AutoSkills.Candidates) != 1 ||
					request.AutoSkills.Candidates[0] != (protocol.SkillRef{Scope: "user", ID: "auto", SHA256: hash}) ||
					len(request.Skills) != 1 || request.Skills[0].ID != "explicit" ||
					request.AllowWrite || request.AllowExec || request.AllowMemoryWrite || request.Auth != "api-key" {
					t.Fatalf("candidate approval changed task text, selection, budget or authority: %+v", request)
				}
			default:
				t.Fatal("no request reached the core")
			}
			mu.Lock()
			got := slices.Clone(operations)
			mu.Unlock()
			want := []string{"GET /v1/capabilities", "POST /v1/runs"}
			if named {
				want = append([]string{"GET /v1/skills", "GET /v1/skills/user/auto"}, want...)
			}
			if !slices.Equal(got, want) || !strings.Contains(string(out), `"future":9007199254740993`) {
				t.Fatalf("wire operations or native JSON changed: %v %s", got, out)
			}
		})
	}
}

func TestAHeadlessRunOffersTheSkillsATUIRunWould(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	settings := filepath.Join(home, ".biv", "settings")
	if err := os.MkdirAll(settings, 0o700); err != nil {
		t.Fatal(err)
	}
	offFile := filepath.Join(settings, "skills.json")
	pinned := "pack/code-craft@" + fmt.Sprintf("%x", sha256.Sum256([]byte("craft")))
	for _, tc := range []struct {
		name, off    string
		catalogFails bool
		flags, want  []string
		stderr       string
	}{
		{"the pack's, then the workspace's, not off", `{"version":1,"off":["pack/office-make"]}`, false, nil, []string{"pack/code-craft", "workspace/review"}, ""},
		{"not the pinned", `{"version":1,"off":["pack/office-make"]}`, false, []string{"--skill", pinned}, []string{"workspace/review"}, ""},
		{"named candidates win", "", false, []string{"--auto-skill", "user/auto@" + strings.Repeat("a", 64)}, []string{"user/auto"}, ""},
		{"an unreadable off list", "not json", false, nil, []string{"pack/code-craft", "pack/office-make", "workspace/review"}, "the skills switched off could not be read"},
		{"an unreadable skill list", "", true, nil, nil, "the skill list could not be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(offFile, []byte(tc.off), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.off == "" {
				_ = os.Remove(offFile)
			}
			submitted := make(chan protocol.Request, 1)
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/capabilities":
					sendJSON(t, w, `{"product":"biv-core","version":1,"features":[]}`)
				case "GET /v1/skills":
					if tc.catalogFails {
						w.WriteHeader(500)
						return
					}
					sendJSON(t, w, "["+strings.Join([]string{selectionSkillJSON("pack", "code-craft", "code-craft", "craft", "", false),
						selectionSkillJSON("pack", "office-make", "office-make", "office", "", false),
						selectionSkillJSON("workspace", "review", "review", "review", "", false),
						selectionSkillJSON("user", "doc-style", "doc-style", "style", "", false)}, ",")+"]")
				case "POST /v1/runs":
					body, _ := io.ReadAll(r.Body)
					var request protocol.Request
					if err := json.Unmarshal(body, &request); err != nil {
						t.Error(err)
					}
					submitted <- request
					sendJSON(t, w, `{"id":"R","state":"running","sequence":1,"request":`+string(body)+`}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			})
			var stderr strings.Builder
			args := append([]string{"--core-socket", h.socket, "plan", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
				"--workspace", "/core/work", "--prompt", "inspect", "--detach"}, tc.flags...)
			if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: &stderr}); err != nil {
				t.Fatal(err)
			}
			request := <-submitted
			var got []string
			if p := request.AutoSkills; p != nil {
				for _, ref := range p.Candidates {
					got = append(got, ref.Scope+"/"+ref.ID)
				}
				if tc.flags == nil && (p.MaxCalls != 3 || p.MaxBytes != 512<<10) {
					t.Fatalf("the headless policy is not the TUI's: %+v", p)
				}
			}
			if !slices.Equal(got, tc.want) || !strings.Contains(stderr.String(), tc.stderr) {
				t.Fatalf("offered %v (want %v), stderr %q", got, tc.want, stderr.String())
			}
		})
	}
}

func TestAutomaticSkillCLIRejectsBadLimitsAndOverlapsBeforeNetwork(t *testing.T) {
	pin := "user/auto@" + strings.Repeat("a", 64)
	for _, flags := range [][]string{
		{"--auto-skill-calls", "2"},
		{"--auto-skill-bytes", "1"},
		{"--auto-skill", pin, "--auto-skill-calls", "0"},
		{"--auto-skill", pin, "--auto-skill-bytes", "524289"},
		{"--skill", pin, "--auto-skill", pin},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("invalid local policy reached %s %s", r.Method, r.URL)
				w.WriteHeader(500)
			})
			args := append([]string{"plan", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
				"--workspace", "/core/work", "--prompt", "inspect", "--detach"}, flags...)
			if _, err := h.run(bounded(t), args...); !errors.Is(err, protocol.ErrInvalid) {
				t.Fatalf("invalid policy returned %v", err)
			}
		})
	}
}
