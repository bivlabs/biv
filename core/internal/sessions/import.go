package sessions

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
)

const (
	ImportMaxBytes    = 16 << 20
	ImportMaxMessages = 10000
)

type Import struct {
	File                 string             `json:"file"`
	SHA256               string             `json:"sha256"`
	SourceSessionID      runstate.SessionID `json:"source_session_id,omitempty"`
	Messages             int                `json:"messages"`
	DroppedProviderState int                `json:"dropped_provider_state,omitempty"`
	OmittedImages        int                `json:"omitted_images,omitempty"`
}

func ValidImportFile(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && utf8.ValidString(name) &&
		!strings.ContainsRune(name, '/') && strings.IndexFunc(name, unicode.IsControl) < 0
}

var importKind = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

var safeID = regexp.MustCompile(runstate.IDPattern)

type ExportHeader struct {
	Kind      string
	RunID     runstate.RunID
	Sequence  uint64
	RecordID  runstate.RunID
	SessionID runstate.SessionID
}

type ExportEvent struct {
	Kind                    string
	RunID                   runstate.RunID
	Message                 *provider.Message
	Instruction, Withdrawal json.RawMessage
}

func importLineError(line int, format string, args ...any) error {
	return fmt.Errorf("%w: line %d: %s", runstate.ErrInvalid, line, fmt.Sprintf(format, args...))
}

func DecodeStrict(raw json.RawMessage, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func ScanExport(data []byte, decodeHeader func([]byte, map[string]json.RawMessage) (ExportHeader, error), visit func(ExportEvent) error) (Import, error) {
	var note Import
	if len(data) > ImportMaxBytes {
		return note, fmt.Errorf("%w: the file exceeds %d bytes", runstate.ErrInvalid, ImportMaxBytes)
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return note, fmt.Errorf("%w: the file holds no events", runstate.ErrInvalid)
	}
	seen := make(map[runstate.RunID]bool)
	var current runstate.RunID
	var sequence uint64
	for index, line := range lines {
		number := index + 1
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(line, &fields); err != nil || fields == nil {
			return note, importLineError(number, "not a JSON object")
		}
		event, err := decodeHeader(line, fields)
		if err != nil {
			return note, importLineError(number, "%v", err)
		}
		if !importKind.MatchString(event.Kind) {
			return note, importLineError(number, "invalid event kind")
		}
		if !safeID.MatchString(string(event.RunID)) || event.Sequence == 0 {
			return note, importLineError(number, "an event needs its run_id and sequence")
		}
		switch {
		case event.RunID == current && event.Sequence == sequence+1:
		case event.RunID != current && !seen[event.RunID] && event.Sequence == 1:
			current, seen[event.RunID] = event.RunID, true
		default:
			return note, importLineError(number, "event %s/%d is out of run and sequence order", event.RunID, event.Sequence)
		}
		sequence = event.Sequence
		if event.RecordID != "" && event.RecordID != event.RunID ||
			event.SessionID != "" && !safeID.MatchString(string(event.SessionID)) {
			return note, importLineError(number, "run record does not match its event")
		}
		if session := event.SessionID; session != "" {
			if note.SourceSessionID != "" && note.SourceSessionID != session {
				return note, importLineError(number, "names session %s; earlier lines name %s", session, note.SourceSessionID)
			}
			note.SourceSessionID = session
		}
		kept := ExportEvent{Kind: event.Kind, RunID: event.RunID, Instruction: fields["instruction"], Withdrawal: fields["withdrawal"]}
		if raw, ok := fields["message"]; ok {
			var message provider.Message
			if err := DecodeStrict(raw, &message); err != nil {
				return note, importLineError(number, "message: %v", err)
			}
			if err := validImportMessage(message); err != nil {
				return note, importLineError(number, "message: %v", err)
			}
			kept.Message = &message
		}
		if err := visit(kept); err != nil {
			return note, importLineError(number, "%v", err)
		}
	}
	return note, nil
}

func FinishImport(data []byte, plain []provider.Message, note Import) ([]provider.Message, Import, error) {
	messages, dropped, _ := PortableMessages(plain, func(int) bool { return false })
	if len(messages) == 0 {
		return nil, note, fmt.Errorf("%w: the file holds no conversation", runstate.ErrInvalid)
	}
	if len(messages) > ImportMaxMessages {
		return nil, note, fmt.Errorf("%w: more than %d messages", runstate.ErrInvalid, ImportMaxMessages)
	}
	for i := range messages {
		note.OmittedImages += textImages(&messages[i])
	}
	sum := sha256.Sum256(data)
	note.SHA256, note.Messages, note.DroppedProviderState = hex.EncodeToString(sum[:]), len(messages), dropped
	return messages, note, nil
}

func validImportMessage(message provider.Message) error {
	switch message.Role {
	case provider.User, provider.Assistant:
		if message.ToolCallID != "" || message.IsError {
			return fmt.Errorf("only a tool result answers a tool call")
		}
	case provider.ToolRole:
		if message.ToolCallID == "" || len(message.ToolCalls) != 0 {
			return fmt.Errorf("a tool result names the call it answers")
		}
	default:
		return fmt.Errorf("unknown role %q", message.Role)
	}
	if len(message.ToolCalls) != 0 && message.Role != provider.Assistant {
		return fmt.Errorf("only the assistant calls tools")
	}
	for _, call := range message.ToolCalls {
		if call.ID == "" || call.Name == "" || len(call.Arguments) == 0 {
			return fmt.Errorf("a tool call needs its ID, name and arguments")
		}
	}
	return nil
}

func textImages(message *provider.Message) int {
	refs := append(append([]images.Ref(nil), message.Images...), message.ResultImages...)
	if len(refs) == 0 {
		return 0
	}
	var text strings.Builder
	text.WriteString(message.Content)
	for _, ref := range refs {
		if text.Len() != 0 {
			text.WriteString("\n")
		}
		fmt.Fprintf(&text, "[image %s (%s, %dx%d) was not imported]", ref.ID, ref.MediaType, ref.Width, ref.Height)
	}
	message.Content, message.Images, message.ResultImages = text.String(), nil, nil
	return len(refs)
}
