package control

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxClientLifetime = 30 * 24 * time.Hour
	MaxPolicyLifetime = 5 * time.Minute
)

var (
	ErrInvalid      = errors.New("invalid capability request")
	ErrUnauthorized = errors.New("unknown capability")
	ErrForbidden    = errors.New("capability does not authorize operation")
	ErrConflict     = errors.New("capability request conflict")
	ErrExpired      = errors.New("capability expired")
	ErrRevoked      = errors.New("capability revoked")
	ErrClosed       = errors.New("capability authority unavailable")
	ErrCorrupt      = errors.New("capability authority corrupt")
	ErrLocked       = errors.New("capability authority already open")
)

var grants = []string{
	"read", "submit", "control", "write", "exec",
	"memory.workspace.read", "memory.workspace.write",
	"memory.user.read", "memory.user.write", "auth.read", "billing.api-key", ManageGrant,
}

const ManageGrant = "manage"

const rootScope = "/"

type Limits struct {
	MaxActiveRuns     int `json:"max_active_runs,omitempty"`
	StopAtLeftPercent int `json:"stop_at_left_percent,omitempty"`
}

const (
	MaxActiveRunsLimit     = 64
	StopAtLeftPercentLimit = 99
)

type Registration struct {
	RequestID  string    `json:"request_id"`
	ClientName string    `json:"client_name"`
	Workspaces []string  `json:"workspaces"`
	Grants     []string  `json:"grants"`
	ExpiresAt  time.Time `json:"expires_at"`
	Limits
}

type Descriptor struct {
	ID         string    `json:"client_id"`
	ClientName string    `json:"client_name"`
	Workspaces []string  `json:"workspaces"`
	Grants     []string  `json:"grants"`
	ExpiresAt  time.Time `json:"expires_at"`
	GoalID     string    `json:"goal_id,omitempty"`
	Operator   bool      `json:"operator,omitempty"`
	Limits
}

func (d Descriptor) clone() Descriptor {
	d.Workspaces = slices.Clone(d.Workspaces)
	d.Grants = slices.Clone(d.Grants)
	return d
}

type Issued struct {
	Token  string     `json:"token"`
	Client Descriptor `json:"client"`
}

func (i Issued) String() string {
	return fmt.Sprintf("Issued{Client:%s Token:[redacted]}", i.Client.ID)
}
func (i Issued) GoString() string { return i.String() }

type entry struct {
	registrationSequence uint64
	client               Descriptor
	request              Registration
	done                 chan struct{}
	timer                *time.Timer
	ended                bool
	revoked              bool
	transient            bool
	tokenHash            [32]byte
}

type Principal struct {
	store *Store
	entry *entry
}

var closedSignal = func() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }()

func (p Principal) Descriptor() Descriptor {
	if p.store == nil || p.entry == nil {
		return Descriptor{}
	}
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	return p.entry.client.clone()
}

func (p Principal) Done() <-chan struct{} {
	if p.store == nil || p.entry == nil {
		return closedSignal
	}
	return p.entry.done
}

func (p Principal) check(test func(Descriptor) bool) bool {
	if p.store == nil || p.entry == nil {
		return false
	}
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	return p.store.live(p.entry) == nil && test(p.entry.client)
}

func (p Principal) Valid() bool { return p.check(func(Descriptor) bool { return true }) }
func (p Principal) IsOperator() bool {
	return p.check(func(d Descriptor) bool { return d.Operator })
}
func (p Principal) HasGrant(grant string) bool {
	return p.check(func(d Descriptor) bool { return d.Operator || slices.Contains(d.Grants, grant) })
}
func (p Principal) AllowsWorkspace(workspace string) bool {
	return p.check(func(d Descriptor) bool { return d.Operator || inScope(d, workspace) })
}

func (p Principal) OwnerScope() bool {
	return p.check(func(d Descriptor) bool { return d.Operator || ownerScope(d) })
}

func ownerScope(d Descriptor) bool {
	return d.GoalID == "" && len(d.Workspaces) == 1 && d.Workspaces[0] == rootScope
}

