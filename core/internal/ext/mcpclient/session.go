package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/launch"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Config struct {
	Name      string
	Transport string
	Origin    string
	URL       string
	Headers   map[string]string
	Command   string
	Args, Env []string
	Cwd       string
}

type TokenSource interface {
	Token(context.Context, Config) (string, error)
}

type ChallengeSource interface {
	TokenSource
	Authorize(ctx context.Context, cfg Config, challenges []string, rejectedToken string) (string, error)
}

type Ports struct {
	CloseBy    time.Time
	Unattended bool
	Elicitor   Elicitor
	Tokens     TokenSource
	Notice     func(context.Context, string) error
}

type Session struct {
	cfg              Config
	ports            Ports
	sdk              *mcp.ClientSession
	close            func() error
	calls, questions chan struct{}
	mu               sync.Mutex
	closed           bool
	active           context.Context
	stop             context.CancelFunc
}

func Connect(ctx context.Context, cfg Config, ports Ports) (*Session, error) {
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, errors.New("missing MCP server name")
	}
	switch cfg.Origin {
	case "user", "project", "plugin":
	default:
		return nil, fmt.Errorf("unknown MCP origin %q", cfg.Origin)
	}
	switch cfg.Transport {
	case "http":
		u, err := url.Parse(cfg.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return nil, errors.New("invalid MCP HTTP endpoint")
		}
		transport := &httpTransport{
			base: http.DefaultTransport, cfg: cfg, tokens: ports.Tokens,
			notice: ports.Notice, closeBy: ports.CloseBy, unattended: ports.Unattended,
		}
		client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		return connect(ctx, cfg, ports, &mcp.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: client}, nil)
	case "stdio":
		life, stop := context.WithCancel(context.WithoutCancel(ctx))
		abort := context.AfterFunc(ctx, stop)
		p, err := launch.Start(life, launch.Spec{Path: cfg.Command, Dir: cfg.Cwd, Args: cfg.Args, Env: cfg.Env})
		if err != nil {
			abort()
			stop()
			return nil, err
		}
		drained := make(chan struct{})
		go func() { defer close(drained); _, _ = io.Copy(io.Discard, p.Stderr) }()
		release := func() error {
			stop()
			err := p.Close()
			<-drained
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		session, err := ConnectLocal(ctx, cfg, ports, &mcp.IOTransport{Reader: p.Stdout, Writer: p.Stdin}, release)
		if !abort() && err == nil {
			session.Close()
			return nil, ctx.Err()
		}
		return session, err
	default:
		return nil, fmt.Errorf("unknown MCP transport %q", cfg.Transport)
	}
}

func ConnectLocal(ctx context.Context, cfg Config, p Ports, t mcp.Transport, release func() error) (*Session, error) {
	return connect(ctx, cfg, p, listTransport{t}, release)
}

func connect(ctx context.Context, cfg Config, p Ports, t mcp.Transport, release func() error) (*Session, error) {
	s := &Session{cfg: cfg, ports: p, calls: make(chan struct{}, 1), questions: make(chan struct{}, 1)}
	c := mcp.NewClient(&mcp.Implementation{Name: "biv-core", Version: "1"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}}, ElicitationHandler: s.elicit})
	err := mcp.AddSendingCustomMethod[*mcp.ListToolsParams, *listPage](c, listMethod)
	if err == nil {
		c.AddSendingMiddleware(listMiddleware)
		s.sdk, err = c.Connect(ctx, t, nil)
	}
	if err != nil {
		if release != nil {
			err = errors.Join(err, release())
		}
		return nil, err
	}
	s.close = sync.OnceValue(func() error {
		s.mu.Lock()
		s.closed = true
		if s.stop != nil {
			s.stop()
		}
		s.mu.Unlock()
		err := s.sdk.Close()
		if release != nil {
			err = errors.Join(err, release())
		}
		return err
	})
	return s, nil
}

func (s *Session) Close() error { return s.close() }
