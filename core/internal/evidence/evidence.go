package evidence

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxScopePaths = 32
	MaxPathBytes  = 1024
	MaxEntries    = 256
	MaxFileBytes  = 1 << 20
	MaxTotalBytes = 4 << 20
	MaxDiffBytes  = 128 << 10
)

var (
	ErrScope       = errors.New("invalid evidence scope")
	ErrLimit       = errors.New("evidence limit exceeded")
	ErrUnstable    = errors.New("workspace changed during observation")
	ErrUnsupported = errors.New("unsupported workspace node")
)

type Scope struct {
	Paths          []string   `json:"paths"`
	Exclude        []string   `json:"exclude,omitempty"`
	GraphPlan      *GraphPlan `json:"graph_plan,omitempty"`
	TemplateSHA256 string     `json:"template_sha256,omitempty"`
}

type GraphPlan struct {
	RequiredInputs []string `json:"required_inputs"`
	ArtifactPaths  []string `json:"artifact_paths,omitempty"`
	AnchorCeiling  bool     `json:"anchor_ceiling,omitempty"`
}

type Observation struct {
	failureSHA256 string
	Scope         Scope        `json:"scope"`
	Workspace     string       `json:"workspace"`
	CapturedAt    time.Time    `json:"captured_at"`
	Complete      bool         `json:"complete"`
	SHA256        string       `json:"sha256"`
	Entries       []Entry      `json:"entries"`
	Problems      []string     `json:"problems"`
	Manifest      *ManifestRef `json:"manifest,omitempty"`
	PlanSHA256    string       `json:"plan_sha256,omitempty"`
	Artifacts     *ManifestRef `json:"artifacts,omitempty"`
}

func (o Observation) AdmissionFailure() string {
	return o.failureSHA256
}

type Entry struct {
	Path         string `json:"path"`
	Kind         string `json:"kind"`
	Mode         uint32 `json:"mode"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256,omitempty"`
	Content      []byte `json:"content,omitempty"`
	ContentState string `json:"content_state,omitempty"`
	LinkTarget   string `json:"link_target,omitempty"`
}

func Normalize(scope Scope) (Scope, error) {
	if len(scope.Paths) == 0 || len(scope.Paths) > MaxScopePaths || len(scope.Exclude) > MaxScopePaths {
		return Scope{}, fmt.Errorf("%w: require 1..32 paths and at most 32 exclusions", ErrScope)
	}
	for _, paths := range [][]string{scope.Paths, scope.Exclude} {
		for _, name := range paths {
			if len(name) > MaxPathBytes {
				return Scope{}, fmt.Errorf("%w: path exceeds %d bytes", ErrScope, MaxPathBytes)
			}
			if !validPath(name) {
				return Scope{}, fmt.Errorf("%w: %q must be a clean local slash-separated path", ErrScope, name)
			}
		}
	}
	paths, excluded := slices.Clone(scope.Paths), slices.Clone(scope.Exclude)
	if len(excluded) == 0 {
		excluded = nil
	}
	slices.Sort(paths)
	slices.Sort(excluded)
	out := Scope{Paths: slices.Compact(paths), Exclude: slices.Compact(excluded)}
	if scope.TemplateSHA256 != "" {
		if scope.GraphPlan == nil || !validDigest(scope.TemplateSHA256) {
			return Scope{}, ErrScope
		}
		out.TemplateSHA256 = scope.TemplateSHA256
	}
	if scope.GraphPlan != nil {
		plan, err := normalizePlan(*scope.GraphPlan)
		if err != nil {
			return Scope{}, err
		}
		if len(excluded) != 0 {
			return Scope{}, fmt.Errorf("%w: graph evidence uses artifact_paths, not exclusions", ErrScope)
		}
		if scope.TemplateSHA256 == "" {
			for _, roots := range [][]string{plan.RequiredInputs, plan.ArtifactPaths} {
				for _, p := range roots {
					if !slices.ContainsFunc(out.Paths, func(r string) bool { return within(p, r) }) {
						return Scope{}, fmt.Errorf("%w: %q outside template ceiling", ErrScope, p)
					}
				}
			}
		}
		out.GraphPlan = &plan
	}
	return out, nil
}

func validPath(name string) bool {
	first, _, _ := strings.Cut(name, "/")
	return len(name) <= MaxPathBytes && fs.ValidPath(name) && filepath.IsLocal(name) && path.Clean(name) == name &&
		utf8.ValidString(name) && !strings.ContainsAny(name, "\\\x00") && !strings.Contains(first, ":")
}

func within(name, parent string) bool {
	return parent == "." || name == parent || strings.HasPrefix(name, parent+"/")
}

func excluded(name string, scope Scope) bool {
	for _, parent := range scope.Exclude {
		if within(name, parent) {
			return true
		}
	}
	return false
}
