package protocol

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"time"
)

type UsageCounter struct {
	Value      *int64 `json:"value"`
	Reported   int    `json:"reported"`
	Unreported int    `json:"unreported"`
}

type UsageGroup struct {
	Provider       string                  `json:"provider"`
	Auth           string                  `json:"auth"`
	Model          string                  `json:"model"`
	Purpose        string                  `json:"purpose"`
	Attempts       int                     `json:"attempts"`
	Succeeded      int                     `json:"succeeded"`
	Failed         int                     `json:"failed"`
	OutcomeUnknown int                     `json:"outcome_unknown"`
	UsageEvents    int                     `json:"usage_events"`
	Tokens         map[string]UsageCounter `json:"tokens"`
}

type UsageSource struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type UsageReport struct {
	ObservedAt time.Time     `json:"observed_at"`
	Workspace  string        `json:"workspace,omitempty"`
	Scope      string        `json:"scope"`
	Billing    string        `json:"billing"`
	Quota      string        `json:"quota"`
	Sources    []UsageSource `json:"sources"`
	Groups     []UsageGroup  `json:"groups"`
	Zone       string        `json:"zone,omitempty"`
	Days       []UsageBucket `json:"days,omitempty"`
	Plan       []PlanShare   `json:"plan,omitempty"`

	Conversations     []UsageBucket `json:"conversations,omitempty"`
	MoreConversations int           `json:"more_conversations,omitempty"`
	raw               json.RawMessage
}

type UsageBucket struct {
	Day        string                  `json:"day,omitempty"`
	Thread     string                  `json:"thread,omitempty"`
	Workspace  string                  `json:"workspace,omitempty"`
	Title      string                  `json:"title,omitempty"`
	Turns      int                     `json:"turns"`
	Measured   int                     `json:"measured"`
	Plan       []PlanShare             `json:"plan"`
	Tokens     map[string]UsageCounter `json:"tokens"`
	Background map[string]UsageCounter `json:"background"`
	Split      *UsageSplit             `json:"split,omitempty"`
}

type UsageSplit struct {
	Lead       map[string]UsageCounter `json:"lead"`
	Helpers    map[string]UsageCounter `json:"helpers"`
	Other      map[string]UsageCounter `json:"other"`
	Total      map[string]UsageCounter `json:"total"`
	HelperRuns int                     `json:"helper_runs"`
}

type PlanShare struct {
	Provider             string  `json:"provider"`
	Window               string  `json:"window"`
	EstimatedUsedPercent float64 `json:"estimated_used_percent"`
	Turns                int     `json:"turns"`
}

func validPlanShares(shares []PlanShare) bool {
	for _, s := range shares {
		if s.Provider == "" || s.Window == "" || s.Turns < 1 || s.EstimatedUsedPercent < 0 ||
			math.IsNaN(s.EstimatedUsedPercent) || math.IsInf(s.EstimatedUsedPercent, 0) {
			return false
		}
	}
	return true
}

func validUsageBucket(b UsageBucket) bool {
	if b.Turns < 0 || b.Measured < 0 || b.Measured > b.Turns || !validPlanShares(b.Plan) {
		return false
	}
	counters := []map[string]UsageCounter{b.Tokens, b.Background}
	if s := b.Split; s != nil {
		if s.HelperRuns < 0 {
			return false
		}
		counters = append(counters, s.Lead, s.Helpers, s.Other, s.Total)
	}
	for _, counters := range counters {
		for _, c := range counters {
			if c.Reported < 0 || c.Unreported < 0 || (c.Value == nil) != (c.Reported == 0) || c.Value != nil && *c.Value < 0 {
				return false
			}
		}
	}
	return true
}

