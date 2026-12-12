package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/runstate"
)

const applicabilityPreviewLifetime = 5 * time.Minute

type memoryApplicabilityState struct {
	key      [32]byte
	previews map[string]applicabilityPreview
}

type applicabilityPreview struct {
	Principal string
	Key       memory.ControlKey
	Revision  uint64
	Digest    string
	Actions   []string
	ExpiresAt time.Time
	Record    memory.ApplicabilityRecord
}

func (tokens *memoryApplicabilityState) prepareLocked(now func() time.Time) error {
	if tokens.previews == nil {
		if _, err := rand.Read(tokens.key[:]); err != nil {
			return applicabilityError("unavailable", "Shared-memory previews are temporarily unavailable.")
		}
		tokens.previews = map[string]applicabilityPreview{}
	}
	at := now()
	for token, preview := range tokens.previews {
		if !at.Before(preview.ExpiresAt) {
			delete(tokens.previews, token)
		}
	}
	return nil
}

func (state *memoryApplicabilityState) previewMAC(nonce string, preview applicabilityPreview) ([]byte, error) {
	data, err := json.Marshal(struct {
		Purpose string
		Nonce   string
		Preview applicabilityPreview
	}{"memory-applicability-preview-v1", nonce, preview})
	if err != nil {
		return nil, err
	}
	sign := hmac.New(sha256.New, state.key[:])
	if _, err := sign.Write(data); err != nil {
		return nil, err
	}
	return sign.Sum(nil), nil
}

func (tokens *memoryApplicabilityState) issueApplicabilityPreviewLocked(now func() time.Time, item *MemoryApplicabilityItem, record memory.ApplicabilityRecord,
	access MemoryApplicabilityAccess, key memory.ControlKey) error {
	if len(item.AllowedActions) == 0 {
		return nil
	}
	if err := tokens.prepareLocked(now); err != nil {
		return err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return applicabilityError("unavailable", "Shared-memory previews are temporarily unavailable.")
	}
	nonce := base64.RawURLEncoding.EncodeToString(random[:])
	preview := applicabilityPreview{Principal: access.Principal, Key: key, Revision: item.Revision,
		Digest: item.Digest, Actions: slices.Clone(item.AllowedActions), ExpiresAt: now().Add(applicabilityPreviewLifetime),
		Record: record}
	signature, err := tokens.previewMAC(nonce, preview)
	if err != nil {
		return applicabilityError("unavailable", "The shared-memory preview could not be prepared.")
	}
	item.Token = nonce + "." + base64.RawURLEncoding.EncodeToString(signature)
	at := preview.ExpiresAt
	item.TokenExpiresAt = &at
	tokens.previews[item.Token] = preview
	return nil
}

func (tokens *memoryApplicabilityState) readApplicabilityPreviewLocked(now func() time.Time, change MemoryApplicabilityChange, access MemoryApplicabilityAccess) (applicabilityPreview, error) {
	stale := applicabilityError("stale", "This shared-memory preview changed or expired. Open it again.")
	if tokens.previews == nil {
		return applicabilityPreview{}, stale
	}
	preview, found := tokens.previews[change.Token]
	nonce, encoded, separated := strings.Cut(change.Token, ".")
	signature, err := base64.RawURLEncoding.DecodeString(encoded)
	if !found || !separated || err != nil || !now().Before(preview.ExpiresAt) ||
		preview.Principal != access.Principal || preview.Key != change.ControlKey ||
		preview.Record.ID != change.ID || preview.Revision != change.ExpectedRevision ||
		preview.Digest != change.Digest || !slices.Contains(preview.Actions, change.Action) {
		return applicabilityPreview{}, stale
	}
	expected, err := tokens.previewMAC(nonce, preview)
	if err != nil || !hmac.Equal(signature, expected) {
		return applicabilityPreview{}, stale
	}
	return preview, nil
}

type applicabilityCursor struct {
	Principal string            `json:"principal"`
	Key       memory.ControlKey `json:"context"`
	ID        string            `json:"id,omitempty"`
	LocalUID  string            `json:"local_uid,omitempty"`
	LocalRev  uint64            `json:"local_revision,omitempty"`
	After     string            `json:"after"`
}

func (tokens *memoryApplicabilityState) applicabilityCursorLocked(now func() time.Time, query MemoryApplicabilityQuery, principal, after string) (string, error) {
	if err := tokens.prepareLocked(now); err != nil {
		return "", err
	}
	value := applicabilityCursor{principal, query.ControlKey, query.ID, query.LocalUID, query.LocalRevision, after}
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sign := hmac.New(sha256.New, tokens.key[:])
	if _, err := sign.Write(append([]byte("memory-applicability-cursor-v1\n"), body...)); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(sign.Sum(nil)), nil
}

func (tokens *memoryApplicabilityState) readApplicabilityCursorLocked(query MemoryApplicabilityQuery, principal string) (string, error) {
	if query.Cursor == "" {
		return "", nil
	}
	invalid := applicabilityError("invalid", "The shared-memory page belongs to a different or expired view.")
	bodyText, signatureText, found := strings.Cut(query.Cursor, ".")
	body, err := base64.RawURLEncoding.DecodeString(bodyText)
	if !found || err != nil || tokens.previews == nil {
		return "", invalid
	}
	var cursor applicabilityCursor
	if err := json.Unmarshal(body, &cursor); err != nil || cursor.Principal != principal || cursor.Key != query.ControlKey ||
		cursor.ID != query.ID || cursor.LocalUID != query.LocalUID || cursor.LocalRev != query.LocalRevision ||
		!runstate.ValidSHA256(cursor.After) {
		return "", invalid
	}
	sign := hmac.New(sha256.New, tokens.key[:])
	if _, err := sign.Write(append([]byte("memory-applicability-cursor-v1\n"), body...)); err != nil {
		return "", err
	}
	signature, err := base64.RawURLEncoding.DecodeString(signatureText)
	if err != nil || !hmac.Equal(signature, sign.Sum(nil)) {
		return "", invalid
	}
	return cursor.After, nil
}

