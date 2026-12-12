package protocol

import (
	"fmt"
	"slices"
	"time"
)

type MemoryApplicabilityQuery struct {
	Workspace     string
	SessionID     string
	ID            string
	LocalUID      string
	LocalRevision uint64
	Limit         int
	Cursor        string
}

func (q MemoryApplicabilityQuery) Validate() error {
	if !validMemoryWorkspace(q.Workspace) || ValidateID(q.SessionID) != nil ||
		q.ID != "" && !GoalDigest(q.ID) ||
		(q.LocalUID == "") != (q.LocalRevision == 0) ||
		q.LocalUID != "" && ValidateID(q.LocalUID) != nil ||
		q.ID != "" && q.LocalUID != "" || q.Limit < 0 || q.Limit > 200 ||
		q.Cursor != "" && (q.ID != "" || q.LocalUID != "") {
		return fmt.Errorf("%w: invalid memory applicability lookup", ErrInvalid)
	}
	return nil
}

type MemoryApplicabilityPage struct {
	Version    int                       `json:"version"`
	Items      []MemoryApplicabilityItem `json:"items"`
	NextCursor string                    `json:"next_cursor,omitempty"`
}

type MemoryApplicabilityItem struct {
	ID             string   `json:"id"`
	Revision       uint64   `json:"revision"`
	State          string   `json:"state"`
	Scope          string   `json:"scope"`
	Digest         string   `json:"digest"`
	AllowedActions []string `json:"allowed_actions"`
	Reason         string   `json:"reason,omitempty"`
	Basis          string   `json:"basis,omitempty"`
	Type           string   `json:"type,omitempty"`
	Subject        string   `json:"subject,omitempty"`
	Side           string   `json:"side,omitempty"`
	Text           string   `json:"text,omitempty"`
	ProjectCount   int      `json:"project_count,omitempty"`
	ExpiresAt      string   `json:"expires_at,omitempty"`
	Token          string   `json:"token,omitempty"`
	TokenExpiresAt string   `json:"token_expires_at,omitempty"`
}

func DecodeMemoryApplicabilityPage(data []byte, query MemoryApplicabilityQuery) (MemoryApplicabilityPage, error) {
	var page MemoryApplicabilityPage
	if err := decodeWorkWire(data, &page); err != nil {
		return MemoryApplicabilityPage{}, fmt.Errorf("%w: invalid memory applicability page", ErrProtocol)
	}
	limit := query.Limit
	if limit == 0 {
		limit = 50
	}
	selected := query.ID != "" || query.LocalUID != ""
	if page.Version != 1 || len(page.Items) > limit || selected && (len(page.Items) != 1 || page.NextCursor != "") ||
		page.NextCursor != "" && (len(page.Items) == 0 || page.NextCursor == query.Cursor) {
		return MemoryApplicabilityPage{}, fmt.Errorf("%w: invalid memory applicability page bounds", ErrProtocol)
	}
	for index, item := range page.Items {
		if !item.valid() || query.ID != "" && item.ID != query.ID ||
			index > 0 && page.Items[index-1].ID >= item.ID ||
			query.LocalUID == "" && slices.Contains(item.AllowedActions, "declare") ||
			query.LocalUID != "" && slices.Contains(item.AllowedActions, "confirm") ||
			!selected && item.State != "pending" && slices.Contains(item.AllowedActions, "confirm") {
			return MemoryApplicabilityPage{}, fmt.Errorf("%w: invalid memory applicability item", ErrProtocol)
		}
	}
	return page, nil
}

func (i MemoryApplicabilityItem) valid() bool {
	if !GoalDigest(i.ID) || !GoalDigest(i.Digest) || i.Scope != "user" ||
		!slices.Contains([]string{"pending", "active", "held", "dismissed", "withdrawn"}, i.State) ||
		(i.State == "pending") != (i.Revision == 0) ||
		i.Reason != "" && !slices.Contains([]string{"basis_changed", "basis_unavailable", "source_excluded", "expired"}, i.Reason) {
		return false
	}
	full := i.Basis != ""
	if !full {
		if i.State == "pending" || i.Type != "" || i.Subject != "" || i.Side != "" || i.Text != "" || i.ProjectCount != 0 || i.ExpiresAt != "" {
			return false
		}
	} else {
		if i.Text == "" || !(i.Basis == "two_projects" && i.ProjectCount == 2 || i.Basis == "owner_declaration" && i.ProjectCount == 1) {
			return false
		}
		switch i.Type {
		case "preference":
			if i.Subject != "" || i.Side != "" {
				return false
			}
		case "boundary", "agreement":
			if i.Basis != "owner_declaration" || i.Subject != "" || i.Side != "" {
				return false
			}
		case "lesson":
			if i.Basis != "two_projects" || i.Subject != "self" || i.Side != "sustain" && i.Side != "improve" {
				return false
			}
		default:
			return false
		}
	}
	if i.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, i.ExpiresAt); err != nil {
			return false
		}
	}
	if (len(i.AllowedActions) == 0) != (i.Token == "") || (i.Token == "") != (i.TokenExpiresAt == "") {
		return false
	}
	if i.Token != "" {
		if _, err := time.Parse(time.RFC3339Nano, i.TokenExpiresAt); err != nil {
			return false
		}
	}
	for index, action := range i.AllowedActions {
		if slices.Contains(i.AllowedActions[:index], action) {
			return false
		}
		switch action {
		case "confirm":
			if !full || i.Basis != "two_projects" || i.State == "active" {
				return false
			}
		case "declare":
			if !full || i.Basis != "owner_declaration" {
				return false
			}
		case "dismiss":
			if !full || i.State != "pending" || i.Basis != "two_projects" {
				return false
			}
		case "withdraw":
			if i.State != "active" && i.State != "held" {
				return false
			}
		default:
			return false
		}
	}
	return true
}
