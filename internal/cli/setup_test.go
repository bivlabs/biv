package cli_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen"
	"github.com/bivlabs/biv/skills"
)

type setupResult struct {
	Components map[string]struct{ State, Repair, Reason string }
	Details    map[string]string
	Next       string
}

func readSetupResult(t *testing.T, out string) setupResult {
	t.Helper()
	var r setupResult
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err, out)
	}
	if len(r.Components) != 11 || r.Next == "" {
		t.Fatal(r)
	}
	return r
}

func TestMain(m *testing.M) {
	if os.Getenv("BIV_TEST_CORE") == "1" {
		os.Exit(fakeBivCore(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeBivCore(args []string) int {
	if len(args) < 3 || args[0] != "--data-dir" {
		return 2
	}
	dir := args[1]
	if code, ok := talkFakeDeps(dir, args[2:]); ok {
		return code
	}
	if code, ok := fakePythonDeps(dir, args[2:]); ok {
		return code
	}
	if code, ok := fakeCodeChecks(dir, args[2:]); ok {
		return code
	}
	if len(args) == 5 && args[2] == "policy" && args[3] == "install" {
		file, err := os.OpenFile(filepath.Join(dir, "policy-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 1
		}
		defer file.Close()
		fmt.Fprintln(file, args[4])
		fmt.Println(`{"sha256":"fixture"}`)
		return 0
	}
	if len(args) != 4 || args[2] != "prepare" || args[3] != "--request-stdin" {
		return 2
	}
	mode := os.Getenv("BIV_TEST_CORE_MODE")
	if mode == "unsupported" {
		fmt.Fprintln(os.Stderr, "biv-core: invalid required feature")
		return 1
	}
	var request protocol.PreparationRequest
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		return 2
	}
	if file, err := os.OpenFile(filepath.Join(dir, "prepare-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		line, _ := json.Marshal(request)
		fmt.Fprintln(file, string(line))
		file.Close()
	}
	exe := os.Getenv("BIV_TEST_CORE_EXE")
	data, err := os.ReadFile(exe)
	if err != nil {
		return 1
	}
	sum := sha256.Sum256(data)
	socket := filepath.Join(dir, "core.sock")
	receipt := protocol.PreparationReceipt{Version: 1, Runtime: protocol.RuntimeInfo{Product: "biv-core", Version: 1, InstanceID: "fixture",
		PID: os.Getpid(), Socket: socket, Directory: dir, GoVersion: "fixture",
		Features:   []string{protocol.PreparationFeature, protocol.ClientFeature, protocol.ClientSetupFeature},
		Executable: exe, ExecutableSHA256: hex.EncodeToString(sum[:])}}
	if request.Setup != nil {
		if mode == "waiting" {
			receipt.Setup = &protocol.SetupOutcome{Status: protocol.SetupWaiting, ActiveWork: 2}
		} else {
			rpcSocket := filepath.Join(dir, "core-rpc.sock")
			for _, d := range []struct{ file, endpoint, token string }{
				{request.Setup.CapabilityFile, socket, "fixture-task"}, {request.Setup.ManagementCapabilityFile, socket, "fixture-manage"},
				{request.Setup.RPCCapabilityFile, rpcSocket, "fixture-task"}, {request.Setup.RPCManagementCapabilityFile, rpcSocket, "fixture-manage"},
			} {
				if d.file == "" {
					continue
				}
				key, _ := json.Marshal(map[string]any{"version": 1, "socket": d.endpoint, "token": d.token})
				if err := os.WriteFile(d.file, key, 0o600); err != nil {
					return 1
				}
			}
			expires := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Second)
			receipt.Setup = &protocol.SetupOutcome{Status: protocol.SetupCreated, ExpiresAt: &expires, Initialized: true}
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(receipt); err != nil {
		return 1
	}
	return 0
}

type setupHome struct {
	dir, data, config, bivCore string
	real                       string
}

func (h setupHome) registration() string { return filepath.Join(h.config, "runtime.json") }

func (h setupHome) realConfig(t *testing.T) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(h.config)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func (h setupHome) policyCalls(t *testing.T) []string {
	t.Helper()
	return h.calls(t, "policy-calls")
}

func (h setupHome) calls(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.data, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type setupEngine struct {
	mu        sync.Mutex
	claude    string
	program   string
	version   string
	signedIn  bool
	packs     []string
	removed   []string
	posts     []string
	refused   []string
	slots     string
	puts      []string
	putStatus int
}

func serveSetupEngine(t *testing.T, socket, claude string, packs ...string) *setupEngine {
	t.Helper()
	e := &setupEngine{claude: claude, packs: packs, slots: "[]"}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, key := r.Method+" "+r.URL.Path, r.Header.Get("Authorization")
		e.mu.Lock()
		defer e.mu.Unlock()
		task := key == "Bearer fixture-task" && (route == "GET /v1/capabilities" || r.URL.Path == "/v1/models/slots")
		if !task && (key != "Bearer fixture-manage" || route == "PUT /v1/models/slots") {
			e.refused = append(e.refused, route+" "+key)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if r.Method == http.MethodPost {
			e.posts = append(e.posts, route+" "+string(body))
		}
		switch route {
		case "GET /v1/capabilities":
			sendJSON(t, w, `{"product":"biv-core","version":1,"features":[]}`)
		case "GET /v1/auth":
			sendJSON(t, w, fmt.Sprintf(`[{"provider":"openai","mode":"oauth","revision":1,"configured":%t}]`, e.signedIn))
		case "POST /v1/auth/logins":
			e.signedIn = true
			sendJSON(t, w, `{"login_id":"login_1","provider":"openai","state":"completed","sequence":3,"expires_at":"2026-12-01T00:00:00Z","authorization_url":"https://auth.example/authorize"}`)
		case "GET /v1/auth/claude-code", "POST /v1/auth/claude-code":
			if r.Method == http.MethodPost {
				if e.claude == "missing" && !strings.Contains(string(body), `"executable"`) {
					w.WriteHeader(http.StatusConflict)
					sendJSON(t, w, `{"error":"not found","code":"claude_code_not_installed"}`)
					return
				}
				e.claude = "on"
			}
			switch e.claude {
			case "missing":
				sendJSON(t, w, `{"installed":false,"enabled":false,"signed_in":false,"install_url":"https://example.com/install","terms_notice":"terms","terms_url":"https://example.com/terms"}`)
			default:
				program := cmp.Or(e.program, "/opt/claude/bin/claude")
				sendJSON(t, w, fmt.Sprintf(`{"installed":true,"enabled":%t,"signed_in":false,"executable":%q,"version":%q,`+
					`"directory":"/opt/claude/config","sign_in":{"argv":[%q,"/login"],"env":{}},"sign_in_command":"claude /login",`+
					`"terms_notice":"Claude runs only through your own Claude Code.","terms_url":"https://example.com/terms"}`,
					e.claude == "on", program, cmp.Or(e.version, "2.1"), program))
			}
		case "GET /v1/skills/packs", "POST /v1/skills/packs":
			var change struct{ Action, Path string }
			if json.Unmarshal(body, &change) == nil && change.Action == "remove" {
				e.removed = append(e.removed, change.Path)
				e.packs = slices.DeleteFunc(e.packs, func(p string) bool { return p == change.Path })
			}
			data, _ := json.Marshal(map[string]any{"packs": e.packs})
			sendJSON(t, w, string(data))
		case "GET /v1/models/slots":
			sendJSON(t, w, `{"slots":`+e.slots+`}`)
		case "PUT /v1/models/slots":
			e.puts = append(e.puts, string(body))
			if e.putStatus != 0 {
				w.WriteHeader(e.putStatus)
				return
			}
			var doc struct{ Slots json.RawMessage }
			if err := json.Unmarshal(body, &doc); err != nil {
				t.Error(err)
			}
			e.slots = string(doc.Slots)
			sendJSON(t, w, string(body))
		default:
			http.NotFound(w, r)
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return e
}

func (e *setupEngine) offer(slots string, putStatus int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.slots, e.putStatus = slots, putStatus
}

func (e *setupEngine) slotWrites() (puts, refused []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.puts), slices.Clone(e.refused)
}

func (e *setupEngine) seen() (removed, posts, refused []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.removed), slices.Clone(e.posts), slices.Clone(e.refused)
}

func TestSetupPairsPinsThePackAndSaysWhatIsLeft(t *testing.T) {
	h := newSetupHome(t)
	pack := filepath.Join(h.real, ".biv", "skills", skills.Digest())
	old, mine := filepath.Join(h.dir, "old-pack"), filepath.Join(h.dir, "mine")
	for _, skill := range []string{filepath.Join(old, skills.Names()[0]), filepath.Join(old, skills.Names()[1]), filepath.Join(mine, "my-skill")} {
		if err := os.MkdirAll(skill, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	engine := serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing", pack, old, mine)
	setup := func(args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		err := cli.RunSetup(bounded(t), append([]string{"setup", "--data-dir", h.data, "--no-input", "--json"}, args...),
			cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
		if err != nil {
			t.Fatalf("setup: %v\n%s", err, errs.String())
		}
		return out.String()
	}
	out := setup("--biv-core", h.bivCore)
	r, err := activation.ReadRegistration(h.registration())
	if err != nil || r == nil {
		t.Fatalf("runtime.json: %v %v", r, err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if r.Executable != h.bivCore || r.SHA256 != fileDigest(t, h.bivCore) || r.Directory != h.data || r.SkillPack != pack ||
		r.ExpiresAt == nil || r.BivSHA256 != fileDigest(t, self) || r.CapabilityFile != filepath.Join(h.realConfig(t), "client.json") ||
		r.ManagementCapabilityFile != filepath.Join(h.realConfig(t), "management.json") {
		t.Fatalf("runtime.json holds %+v", r)
	}
	if r.RPCCapabilityFile != filepath.Join(h.realConfig(t), "rpc-client.json") ||
		r.RPCManagementCapabilityFile != filepath.Join(h.realConfig(t), "rpc-management.json") {
		t.Fatal("RPC deliveries are not next to the HTTP deliveries")
	}
	for file, want := range map[string]string{r.RPCCapabilityFile: "fixture-task", r.RPCManagementCapabilityFile: "fixture-manage"} {
		if got, err := activation.ReadCapability(file, filepath.Join(h.data, "core-rpc.sock")); err != nil || got != want {
			t.Fatalf("cannot read the registered RPC capability: %v", err)
		}
	}
	rpt := readSetupResult(t, out)
	if rpt.Components["biv-core"].State != "ready" || rpt.Components["sign-in"].State != "missing" || rpt.Next != "biv setup --sign-in" || rpt.Details["replaced_packs"] != old {
		t.Fatal(rpt)
	}
	if _, err := os.Stat(filepath.Join(pack, skills.Names()[0], "SKILL.md")); err != nil {
		t.Fatalf("the pack was not unpacked: %v", err)
	}
	removed, posts, refused := engine.seen()
	if !slices.Equal(h.policyCalls(t), []string{self}) || !slices.Equal(removed, []string{old}) || len(posts) != 1 || len(refused) != 0 {
		t.Fatalf("policy %v, removed %v, posts %v, refused %v", h.policyCalls(t), removed, posts, refused)
	}
	t.Setenv("PATH", h.dir)
	if again := readSetupResult(t, setup()); again.Details["replaced_packs"] != "" || again.Components["biv-core"].State != "ready" || len(h.policyCalls(t)) != 1 {
		t.Fatal(again)
	}
}

func TestSetupAsksOnceToSignInAndTurnClaudeCodeOn(t *testing.T) {
	h := newSetupHome(t)
	engine := serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "off")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	version := activation.ExecutableVersion(self)
	if version == "" {
		t.Fatal("the test binary has no build version")
	}
	t.Setenv("BIV_TEST_CORE", "1")
	t.Setenv("BIV_TEST_CORE_EXE", self)
	t.Setenv("BIV_TEST_DEPS_FAIL", "1")
	var out, errs bytes.Buffer
	err = cli.RunSetup(bounded(t), []string{"setup", "--biv-core", self, "--data-dir", h.data},
		cli.Streams{In: strings.NewReader("y\ny\nn\n"), Out: &out, Err: &errs})
	if err == nil || cli.ExitCode(err) == 0 || !strings.HasSuffix(out.String(), "biv setup --repair\n") {
		t.Fatalf("setup: %v, %s", err, out.String())
	}
	reg, err := activation.ReadRegistration(h.registration())
	if err != nil || reg == nil || reg.BivCoreVersion != version {
		t.Fatal(reg, err)
	}
	_, posts, _ := engine.seen()
	var login protocol.LoginStart
	if len(posts) != 2 || !strings.HasPrefix(posts[0], "POST /v1/auth/logins ") ||
		json.Unmarshal([]byte(strings.TrimPrefix(posts[0], "POST /v1/auth/logins ")), &login) != nil ||
		login.Provider != "openai" || login.ExpectedAuthRevision != 1 || login.RequestID == "" ||
		posts[1] != `POST /v1/auth/claude-code {"enabled":true,"accept_terms":true}` {
		t.Fatalf("posts %v", posts)
	}
}

func TestSetupFillsTheRecommendedSlotsOnlyWhereNoneAreSet(t *testing.T) {
	recommended, err := json.Marshal(map[string]any{"slots": protocol.RecommendedModelSlots()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		slots  string
		status int
		row    string
		put    bool
	}{
		{"none set", "[]", 0, "configured", true},
		{"set", `[{"name":"work","primary":{"provider":"openai","auth":"oauth","model":"m"},"switch_at_percent":20,"stop_at_percent":3}]`, 0,
			"retained", false},
		{"refused", "[]", http.StatusForbidden, "refused", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSetupHome(t)
			engine := serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "missing")
			engine.offer(tc.slots, tc.status)
			var out, errs bytes.Buffer
			if err := cli.RunSetup(bounded(t), []string{"setup", "--biv-core", h.bivCore, "--data-dir", h.data, "--no-input", "--json"},
				cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs}); err != nil {
				t.Fatalf("setup: %v\n%s", err, errs.String())
			}
			puts, refused := engine.slotWrites()
			r := readSetupResult(t, out.String())
			if (len(puts) > 0) != tc.put || len(refused) != 0 || r.Next != "biv setup --sign-in" || r.Details["slots"] != tc.row {
				t.Fatal(r, puts, refused)
			}
			if tc.name == "none set" && puts[0] != string(recommended) {
				t.Fatalf("filled %s", puts[0])
			}
		})
	}
}

func TestSetupSaysWhatItNeedsFromBivCore(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		explicit   bool
		code       int
		state      string
	}{
		{"not on PATH", "", false, cli.ExitUnsupported, "missing"},
		{"too old", "unsupported", true, cli.ExitUnsupported, "unavailable"},
		{"busy", "waiting", true, cli.ExitRefused, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSetupHome(t)
			t.Setenv("PATH", h.data)
			t.Setenv("BIV_TEST_CORE_MODE", tc.mode)
			args := []string{"setup", "--json", "--data-dir", h.data}
			if tc.explicit {
				args = append(args, "--biv-core", h.bivCore)
			}
			var out, errs bytes.Buffer
			err := cli.RunSetup(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
			r := readSetupResult(t, out.String())
			if err == nil || cli.ExitCode(err) != tc.code || r.Components["biv-core"].State != tc.state || r.Components["biv-core"].Repair != r.Next || errs.Len() != 0 {
				t.Fatal(err, r, errs.String())
			}
			if _, err := os.Stat(h.registration()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("runtime.json was written: %v", err)
			}
		})
	}
	h := newSetupHome(t)
	var errs bytes.Buffer
	err := cli.RunSetup(bounded(t), []string{"setup", "--biv-core", filepath.Join(h.dir, "none"), "--data-dir", h.data},
		cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: &errs})
	if cli.ExitCode(err) != cli.ExitUnsupported || errs.Len() != 0 {
		t.Fatalf("a missing --biv-core: %v %q", err, errs.String())
	}
	if err := cli.RunSetup(bounded(t), []string{"setup", "--biv-core", h.bivCore, "--data-dir", "data"},
		cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); cli.ExitCode(err) != cli.ExitUsage {
		t.Fatalf("a relative data folder: %v", err)
	}
}

func TestHelpNamesSetup(t *testing.T) {
	var out bytes.Buffer
	if err := cli.Run(bounded(t), []string{"help", "setup"}, cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard}); err != nil ||
		!strings.Contains(out.String(), "setup [--biv-core PATH] [--data-dir DIR] [--no-input]") {
		t.Fatalf("help setup: %v\n%s", err, out.String())
	}
}

func TestABareStartShowsWhatUpkeepDid(t *testing.T) {
	h := newScreenHome(t)
	var opened []screen.Options
	t.Cleanup(cli.SetOpenScreen(func(_ context.Context, opts screen.Options) error {
		opened = append(opened, opts)
		return nil
	}))
	if err := os.MkdirAll(h.config, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.registration(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cli.Run(bounded(t), nil, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); err == nil ||
		!strings.Contains(err.Error(), "biv setup writes it again.") || len(opened) != 0 {
		t.Fatalf("a broken runtime.json: %v, opened %d", err, len(opened))
	}
	expires := time.Now().Add(20 * 24 * time.Hour)
	if err := activation.WriteRegistration(h.registration(), activation.Registration{Version: 1, Executable: h.bivCore,
		SHA256: strings.Repeat("0", 64), BivCoreVersion: "v1", Directory: h.data, CapabilityFile: filepath.Join(h.config, "client.json"),
		RPCCapabilityFile: filepath.Join(h.config, "rpc-task"), RPCManagementCapabilityFile: filepath.Join(h.config, "rpc-manage"),
		ManagementCapabilityFile: filepath.Join(h.config, "management.json"), ExpiresAt: &expires, BivSHA256: fileDigest(t, self)}); err != nil {
		t.Fatal(err)
	}
	serveScreen(t, filepath.Join(h.data, "core-rpc.sock"), "")
	var notices bytes.Buffer
	if err := cli.Run(bounded(t), nil, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: &notices}); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || notices.Len() != 0 || !slices.Equal(opened[0].StartNotes, []activation.Note{{Kind: activation.NoteUpdated}}) {
		t.Fatalf("opened %d times, printed %q", len(opened), notices.String())
	}
	if calls := h.calls(t, "prepare-calls"); len(calls) != 1 {
		t.Fatalf("the engine was prepared %d times: %v", len(calls), calls)
	}
	if r, err := activation.ReadRegistration(h.registration()); err != nil || r == nil || r.SHA256 != fileDigest(t, h.bivCore) {
		t.Fatalf("the new build was not pinned: %+v %v", r, err)
	}
}

func TestRunAndPlanBeforeSetupAndNearTheConnectionsEnd(t *testing.T) {
	h := newSetupHome(t)
	args := func(command string) []string {
		return []string{command, "--provider", "openai", "--auth", "oauth", "--model", "m", "--prompt", "fix", "--workspace", h.dir}
	}
	compare := []string{"plan", "--provider", "openai", "--auth", "oauth", "--model", "m", "--workspace", h.dir,
		"--compare-run", "RUN1", "--compare-through", "3"}
	if err := cli.Run(bounded(t), compare, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); !errors.Is(err, activation.ErrNotSetUp) {
		t.Fatalf("a closing comparison before setup: %v", err)
	}
	for _, command := range []string{"run", "plan"} {
		var errs bytes.Buffer
		err := cli.Run(bounded(t), args(command), cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: &errs})
		if !errors.Is(err, activation.ErrNotSetUp) || err.Error() != "not set up · run biv setup" ||
			cli.ExitCode(err) != cli.ExitUnreachable || errs.Len() != 0 {
			t.Fatalf("%s before setup: %v (exit %d) %q", command, err, cli.ExitCode(err), errs.String())
		}
	}
	if err := os.MkdirAll(h.config, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(47 * time.Hour)
	if err := activation.WriteRegistration(h.registration(), activation.Registration{Version: 1, Executable: h.bivCore,
		SHA256: fileDigest(t, h.bivCore), Directory: h.data, CapabilityFile: filepath.Join(h.config, "client.json"),
		ExpiresAt: &expires, BivSHA256: fileDigest(t, self)}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_TEST_CORE_MODE", "unsupported")
	for _, command := range []string{"run", "plan"} {
		var errs bytes.Buffer
		err := cli.Run(bounded(t), args(command), cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: &errs})
		if err == nil || !strings.HasPrefix(errs.String(), "connection ends in 2 days · biv setup\n") {
			t.Fatalf("%s near the end: %v %q", command, err, errs.String())
		}
	}
}
