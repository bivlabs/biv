package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	consoleKeep        = 200
	consoleShowDefault = 50
	consoleShowMax     = 100
	maxTrackedRequests = 2000
	consoleTextRunes   = 1000
	consoleURLRunes    = 500
)

type ConsoleEntry struct {
	Seq    int       `json:"seq"`
	Kind   string    `json:"kind"`
	Level  string    `json:"level"`
	Text   string    `json:"text"`
	URL    string    `json:"url,omitempty"`
	Line   int       `json:"line,omitempty"`
	Status int       `json:"status,omitempty"`
	At     time.Time `json:"at"`
}

type consoleLog struct {
	mu      sync.Mutex
	next    int
	entries []ConsoleEntry
}

func (l *consoleLog) add(entry ConsoleEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.next++
	entry.Seq, entry.At = l.next, time.Now().UTC()
	entry.Text, entry.URL = clip(strings.TrimSpace(entry.Text), consoleTextRunes), clip(entry.URL, consoleURLRunes)
	l.entries = append(l.entries, entry)
	if len(l.entries) > consoleKeep {
		l.entries = append([]ConsoleEntry(nil), l.entries[len(l.entries)-consoleKeep:]...)
	}
}

type remoteObject struct {
	Type         string          `json:"type"`
	Value        json.RawMessage `json:"value"`
	Unserialized string          `json:"unserializableValue"`
	Description  string          `json:"description"`
}

func (o remoteObject) text() string {
	var s string
	switch {
	case o.Type == "string" && json.Unmarshal(o.Value, &s) == nil:
		return s
	case o.Description != "":
		return o.Description
	case o.Unserialized != "":
		return o.Unserialized
	case len(o.Value) > 0:
		return string(o.Value)
	}
	return o.Type
}

func (l *consoleLog) record(event packet) error {
	switch event.Method {
	case "Network.responseReceived":
		var value struct {
			Type     string `json:"type"`
			Response struct {
				URL        string `json:"url"`
				Status     int    `json:"status"`
				StatusText string `json:"statusText"`
			} `json:"response"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		if value.Response.Status >= 400 {
			l.add(ConsoleEntry{Kind: "http_error", Level: "error", URL: value.Response.URL, Status: value.Response.Status,
				Text: strings.TrimSpace(strconv.Itoa(value.Response.Status) + " " + value.Response.StatusText + " (" + value.Type + ")")})
		}
	case "Runtime.consoleAPICalled":
		var value struct {
			Type  string         `json:"type"`
			Args  []remoteObject `json:"args"`
			Stack struct {
				Frames []struct {
					URL  string `json:"url"`
					Line int    `json:"lineNumber"`
				} `json:"callFrames"`
			} `json:"stackTrace"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		level := map[string]string{"error": "error", "assert": "error", "warning": "warning"}[value.Type]
		if level == "" {
			return nil
		}
		parts := make([]string, 0, len(value.Args))
		for _, arg := range value.Args {
			parts = append(parts, arg.text())
		}
		entry := ConsoleEntry{Kind: "console", Level: level, Text: strings.Join(parts, " ")}
		if len(value.Stack.Frames) > 0 {
			entry.URL, entry.Line = value.Stack.Frames[0].URL, value.Stack.Frames[0].Line+1
		}
		l.add(entry)
	case "Runtime.exceptionThrown":
		var value struct {
			Details struct {
				Text      string       `json:"text"`
				URL       string       `json:"url"`
				Line      int          `json:"lineNumber"`
				Exception remoteObject `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		text := value.Details.Exception.Description
		if text == "" {
			text = value.Details.Text
		}
		l.add(ConsoleEntry{Kind: "exception", Level: "error", Text: text, URL: value.Details.URL, Line: value.Details.Line + 1})
	case "Log.entryAdded":
		var value struct {
			Entry struct {
				Source string `json:"source"`
				Level  string `json:"level"`
				Text   string `json:"text"`
				URL    string `json:"url"`
				Line   int    `json:"lineNumber"`
			} `json:"entry"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		entry := value.Entry
		if entry.Source == "network" || entry.Level != "error" && entry.Level != "warning" {
			return nil
		}
		l.add(ConsoleEntry{Kind: "log", Level: entry.Level, Text: entry.Text, URL: entry.URL, Line: entry.Line})
	}
	return nil
}

func (l *consoleLog) read(request ConsoleRequest) ConsoleResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := ConsoleResult{Since: request.Since, Mark: l.next, Entries: []ConsoleEntry{}}
	if len(l.entries) > 0 && l.entries[0].Seq > request.Since+1 {
		result.Lost = l.entries[0].Seq - request.Since - 1
	}
	var after []ConsoleEntry
	for _, entry := range l.entries {
		if entry.Seq <= request.Since {
			continue
		}
		after = append(after, entry)
		if entry.Level == "error" {
			result.Errors++
		} else {
			result.Warnings++
		}
	}
	result.Total = len(after)
	if len(after) > request.Limit {
		after, result.Truncated = after[len(after)-request.Limit:], true
	}
	result.Entries = append(result.Entries, after...)
	return result
}

type ConsoleRequest struct {
	Since int
	Limit int
}

type ConsoleResult struct {
	URL       string         `json:"url"`
	Since     int            `json:"since"`
	Mark      int            `json:"mark"`
	Entries   []ConsoleEntry `json:"entries"`
	Total     int            `json:"total"`
	Errors    int            `json:"errors"`
	Warnings  int            `json:"warnings"`
	Lost      int            `json:"lost"`
	Truncated bool           `json:"truncated"`
	Refused   int            `json:"blocked_requests"`
}

func (m *Manager) Console(ctx context.Context, workspace, runID string, request ConsoleRequest) (result ConsoleResult, err error) {
	if request.Limit == 0 {
		request.Limit = consoleShowDefault
	}
	if request.Since < 0 || request.Limit < 1 || request.Limit > consoleShowMax {
		return result, errors.New("since must be 0 or more and limit 1..100")
	}
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		if p.mode != "dev" {
			return errors.New("the console is read on dev-server pages; open the dev server's URL first")
		}
		result = p.console.read(request)
		result.Refused = int(p.blocked.Load())
		where, err := p.location(ctx)
		result.URL = where.URL
		return err
	})
	return result, err
}
