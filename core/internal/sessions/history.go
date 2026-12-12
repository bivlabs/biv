package sessions

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
)

type ForkReference struct {
	RunID    runstate.RunID `json:"run_id"`
	Sequence uint64         `json:"sequence"`
	From     string         `json:"from,omitempty"`
}

func (ref ForkReference) Validate() error {
	if !safeID.MatchString(string(ref.RunID)) || ref.Sequence == 0 || ref.From != "" && (!filepath.IsAbs(ref.From) || filepath.Clean(ref.From) != ref.From) {
		return fmt.Errorf("%w: invalid fork reference", runstate.ErrInvalid)
	}
	return nil
}

type RouteIdentity struct {
	Provider       provider.Name
	Auth           provider.AuthMode
	Model, Binding string
}

func SameRoute(a, b RouteIdentity) bool { return a == b }

type Prior struct {
	ID                         runstate.RunID
	SessionID                  runstate.SessionID
	Index                      int
	Parent                     runstate.RunID
	Depth                      int
	Sequence                   uint64
	Running                    bool
	Fork                       *ForkReference
	Continued                  bool
	Workspace                  string
	Route                      RouteIdentity
	Imported, AllowRouteChange bool
}

func (p Prior) Precedes(current Prior) bool {
	return current.SessionID != "" && p.SessionID == current.SessionID && p.ID != current.ID && p.Index < current.Index
}

func (p Prior) TopLevel() bool { return p.Parent == "" && p.Depth == 0 }

func (p Prior) Follows(previous Prior) bool {
	return p.Workspace == previous.Workspace && (p.AllowRouteChange || previous.Imported || SameRoute(p.Route, previous.Route))
}

func (p Prior) ForkFollows(source Prior) bool {
	if p.Fork != nil && p.Fork.From != "" && p.Fork.From == source.Workspace {
		source.Workspace = p.Workspace
	}
	return p.Follows(source)
}

func (p Prior) ValidateOrigin() error {
	if p.Index < 1 || p.Fork != nil && (p.Index != 1 || p.Continued) {
		return fmt.Errorf("%w: invalid fork session origin", runstate.ErrInvalid)
	}
	return nil
}

var (
	ErrRouteMismatch = errors.New("inconsistent session route")
	ErrActivePrior   = errors.New("prior session run is still active")
)

func (p Prior) ValidatePrefix(prior []Prior) error {
	if len(prior) != p.Index-1 {
		return fmt.Errorf("%w: incomplete session history", runstate.ErrInvalid)
	}
	for i, run := range prior {
		if run.Index != i+1 || run.Fork != nil && (i != 0 || run.Continued) {
			return fmt.Errorf("%w: corrupt session ancestry", runstate.ErrInvalid)
		}
		following := p
		if i+1 < len(prior) {
			following = prior[i+1]
		}
		if !following.Follows(run) {
			return ErrRouteMismatch
		}
		if run.Running {
			return ErrActivePrior
		}
	}
	return nil
}
