package computerflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/desktop/screen"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

type Step struct {
	Notice   *protocol.ComputerNotice `json:"notice,omitempty"`
	Question *decisions.QuestionSpec  `json:"question,omitempty"`
	Choice   string                   `json:"choice,omitempty"`
	Call     *provider.ToolCall       `json:"call,omitempty"`
	Result   *provider.Message        `json:"result,omitempty"`
	Danger   *tools.Danger            `json:"danger,omitempty"`
}
type Trace []Step

func (s *Trace) Notice(n protocol.ComputerNotice) error {
	*s = append(*s, Step{Notice: &n})
	return nil
}
func (s *Trace) Ask(ctx context.Context, c provider.ToolCall) (string, error) {
	var q decisions.QuestionSpec
	if err := json.Unmarshal(c.Arguments, &q); err != nil {
		return "", err
	}
	if err := q.Validate(); err != nil {
		return "", err
	}
	n := screen.QuestionNotice(ctx)
	if n == nil {
		return "", fmt.Errorf("unmarked device question: %s", q.Title)
	}
	choice := q.Options[0].ID
	*s = append(*s, Step{Notice: n, Question: &q, Choice: choice})
	answer, err := json.Marshal(decisions.QuestionAnswer{Choices: []string{choice}})
	return string(answer), err
}
func (s *Trace) Start(c provider.ToolCall) { *s = append(*s, Step{Call: &c}) }
func (s *Trace) Finish(c provider.ToolCall, output string) {
	*s = append(*s, Step{Result: &provider.Message{Role: provider.ToolRole, ToolCallID: c.ID, Content: output}})
}
func (s *Trace) Approve(_ context.Context, c provider.ToolCall, d *tools.Danger) error {
	*s = append(*s, Step{Notice: screen.Approval(d), Call: &c, Danger: d})
	return nil
}
func (s Trace) Check(t *testing.T, path string) {
	t.Helper()
	var b bytes.Buffer
	for _, step := range s {
		if err := json.NewEncoder(&b).Encode(step); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("BIV_COMPUTER_INPUTS_UPDATE") == "1" {
		if err := os.WriteFile(path, b.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, b.Bytes()) {
		t.Fatalf("fake device inputs differ from %s", path)
	}
}
