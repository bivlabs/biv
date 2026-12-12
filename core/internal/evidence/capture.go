package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

func Capture(ctx context.Context, workspace string, scope Scope, contents bool) (obs Observation, err error) {
	return CaptureStored(ctx, workspace, scope, contents, "")
}

func CaptureStored(ctx context.Context, workspace string, scope Scope, contents bool, store string, preferred ...string) (obs Observation, err error) {
	obs, _, err = captureBound(ctx, workspace, scope, contents, store, preferred...)
	return obs, err
}

func captureBound(ctx context.Context, workspace string, scope Scope, contents bool, store string, preferred ...string) (obs Observation, identity RootIdentity, err error) {
	obs = Observation{CapturedAt: time.Now().UTC(), Entries: []Entry{}, Problems: []string{}}
	var priority []string
	defer func() {
		compactDetail(&obs, priority)
		if err != nil {
			obs.Problems = append(obs.Problems, err.Error())
		}
		slices.Sort(obs.Problems)
		obs.Problems = slices.Compact(obs.Problems)
		if len(obs.Problems) != 0 || err != nil {
			obs.Complete = false
			obs.SHA256 = ""
		}
	}()
	obs.Scope, err = Normalize(scope)
	if err != nil {
		return obs, identity, err
	}
	if err = ctx.Err(); err != nil {
		return obs, identity, err
	}
	if workspace == "" {
		return obs, identity, fmt.Errorf("workspace: %w", os.ErrInvalid)
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return obs, identity, fmt.Errorf("absolute workspace: %w", err)
	}
	obs.Workspace, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return obs, identity, fmt.Errorf("resolve workspace: %w", err)
	}
	root, err := os.OpenRoot(obs.Workspace)
	if err != nil {
		return obs, identity, fmt.Errorf("open workspace: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	first := newScan(ctx, root, obs.Scope, contents)
	if obs.Scope.GraphPlan != nil {
		if store == "" {
			return obs, identity, fmt.Errorf("%w: graph inventory requires a manifest store", ErrScope)
		}
		for _, p := range obs.Scope.Paths {
			if slices.Contains(obs.Scope.GraphPlan.RequiredInputs, p) || slices.Contains(preferred, p) {
				priority = append(priority, p)
			}
		}
		first.planned = &inventoryScan{workspace: obs.Workspace}
	}
	first.run(priority...)
	identity = RootIdentity{info: first.nodes["."]}
	obs.Entries, obs.Problems = first.entries, first.problems
	if err = ctx.Err(); err != nil {
		return obs, identity, err
	}
	if len(obs.Problems) != 0 {
		return obs, identity, first.bindFailure(&obs)
	}
	second := newScan(ctx, root, obs.Scope, false)
	if first.planned != nil {
		second.planned = &inventoryScan{workspace: obs.Workspace}
	}
	second.run()
	if len(second.problems) == 0 && !sameScans(first, second) {
		second.note("verify", ".", ErrUnstable, ErrUnstable.Error())
	}
	current, statErr := os.Lstat(obs.Workspace)
	if statErr != nil {
		second.note("workspace", ".", statErr, fmt.Sprintf("workspace: %v", statErr))
	} else if initial := first.nodes["."]; initial == nil || !first.sameObservedNode(".", initial, current) {
		second.note("workspace", ".", ErrUnstable, "workspace: "+ErrUnstable.Error())
	}
	obs.Problems = append(obs.Problems, second.problems...)
	if err = ctx.Err(); err != nil {
		return obs, identity, err
	}
	if len(obs.Problems) != 0 {
		return obs, identity, second.bindFailure(&obs)
	}
	if first.planned != nil {
		err = sealInventory(ctx, store, &obs)
	} else {
		obs.SHA256, err = stateHash(obs)
	}
	obs.Complete = err == nil
	return obs, identity, err
}

func (s *scan) bindFailure(obs *Observation) error {
	slices.Sort(s.facts)
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode(slices.Compact(s.facts)); err != nil {
		return err
	}
	for _, row := range s.entries {
		row.Content = nil
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	obs.failureSHA256 = hex.EncodeToString(h.Sum(nil))
	return nil
}

func sameScans(a, b *scan) bool {
	if len(a.entries) != len(b.entries) || len(a.nodes) != len(b.nodes) {
		return false
	}
	for i, left := range a.entries {
		right := b.entries[i]
		if left.Path != right.Path || left.Kind != right.Kind || left.Mode != right.Mode ||
			left.Size != right.Size || left.SHA256 != right.SHA256 {
			return false
		}
	}
	for name, info := range a.nodes {
		other, exists := b.nodes[name]
		if !exists || !a.sameObservedNode(name, info, other) {
			return false
		}
	}
	return true
}

func (s *scan) sameObservedNode(name string, a, b os.FileInfo) bool {
	if sameNode(a, b) {
		return true
	}
	return s.scope.GraphPlan != nil && a != nil && b != nil && a.IsDir() && a.Mode() == b.Mode() &&
		os.SameFile(a, b) && !artifact(s.scope, name) &&
		!slices.ContainsFunc(s.scope.Paths, func(root string) bool { return within(name, root) })
}

func sameNode(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func stateHash(obs Observation) (string, error) {
	entries := slices.Clone(obs.Entries)
	for i := range entries {
		entries[i].Content = nil
	}
	data, err := json.Marshal(struct {
		Scope     Scope   `json:"scope"`
		Workspace string  `json:"workspace"`
		Entries   []Entry `json:"entries"`
	}{obs.Scope, obs.Workspace, entries})
	if err != nil {
		return "", fmt.Errorf("encode evidence manifest: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
