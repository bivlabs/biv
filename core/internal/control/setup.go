package control

import (
	"fmt"
	"slices"
	"time"
)

const SetupRenewal = 7 * 24 * time.Hour

var (
	setupTaskGrants = []string{"auth.read", "control", "exec", "memory.user.read", "memory.user.write",
		"memory.workspace.read", "memory.workspace.write", "read", "submit", "write"}
	setupManagementGrants = []string{"auth.read", ManageGrant, "read"}
)

const (
	SetupCreated   = "created"
	SetupRenewed   = "renewed"
	SetupUnchanged = "unchanged"
)

type SetupResult struct {
	Status     string    `json:"status"`
	ExpiresAt  time.Time `json:"expires_at"`
	Task       Issued    `json:"task"`
	Management Issued    `json:"management"`
}

func (r SetupResult) String() string {
	return fmt.Sprintf("SetupResult{Status:%s Task:%s Management:%s}", r.Status, r.Task, r.Management)
}
func (r SetupResult) GoString() string { return r.String() }

func (s *Store) SetupClient(operator Principal, clientName string) (SetupResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.operator(operator); err != nil {
		return SetupResult{}, err
	}
	task, management := s.setupEntry(clientName, setupTaskGrants), s.setupEntry(clientName, setupManagementGrants)
	now := time.Now().UTC()
	if task != nil && management != nil && task.client.ExpiresAt.Sub(now) > SetupRenewal &&
		management.client.ExpiresAt.Sub(now) > SetupRenewal {
		expires := task.client.ExpiresAt
		if management.client.ExpiresAt.Before(expires) {
			expires = management.client.ExpiresAt
		}
		return SetupResult{Status: SetupUnchanged, ExpiresAt: expires,
			Task:       Issued{Token: s.token("client", task.client.ID), Client: task.client.clone()},
			Management: Issued{Token: s.token("client", management.client.ID), Client: management.client.clone()}}, nil
	}
	result := SetupResult{Status: SetupCreated, ExpiresAt: now.Add(MaxClientLifetime).Truncate(time.Second)}
	if task != nil || management != nil {
		result.Status = SetupRenewed
	}
	for _, issue := range []struct {
		grants []string
		target *Issued
	}{{setupTaskGrants, &result.Task}, {setupManagementGrants, &result.Management}} {
		id, err := randomID("setup_")
		if err != nil {
			return SetupResult{}, err
		}
		issued, err := s.register(Registration{RequestID: id, ClientName: clientName, Workspaces: []string{rootScope},
			Grants: slices.Clone(issue.grants), ExpiresAt: result.ExpiresAt})
		if err != nil {
			return SetupResult{}, err
		}
		*issue.target = issued
	}
	return result, nil
}

func (s *Store) setupEntry(clientName string, grants []string) *entry {
	var latest *entry
	for _, e := range s.entries {
		if !setupShape(e, clientName, grants) || s.live(e) != nil {
			continue
		}
		if latest == nil || e.client.ExpiresAt.After(latest.client.ExpiresAt) {
			latest = e
		}
	}
	return latest
}

func setupShape(e *entry, name string, grants []string) bool {
	return e != nil && !e.transient && !e.client.Operator && e.client.ClientName == name &&
		ownerScope(e.client) && slices.Equal(e.client.Grants, grants)
}

func (p Principal) SameTaskRegistration(client string) bool {
	if p.store == nil || p.entry == nil || client == "" {
		return false
	}
	s := p.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live(p.entry) != nil {
		return false
	}
	if p.entry.client.ID == client {
		return true
	}
	name := p.entry.client.ClientName
	other := s.entries[client]
	return setupShape(p.entry, name, setupTaskGrants) && setupShape(other, name, setupTaskGrants) && !other.revoked
}
