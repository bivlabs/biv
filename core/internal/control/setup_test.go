package control

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func setupPair(t *testing.T, f fixture, name string, left time.Duration) (Issued, Issued) {
	t.Helper()
	expires := time.Now().UTC().Add(left)
	task, _ := issue(t, f, Registration{RequestID: name + "-task", ClientName: name, Workspaces: []string{rootScope},
		Grants: slices.Clone(setupTaskGrants), ExpiresAt: expires})
	management, _ := issue(t, f, Registration{RequestID: name + "-management", ClientName: name, Workspaces: []string{rootScope},
		Grants: slices.Clone(setupManagementGrants), ExpiresAt: expires})
	return task, management
}

func TestSetupClientIssuesOwnerScopePairOnceAndKeepsIt(t *testing.T) {
	f := setup(t)
	first, err := f.store.SetupClient(f.operator, "biv")
	if err != nil || first.Status != SetupCreated {
		t.Fatalf("first setup: %v %v", first, err)
	}
	if until := time.Until(first.ExpiresAt); until <= MaxClientLifetime-time.Minute || until > MaxClientLifetime {
		t.Fatalf("setup expiry: %v", first.ExpiresAt)
	}
	task, err := f.store.Authenticate(first.Task.Token)
	if err != nil || !task.OwnerScope() || !task.Allows(f.workspace, "", "write") || task.HasGrant(ManageGrant) ||
		task.HasGrant("billing.api-key") || task.IsOperator() {
		t.Fatalf("task capability: %+v %v", task.Descriptor(), err)
	}
	management, err := f.store.Authenticate(first.Management.Token)
	if err != nil || !management.OwnerScope() || !management.HasGrant(ManageGrant) || management.HasGrant("submit") ||
		management.IsOperator() {
		t.Fatalf("management capability: %+v %v", management.Descriptor(), err)
	}
	if _, err := f.store.Register(management, request(f)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("management capability registered a client: %v", err)
	}
	if _, err := f.store.SetupClient(management, "biv"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("management capability ran setup: %v", err)
	}
	if text := first.String() + first.GoString(); strings.Contains(text, first.Task.Token) || strings.Contains(text, first.Management.Token) {
		t.Fatal("setup result formatting exposed a token")
	}
	f.store.Close()
	reopened, err := Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	operator, err := reopened.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	again, err := reopened.SetupClient(operator, "biv")
	if err != nil || again.Status != SetupUnchanged || again.Task.Token != first.Task.Token ||
		again.Management.Token != first.Management.Token || !again.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("repeated setup after reopening: %v %v", again, err)
	}
}

func TestSetupClientRenewsWithinSevenDaysAndLeavesOldKeysValid(t *testing.T) {
	f := setup(t)
	oldTask, oldManagement := setupPair(t, f, "biv", SetupRenewal-time.Hour)
	renewed, err := f.store.SetupClient(f.operator, "biv")
	if err != nil || renewed.Status != SetupRenewed || renewed.Task.Token == oldTask.Token ||
		renewed.Management.Token == oldManagement.Token {
		t.Fatalf("renewal: %v %v", renewed, err)
	}
	for _, token := range []string{oldTask.Token, oldManagement.Token, renewed.Task.Token, renewed.Management.Token} {
		if _, err := f.store.Authenticate(token); err != nil {
			t.Fatalf("a key stopped working at renewal: %v", err)
		}
	}
	if again, err := f.store.SetupClient(f.operator, "biv"); err != nil || again.Status != SetupUnchanged ||
		again.Task.Token != renewed.Task.Token {
		t.Fatalf("setup after renewal: %v %v", again, err)
	}

	g := setup(t)
	keptTask, keptManagement := setupPair(t, g, "biv", SetupRenewal+time.Hour)
	kept, err := g.store.SetupClient(g.operator, "biv")
	if err != nil || kept.Status != SetupUnchanged || kept.Task.Token != keptTask.Token || kept.Management.Token != keptManagement.Token {
		t.Fatalf("more than seven days left: %v %v", kept, err)
	}
	if other, err := g.store.SetupClient(g.operator, "other-client"); err != nil || other.Status != SetupCreated {
		t.Fatalf("another client's name reused this pair: %v %v", other, err)
	}
}

func TestSameTaskRegistration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	f := setup(t)
	first, management := setupPair(t, f, "biv", time.Hour)
	pair, err := f.store.SetupClient(f.operator, "biv")
	if err != nil || pair.Status != SetupRenewed {
		t.Fatalf("renewal: %s %v", pair.Status, err)
	}
	current, err := f.store.Authenticate(pair.Task.Token)
	if err != nil {
		t.Fatal(err)
	}
	if !current.SameTaskRegistration(pair.Task.Client.ID) || !current.SameTaskRegistration(first.Client.ID) {
		t.Fatal("renewed task did not recognize both registrations")
	}
	if current.SameTaskRegistration("") || current.SameTaskRegistration("absent") || current.SameTaskRegistration(management.Client.ID) {
		t.Fatal("matched a missing or management registration")
	}
	for _, tc := range []struct {
		name   string
		change func(*entry)
		shared bool
	}{
		{"expired", func(e *entry) { e.client.ExpiresAt = time.Now().Add(-time.Hour) }, true},
		{"other-name", func(e *entry) { e.client.ClientName = "other" }, false},
		{"other-grants", func(e *entry) { e.client.Grants = []string{"read", "submit"} }, false},
		{"management", func(e *entry) { e.client.Grants = setupManagementGrants }, false},
		{"revoked", func(e *entry) { e.revoked = true }, false},
		{"operator", func(e *entry) { e.client.Operator = true }, false},
		{"transient", func(e *entry) { e.transient = true }, false},
		{"scoped", func(e *entry) { e.client.Workspaces = []string{f.workspace} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := first.Client.clone()
			d.ID = "earlier-" + tc.name
			e := &entry{client: d, done: make(chan struct{})}
			tc.change(e)
			f.store.mu.Lock()
			f.store.entries[d.ID] = e
			f.store.mu.Unlock()
			other := Principal{f.store, e}
			if current.SameTaskRegistration(d.ID) != tc.shared || other.SameTaskRegistration(pair.Task.Client.ID) {
				t.Fatal("unexpected cross-registration match")
			}
			if other.Valid() && !other.SameTaskRegistration(d.ID) {
				t.Fatal("lost exact match")
			}
		})
	}
}

func TestManageGrantRequiresOwnerScope(t *testing.T) {
	f := setup(t)
	r := request(f)
	r.Grants = []string{"read", ManageGrant}
	if _, err := f.store.Register(f.operator, r); !errors.Is(err, ErrInvalid) {
		t.Fatalf("manage granted to an exact scope: %v", err)
	}
	r.Workspaces = []string{rootScope}
	if _, err := f.store.Register(f.operator, r); err != nil {
		t.Fatalf("owner-scope manage registration: %v", err)
	}
}
