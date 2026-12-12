package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fixture struct {
	dir       string
	workspace string
	store     *Store
	operator  Principal
	token     string
}

func setup(t *testing.T) fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{dir: filepath.Join(base, "authority"), workspace: filepath.Join(base, "workspace")}
	if err := Initialize(f.dir); err != nil {
		t.Fatal(err)
	}
	f.token, err = ReadOperatorToken(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	f.store, err = Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.store.Close() })
	f.operator, err = f.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func request(f fixture) Registration {
	return Registration{RequestID: "request-1", ClientName: "Biv", Workspaces: []string{f.workspace},
		Grants: []string{"read", "submit"}, ExpiresAt: time.Now().UTC().Add(time.Hour)}
}

func issue(t *testing.T, f fixture, r Registration) (Issued, Principal) {
	t.Helper()
	result, err := f.store.Register(f.operator, r)
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.store.Authenticate(result.Token)
	if err != nil {
		t.Fatal(err)
	}
	return result, p
}

func awaitDone(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("capability invalidation signal did not close")
	}
}

func TestAuthorityAndExactScopes(t *testing.T) {
	f := setup(t)
	r := request(f)
	r.Grants = slices.DeleteFunc(append([]string(nil), grants...), func(g string) bool { return g == ManageGrant })
	issued, p := issue(t, f, r)
	for _, grant := range r.Grants {
		if !p.Allows(f.workspace, "goal-1", grant) {
			t.Fatalf("issued grant %q denied", grant)
		}
	}
	for _, workspace := range []string{filepath.Dir(f.workspace), f.workspace + "/child", f.workspace + "-sibling",
		f.workspace + "/../workspace", "workspace", ""} {
		if p.AllowsWorkspace(workspace) || p.Allows(workspace, "goal-1", "read") {
			t.Fatalf("scope escape accepted: %q", workspace)
		}
	}
	if p.IsOperator() || p.HasGrant("auth.manage") || p.HasGrant("operator") || !p.Valid() {
		t.Fatal("ordinary client has incorrect authority")
	}
	if !f.operator.IsOperator() || !f.operator.Allows("/anything", "any", "auth.manage") {
		t.Fatal("operator capability not recognized")
	}
	for _, token := range []string{"", "operator", "admin", `{"operator":true}`, issued.Token + "x", "ppc1_unknown"} {
		if _, err := f.store.Authenticate(token); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("unknown capability accepted: %v", err)
		}
	}
	var forged Principal
	if err := json.Unmarshal([]byte(`{"Operator":true,"ID":"operator","store":{},"entry":{}}`), &forged); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []Principal{forged, {}, p} {
		if _, err := f.store.Register(candidate, r); !errors.Is(err, ErrForbidden) {
			t.Fatalf("forged/nonoperator registration: %v", err)
		}
		if err := f.store.Revoke(candidate, issued.Client.ID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("forged/nonoperator revocation: %v", err)
		}
	}
	awaitDone(t, forged.Done())
	if forged.Valid() || forged.IsOperator() || forged.Allows(f.workspace, "", "read") {
		t.Fatal("zero principal authorizes")
	}
	other := setup(t)
	if _, err := other.store.Register(f.operator, request(other)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign authority operator accepted: %v", err)
	}
	d := p.Descriptor()
	d.Workspaces[0], d.Grants[0], d.Operator = "/other", "operator", true
	issued.Client.Workspaces[0] = "/also-other"
	if !d.Operator || !p.AllowsWorkspace(f.workspace) || p.IsOperator() {
		t.Fatal("descriptor mutation changed authority")
	}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		if strings.Contains(fmt.Sprintf(format, issued), issued.Token) {
			t.Fatal("formatted issued result reveals token")
		}
	}
}

