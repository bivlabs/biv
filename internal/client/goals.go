package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Goals(ctx context.Context, workspace string) ([]protocol.GoalView, error) {
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return nil, fmt.Errorf("%w: goal list needs an absolute workspace", protocol.ErrInvalid)
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/goals?workspace="+url.QueryEscape(workspace), nil)
	if err != nil {
		return nil, err
	}
	var goals []protocol.GoalView
	if err := json.Unmarshal(data, &goals); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, goal := range goals {
		if seen[goal.ID] || goal.Spec.Template.Workspace != workspace {
			return nil, fmt.Errorf("%w: goal list repeats an ID or changes workspace", protocol.ErrProtocol)
		}
		seen[goal.ID] = true
	}
	return goals, nil
}

func (c *Client) Goal(ctx context.Context, id string) (protocol.GoalView, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.GoalView{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/goals/"+id, nil)
	if err != nil {
		return protocol.GoalView{}, err
	}
	var goal protocol.GoalView
	if err := json.Unmarshal(data, &goal); err != nil {
		return protocol.GoalView{}, err
	}
	if goal.ID != id {
		return protocol.GoalView{}, fmt.Errorf("%w: goal snapshot changed identity", protocol.ErrProtocol)
	}
	return goal, nil
}

func (c *Client) CreateGoal(ctx context.Context, spec protocol.GoalSpec) (protocol.GoalEvent, error) {
	if protocol.ValidateID(spec.RequestID) != nil || spec.Template.Validate() != nil ||
		spec.Template.Intent == nil || spec.Template.Goal != nil || spec.Template.ReviewReference != nil ||
		spec.Template.Fork != nil || spec.Template.OwnerInput != nil || spec.Policy.Validate() != nil || spec.Limits.Validate() != nil {
		return protocol.GoalEvent{}, fmt.Errorf("%w: invalid goal specification", protocol.ErrInvalid)
	}
	spec.Template.Workspace = filepath.Clean(spec.Template.Workspace)
	spec.Commands = slices.Clone(spec.Commands)
	for i := range spec.Commands {
		if spec.Commands[i].Cwd == "" {
			spec.Commands[i].Cwd = spec.Template.Workspace
		}
		spec.Commands[i].Cwd = filepath.Clean(spec.Commands[i].Cwd)
	}
	if spec.Template.Evidence != nil {
		scope := *spec.Template.Evidence
		scope.Paths, scope.Exclude = slices.Clone(scope.Paths), slices.Clone(scope.Exclude)
		slices.Sort(scope.Paths)
		slices.Sort(scope.Exclude)
		scope.Paths, scope.Exclude = slices.Compact(scope.Paths), slices.Compact(scope.Exclude)
		spec.Template.Evidence = &scope
	}
	body, err := json.Marshal(spec)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	if len(body) > 2<<20 {
		return protocol.GoalEvent{}, fmt.Errorf("%w: goal specification exceeds 2 MiB", protocol.ErrInvalid)
	}
	var submitted protocol.GoalSpec
	if err := json.Unmarshal(body, &submitted); err != nil {
		return protocol.GoalEvent{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/goals", body)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	var event protocol.GoalEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.GoalEvent{}, err
	}
	if event.Kind != "admitted" || event.Sequence != 1 || event.Goal == nil ||
		event.Goal.Spec.RequestID != spec.RequestID || event.Goal.Intent.Reference() != *spec.Template.Intent ||
		!reflect.DeepEqual(event.Goal.Spec, submitted) {
		return protocol.GoalEvent{}, fmt.Errorf("%w: goal admission changed identity or intent", protocol.ErrProtocol)
	}
	return event, nil
}

func (c *Client) ChangeGoal(ctx context.Context, id string, change protocol.GoalChange) (protocol.GoalEvent, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.GoalEvent{}, err
	}
	if err := change.Validate(); err != nil {
		return protocol.GoalEvent{}, err
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/goals/"+id+"/controls", body)
	if err != nil {
		return protocol.GoalEvent{}, err
	}
	var event protocol.GoalEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.GoalEvent{}, err
	}
	if event.GoalID != id || event.Kind != "control" || event.Goal == nil ||
		event.Change == nil || !reflect.DeepEqual(*event.Change, change) ||
		event.Goal.ControlRevision != change.ExpectedControl+1 || event.Actor != "local_api" || event.Human != "unverified" {
		return protocol.GoalEvent{}, fmt.Errorf("%w: goal control receipt differs from the request", protocol.ErrProtocol)
	}
	return event, nil
}

func (c *Client) GoalEvents(ctx context.Context, id string, after uint64, consume func(protocol.GoalEvent) error) (cursor uint64, err error) {
	if err := protocol.ValidateID(id); err != nil {
		return after, err
	}
	response, err := c.request(ctx, http.MethodGet, "/v1/goals/"+id+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return after, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return after, err
	}
	cursor = after
	decoder := json.NewDecoder(response.Body)
	for {
		var event protocol.GoalEvent
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return cursor, nil
		} else if err != nil {
			return cursor, err
		}
		if event.GoalID != id || event.Sequence != cursor+1 {
			return cursor, fmt.Errorf("%w: goal event identity or cursor differs", protocol.ErrProtocol)
		}
		if err := consume(event); err != nil {
			return cursor, err
		}
		cursor = event.Sequence
	}
}