func inScope(d Descriptor, workspace string) bool {
	if ownerScope(d) {
		return validWorkspace(workspace, false) == nil
	}
	return slices.Contains(d.Workspaces, workspace)
}
func (p Principal) AllowsGoal(goalID string) bool {
	return p.check(func(d Descriptor) bool { return d.GoalID == "" || d.GoalID == goalID })
}
func (p Principal) Allows(workspace, goalID, grant string) bool {
	return p.check(func(d Descriptor) bool {
		return d.Operator || (inScope(d, workspace) &&
			(d.GoalID == "" || d.GoalID == goalID) && slices.Contains(d.Grants, grant))
	})
}

type Store struct {
	effectFence sync.RWMutex
	challenges  map[string]*Pairing
	mu          sync.Mutex
	root        *os.Root
	lock        *os.File
	file        *os.File
	key         []byte
	entries     map[string]*entry
	tokens      map[[32]byte]*entry
	requests    map[string]*entry
	sequence    uint64
	previous    string
	size        int64
	closed      bool
	broken      bool
}

func (s *Store) live(e *entry) error {
	if s.closed || s.broken {
		return ErrClosed
	}
	if e.revoked {
		return ErrRevoked
	}
	if e.ended {
		return ErrExpired
	}
	if !e.client.ExpiresAt.IsZero() && !time.Now().Before(e.client.ExpiresAt) {
		s.end(e)
		return ErrExpired
	}
	return nil
}

func (s *Store) end(e *entry) {
	if !e.ended {
		e.ended = true
		if e.timer != nil {
			e.timer.Stop()
		}
		close(e.done)
		if e.transient {
			delete(s.tokens, e.tokenHash)
			delete(s.entries, e.client.ID)
		}
	}
}

func (s *Store) activate(e *entry, token string) {
	e.tokenHash = sha256.Sum256([]byte(token))
	s.tokens[e.tokenHash] = e
	if !e.client.ExpiresAt.IsZero() {
		e.timer = time.AfterFunc(time.Until(e.client.ExpiresAt), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.end(e)
		})
	}
	if e.revoked {
		s.end(e)
	}
}

func (s *Store) token(domain, id string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("biv-core-control-v1\x00" + domain + "\x00" + id))
	return "ppc1_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Store) Authenticate(token string) (Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.broken {
		return Principal{}, ErrClosed
	}
	e := s.tokens[sha256.Sum256([]byte(token))]
	if e == nil {
		return Principal{}, ErrUnauthorized
	}
	if err := s.live(e); err != nil {
		return Principal{}, err
	}
	return Principal{store: s, entry: e}, nil
}

func (s *Store) Client(id string) (Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.broken {
		return Principal{}, ErrClosed
	}
	e := s.entries[id]
	if e == nil || e.client.Operator || e.transient {
		return Principal{}, ErrUnauthorized
	}
	if err := s.live(e); err != nil {
		return Principal{}, err
	}
	return Principal{store: s, entry: e}, nil
}

func (s *Store) operator(p Principal) error {
	if p.store != s || p.entry == nil {
		return ErrForbidden
	}
	if err := s.live(p.entry); err != nil {
		return err
	}
	if !p.entry.client.Operator {
		return ErrForbidden
	}
	return nil
}

func (s *Store) Register(operator Principal, input Registration) (Issued, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.operator(operator); err != nil {
		return Issued{}, err
	}
	return s.register(input)
}

func (s *Store) register(input Registration) (Issued, error) {
	request, err := canonicalRequest(input, false)
	if err != nil {
		return Issued{}, err
	}
	if prior := s.requests[request.RequestID]; prior != nil {
		a, _ := json.Marshal(prior.request)
		b, _ := json.Marshal(request)
		if string(a) != string(b) {
			return Issued{}, ErrConflict
		}
		return Issued{Token: s.token("client", prior.client.ID), Client: prior.client.clone()}, nil
	}
	now := time.Now().UTC()
	if !request.ExpiresAt.After(now) || request.ExpiresAt.Sub(now) > MaxClientLifetime {
		return Issued{}, ErrInvalid
	}
	if _, err := canonicalRequest(request, true); err != nil {
		return Issued{}, err
	}
	id, err := randomID("client_")
	if err != nil {
		return Issued{}, err
	}
	record := event{Kind: "register", Time: now, ClientID: id, Request: &request}
	if err := s.append(record); err != nil {
		return Issued{}, err
	}
	e := s.entries[id]
	token := s.token("client", id)
	s.activate(e, token)
	return Issued{Token: token, Client: e.client.clone()}, nil
}

