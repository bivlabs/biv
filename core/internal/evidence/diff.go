package evidence

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"unicode/utf8"
)

type Comparison struct {
	Changes    []Change `json:"changes"`
	Incomplete bool     `json:"incomplete"`
	Truncated  bool     `json:"truncated"`
	Problems   []string `json:"problems,omitempty"`
}

type Change struct {
	Path            string `json:"path"`
	Kind            string `json:"kind"`
	Before          *Entry `json:"before,omitempty"`
	After           *Entry `json:"after,omitempty"`
	TypeChanged     bool   `json:"type_changed"`
	ModeChanged     bool   `json:"mode_changed"`
	ContentChanged  bool   `json:"content_changed"`
	Binary          bool   `json:"binary"`
	Diff            string `json:"diff,omitempty"`
	Incomplete      bool   `json:"incomplete"`
	Truncated       bool   `json:"truncated"`
	TextUnavailable bool   `json:"text_unavailable,omitempty"`
}

func Diff(before, after Observation) Comparison {
	if before.Manifest != nil || after.Manifest != nil {
		return Comparison{Incomplete: true, Problems: []string{"planned comparison requires the complete stored manifests"}}
	}
	return diff(before, after, false)
}

func CompareStored(ctx context.Context, store string, before, after Observation) (Comparison, error) {
	if before.Scope.GraphPlan == nil && after.Scope.GraphPlan == nil {
		return Diff(before, after), nil
	}
	if !before.Complete || !after.Complete || before.PlanSHA256 == "" || before.PlanSHA256 != after.PlanSHA256 {
		return Comparison{Incomplete: true, Problems: append(append([]string{"incomplete or different evidence plan"}, before.Problems...), after.Problems...)}, nil
	}
	for _, obs := range []*Observation{&before, &after} {
		if obs.Manifest == nil {
			return Comparison{}, ErrUnstable
		}
		rows, err := readManifest(ctx, store, *obs.Manifest, 0, obs.Manifest.Count)
		if err != nil {
			return Comparison{}, err
		}
		details := indexEntries(*obs)
		for i := range rows {
			entry := &rows[i]
			if entry.Kind != "file" {
				continue
			}
			entry.ContentState = "hash_only"
			if d, ok := details[entry.Path]; ok && d.ContentState == "retained" && d.SHA256 == entry.SHA256 {
				entry.Content = d.Content
				entry.ContentState = "retained"
			}
		}
		obs.Entries = rows
	}
	return diff(before, after, true), nil
}

