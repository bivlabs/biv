package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func PrepareExport(e *core.Engine, runs []core.Run, id core.SessionID, format string, out io.Writer) (func(context.Context, func() error) error, error) {
	if len(runs) == 0 {
		return nil, core.ErrNotFound
	}
	labels, err := e.SessionLabels(runs[0].Request.Workspace)
	if err != nil {
		return nil, err
	}
	first, err := exportBatch(e, runs[0], 0)
	if err != nil {
		return nil, err
	}
	var exporter sessionExporter
	if format == "markdown" {
		view := markdownSession{runs: runs}
		for _, label := range labels {
			if label.SessionID == id {
				view.label = label
			}
		}
		if fork := runs[0].Request.Fork; fork != nil {
			if source, _, err := e.Status(fork.RunID); err == nil {
				view.sourceSession = source.SessionID
			}
		}
		markdown := &markdownExport{out: out, session: view, tools: make(map[string]string)}
		if parts, ok := out.(runSplitter); ok {
			markdown.split = parts.nextRun
		}
		exporter = markdown
	} else {
		exporter = &jsonlExport{encoder: json.NewEncoder(out)}
	}
	return func(ctx context.Context, flush func() error) error {
		if err := exporter.begin(); err != nil {
			return err
		}
		for i, run := range runs {
			if err := exporter.beginRun(i, run); err != nil {
				return err
			}
			events := first
			for cursor := uint64(0); cursor < run.Sequence; {
				if err := ctx.Err(); err != nil {
					return err
				}
				if i != 0 || cursor != 0 {
					var err error
					events, err = exportBatch(e, run, cursor)
					if err != nil {
						return err
					}
				}
				if len(events) == 0 {
					return io.ErrUnexpectedEOF
				}
				for _, event := range events {
					if err := exporter.event(event); err != nil {
						return err
					}
					cursor = event.Sequence
				}
				if err := flush(); err != nil {
					return err
				}
			}
			if err := exporter.endRun(run); err != nil {
				return err
			}
		}
		return flush()
	}, nil
}

func exportBatch(e *core.Engine, run core.Run, after uint64) ([]core.Event, error) {
	_, events, _, err := e.EventBatch(run.ID, after)
	if err != nil {
		return nil, err
	}
	for i, event := range events {
		if event.Sequence > run.Sequence {
			return events[:i], nil
		}
	}
	return events, nil
}

type runSplitter interface{ nextRun() }

type sessionExporter interface {
	begin() error
	beginRun(index int, run core.Run) error
	event(core.Event) error
	endRun(core.Run) error
}

type jsonlExport struct{ encoder *json.Encoder }

func (*jsonlExport) begin() error                 { return nil }
func (*jsonlExport) beginRun(int, core.Run) error { return nil }
func (e *jsonlExport) event(event core.Event) error {
	return e.encoder.Encode(event)
}

func (*jsonlExport) endRun(core.Run) error { return nil }

type markdownSession struct {
	runs          []core.Run
	label         core.SessionLabel
	sourceSession core.SessionID
}

type markdownExport struct {
	out      io.Writer
	session  markdownSession
	tools    map[string]string
	thinking strings.Builder
	err      error
	split    func()
}

func (m *markdownExport) printf(format string, args ...any) {
	if m.err == nil {
		_, m.err = fmt.Fprintf(m.out, format, args...)
	}
}

func (m *markdownExport) begin() error {
	runs := m.session.runs
	first := runs[0]
	if label := m.session.label.Label; label != "" {
		m.printf("# %s\n\n", label)
	} else {
		m.printf("# Session %s\n\n", first.SessionID)
	}
	m.printf("- Session: `%s`\n- Workspace: `%s`\n", first.SessionID, first.Request.Workspace)
	if m.session.label.Label != "" {
		m.printf("- Label revision: %d\n", m.session.label.Revision)
	}
	if fork := first.Request.Fork; fork != nil {
		m.printf("- Forked from: run `%s` at event %d", fork.RunID, fork.Sequence)
		if m.session.sourceSession != "" {
			m.printf(" (session `%s`)", m.session.sourceSession)
		}
		m.printf("\n")
	}
	last := first.UpdatedAt
	for _, run := range runs {
		if run.UpdatedAt.After(last) {
			last = run.UpdatedAt
		}
	}
	m.printf("- Created: %s\n- Last activity: %s\n- Runs: %d\n\n", stamp(first.CreatedAt), stamp(last), len(runs))
	return m.err
}