func (s *Store) Revoke(operator Principal, clientID string) error {
	s.effectFence.Lock()
	defer s.effectFence.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.operator(operator); err != nil {
		return err
	}
	e := s.entries[clientID]
	if e == nil || e.client.Operator || e.transient {
		return ErrInvalid
	}
	if e.revoked {
		return nil
	}
	if err := s.append(event{Kind: "revoke", Time: time.Now().UTC(), ClientID: clientID}); err != nil {
		return err
	}
	s.end(e)
	return nil
}

func (s *Store) IssuePolicy(workspace, goalID string, ttl time.Duration) (Issued, func(), error) {
	if !validText(goalID, 128) || ttl <= 0 || ttl > MaxPolicyLifetime || validWorkspace(workspace, true) != nil {
		return Issued{}, nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.broken {
		return Issued{}, nil, ErrClosed
	}
	id, err := randomID("policy_")
	if err != nil {
		return Issued{}, nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Issued{}, nil, err
	}
	token := "ppc1_" + base64.RawURLEncoding.EncodeToString(secret)
	e := &entry{client: Descriptor{ID: id, ClientName: "runtime policy", Workspaces: []string{workspace},
		Grants: []string{"read", "memory.workspace.read"}, GoalID: goalID, ExpiresAt: time.Now().UTC().Add(ttl)},
		done: make(chan struct{}), transient: true}
	s.entries[id] = e
	s.activate(e, token)
	release := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		e.revoked = true
		s.end(e)
	}
	return Issued{Token: token, Client: e.client.clone()}, release, nil
}

func (s *Store) Close() error {
	s.effectFence.Lock()
	defer s.effectFence.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	for _, e := range s.entries {
		s.end(e)
	}
	clear(s.key)
	return errors.Join(s.file.Close(), syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN), s.lock.Close(), s.root.Close())
}

func randomID(prefix string) (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(value[:]), nil
}

func validText(value string, limit int) bool {
	return len(value) > 0 && len(value) <= limit && utf8.ValidString(value) &&
		strings.TrimSpace(value) == value && !strings.ContainsFunc(value, unicode.IsControl)
}

func validWorkspace(path string, filesystem bool) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return ErrInvalid
	}
	if filesystem {
		for parent := path; ; parent = filepath.Dir(parent) {
			resolved, err := filepath.EvalSymlinks(parent)
			if err == nil {
				if resolved != parent {
					return ErrInvalid
				}
				break
			}
			if !errors.Is(err, os.ErrNotExist) || parent == filepath.Dir(parent) {
				return ErrInvalid
			}
		}
	}
	return nil
}

func canonicalRequest(input Registration, filesystem bool) (Registration, error) {
	if !validText(input.RequestID, 128) || !validText(input.ClientName, 128) ||
		strings.EqualFold(input.ClientName, "operator") || strings.EqualFold(input.ClientName, "admin") ||
		input.ExpiresAt.IsZero() || len(input.Workspaces) == 0 || len(input.Workspaces) > 128 ||
		len(input.Grants) == 0 || len(input.Grants) > len(grants) ||
		input.MaxActiveRuns < 0 || input.MaxActiveRuns > MaxActiveRunsLimit ||
		input.StopAtLeftPercent < 0 || input.StopAtLeftPercent > StopAtLeftPercentLimit {
		return Registration{}, ErrInvalid
	}
	input.Workspaces = slices.Clone(input.Workspaces)
	input.Grants = slices.Clone(input.Grants)
	input.ExpiresAt = input.ExpiresAt.UTC()
	slices.Sort(input.Workspaces)
	slices.Sort(input.Grants)
	for i, path := range input.Workspaces {
		if len(path) > 4096 || validWorkspace(path, filesystem) != nil || (i > 0 && path == input.Workspaces[i-1]) ||
			path == rootScope && len(input.Workspaces) > 1 {
			return Registration{}, ErrInvalid
		}
	}
	for i, grant := range input.Grants {
		if !slices.Contains(grants, grant) || (i > 0 && grant == input.Grants[i-1]) ||
			grant == ManageGrant && (len(input.Workspaces) != 1 || input.Workspaces[0] != rootScope) {
			return Registration{}, ErrInvalid
		}
	}
	return input, nil
}