func (u *UsageReport) UnmarshalJSON(data []byte) error {
	type fields UsageReport
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: usage: %v", ErrProtocol, err)
	}
	if value.ObservedAt.IsZero() || value.Scope != "retained-core-journals" ||
		value.Workspace != "" && !filepath.IsAbs(value.Workspace) {
		return fmt.Errorf("%w: invalid usage scope", ErrProtocol)
	}
	seen := make(map[string]bool)
	for _, source := range value.Sources {
		if ValidateID(source.RunID) != nil || source.Sequence == 0 || seen[source.RunID] {
			return fmt.Errorf("%w: invalid usage source", ErrProtocol)
		}
		seen[source.RunID] = true
	}
	for _, g := range value.Groups {
		if g.Provider != "openai" && g.Provider != "anthropic" || g.Auth != "api-key" && g.Auth != "oauth" ||
			g.Model == "" || g.Purpose == "" || g.Attempts < 1 || g.Succeeded < 0 || g.Succeeded > g.Attempts ||
			g.Failed < 0 || g.Failed > g.Attempts-g.Succeeded || g.OutcomeUnknown != g.Attempts-g.Succeeded-g.Failed ||
			g.UsageEvents < 0 || g.UsageEvents > g.Attempts {
			return fmt.Errorf("%w: invalid usage group", ErrProtocol)
		}
		for _, key := range []string{"total_input", "ordinary_input", "cache_read", "cache_write", "output"} {
			c, ok := g.Tokens[key]
			if !ok || c.Reported < 0 || c.Reported > g.Attempts || c.Unreported != g.Attempts-c.Reported ||
				(c.Value == nil) != (c.Reported == 0) || c.Value != nil && *c.Value < 0 {
				return fmt.Errorf("%w: invalid usage counter %s", ErrProtocol, key)
			}
		}
	}
	if !validPlanShares(value.Plan) {
		return fmt.Errorf("%w: invalid usage plan share", ErrProtocol)
	}
	for _, d := range value.Days {
		if _, err := time.Parse(time.DateOnly, d.Day); err != nil || !validUsageBucket(d) {
			return fmt.Errorf("%w: invalid usage day", ErrProtocol)
		}
	}
	for _, c := range value.Conversations {
		if c.Thread == "" || !validUsageBucket(c) {
			return fmt.Errorf("%w: invalid usage conversation", ErrProtocol)
		}
	}
	if value.MoreConversations < 0 {
		return fmt.Errorf("%w: invalid usage conversation count", ErrProtocol)
	}
	*u = UsageReport(value)
	u.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (u UsageReport) MarshalJSON() ([]byte, error) {
	if len(u.raw) != 0 {
		return u.raw, nil
	}
	type fields UsageReport
	return json.Marshal(fields(u))
}

type ResourceDisk struct {
	Path           string `json:"path"`
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

type Resources struct {
	ObservedAt    time.Time         `json:"observed_at"`
	CompletedAt   time.Time         `json:"completed_at"`
	Hostname      string            `json:"hostname"`
	Workspace     string            `json:"workspace"`
	OS            string            `json:"os"`
	Arch          string            `json:"arch"`
	LogicalCPUs   int               `json:"logical_cpus"`
	CorePID       int               `json:"core_pid"`
	Goroutines    int               `json:"goroutines"`
	HeapBytes     uint64            `json:"heap_bytes"`
	GoSystemBytes uint64            `json:"go_system_bytes"`
	MemoryBytes   *uint64           `json:"memory_bytes"`
	LoadAverage   *[3]float64       `json:"load_average"`
	MemoryPages   map[string]uint64 `json:"memory_pages"`
	PageBytes     *uint64           `json:"page_bytes"`
	Disk          *ResourceDisk     `json:"disk"`
	Errors        map[string]string `json:"errors"`
	raw           json.RawMessage
}

func (r *Resources) UnmarshalJSON(data []byte) error {
	type fields Resources
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: resources: %v", ErrProtocol, err)
	}
	if value.ObservedAt.IsZero() || value.CompletedAt.Before(value.ObservedAt) || !filepath.IsAbs(value.Workspace) ||
		value.OS == "" || value.Arch == "" || value.CorePID < 1 || value.LogicalCPUs < 1 || value.Goroutines < 1 ||
		value.PageBytes != nil && *value.PageBytes == 0 || value.MemoryBytes != nil && *value.MemoryBytes == 0 {
		return fmt.Errorf("%w: invalid resource observation", ErrProtocol)
	}
	if value.Disk != nil && (value.Disk.Path != value.Workspace || value.Disk.AvailableBytes > value.Disk.TotalBytes) {
		return fmt.Errorf("%w: invalid resource disk", ErrProtocol)
	}
	if value.LoadAverage != nil {
		for _, load := range *value.LoadAverage {
			if load < 0 || math.IsNaN(load) || math.IsInf(load, 0) {
				return fmt.Errorf("%w: invalid resource load", ErrProtocol)
			}
		}
	}
	*r = Resources(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r Resources) MarshalJSON() ([]byte, error) {
	if len(r.raw) != 0 {
		return r.raw, nil
	}
	type fields Resources
	return json.Marshal(fields(r))
}
