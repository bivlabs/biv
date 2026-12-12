package provider

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
)

type Name string

const (
	OpenAI    Name = "openai"
	Anthropic Name = "anthropic"
)

const (
	ChatAccountOrigin = "https://chatgpt.com"
	OpenAIAuthOrigin  = "https://auth.openai.com"
	ClaudeAccountHost = "claude.ai"
)

func SubscriptionAccountOrigin(origin string) bool {
	return origin == ChatAccountOrigin || origin == OpenAIAuthOrigin || origin == "https://"+ClaudeAccountHost
}

type AuthMode string

const (
	APIKey AuthMode = "api-key"
	OAuth  AuthMode = "oauth"
)

var (
	ErrInvalidInput           = errors.New("invalid provider input")
	ErrIncompleteStream       = errors.New("provider stream ended before completion")
	ErrOutputLimit            = errors.New("model output reached the requested output limit")
	ErrAuthentication         = errors.New("provider authentication failed")
	ErrCredentials            = errors.New("credentials are not configured")
	ErrCompaction             = errors.New("provider did not return a complete compaction")
	ErrTokenCounting          = errors.New("preflight token counting is not supported for this authentication path")
	ErrClaudeCodeRouteOff     = errors.New("the Claude subscription runs through your own Claude Code; turn the Claude Code route on first")
	ErrClaudeCodeNotInstalled = errors.New("the claude executable was not found")
)

type Credential struct {
	BindingID    string    `json:"-"`
	Mode         AuthMode  `json:"mode"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	AccountID    string    `json:"account_id,omitempty"`
	AccountLabel string    `json:"account_label,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

type Role string

const (
	User      Role = "user"
	Assistant Role = "assistant"
	ToolRole  Role = "tool"
)

type ToolCall struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Arguments          json.RawMessage `json:"arguments"`
	MalformedArguments *string         `json:"malformed_arguments,omitempty"`
	Hosted             bool            `json:"hosted,omitempty"`
}

func (c ToolCall) WithSafeArguments() ToolCall {
	if !json.Valid(c.Arguments) {
		c.MalformedArguments = new(string(c.Arguments))
		c.Arguments = json.RawMessage(`{}`)
	}
	return c
}

type Message struct {
	MemoryReference bool         `json:"-"`
	Role            Role         `json:"role"`
	Content         string       `json:"content,omitempty"`
	Images          []images.Ref `json:"images,omitempty"`
	ToolCalls       []ToolCall   `json:"tool_calls,omitempty"`
	ToolCallID      string       `json:"tool_call_id,omitempty"`
	IsError         bool         `json:"is_error,omitempty"`
	Native          *NativeState `json:"native,omitempty"`

	ResultImages []images.Ref `json:"result_images,omitempty"`

	PicturesWithheld int `json:"-"`
}

type NativeState struct {
	Provider Name              `json:"provider"`
	Blocks   []json.RawMessage `json:"blocks"`
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Usage struct {
	Known            bool        `json:"known"`
	InputTokens      int64       `json:"input_tokens"`
	OutputTokens     int64       `json:"output_tokens"`
	CacheReadTokens  int64       `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64       `json:"cache_write_tokens,omitempty"`
	Normalized       *TokenUsage `json:"normalized,omitempty"`
}

type TokenUsage struct {
	TotalInputTokens    *int64 `json:"total_input_tokens"`
	OrdinaryInputTokens *int64 `json:"ordinary_input_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_tokens"`
	CacheWriteTokens    *int64 `json:"cache_write_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
}

type CachePolicy string

const (
	CacheReuse           CachePolicy = "reuse"
	CacheProviderDefault CachePolicy = "provider-default"
)

func (p CachePolicy) Valid() bool {
	return p == "" || p == CacheReuse || p == CacheProviderDefault
}

type Input struct {
	WorkDisposition bool `json:"-"`
	Model           string
	System          string
	Messages        []Message
	ImageData       map[string][]byte
	Tools           []Tool
	Credential      Credential
	MaxTokens       int
	Reasoning       Reasoning
	Cache           CachePolicy
	CacheKey        string
	CompactReason   string
	CompactMidTurn  bool
	RunID           string
	WebSearch       *WebSearch
	ImageGeneration bool
}

type WebSearch struct {
	Reserve func(string) error `json:"-"`
	Fetch   bool
	Limit   int
}

type WebSearcher interface {
	HostsWebSearch(AuthMode) bool
}

type ImageGenerator interface {
	HostsImageGeneration(AuthMode) bool
}

type HostedCall struct {
	Call         ToolCall
	Result       string
	Failed       bool
	Image        []byte `json:"-"`
	ResultImages []images.Ref
}

type Turn struct {
	WorkDisposition *WorkDisposition `json:"-"`
	Text            string
	ToolCalls       []ToolCall
	Usage           Usage
	Native          *NativeState
	Quota           *Quota
	Hosted          []HostedCall
}

type Compactor interface {
	Compact(context.Context, Input) (Compacted, error)
}

type Compacted struct {
	Messages []Message
	Usage    Usage
}

type TokenCountKind string

const (
	ProviderCount    TokenCountKind = "provider_count"
	ProviderEstimate TokenCountKind = "provider_estimate"
)

type TokenCounter interface {
	TokenCounting(AuthMode) TokenCountKind
	CountTokens(context.Context, Input) (TokenCount, error)
}

type TokenCount struct {
	InputTokens int64          `json:"input_tokens"`
	Kind        TokenCountKind `json:"kind"`
	Source      string         `json:"source"`
}

type Login struct {
	URL         string
	State       string
	Verifier    string
	RedirectURI string
}

type Backend interface {
	Complete(context.Context, Input, func(string) error) (Turn, error)
	BeginOAuth(string) (Login, error)
	ExchangeOAuth(context.Context, Login, string) (Credential, error)
	RefreshOAuth(context.Context, Credential) (Credential, error)
}

type OAuthElsewhere interface {
	OAuthOff() error
}

type OwnLogin interface {
	Login(context.Context) (string, error)
	SignInCommand() string
}

type RunEnder interface {
	EndRun(runID string)
}

type ConversationKeeper interface {
	Unseen([]Message) []Message
}

type PictureHolder interface {
	HoldsPictures(Input) bool
}
