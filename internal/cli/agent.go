package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

type observeOptions struct {
	output    string
	questions string
}

func addObserveFlags(flags *flag.FlagSet) *observeOptions {
	o := &observeOptions{}
	flags.StringVar(&o.output, "output", "text", "text (receipt and events as JSON lines), json (only the final result) or stream-json (events, then the result)")
	flags.StringVar(&o.questions, "questions", "", "wait or return (default: return with json and stream-json, wait with text)")
	return o
}

func (o *observeOptions) resolve() error {
	if o.output != "text" && o.output != "json" && o.output != "stream-json" {
		return fmt.Errorf("%w: --output must be text, json or stream-json", errUsage)
	}
	if o.questions == "" {
		o.questions = "return"
		if o.output == "text" {
			o.questions = "wait"
		}
	}
	if o.questions != "wait" && o.questions != "return" {
		return fmt.Errorf("%w: --questions must be wait or return", errUsage)
	}
	return nil
}

type QuestionWait struct {
	RunID, QuestionID string
	Sequence          uint64
}

func (e *QuestionWait) Error() string {
	return fmt.Sprintf("run %s waits on question %s (sequence %d); answer it with 'biv answer %s --question %s'",
		e.RunID, e.QuestionID, e.Sequence, e.RunID, e.QuestionID)
}

type runResult struct {
	Kind      string            `json:"kind"`
	RunID     string            `json:"run_id"`
	SessionID string            `json:"session_id,omitempty"`
	State     string            `json:"state"`
	Sequence  uint64            `json:"sequence"`
	Answer    string            `json:"answer"`
	Questions []pendingQuestion `json:"questions"`
	Usage     usageTotals       `json:"usage"`
	Error     string            `json:"error,omitempty"`
	Failure   json.RawMessage   `json:"failure,omitempty"`
	Audit     json.RawMessage   `json:"audit,omitempty"`
}

type pendingQuestion struct {
	ID                string                    `json:"id"`
	Title             string                    `json:"title"`
	Prompt            string                    `json:"prompt"`
	Options           []protocol.QuestionOption `json:"options"`
	MultiSelect       bool                      `json:"multi_select"`
	Required          bool                      `json:"required"`
	RequestedSequence uint64                    `json:"requested_sequence"`
	SHA256            string                    `json:"sha256"`
}

type usageTotals struct {
	Events              int    `json:"events"`
	TotalInputTokens    *int64 `json:"total_input_tokens"`
	OrdinaryInputTokens *int64 `json:"ordinary_input_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_tokens"`
	CacheWriteTokens    *int64 `json:"cache_write_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
}

type normalizedUsage struct {
	TotalInputTokens    *int64 `json:"total_input_tokens"`
	OrdinaryInputTokens *int64 `json:"ordinary_input_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_tokens"`
	CacheWriteTokens    *int64 `json:"cache_write_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
}

type resultBuilder struct {
	answer  string
	audit   json.RawMessage
	events  int
	sums    [5]int64
	unknown [5]bool
}

