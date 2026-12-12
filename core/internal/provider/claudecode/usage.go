package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.QuotaReader = (*Client)(nil)

var ErrUsageUnavailable = errors.New("the /usage command of Claude Code reported no plan windows")

var usageLine = regexp.MustCompile(`^Current (session|week)(?: \(([^)]*)\))?: (\d+(?:\.\d+)?)% used(?: · resets (.+) \(([^)]+)\))?$`)

func (c *Client) ReadQuota(ctx context.Context, _ provider.Credential) (*provider.Quota, error) {
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	if c.usageOff {
		return nil, fmt.Errorf("%w: off since /usage made a model call", ErrUsageUnavailable)
	}
	cmd := exec.CommandContext(ctx, c.executable(), "-p", "/usage", "--output-format", "json",
		"--tools", "", "--strict-mcp-config", "--setting-sources", "user", "--no-session-persistence")
	cmd.Dir = filepath.Join(c.config.Directory, "work")
	cmd.Env = environment(c.config.Directory, 0)
	cmd.WaitDelay = time.Second
	out, runErr := cmd.Output()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var answer struct {
		IsError bool    `json:"is_error"`
		Turns   int     `json:"num_turns"`
		Cost    float64 `json:"total_cost_usd"`
		Text    string  `json:"result"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUsageUnavailable, errors.Join(runErr, err))
	}
	if answer.Turns > 0 || answer.Cost > 0 {
		c.usageOff = true
		return nil, fmt.Errorf("%w: it made a model call", ErrUsageUnavailable)
	}
	windows := usageWindows(answer.Text, time.Now())
	if answer.IsError || len(windows) == 0 {
		return nil, ErrUsageUnavailable
	}
	return &provider.Quota{Windows: windows}, nil
}

func usageWindows(text string, now time.Time) []provider.QuotaWindow {
	var windows []provider.QuotaWindow
	for _, line := range strings.Split(text, "\n") {
		match := usageLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		used, err := strconv.ParseFloat(match[3], 64)
		if err != nil {
			continue
		}
		window := provider.QuotaWindow{Name: "five_hour", UsedPercent: min(used, 100), Minutes: 300}
		if match[1] == "week" {
			window.Name, window.Minutes = "seven_day", 10080
			if family := strings.Fields(strings.ToLower(match[2])); len(family) > 0 && !strings.EqualFold(match[2], "all models") {
				window.Name += "_" + family[0]
			}
		}
		if match[4] != "" {
			window.ResetAt = usageReset(match[4], match[5], now)
		}
		windows = append(windows, window)
	}
	slices.SortFunc(windows, func(a, b provider.QuotaWindow) int { return strings.Compare(a.Name, b.Name) })
	return windows
}

func usageReset(when, zone string, now time.Time) time.Time {
	location, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}
	}
	now = now.In(location)
	day, at, dated := strings.Cut(when, " at ")
	if !dated {
		at = when
	}
	var clock time.Time
	for _, layout := range []string{"3:04pm", "3pm"} {
		if clock, err = time.Parse(layout, at); err == nil {
			break
		}
	}
	if err != nil {
		return time.Time{}
	}
	if !dated {
		reset := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, location)
		if !reset.After(now) {
			reset = reset.AddDate(0, 0, 1)
		}
		return reset.UTC()
	}
	date, err := time.Parse("Jan 2", day)
	if err != nil {
		return time.Time{}
	}
	reset := time.Date(now.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, location)
	if reset.Before(now.AddDate(0, 0, -1)) {
		reset = reset.AddDate(1, 0, 0)
	}
	return reset.UTC()
}