func diff(before, after Observation, planned bool) Comparison {
	result := Comparison{Changes: []Change{}, Incomplete: !before.Complete || !after.Complete}
	for _, problem := range before.Problems {
		result.Problems = append(result.Problems, "before: "+problem)
	}
	for _, problem := range after.Problems {
		result.Problems = append(result.Problems, "after: "+problem)
	}
	leftScope, leftErr := Normalize(before.Scope)
	rightScope, rightErr := Normalize(after.Scope)
	if leftErr != nil || rightErr != nil || before.Workspace != after.Workspace ||
		!slices.Equal(leftScope.Paths, rightScope.Paths) || !slices.Equal(leftScope.Exclude, rightScope.Exclude) {
		result.Incomplete = true
		result.Problems = append(result.Problems, "observations have different or invalid workspace scopes")
		return result
	}
	left, right := indexEntries(before), indexEntries(after)
	names := make([]string, 0, len(left)+len(right))
	for name := range left {
		names = append(names, name)
	}
	for name := range right {
		names = append(names, name)
	}
	slices.Sort(names)
	budget := MaxDiffBytes
	for _, name := range slices.Compact(names) {
		old, oldSeen := left[name]
		current, newSeen := right[name]
		if (!oldSeen && !knownAbsent(before, name)) || (!newSeen && !knownAbsent(after, name)) {
			result.Incomplete = true
			continue
		}
		oldPresent, newPresent := oldSeen && old.Kind != "missing", newSeen && current.Kind != "missing"
		if !oldPresent && !newPresent {
			continue
		}
		change := Change{Path: name, Incomplete: !before.Complete || !after.Complete}
		if oldPresent {
			copy := old
			copy.Content = nil
			change.Before = &copy
		}
		if newPresent {
			copy := current
			copy.Content = nil
			change.After = &copy
		}
		switch {
		case !oldPresent:
			change.Kind = "added"
		case !newPresent:
			change.Kind = "deleted"
		default:
			change.Kind = "modified"
			change.TypeChanged = old.Kind != current.Kind
			change.ModeChanged = old.Mode != current.Mode
		}
		change.ContentChanged = (old.Kind == "file" || current.Kind == "file") &&
			(old.Kind != current.Kind || old.Size != current.Size || old.SHA256 != current.SHA256)
		if old.LinkTarget != current.LinkTarget {
			change.ContentChanged = true
		}
		unknownHash := (oldPresent && old.Kind == "file" && old.SHA256 == "") ||
			(newPresent && current.Kind == "file" && current.SHA256 == "")
		if unknownHash {
			result.Incomplete = true
			change.Incomplete = true
		}
		if change.Kind == "modified" && !change.TypeChanged && !change.ModeChanged && !change.ContentChanged {
			continue
		}
		if change.ContentChanged {
			oldData, oldOK := entryContent(old)
			newData, newOK := entryContent(current)
			switch {
			case old.Kind == "symlink" || current.Kind == "symlink":
				change.Diff, change.Truncated = boundedString(fmt.Sprintf("link target %q -> %q\n", old.LinkTarget, current.LinkTarget), budget)
			case planned && (!oldOK || !newOK):
				change.TextUnavailable = true
			case !oldOK || !newOK:
				change.Incomplete = true
				result.Incomplete = true
				result.Problems = append(result.Problems, name+": file content unavailable")
			case !textContent(oldData) || !textContent(newData):
				change.Binary = true
				marker := fmt.Sprintf("Binary files %s and %s differ\n", diffName("a", old), diffName("b", current))
				change.Diff, change.Truncated = boundedString(marker, budget)
			default:
				change.Diff, change.Truncated = unified(old, current, budget)
			}
			budget -= len(change.Diff)
		}
		result.Truncated = result.Truncated || change.Truncated
		if !planned || len(result.Changes) < MaxEntries {
			result.Changes = append(result.Changes, change)
		} else {
			result.Truncated = true
		}
	}
	slices.Sort(result.Problems)
	result.Problems = slices.Compact(result.Problems)
	return result
}

func indexEntries(obs Observation) map[string]Entry {
	result := make(map[string]Entry, len(obs.Entries))
	for _, entry := range obs.Entries {
		result[entry.Path] = entry
	}
	return result
}

func (obs Observation) File(name string) (content []byte, ok bool) {
	for _, entry := range obs.Entries {
		if entry.Path != name {
			continue
		}
		switch entry.Kind {
		case "missing":
			return nil, true
		case "file":
			return entryContent(entry)
		}
		return nil, false
	}
	if obs.Scope.GraphPlan != nil {
		return nil, false
	}
	return nil, knownAbsent(obs, name)
}

func knownAbsent(obs Observation, name string) bool {
	for _, entry := range obs.Entries {
		if entry.Kind == "missing" && within(name, entry.Path) {
			return true
		}
	}
	if !obs.Complete || excluded(name, obs.Scope) {
		return false
	}
	for _, scoped := range obs.Scope.Paths {
		if within(name, scoped) {
			return true
		}
	}
	return false
}

func entryContent(entry Entry) ([]byte, bool) {
	if entry.Kind != "file" {
		return nil, true
	}
	if int64(len(entry.Content)) != entry.Size || entry.SHA256 != digest(entry.Content) {
		return nil, false
	}
	return entry.Content, true
}

func textContent(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

func diffName(prefix string, entry Entry) string {
	if entry.Kind != "file" {
		return "/dev/null"
	}
	return fmt.Sprintf("%q", prefix+"/"+entry.Path)
}

func boundedString(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	end := limit
	for end > 0 && !utf8.ValidString(text[:end]) {
		end--
	}
	return text[:end], true
}
