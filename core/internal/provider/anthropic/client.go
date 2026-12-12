package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

const messagesURL = "https://api.anthropic.com/v1/messages"

var (
	errProtocol  = errors.New("invalid Anthropic response")
	errTransport = errors.New("Anthropic HTTP request failed")
	errStream    = errors.New("Anthropic stream reported an error")
	errDone      = errors.New("Anthropic message complete")
)

type Client struct {
	http *http.Client
}

var (
	_ provider.Backend        = (*Client)(nil)
	_ provider.OAuthElsewhere = (*Client)(nil)
)

func (*Client) OAuthOff() error { return provider.ErrClaudeCodeRouteOff }

func (*Client) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrClaudeCodeRouteOff
}

func (*Client) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrClaudeCodeRouteOff
}

func (*Client) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrClaudeCodeRouteOff
}

func New(client *http.Client) *Client {
	if client == nil {
		client = provider.NewHTTPClient()
	}
	copy := *client
	copy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{http: &copy}
}

func (c *Client) Complete(ctx context.Context, input provider.Input, emit func(string) error) (provider.Turn, error) {
	payload, err := buildRequest(input)
	if err != nil {
		return provider.Turn{}, err
	}
	req, err := newRequest(ctx, input.Credential, payload)
	if err != nil {
		return provider.Turn{}, err
	}
	response, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{}, errTransport
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return provider.Turn{}, messageError(response)
	}
	stream := messageStream{emit: emit, work: input.WorkWire(), workPosition: -1,
		progress: func(progress provider.Progress) error { return provider.ReportProgress(ctx, progress) }}
	frameLimit := 4 << 20
	if stream.work.Offered {
		frameLimit = provider.WorkFrameLimit
	}
	err = provider.ReadSSELimit(ctx, response.Body, frameLimit, stream.receive)
	if ctx.Err() != nil {
		return provider.Turn{}, ctx.Err()
	}
	if errors.Is(err, errDone) && stream.finished {
		return stream.turn, nil
	}
	if errors.Is(err, errProtocol) {
		return provider.Turn{}, fmt.Errorf("%w: %w", provider.ErrIncompleteStream, err)
	}
	if err != nil {
		return provider.Turn{}, err
	}
	return provider.Turn{}, provider.ErrIncompleteStream
}

func messageError(response *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	err := messageCause(response, raw)
	var failure *provider.HTTPError
	if errors.As(err, &failure) {
		failure.Body = raw
	}
	return err
}

func messageCause(response *http.Response, raw []byte) error {
	cause := provider.HTTPFailure(response, "")
	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Details struct {
				Code string `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.NewDecoder(bytes.NewReader(raw)).Decode(&body) != nil {
		return cause
	}
	cause = provider.HTTPFailure(response, body.Error.Details.Code)
	if cause.Code == "" {
		cause = provider.HTTPFailure(response, body.Error.Type)
	}
	cause.ModelNamed = provider.NamesModel(body.Error.Message)
	switch body.Error.Details.Code {
	case "compaction_signature_invalid", "compaction_content_mismatch",
		"compaction_block_misplaced", "compaction_nothing_to_summarize",
		"compaction_unavailable", "prefix_binding_mismatch", "model_binding_mismatch":
		return fmt.Errorf("%w (%s)", cause, body.Error.Details.Code)
	}
	message := strings.ToLower(body.Error.Message)
	sentBack := strings.Contains(message, "messages.") && !strings.Contains(message, "must start with")
	if cause.Code == "" && response.StatusCode == http.StatusBadRequest && strings.Contains(message, "thinking") &&
		(strings.Contains(message, "signature") || strings.Contains(message, "cannot be modified") ||
			strings.Contains(message, "must remain as they were") || sentBack ||
			strings.Contains(message, "redacted_thinking") && strings.Contains(message, "invalid")) {
		cause = provider.HTTPFailure(response, "thinking_block_rejected")
	}
	if cause.Code == "" && response.StatusCode == http.StatusBadRequest && strings.Contains(message, "prompt is too long") {
		return provider.HTTPFailure(response, "context_length_exceeded")
	}
	for _, phrase := range []string{
		"tool_use", "tool_result", "compaction", "thinking", "signature",
		"cache_control", "max_tokens", "messages", "beta", "extra inputs",
	} {
		if strings.Contains(message, phrase) {
			return fmt.Errorf("%w (invalid %s)", cause, phrase)
		}
	}
	return cause
}

func newRequest(ctx context.Context, credential provider.Credential, payload messageRequest) (*http.Request, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, provider.ErrInvalidInput
	}
	return newJSONRequest(ctx, credential, messagesURL, body, payload.Stream, payload.Compaction != nil || payload.hasCompaction)
}

func newJSONRequest(ctx context.Context, credential provider.Credential, endpoint string, body []byte, stream, compaction bool) (*http.Request, error) {
	switch credential.Mode {
	case provider.APIKey:
	case provider.OAuth:
		return nil, provider.ErrClaudeCodeRouteOff
	default:
		return nil, provider.ErrInvalidInput
	}
	if credential.AccessToken == "" {
		return nil, provider.ErrCredentials
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, provider.ErrInvalidInput
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	req.Header.Set("Anthropic-Version", "2026-10-21")
	req.Header.Set("X-Api-Key", credential.AccessToken)
	if compaction {
		req.Header.Set("Anthropic-Beta", "compact-2026-09-04")
	}
	return req, nil
}
