package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	apiEndpoint        = "https://api.openai.com/v1/responses"
	codexEndpoint      = provider.ChatAccountOrigin + "/backend-api/codex/responses"
	tokenEndpoint      = provider.OpenAIAuthOrigin + "/oauth/token"
	clientID           = "app_EMoamEEZ73f0CkXaXp7hrann"
	originator         = "biv"
	BrowserRedirectURI = "http://localhost:1455/auth/callback"
)

var (
	ErrProtocol       = errors.New("invalid OpenAI protocol response")
	ErrResponseFailed = errors.New("OpenAI response failed")
	ErrTransport      = errors.New("OpenAI transport failed")
	errCompleted      = errors.New("response completed")
)

type Client struct {
	http *http.Client
}

var (
	_ provider.Backend        = (*Client)(nil)
	_ provider.WebSearcher    = (*Client)(nil)
	_ provider.ImageGenerator = (*Client)(nil)
)

func (c *Client) HostsWebSearch(mode provider.AuthMode) bool { return mode == provider.OAuth }

func (c *Client) HostsImageGeneration(mode provider.AuthMode) bool { return mode == provider.OAuth }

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
	wire, endpoint, err := makeRequest(input)
	if err != nil {
		return provider.Turn{}, err
	}
	return c.completeRequest(ctx, input, wire, endpoint, emit, false)
}

func (c *Client) completeRequest(ctx context.Context, input provider.Input, wire request, endpoint string, emit func(string) error, compacting bool) (provider.Turn, error) {
	body, err := json.Marshal(wire)
	if err != nil {
		return provider.Turn{}, provider.ErrInvalidInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return provider.Turn{}, provider.ErrInvalidInput
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+input.Credential.AccessToken)
	if input.Credential.Mode == provider.OAuth {
		req.Header.Set("ChatGPT-Account-Id", input.Credential.AccountID)
		req.Header.Set("originator", originator)
		if wire.PromptCacheKey != "" {
			req.Header.Set("Session-Id", wire.PromptCacheKey)
		}
		if metadata := wire.ClientMetadata["x-codex-turn-metadata"]; metadata != "" {
			req.Header.Set("x-codex-turn-metadata", metadata)
		}
	}
	resp, err := c.send(req)
	if err != nil {
		return provider.Turn{}, err
	}
	defer resp.Body.Close()
	rawType := resp.Header.Get("Content-Type")
	contentType, _, err := mime.ParseMediaType(rawType)
	if rawType != "" && (err != nil || contentType != "text/event-stream") {
		return provider.Turn{}, protocolFailure("unexpected response content type")
	}
	stream := responseStream{work: input.WorkWire(), items: make(map[int]*outputState), emit: emit, compacting: compacting, images: input.ImageGeneration && input.Credential.Mode == provider.OAuth && !compacting,
		progress: func(progress provider.Progress) error { return provider.ReportProgress(ctx, progress) }}
	var receiveErr error
	frameLimit := 4 << 20
	if stream.work.Offered {
		frameLimit = provider.WorkFrameLimit
	}
	if stream.images {
		frameLimit = imageFrameLimit
	}
	err = provider.ReadSSELimit(ctx, resp.Body, frameLimit, func(event string, data []byte) error {
		receiveErr = stream.receive(event, data)
		return receiveErr
	})
	if ctx.Err() != nil {
		return provider.Turn{}, ctx.Err()
	}
	if errors.Is(receiveErr, errCompleted) {
		stream.turn.Quota = quotaStatus(resp.Header, time.Now())
		return stream.turn, nil
	}
	if receiveErr != nil {
		return provider.Turn{}, receiveErr
	}
	if err != nil {
		return provider.Turn{}, errors.Join(provider.ErrIncompleteStream, ErrTransport)
	}
	return provider.Turn{}, incomplete("the stream ended before response.completed")
}

func protocolFailure(reason string) error {
	return fmt.Errorf("%w: %s", ErrProtocol, reason)
}

func (c *Client) send(req *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		return nil, ErrTransport
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		var body struct {
			Error struct {
				Code     string      `json:"code"`
				Type     string      `json:"type"`
				Message  string      `json:"message"`
				ResetsAt json.Number `json:"resets_at"`
			} `json:"error"`
			Detail json.RawMessage `json:"detail"`
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.NewDecoder(bytes.NewReader(raw)).Decode(&body) != nil {
			failure := provider.HTTPFailure(resp, "")
			failure.Quota, failure.Body = quotaStatus(resp.Header, time.Now()), raw
			return nil, failure
		}
		var detail string
		if json.Unmarshal(body.Detail, &detail) != nil {
			detail = ""
		}
		failure := provider.HTTPFailure(resp, body.Error.Code)
		if failure.Code == "" {
			failure = provider.HTTPFailure(resp, body.Error.Type)
		}
		if failure.Code == "" {
			failure = provider.HTTPFailure(resp, rejectionCode(resp.StatusCode, body.Error.Message, detail))
		}
		if body.Error.Code != "" {
			failure.ProviderCode = provider.ProviderCode(body.Error.Code)
		}
		failure.ModelNamed = provider.NamesModel(body.Error.Message + " " + detail)
		if failure.Code == "usage_limit_reached" {
			failure.ResetAt = usageReset(resp.Header, body.Error.ResetsAt, time.Now())
		}
		failure.Quota, failure.Body = quotaStatus(resp.Header, time.Now()), raw
		return nil, failure
	}
	return resp, nil
}

func (c *Client) tokens(req *http.Request) (tokenResponse, error) {
	resp, err := c.send(req)
	if err != nil {
		return tokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if req.Context().Err() != nil {
		return tokenResponse{}, req.Context().Err()
	}
	if err != nil || len(body) > 1<<20 {
		return tokenResponse{}, ErrProtocol
	}
	var tokens tokenResponse
	if json.Unmarshal(body, &tokens) != nil {
		return tokenResponse{}, ErrProtocol
	}
	return tokens, nil
}
