package trust

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Kind string
type Origin string
type Decision string

const (
	KindHook      Kind = "hook"
	KindPlugin    Kind = "plugin"
	KindMCPServer Kind = "mcp_server"
	KindProject   Kind = "project"

	OriginUser    Origin = "user"
	OriginPlugin  Origin = "plugin"
	OriginProject Origin = "project"

	Allowed   Decision = "allowed"
	Declined  Decision = "declined"
	Undecided Decision = "undecided"
)

type Subject struct {
	Kind   Kind
	Origin Origin
	ID     string
}

type Record struct {
	Subject
	Fingerprint Fingerprint
	Decision    Decision
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

var ErrConflict = errors.New("extension trust fingerprint conflict")

type Store interface {
	Get(ctx context.Context, subject Subject, current Fingerprint) (effective Record, previous Fingerprint, err error)
	Decide(ctx context.Context, subject Subject, previous, current Fingerprint, decision Decision) error
	List(ctx context.Context) ([]Record, error)
}

func (s Subject) validate() error {
	switch s.Kind {
	case KindHook, KindPlugin, KindMCPServer, KindProject:
	default:
		return fmt.Errorf("invalid extension kind %q", s.Kind)
	}
	switch s.Origin {
	case OriginUser, OriginPlugin, OriginProject:
	default:
		return fmt.Errorf("invalid extension origin %q", s.Origin)
	}
	if strings.TrimSpace(s.ID) == "" || strings.ContainsRune(s.ID, 0) {
		return errors.New("invalid extension subject ID")
	}
	return nil
}

func (f Fingerprint) valid() bool {
	return len(f) == 64 && strings.Trim(string(f), "0123456789abcdef") == ""
}
