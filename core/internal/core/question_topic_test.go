package core

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestLoopQuestionTopicArgumentError(t *testing.T) {
	r := inputJournals(t).run(Run{ID: "question", Request: Request{Loop: LoopRequest{Version: 1}, MemoryScope: "workspace"}})
	call := provider.ToolCall{ID: "ask", Name: "ask_user", Arguments: []byte(`{"topic":"todo_persistence","title":"List","prompt":"Keep the list?","options":[],"multi_select":false,"required":true}`)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := r.questionTool(ctx, call); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("invalid topic: got %v, want an arguments error", err)
	}
}

func TestLoopQuestionTopicSchemaMatchesMemory(t *testing.T) {
	q := Request{Loop: LoopRequest{Version: 1}, MemoryScope: "workspace"}
	var schema struct {
		Properties struct {
			Topic struct {
				Pattern   string `json:"pattern"`
				MaxLength int    `json:"maxLength"`
			} `json:"topic"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(loopQuestionDefinitions(Run{Request: q})[0].Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	topic := schema.Properties.Topic
	if topic.Pattern == "" || topic.MaxLength != 71 {
		t.Fatalf("unexpected topic constraints: %+v", topic)
	}
	pattern := regexp.MustCompile(topic.Pattern)
	for _, name := range []string{"a", "0", "list-storage", "2-lists-3", strings.Repeat("a", 71), strings.Repeat("a", 72),
		"", "todo_persistence", "List", "-list", "list-", "list--storage", "list storage", "목록", "list\n"} {
		got := pattern.MatchString(name) && utf8.RuneCountInString(name) <= topic.MaxLength
		if want := memory.ValidTypedName("decision", "decision-"+name); got != want {
			t.Errorf("topic %q: schema accepts=%t, memory accepts=%t", name, got, want)
		}
	}
}
