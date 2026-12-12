package mcpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Annotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool `json:"openWorldHint,omitempty"`
}

type Spec struct {
	Name, RemoteName, Description string
	InputSchema                   json.RawMessage
	Annotations                   Annotations
	Meta                          json.RawMessage
}

const listMethod = "biv.internal/listTools"

type listing struct{}
type pinnedDefinition struct{}
type listPage struct {
	mcp.ResultBase
	mcp.Cacheable
	Tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
		Annotations Annotations     `json:"annotations"`
		Meta        json.RawMessage `json:"_meta"`
	} `json:"tools"`
	NextCursor string `json:"nextCursor"`
}

type listedSchema struct {
	json.RawMessage
	hints Annotations
	meta  json.RawMessage
}

func listMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "tools/list" {
			return next(ctx, method, req)
		}
		if tool, ok := ctx.Value(pinnedDefinition{}).(*mcp.Tool); ok {
			return &mcp.ListToolsResult{Tools: []*mcp.Tool{tool}}, nil
		}
		ctx = context.WithValue(ctx, listing{}, true)
		page, err := mcp.CallCustomMethod[*mcp.ListToolsParams, *listPage](ctx, req.GetSession().(*mcp.ClientSession), listMethod, req.GetParams().(*mcp.ListToolsParams))
		if err != nil {
			return nil, err
		}
		result := &mcp.ListToolsResult{NextCursor: page.NextCursor, Cacheable: page.Cacheable}
		for _, t := range page.Tools {
			result.Tools = append(result.Tools, &mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: listedSchema{t.InputSchema, t.Annotations, t.Meta}})
		}
		return result, nil
	}
}

func (s *Session) Tools(ctx context.Context) ([]Spec, error) {
	var out []Spec
	names := map[string]string{}
	cursors := map[string]bool{}
	for cursor := ""; ; {
		p, err := s.sdk.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, t := range p.Tools {
			if t.Name == "" {
				return nil, fmt.Errorf("%s offered an unnamed tool", s.cfg.Name)
			}
			name := toolName(s.cfg.Name, t.Name)
			if prev, used := names[name]; used {
				return nil, fmt.Errorf("MCP name collision: %q and %q map to %q", prev, t.Name, name)
			}
			names[name] = t.Name
			schema := t.InputSchema.(listedSchema)
			out = append(out, Spec{Name: name, RemoteName: t.Name, Description: s.cfg.Name + ": " + t.Description, InputSchema: bytes.Clone(schema.RawMessage), Annotations: schema.hints, Meta: bytes.Clone(schema.meta)})
		}
		cursor = p.NextCursor
		if cursor == "" {
			return out, nil
		}
		if cursors[cursor] {
			return nil, fmt.Errorf("%s repeated its tool list cursor", s.cfg.Name)
		}
		cursors[cursor] = true
	}
}

func toolName(server, tool string) string {
	raw := "mcp__" + server + "__" + tool
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, raw)
	if len(name) <= 54 {
		return name
	}
	hash := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%s_%x", name[:45], hash[:4])
}

type listTransport struct{ mcp.Transport }

func (t listTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	c, e := t.Transport.Connect(ctx)
	if e != nil {
		return nil, e
	}
	return listConn{c}, nil
}

type listConn struct{ mcp.Connection }

func (c listConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	if req, ok := msg.(*jsonrpc.Request); ok && req.Method == listMethod {
		cp := *req
		cp.Method = "tools/list"
		msg = &cp
	}
	return c.Connection.Write(ctx, msg)
}

type httpTransport struct {
	notice     func(context.Context, string) error
	base       http.RoundTripper
	cfg        Config
	tokens     TokenSource
	closeBy    time.Time
	unattended bool
}

func (t *httpTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if r.URL.String() != t.cfg.URL {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, fmt.Errorf("request does not match the configured MCP resource")
	}
	if r.Method == http.MethodDelete && !t.closeBy.IsZero() {
		ctx, cancel := context.WithDeadline(r.Context(), t.closeBy)
		defer cancel()
		r = r.WithContext(ctx)
	}
	for k, v := range t.cfg.Headers {
		if _, reserved := r.Header[http.CanonicalHeaderKey(k)]; !reserved {
			r.Header.Set(k, v)
		}
	}
	var token string
	source, canSignIn := t.tokens.(ChallengeSource)
	if t.tokens != nil && (!canSignIn || r.Header.Get("Authorization") == "") {
		var err error
		token, err = t.tokens.Token(r.Context(), t.cfg)
		if err != nil {
			if r.Body != nil {
				r.Body.Close()
			}
			return nil, err
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}
	if r.Method == http.MethodPost && r.Context().Value(listing{}) == true {
		data, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		msg, err := jsonrpc.DecodeMessage(data)
		if err != nil {
			return nil, err
		}
		if call, ok := msg.(*jsonrpc.Request); ok && call.Method == listMethod {
			call.Method = "tools/list"
			data, err = jsonrpc.EncodeMessage(call)
			if err != nil {
				return nil, err
			}
			if r.Header.Get("Mcp-Method") != "" {
				r.Header.Set("Mcp-Method", call.Method)
			}
		}
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
		r.Body, _ = r.GetBody()
		r.ContentLength = int64(len(data))
	}
	resp, err := t.base.RoundTrip(r)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	if t.notice != nil {
		if err := t.notice(r.Context(), "sign_in_needed"); err != nil {
			resp.Body.Close()
			return nil, err
		}
	}
	if !canSignIn || t.unattended ||
		(token == "" && r.Header.Get("Authorization") != "") || (r.Body != nil && r.GetBody == nil) {
		return resp, err
	}
	resp.Body.Close()
	bearer, err := source.Authorize(r.Context(), t.cfg, resp.Header.Values("WWW-Authenticate"), token)
	if err != nil {
		return nil, err
	}
	retry := r.Clone(r.Context())
	if r.GetBody != nil {
		retry.Body, err = r.GetBody()
		if err != nil {
			return nil, err
		}
	}
	retry.Header.Set("Authorization", "Bearer "+bearer)
	resp, err = t.base.RoundTrip(retry)
	if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 && t.notice != nil {
		if err := t.notice(r.Context(), "signed_in"); err != nil {
			resp.Body.Close()
			return nil, err
		}
	}
	return resp, err
}