type MemoryApplicabilityError struct {
	Code    string
	Message string
}

func (err *MemoryApplicabilityError) Error() string { return err.Message }

func applicabilityError(code, message string) error {
	return &MemoryApplicabilityError{Code: "memory_applicability_" + code, Message: message}
}

type MemoryApplicabilityQuery struct {
	memory.ControlKey
	ID            string
	LocalUID      string
	LocalRevision uint64
	Limit         int
	Cursor        string
}

func (query MemoryApplicabilityQuery) normalize() (MemoryApplicabilityQuery, error) {
	if query.ControlKey.Validate() != nil || query.ID != "" && !runstate.ValidSHA256(query.ID) ||
		query.LocalUID != "" && !memory.ValidUID(query.LocalUID) ||
		(query.LocalUID == "") != (query.LocalRevision == 0) || query.ID != "" && query.LocalUID != "" ||
		query.Limit < 0 || query.Limit > 200 {
		return query, applicabilityError("invalid", "Choose one valid shared-memory view and an existing conversation.")
	}
	if query.Limit == 0 {
		query.Limit = 50
	}
	return query, nil
}

type MemoryApplicabilityChange struct {
	Version int `json:"version"`
	memory.ControlKey
	ID               string    `json:"id"`
	ExpectedRevision uint64    `json:"expected_revision"`
	Digest           string    `json:"digest"`
	Token            string    `json:"token"`
	Action           string    `json:"action"`
	RequestID        string    `json:"request_id"`
	OwnerInput       *struct{} `json:"owner_input"`
}

func (change *MemoryApplicabilityChange) UnmarshalJSON(raw []byte) error {
	fields, err := observationObject(raw, "version", "workspace", "session_id", "id", "expected_revision",
		"digest", "token", "action", "request_id", "owner_input")
	if err != nil || len(fields) != 10 {
		return applicabilityError("invalid", "A shared-memory action requires its exact preview and explicit input.")
	}
	owner, err := observationObject(fields["owner_input"])
	if err != nil || len(owner) != 0 {
		return applicabilityError("invalid", "The shared-memory input marker must be an empty object.")
	}
	type plain MemoryApplicabilityChange
	var value plain
	if err := json.Unmarshal(raw, &value); err != nil {
		return applicabilityError("invalid", "The shared-memory action has an invalid field.")
	}
	*change = MemoryApplicabilityChange(value)
	return change.validate()
}

func (change MemoryApplicabilityChange) validate() error {
	if change.Version != 1 || change.ControlKey.Validate() != nil || !runstate.ValidSHA256(change.ID) ||
		!runstate.ValidSHA256(change.Digest) || change.Token == "" || change.OwnerInput == nil ||
		!safeID.MatchString(change.RequestID) || len(change.RequestID) > 80 ||
		!slices.Contains([]string{"confirm", "declare", "dismiss", "withdraw"}, change.Action) {
		return applicabilityError("invalid", "The shared-memory action needs a valid version, preview and request ID.")
	}
	return nil
}

func (change MemoryApplicabilityChange) String() string {
	return fmt.Sprintf("MemoryApplicabilityChange{ID:%s Action:%s Token:[redacted]}", change.ID, change.Action)
}

func (change MemoryApplicabilityChange) GoString() string { return change.String() }

type MemoryApplicabilityItem struct {
	ID             string     `json:"id"`
	Revision       uint64     `json:"revision"`
	State          string     `json:"state"`
	Scope          string     `json:"scope"`
	Digest         string     `json:"digest"`
	AllowedActions []string   `json:"allowed_actions"`
	Reason         string     `json:"reason,omitempty"`
	Basis          string     `json:"basis,omitempty"`
	Type           string     `json:"type,omitempty"`
	Subject        string     `json:"subject,omitempty"`
	Side           string     `json:"side,omitempty"`
	Text           string     `json:"text,omitempty"`
	ProjectCount   int        `json:"project_count,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Token          string     `json:"token,omitempty"`
	TokenExpiresAt *time.Time `json:"token_expires_at,omitempty"`
}

type MemoryApplicabilityList struct {
	Version    int                       `json:"version"`
	Items      []MemoryApplicabilityItem `json:"items"`
	NextCursor string                    `json:"next_cursor,omitempty"`
}

type MemoryApplicabilityReceipt struct {
	Version          int       `json:"version"`
	ID               string    `json:"id"`
	Scope            string    `json:"scope"`
	Action           string    `json:"action"`
	State            string    `json:"state"`
	RequestID        string    `json:"request_id"`
	ExpectedRevision uint64    `json:"expected_revision"`
	Revision         uint64    `json:"revision"`
	Digest           string    `json:"digest"`
	Time             time.Time `json:"time"`
}

type MemoryApplicabilityAccess struct {
	Owner     bool
	Principal string
	CanChange bool
	Run       func(RunID) bool
	Key       func(memory.Key) bool
	Source    func(memory.Source) bool
	Commit    func(context.Context, func() error) error
}

func applicabilityReceipt(record memory.Record) MemoryApplicabilityReceipt {
	change := record.Applicability
	return MemoryApplicabilityReceipt{Version: 1, ID: change.ID, Scope: "user", Action: change.Action,
		State: change.State(), RequestID: change.RequestID, ExpectedRevision: change.ExpectedRevision,
		Revision: record.Revision, Digest: change.Digest, Time: record.Time}
}