func TestRootOwnerScope(t *testing.T) {
	f := setup(t)
	r := request(f)
	r.Workspaces, r.Grants = []string{"/"}, []string{"read", "billing.api-key"}
	issued, p := issue(t, f, r)
	parent := request(f)
	parent.RequestID, parent.Workspaces = "parent", []string{filepath.Dir(f.workspace)}
	_, exact := issue(t, f, parent)
	policy, release, err := f.store.IssuePolicy("/", "goal-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	policyPrincipal, err := f.store.Authenticate(policy.Token)
	if err != nil {
		t.Fatal(err)
	}
	check := func(p Principal) {
		t.Helper()
		for _, workspace := range []string{"/", f.workspace, f.workspace + "/child", "/never/registered"} {
			if !p.AllowsWorkspace(workspace) || !p.Allows(workspace, "goal-1", "read") {
				t.Fatalf("root scope denied %q", workspace)
			}
		}
		for _, workspace := range []string{"", "relative", f.workspace + "/../workspace", "/a//b", "/a/"} {
			if p.AllowsWorkspace(workspace) {
				t.Fatalf("root scope accepted noncanonical %q", workspace)
			}
		}
		if !p.HasGrant("billing.api-key") || p.Allows(f.workspace, "", "submit") || p.IsOperator() {
			t.Fatal("root scope changed grant authority")
		}
	}
	check(p)
	if exact.AllowsWorkspace(f.workspace) || !exact.AllowsWorkspace(filepath.Dir(f.workspace)) {
		t.Fatal("non-root scope is not exact")
	}
	if policyPrincipal.AllowsWorkspace(f.workspace) || !policyPrincipal.AllowsWorkspace("/") {
		t.Fatal("runtime policy principal became root-scoped")
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	replayed, err := s.Authenticate(issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	if d := replayed.Descriptor(); !slicesEqual(d.Workspaces, []string{"/"}) {
		t.Fatalf("root scope wire shape changed: %v", d.Workspaces)
	}
	check(replayed)
}

func TestRegistrationValidation(t *testing.T) {
	f := setup(t)
	alias := filepath.Join(filepath.Dir(f.dir), "alias")
	if err := os.Symlink(filepath.Dir(f.dir), alias); err != nil {
		t.Fatal(err)
	}
	tests := map[string]func(*Registration){
		"operator name":    func(r *Registration) { r.ClientName = "OpErAtOr" },
		"admin name":       func(r *Registration) { r.ClientName = "admin" },
		"empty name":       func(r *Registration) { r.ClientName = "" },
		"control name":     func(r *Registration) { r.ClientName = "a\nb" },
		"empty request":    func(r *Registration) { r.RequestID = "" },
		"operator grant":   func(r *Registration) { r.Grants = []string{"operator"} },
		"management grant": func(r *Registration) { r.Grants = []string{"auth.manage"} },
		"unknown grant":    func(r *Registration) { r.Grants = []string{"unknown"} },
		"duplicate grant":  func(r *Registration) { r.Grants = []string{"read", "read"} },
		"no grants":        func(r *Registration) { r.Grants = nil },
		"no scopes":        func(r *Registration) { r.Workspaces = nil },
		"relative scope":   func(r *Registration) { r.Workspaces = []string{"relative"} },
		"unclean scope":    func(r *Registration) { r.Workspaces = []string{f.workspace + "/../workspace"} },
		"duplicate scope":  func(r *Registration) { r.Workspaces = []string{f.workspace, f.workspace} },
		"root plus scope":  func(r *Registration) { r.Workspaces = []string{"/", f.workspace} },
		"symlink scope":    func(r *Registration) { r.Workspaces = []string{filepath.Join(alias, "workspace")} },
		"expired":          func(r *Registration) { r.ExpiresAt = time.Now().Add(-time.Second) },
		"unbounded":        func(r *Registration) { r.ExpiresAt = time.Now().Add(MaxClientLifetime + time.Hour) },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			r := request(f)
			change(&r)
			if _, err := f.store.Register(f.operator, r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("invalid registration accepted: %v", err)
			}
		})
	}
}

func TestDurableRetryAndRevocation(t *testing.T) {
	f := setup(t)
	r := request(f)
	first, p := issue(t, f, r)
	r.Grants[0], r.Grants[1] = r.Grants[1], r.Grants[0]
	retry, err := f.store.Register(f.operator, r)
	if err != nil || first.Token != retry.Token || first.Client.ID != retry.Client.ID {
		t.Fatalf("retry changed credential: %v", err)
	}
	changed := r
	changed.ClientName = "changed"
	if _, err := f.store.Register(f.operator, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request did not conflict: %v", err)
	}
	if err := f.store.Revoke(f.operator, first.Client.ID); err != nil {
		t.Fatal(err)
	}
	awaitDone(t, p.Done())
	if p.Valid() || p.HasGrant("read") || p.AllowsWorkspace(f.workspace) {
		t.Fatal("revoked principal still grants access")
	}
	if _, err := f.store.Authenticate(first.Token); !errors.Is(err, ErrRevoked) {
		t.Fatalf("revoked token accepted: %v", err)
	}
	before, err := os.ReadFile(filepath.Join(f.dir, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Revoke(f.operator, first.Client.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	awaitDone(t, f.operator.Done())
	s, err := Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	operatorToken, err := ReadOperatorToken(f.dir)
	if err != nil || operatorToken != f.token {
		t.Fatalf("operator root changed: %v", err)
	}
	op, err := s.Authenticate(operatorToken)
	if err != nil {
		t.Fatal(err)
	}
	retry, err = s.Register(op, r)
	if err != nil || retry.Token != first.Token || !slicesEqual(retry.Client.Grants, first.Client.Grants) {
		t.Fatalf("durable retry changed capability: %v", err)
	}
	if _, err := s.Authenticate(retry.Token); !errors.Is(err, ErrRevoked) {
		t.Fatalf("retry resurrected revocation: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(f.dir, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || bytes.Contains(after, []byte(first.Token)) || bytes.Contains(after, []byte(f.token)) {
		t.Fatal("retry appended or ledger contains a bearer")
	}
}

func slicesEqual(a, b []string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestExpiryAndPolicyLifecycle(t *testing.T) {
	f := setup(t)
	r := request(f)
	r.ExpiresAt = time.Now().Add(100 * time.Millisecond)
	result, p := issue(t, f, r)
	awaitDone(t, p.Done())
	if p.Valid() {
		t.Fatal("expired principal remains valid")
	}
	if _, err := f.store.Authenticate(result.Token); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired authentication: %v", err)
	}
	retry, err := f.store.Register(f.operator, r)
	if err != nil || retry.Token != result.Token {
		t.Fatalf("expired retry changed receipt: %v", err)
	}
	for _, mode := range []string{"release", "expiry", "close"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			ttl := time.Minute
			if mode == "expiry" {
				ttl = 50 * time.Millisecond
			}
			issued, release, err := f.store.IssuePolicy(f.workspace, "goal-1", ttl)
			if err != nil {
				t.Fatal(err)
			}
			p, err := f.store.Authenticate(issued.Token)
			if err != nil {
				t.Fatal(err)
			}
			if !p.Allows(f.workspace, "goal-1", "read") || !p.Allows(f.workspace, "goal-1", "memory.workspace.read") ||
				p.Allows(f.workspace, "goal-2", "read") || p.Allows(f.workspace, "", "read") ||
				p.Allows(f.workspace+"-other", "goal-1", "read") || p.HasGrant("submit") ||
				p.HasGrant("memory.user.read") || p.IsOperator() {
				t.Fatal("policy restrictions are incorrect")
			}
			switch mode {
			case "release":
				release()
				release()
			case "close":
				if err := f.store.Close(); err != nil {
					t.Fatal(err)
				}
			}
			awaitDone(t, p.Done())
			if p.Valid() {
				t.Fatal("ended policy remains valid")
			}
			if _, err := f.store.Authenticate(issued.Token); err == nil {
				t.Fatal("ended policy token accepted")
			}
			ledger, err := os.ReadFile(filepath.Join(f.dir, ledgerName))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(ledger, []byte(issued.Token)) || bytes.Contains(ledger, []byte(issued.Client.ID)) {
				t.Fatal("ephemeral policy persisted")
			}
			f.store.Close()
			s, err := Open(f.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := s.Authenticate(issued.Token); !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("policy survived restart: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		path string
		goal string
		ttl  time.Duration
	}{{f.workspace, "", time.Second}, {f.workspace, "g", 0}, {f.workspace, "g", MaxPolicyLifetime + time.Second}, {"relative", "g", time.Second}} {
		if _, _, err := f.store.IssuePolicy(tc.path, tc.goal, tc.ttl); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid policy accepted: %v", err)
		}
	}
}

func TestConcurrentRetryAndExclusiveOwner(t *testing.T) {
	f := setup(t)
	if s, err := Open(f.dir); !errors.Is(err, ErrLocked) {
		if s != nil {
			s.Close()
		}
		t.Fatalf("concurrent owner accepted: %v", err)
	}
	r := request(f)
	results := make(chan Issued, 16)
	failures := make(chan error, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			result, err := f.store.Register(f.operator, r)
			if err != nil {
				failures <- err
				return
			}
			p, err := f.store.Authenticate(result.Token)
			if err != nil || !p.Allows(f.workspace, "goal", "read") {
				failures <- fmt.Errorf("concurrent authentication: %v", err)
			}
			results <- result
		})
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	var token string
	for result := range results {
		if token != "" && token != result.Token {
			t.Fatal("concurrent retry created multiple credentials")
		}
		token = result.Token
	}
	fd, err := syscall.Dup(int(f.store.lock.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	syscall.CloseOnExec(fd)
	inherited := os.NewFile(uintptr(fd), "inherited-authority-lock")
	defer inherited.Close()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(f.dir)
	if err != nil {
		t.Fatalf("closed owner left its lock in a duplicated descriptor: %v", err)
	}
	defer reopened.Close()
	if _, err := reopened.Authenticate(token); err != nil {
		t.Fatalf("reopened authority lost committed capability: %v", err)
	}
}

func TestPartialTailRecoveryAndFailedAppend(t *testing.T) {
	t.Run("incomplete final record", func(t *testing.T) {
		f := setup(t)
		r := request(f)
		result, _ := issue(t, f, r)
		f.store.Close()
		path := filepath.Join(f.dir, ledgerName)
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(append([]byte(nil), original...), []byte(`{"sequence":3`)...), 0600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(f.dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.Authenticate(result.Token); err != nil {
			t.Fatal(err)
		}
		actual, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(actual, original) {
			t.Fatalf("recovery changed committed bytes: %v", err)
		}
	})
	t.Run("write failure poisons authority", func(t *testing.T) {
		f := setup(t)
		_, p := issue(t, f, request(f))
		if err := f.store.file.Close(); err != nil {
			t.Fatal(err)
		}
		r := request(f)
		r.RequestID = "second"
		if _, err := f.store.Register(f.operator, r); !errors.Is(err, ErrClosed) {
			t.Fatalf("failed append did not poison authority: %v", err)
		}
		awaitDone(t, p.Done())
		awaitDone(t, f.operator.Done())
		if p.Valid() || f.operator.IsOperator() {
			t.Fatal("poisoned store still authorizes")
		}
	})
}

func TestPersistenceFailsClosed(t *testing.T) {
	mutations := map[string]func(*testing.T, fixture){
		"missing root":             func(t *testing.T, f fixture) { mustRemove(t, filepath.Join(f.dir, rootName)) },
		"corrupt root":             func(t *testing.T, f fixture) { mustWrite(t, filepath.Join(f.dir, rootName), []byte("broken\n")) },
		"empty ledger":             func(t *testing.T, f fixture) { mustWrite(t, filepath.Join(f.dir, ledgerName), nil) },
		"missing ledger":           func(t *testing.T, f fixture) { mustRemove(t, filepath.Join(f.dir, ledgerName)) },
		"partial initialization":   func(t *testing.T, f fixture) { mustWrite(t, filepath.Join(f.dir, ledgerName), []byte(`{"sequence":1`)) },
		"committed malformed tail": func(t *testing.T, f fixture) { appendFixture(t, f, []byte("{broken}\n")) },
		"committed unknown record": func(t *testing.T, f fixture) { appendFixture(t, f, []byte("{}\n")) },
		"modified committed byte": func(t *testing.T, f fixture) {
			path := filepath.Join(f.dir, ledgerName)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			data = bytes.Replace(data, []byte("Biv"), []byte("forged"), 1)
			mustWrite(t, path, data)
		},
		"valid different root": func(t *testing.T, f fixture) {
			other := setup(t)
			data, err := os.ReadFile(filepath.Join(other.dir, rootName))
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(f.dir, rootName), data)
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			issue(t, f, request(f))
			f.store.Close()
			mutate(t, f)
			if s, err := Open(f.dir); err == nil {
				s.Close()
				t.Fatal("corrupt persistence accepted")
			}
			if err := Initialize(f.dir); err == nil {
				t.Fatal("initialization replaced damaged authority")
			}
		})
	}
}

func TestCommittedSemanticValidation(t *testing.T) {
	changes := map[string]func(*event){
		"sequence gap":      func(e *event) { e.Sequence++ },
		"unknown kind":      func(e *event) { e.Kind = "elevate" },
		"operator identity": func(e *event) { e.ClientID = "operator" },
		"operator grant":    func(e *event) { e.Request.Grants = []string{"operator"} },
		"unbounded expiry":  func(e *event) { e.Request.ExpiresAt = e.Time.Add(MaxClientLifetime + time.Second) },
		"invalid workspace": func(e *event) { e.Request.Workspaces = []string{"relative"} },
		"root plus scope":   func(e *event) { e.Request.Workspaces = []string{"/", "/other"} },
		"unknown grant":     func(e *event) { e.Request.Grants = []string{"billing.unknown"} },
		"empty time":        func(e *event) { e.Time = time.Time{} },
		"wrong predecessor": func(e *event) { e.Previous = strings.Repeat("0", 64) },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			issue(t, f, request(f))
			path := filepath.Join(f.dir, ledgerName)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(data, []byte{'\n'})
			var record event
			if err := json.Unmarshal(lines[1], &record); err != nil {
				t.Fatal(err)
			}
			change(&record)
			record.MAC = f.store.sign(record)
			lines[1], err = json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			f.store.Close()
			mustWrite(t, path, bytes.Join(lines, []byte{'\n'}))
			if s, err := Open(f.dir); !errors.Is(err, ErrCorrupt) {
				if s != nil {
					s.Close()
				}
				t.Fatalf("invalid committed transition accepted: %v", err)
			}
		})
	}
}

func TestPrivateFilesystemBoundaries(t *testing.T) {
	for _, name := range []string{rootName, ledgerName, "authority.lock"} {
		for _, kind := range []string{"symlink", "hardlink", "fifo", "public"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				f := setup(t)
				f.store.Close()
				path := filepath.Join(f.dir, name)
				if kind == "public" {
					if err := os.Chmod(path, 0644); err != nil {
						t.Fatal(err)
					}
				} else {
					target := filepath.Join(filepath.Dir(f.dir), "target")
					if err := os.Rename(path, target); err != nil {
						t.Fatal(err)
					}
					var err error
					switch kind {
					case "symlink":
						err = os.Symlink(target, path)
					case "hardlink":
						err = os.Link(target, path)
					case "fifo":
						err = syscall.Mkfifo(path, 0600)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				if s, err := Open(f.dir); err == nil {
					s.Close()
					t.Fatal("unsafe authority file accepted")
				}
			})
		}
	}
	t.Run("directory symlink", func(t *testing.T) {
		f := setup(t)
		f.store.Close()
		alias := f.dir + "-alias"
		if err := os.Symlink(f.dir, alias); err != nil {
			t.Fatal(err)
		}
		if s, err := Open(alias); err == nil {
			s.Close()
			t.Fatal("symlink authority directory accepted")
		}
	})
	t.Run("ordinary open cannot initialize", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing")
		if s, err := Open(dir); err == nil {
			s.Close()
			t.Fatal("ordinary open initialized")
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ordinary open created directory: %v", err)
		}
	})
	t.Run("explicit initialize is repeatable", func(t *testing.T) {
		f := setup(t)
		f.store.Close()
		if err := Initialize(f.dir); err != nil {
			t.Fatal(err)
		}
		token, err := ReadOperatorToken(f.dir)
		if err != nil || token != f.token {
			t.Fatalf("initialize changed root: %v", err)
		}
	})
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func appendFixture(t *testing.T, f fixture, tail []byte) {
	t.Helper()
	path := filepath.Join(f.dir, ledgerName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, append(data, tail...))
}