func (b *resultBuilder) add(event protocol.Event) error {
	if event.Kind == "completion_audit" {
		data, err := json.Marshal(event)
		if err != nil {
			return err
		}
		var body struct {
			Audit json.RawMessage `json:"audit"`
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return fmt.Errorf("%w: %s event: %w", protocol.ErrProtocol, event.Kind, err)
		}
		b.audit = body.Audit
		return nil
	}
	if event.Kind != "message" && event.Kind != "usage" {
		return nil
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	var body struct {
		Message *struct {
			Role       string            `json:"role"`
			Content    string            `json:"content"`
			ToolCalls  []json.RawMessage `json:"tool_calls"`
			ToolCallID string            `json:"tool_call_id"`
		} `json:"message"`
		Usage *struct {
			Normalized *normalizedUsage `json:"normalized"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return fmt.Errorf("%w: %s event: %w", protocol.ErrProtocol, event.Kind, err)
	}
	if m := body.Message; event.Kind == "message" && m != nil && m.Role == "assistant" &&
		len(m.ToolCalls) == 0 && m.ToolCallID == "" && m.Content != "" {
		b.answer = m.Content
	}
	if event.Kind == "usage" && body.Usage != nil {
		b.events++
		var n normalizedUsage
		if body.Usage.Normalized != nil {
			n = *body.Usage.Normalized
		}
		for i, counter := range []*int64{n.TotalInputTokens, n.OrdinaryInputTokens, n.CacheReadTokens, n.CacheWriteTokens, n.OutputTokens} {
			if counter == nil {
				b.unknown[i] = true
			} else {
				b.sums[i] += *counter
			}
		}
	}
	return nil
}

func (b *resultBuilder) result(run protocol.Run, state string, questions []pendingQuestion) (runResult, error) {
	data, err := json.Marshal(run)
	if err != nil {
		return runResult{}, err
	}
	var snapshot struct {
		SessionID string          `json:"session_id"`
		Failure   json.RawMessage `json:"failure"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return runResult{}, fmt.Errorf("%w: run snapshot: %w", protocol.ErrProtocol, err)
	}
	if string(snapshot.Failure) == "null" {
		snapshot.Failure = nil
	}
	usage := usageTotals{Events: b.events}
	counters := []**int64{&usage.TotalInputTokens, &usage.OrdinaryInputTokens, &usage.CacheReadTokens, &usage.CacheWriteTokens, &usage.OutputTokens}
	for i, counter := range counters {
		if b.events > 0 && !b.unknown[i] {
			value := b.sums[i]
			*counter = &value
		}
	}
	if questions == nil {
		questions = []pendingQuestion{}
	}
	return runResult{Kind: "result", RunID: run.ID, SessionID: snapshot.SessionID, State: state, Sequence: run.Sequence,
		Answer: b.answer, Questions: questions, Usage: usage, Error: run.Error, Failure: snapshot.Failure, Audit: b.audit}, nil
}

var errQuestionStop = errors.New("question pending")

func (c command) observe(ctx context.Context, id string, after uint64, o *observeOptions) error {
	start := after
	if o.output != "text" {
		start = 0
	}
	var (
		summary resultBuilder
		pending *pendingQuestion
	)
	cursor, err := c.client.Events(ctx, id, start, func(event protocol.Event) error {
		if err := summary.add(event); err != nil {
			return err
		}
		if event.Sequence > after && o.output != "json" {
			if err := c.print(event); err != nil {
				return err
			}
			if o.output == "text" {
				c.auditLine(event)
			}
		}
		if o.questions == "return" && event.Kind == "question_requested" {
			question, err := c.pendingQuestion(ctx, id, event)
			if err != nil {
				return err
			}
			if question != nil {
				pending = question
				return errQuestionStop
			}
		}
		return nil
	})
	if pending != nil && errors.Is(err, errQuestionStop) {
		run, err := c.client.Snapshot(ctx, id)
		if err != nil {
			return fmt.Errorf("confirm run %s after sequence %d: %w", id, cursor, err)
		}
		if err := c.printResult(o, &summary, run, "needs_answer", []pendingQuestion{*pending}); err != nil {
			return err
		}
		return &QuestionWait{RunID: id, QuestionID: pending.ID, Sequence: pending.RequestedSequence}
	}
	if err != nil {
		return fmt.Errorf("follow run %s after sequence %d: %w", id, cursor, err)
	}
	run, err := c.client.Snapshot(ctx, id)
	if err != nil {
		return fmt.Errorf("confirm run %s after sequence %d: %w", id, cursor, err)
	}
	if run.State == protocol.Completed && run.Sequence != cursor {
		return fmt.Errorf("%w: run %s ended at sequence %d; received through %d",
			protocol.ErrProtocol, id, run.Sequence, cursor)
	}
	if err := c.printResult(o, &summary, run, string(run.State), nil); err != nil {
		return err
	}
	if run.State != protocol.Completed {
		return &RunError{ID: id, State: run.State, Cause: run.Error}
	}
	return nil
}

func (c command) printResult(o *observeOptions, summary *resultBuilder, run protocol.Run, state string, questions []pendingQuestion) error {
	if o.output == "text" {
		return nil
	}
	result, err := summary.result(run, state, questions)
	if err != nil {
		return err
	}
	return c.print(result)
}

func (c command) pendingQuestion(ctx context.Context, id string, event protocol.Event) (*pendingQuestion, error) {
	requested, err := protocol.DecodeQuestion(event)
	if err != nil {
		return nil, err
	}
	list, err := c.client.Questions(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, q := range list {
		if q.ID == requested.ID && q.Requested.Sequence == event.Sequence && q.State == "pending" {
			spec := q.Input.Spec
			return &pendingQuestion{ID: q.ID, Title: spec.Title, Prompt: spec.Prompt,
				Options: append([]protocol.QuestionOption{}, spec.Options...), MultiSelect: spec.MultiSelect,
				Required: spec.Required, RequestedSequence: q.Requested.Sequence, SHA256: q.Input.SHA256}, nil
		}
	}
	return nil, nil
}

func codeMapChoice(features []string, err error, set, value bool) (bool, error) {
	if set && !value {
		return false, nil
	}
	if set {
		if err != nil {
			return false, err
		}
		if !slices.Contains(features, protocol.CodeMapFeature) {
			return false, errCodeMapUnsupported
		}
		return true, nil
	}
	return err == nil && slices.Contains(features, protocol.CodeMapFeature), nil
}

func parseRun(flags *flag.FlagSet, args []string, c command) (string, error) {
	var id string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, args = args[0], args[1:]
	}
	if err := parse(flags, args, c.io.Err); err != nil {
		return "", err
	}
	switch {
	case id == "" && flags.NArg() == 1:
		id = flags.Arg(0)
	case id == "" || flags.NArg() != 0:
		return "", errUsage
	}
	return id, nil
}

type answerResult struct {
	Kind              string `json:"kind"`
	RunID             string `json:"run_id"`
	QuestionID        string `json:"question_id"`
	State             string `json:"state"`
	RequestedSequence uint64 `json:"requested_sequence"`
	Sequence          uint64 `json:"sequence"`
	RequestID         string `json:"request_id"`
}

func (c command) answer(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("answer", flag.ContinueOnError)
	var input protocol.QuestionAnswer
	flags.StringVar(&input.QuestionID, "question", "", "pending question ID (required)")
	flags.Func("choice", "selected option ID; repeat for a multiple-choice question", func(id string) error {
		input.Choices = append(input.Choices, id)
		return nil
	})
	flags.StringVar(&input.Text, "text", "", "free text answer or addition to selected choices")
	flags.BoolVar(&input.Skipped, "skip", false, "skip an optional question; a required question cannot be skipped")
	output := flags.String("output", "text", "text (the committed event) or json (an answer result)")
	flags.StringVar(&input.RequestID, "request-id", "", "idempotency ID (default: derived from the run, question and answer)")
	id, err := parseRun(flags, args, c)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if input.QuestionID == "" || *output != "text" && *output != "json" {
		return errUsage
	}
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	if handled, err := c.answerRPC(ctx, id, input); handled {
		return err
	}
	list, err := c.client.Questions(ctx, id)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(list, func(q protocol.Question) bool { return q.ID == input.QuestionID })
	if index < 0 {
		return fmt.Errorf("%w: run %s has no question %s", protocol.ErrInvalid, id, input.QuestionID)
	}
	question := list[index]
	input.RequestedSequence, input.SHA256 = question.Requested.Sequence, question.Input.SHA256
	if err := input.Matches(question.Input.Spec); err != nil {
		return err
	}
	if err := answerKey(id, &input); err != nil {
		return err
	}
	event, err := c.client.AnswerQuestion(ctx, id, input)
	if err != nil {
		return err
	}
	if *output == "text" {
		return c.print(event)
	}
	state := "answered"
	if input.Skipped {
		state = "skipped"
	}
	return c.print(answerResult{Kind: "answer", RunID: id, QuestionID: input.QuestionID, State: state,
		RequestedSequence: input.RequestedSequence, Sequence: event.Sequence, RequestID: input.RequestID})
}

func answerKey(id string, input *protocol.QuestionAnswer) error {
	if input.RequestID != "" {
		return nil
	}
	bound, err := json.Marshal(struct {
		RunID string                  `json:"run_id"`
		Input protocol.QuestionAnswer `json:"input"`
	}{id, *input})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(bound)
	input.RequestID = "answer-" + hex.EncodeToString(sum[:20])
	return nil
}