func (m *markdownExport) beginRun(index int, run core.Run) error {
	if index > 0 && m.split != nil {
		m.split()
	}
	m.printf("---\n\n## Run %d · `%s`\n\n", index+1, run.ID)
	if imported := run.Request.Import; imported != nil {
		m.printf("- Started: %s\n- Imported from: `%s` (sha256 `%s`", stamp(run.CreatedAt), imported.File, imported.SHA256)
		if imported.SourceSessionID != "" {
			m.printf(", session `%s`", imported.SourceSessionID)
		}
		m.printf(")\n\n")
		return m.err
	}
	m.printf("- Started: %s\n- Route: %s / %s / %s\n- Mode: %s\n\n", stamp(run.CreatedAt),
		run.Request.Provider, run.Request.Auth, run.Request.Model, run.Request.Mode)
	return m.err
}

func (m *markdownExport) event(event core.Event) error {
	if event.Kind == "thinking_delta" {
		m.thinking.WriteString(event.Text)
		return nil
	}
	m.flushThinking()
	switch event.Kind {
	case "message":
		message := event.Message
		if message == nil {
			break
		}
		switch message.Role {
		case provider.User:
			m.message("User", message)
		case provider.Assistant:
			m.message("Assistant", message)
			for _, call := range message.ToolCalls {
				m.tools[call.ID] = call.Name
				m.details("Tool call: "+call.Name, "json", prettyJSON(call.Arguments), nil)
			}
		case provider.ToolRole:
			summary := "Tool result: " + cmp.Or(m.tools[message.ToolCallID], message.ToolCallID)
			if message.IsError {
				summary += " (error)"
			}
			m.details(summary, "text", message.Content, message.Images)
		}
	case "instruction_applied":
		if event.Message != nil {
			m.message("User (instruction)", event.Message)
		}
	case "shell_result":
		if event.Message != nil {
			m.details("Shell result", "text", event.Message.Content, nil)
		}
	case "context_route_changed":
		if change := event.RouteChange; change != nil {
			m.printf("_Route changed: %s / %s / %s → %s / %s / %s", change.From.Provider, change.From.Auth,
				change.From.Model, change.To.Provider, change.To.Auth, change.To.Model)
			if change.AccountChanged {
				m.printf(" (another account)")
			}
			m.printf("_\n\n")
		}
	case "session_label_changed":
		if label := event.SessionLabel; label != nil {
			if label.Label == "" {
				m.printf("_Label cleared_\n\n")
			} else {
				m.printf("_Label set: %s_\n\n", label.Label)
			}
		}
	}
	return m.err
}

func (m *markdownExport) endRun(run core.Run) error {
	m.flushThinking()
	if run.State == core.Running {
		m.printf("_Run still running at export, shown through event %d_\n\n", run.Sequence)
	} else {
		m.printf("_Run %s_", run.State)
		if run.Error != "" {
			m.printf(": %s", run.Error)
		}
		m.printf("\n\n")
	}
	return m.err
}

func (m *markdownExport) flushThinking() {
	if m.thinking.Len() == 0 {
		return
	}
	m.details("Thinking", "text", m.thinking.String(), nil)
	m.thinking.Reset()
}

func (m *markdownExport) message(heading string, message *provider.Message) {
	m.printf("### %s\n\n", heading)
	if message.Content != "" {
		m.printf("%s\n\n", strings.TrimRight(message.Content, "\n"))
	}
	m.imageRefs(message.Images)
}

func (m *markdownExport) details(summary, language, text string, refs []images.Ref) {
	m.printf("<details>\n<summary>%s</summary>\n\n%s\n", html.EscapeString(summary), fenced(language, text))
	m.imageRefs(refs)
	m.printf("</details>\n\n")
}

func (m *markdownExport) imageRefs(refs []images.Ref) {
	for _, ref := range refs {
		m.printf("- Image `%s` (%s, %d bytes, %d×%d)\n", ref.ID, ref.MediaType, ref.Bytes, ref.Width, ref.Height)
	}
	if len(refs) != 0 {
		m.printf("\n")
	}
}

func fenced(language, text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + language + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

func prettyJSON(raw json.RawMessage) string {
	var out bytes.Buffer
	if json.Indent(&out, raw, "", "  ") != nil {
		return string(raw)
	}
	return out.String()
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }
