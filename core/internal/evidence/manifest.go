package evidence

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type ManifestRef struct {
	SHA256 string `json:"sha256"`
	Count  int    `json:"count"`
}

func validDigest(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil && strings.ToLower(s) == s
}

func sealInventory(ctx context.Context, store string, obs *Observation) error {
	scope, err := json.Marshal(obs.Scope)
	if err != nil {
		return err
	}
	obs.PlanSHA256 = digest(scope)
	for _, art := range []bool{false, true} {
		if art && len(obs.Scope.GraphPlan.ArtifactPaths) == 0 {
			continue
		}
		ref, err := writeManifest(ctx, store, obs.Entries, func(e Entry) bool { return artifact(obs.Scope, e.Path) == art })
		if err != nil {
			return err
		}
		if art {
			obs.Artifacts = &ref
		} else {
			obs.Manifest = &ref
		}
	}
	state, err := json.Marshal([]string{"graph-source-v1", obs.Workspace, obs.PlanSHA256, obs.Manifest.SHA256})
	if err != nil {
		return err
	}
	obs.SHA256 = digest(state)
	return nil
}

func compactDetail(obs *Observation, priority []string) {
	if obs.Scope.GraphPlan == nil {
		return
	}
	slices.SortStableFunc(obs.Entries, func(a, b Entry) int {
		rank := func(e Entry) int {
			if slices.Contains(priority, e.Path) {
				return 0
			}
			if artifact(obs.Scope, e.Path) {
				return 4
			}
			if slices.ContainsFunc(priority, func(root string) bool { return within(e.Path, root) }) {
				return 1
			}
			if slices.Contains(obs.Scope.Paths, e.Path) {
				return 2
			}
			return 3
		}
		return rank(a) - rank(b)
	})
	obs.Entries = slices.Clone(obs.Entries[:min(MaxEntries, len(obs.Entries))])
	slices.SortFunc(obs.Entries, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
}

func writeManifest(ctx context.Context, store string, entries []Entry, keep func(Entry) bool) (ref ManifestRef, err error) {
	if err = os.MkdirAll(store, 0700); err != nil {
		return ref, err
	}
	f, err := os.CreateTemp(store, ".inventory-")
	if err != nil {
		return ref, err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	defer func() { err = errors.Join(err, f.Close()) }()
	hash := sha256.New()
	w := bufio.NewWriter(io.MultiWriter(f, hash))
	enc := json.NewEncoder(w)
	for _, e := range entries {
		if err = ctx.Err(); err != nil {
			return ref, err
		}
		if !keep(e) {
			continue
		}
		e.Content = nil
		e.ContentState = ""
		if err = enc.Encode(e); err != nil {
			return ref, err
		}
		ref.Count++
	}
	if err = w.Flush(); err != nil {
		return ref, err
	}
	if err = f.Sync(); err != nil {
		return ref, err
	}
	ref.SHA256 = hex.EncodeToString(hash.Sum(nil))
	dest := filepath.Join(store, ref.SHA256)
	if err = os.Link(f.Name(), dest); err != nil && !errors.Is(err, os.ErrExist) {
		return ref, err
	}
	if errors.Is(err, os.ErrExist) {
		_, err = readManifest(ctx, store, ref, 0, 0)
		return ref, err
	}
	dir, err := os.Open(store)
	if err != nil {
		return ref, err
	}
	return ref, errors.Join(dir.Sync(), dir.Close())
}

func ReadManifest(ctx context.Context, store string, ref ManifestRef, offset, limit int) ([]Entry, error) {
	if offset < 0 || limit < 1 || limit > MaxEntries {
		return nil, ErrScope
	}
	return readManifest(ctx, store, ref, offset, limit)
}

func readManifest(ctx context.Context, store string, ref ManifestRef, offset, limit int) (rows []Entry, err error) {
	if !validDigest(ref.SHA256) || ref.Count < 0 || offset > ref.Count {
		return nil, ErrScope
	}
	f, err := os.Open(filepath.Join(store, ref.SHA256))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	hash := sha256.New()
	s := bufio.NewScanner(io.TeeReader(f, hash))
	n := 0
	for s.Scan() {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if n >= offset && len(rows) < limit {
			var e Entry
			if err = json.Unmarshal(bytes.TrimSpace(s.Bytes()), &e); err != nil {
				return nil, err
			}
			rows = append(rows, e)
		}
		n++
	}
	if err = s.Err(); err != nil {
		return nil, err
	}
	if n != ref.Count || hex.EncodeToString(hash.Sum(nil)) != ref.SHA256 {
		return nil, fmt.Errorf("%w: inventory receipt mismatch", ErrUnstable)
	}
	return rows, nil
}
