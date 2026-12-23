package claudecode

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

type runError struct{}

func (runError) Error() string        { return "run through Claude Code failed" }
func (runError) Is(target error) bool { return target == provider.ErrRouteProcess }

var (
	ErrRun            error = runError{}
	ErrDelegatedLogin       = errors.New("sign in with Claude Code in the Biv Core folder; the core keeps no Claude subscription token")
)

type Config struct {
	Executable string
	Directory  string
	Bridge     []string
	Silence    time.Duration
}

const DefaultSilence = 15 * time.Minute

const interruptGrace = 3 * time.Second

type Client struct {
	usageMu   sync.Mutex
	usageOff  bool
	config    Config
	listener  net.Listener
	mu        sync.Mutex
	runs      map[string]*run
	tokens    map[string]*run
	windows   map[string]int64
	binding   string
	bindingAt time.Time
}

var (
	_ provider.Backend     = (*Client)(nil)
	_ provider.WebSearcher = (*Client)(nil)
)

func (c *Client) HostsWebSearch(mode provider.AuthMode) bool { return mode == provider.OAuth }

type run struct {
	tools              []provider.Tool
	cmd                *exec.Cmd
	events             chan streamEvent
	calls              chan *toolCall
	gone               chan struct{}
	exited             chan error
	pending            map[string]*toolCall
	announced          map[string]bool
	seen               map[string]bool
	text               strings.Builder
	used               messageUsage
	known              bool
	quota              *provider.Quota
	limit              *rateLimit
	session            string
	dir                string
	token              string
	asked, model       string
	stdin              io.WriteCloser
	written, replayed  int
	progress           func(provider.Progress) error
	partials           map[int]partialBlock
	streamed           map[string]bool
	messageID          string
	emitted            bool
	notice             *apiNotice
	web                webUse
	searching          map[string]provider.ToolCall
	hosted             []provider.HostedCall
	pictures, withheld bool
}

type apiNotice struct{ text, code, requestID string }

type toolCall struct {
	id, name    string
	arguments   json.RawMessage
	reply       chan toolReply
	unannounced bool
}

type toolReply struct {
	text   string
	failed bool
	images []mcpContent
}

func New(config Config) (*Client, error) {
	if config.Executable == "" || config.Directory == "" || len(config.Bridge) == 0 {
		return nil, provider.ErrInvalidInput
	}
	for _, dir := range []string{config.Directory, filepath.Join(config.Directory, "work"), filepath.Join(config.Directory, "runs")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	socket := filepath.Join(config.Directory, "bridge.sock")
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	c := &Client{config: config, listener: listener, runs: make(map[string]*run), tokens: make(map[string]*run)}
	go c.accept()
	return c, nil
}

func (c *Client) Close() error {
	err := c.listener.Close()
	c.mu.Lock()
	ids := make([]string, 0, len(c.runs))
	for id := range c.runs {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() { c.end(id, false) })
	}
	wg.Wait()
	return err
}

func (c *Client) executable() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return program(c.config.Executable)
}

func (c *Client) setExecutable(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.config.Executable = path
}

func (c *Client) EndRun(id string) { c.end(id, false) }

func (c *Client) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, ErrDelegatedLogin
}

func (c *Client) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, ErrDelegatedLogin
}

func (c *Client) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, ErrDelegatedLogin
}

func (c *Client) accept() {
	for {
		conn, err := c.listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			reader := bufio.NewReader(conn)
			token, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			c.mu.Lock()
			r := c.tokens[strings.TrimSpace(token)]
			c.mu.Unlock()
			if r == nil {
				return
			}
			_ = serveMCP(struct {
				io.Reader
				io.Writer
			}{reader, conn}, r.tools, r.call, r.web.permit)
		}()
	}
}

func (c *Client) Complete(ctx context.Context, input provider.Input, emit func(string) error) (provider.Turn, error) {
	if input.RunID == "" {
		return provider.Turn{}, fmt.Errorf("%w: a Claude Code turn needs its run", provider.ErrInvalidInput)
	}
	c.mu.Lock()
	r := c.runs[input.RunID]
	c.mu.Unlock()
	if r == nil {
		var err error
		if r, err = c.start(input); err != nil {
			return provider.Turn{}, err
		}
	}
	r.progress = func(progress provider.Progress) error { return provider.ReportProgress(ctx, progress) }
	r.withheld = r.withheld || picturesWithheld(input.Messages)
	last := -1
	for id := range r.pending {
		i := resultIndex(input.Messages, id)
		if i < 0 {
			c.end(input.RunID, false)
			return provider.Turn{}, fmt.Errorf("%w: no result for tool call %s", provider.ErrInvalidInput, id)
		}
		last = max(last, i)
	}
	waiting := len(r.pending) > 0
	if waiting {
		if err := r.send(input, input.Messages[last+1:]); err != nil {
			c.end(input.RunID, false)
			return provider.Turn{}, err
		}
		for id, call := range r.pending {
			reply, err := resultReply(input, input.Messages[resultIndex(input.Messages, id)])
			if err != nil {
				c.end(input.RunID, false)
				return provider.Turn{}, err
			}
			r.pictures = r.pictures || len(reply.images) > 0
			call.reply <- reply
			delete(r.pending, id)
		}
	}
	limit := c.config.Silence
	if limit <= 0 {
		limit = DefaultSilence
	}
	silence := time.NewTimer(limit)
	defer silence.Stop()
	phased := func(err error) error {
		if waiting {
			return &provider.Detail{Err: err, Phase: provider.PhaseToolWait}
		}
		return err
	}
	stalled := func() (provider.Turn, error) {
		c.end(input.RunID, false)
		return provider.Turn{}, phased(fmt.Errorf("%w: Claude Code sent nothing for %s", errors.Join(provider.ErrStreamIdle, provider.ErrIncompleteStream), limit))
	}
	for {
		var event streamEvent
		open := true
		select {
		case <-ctx.Done():
			c.end(input.RunID, false)
			return provider.Turn{}, ctx.Err()
		case <-silence.C:
			return stalled()
		case call := <-r.calls:
			silence.Reset(limit)
			waiting = false
			for open && !call.unannounced && !r.announced[call.id] {
				select {
				case <-ctx.Done():
					c.end(input.RunID, false)
					return provider.Turn{}, ctx.Err()
				case <-silence.C:
					return stalled()
				case event, open = <-r.events:
					silence.Reset(limit)
					waiting = false
					if open {
						if final, turn, err := c.take(r, event, emit); final {
							c.end(input.RunID, err == nil)
							return turn, err
						}
					}
				}
			}
			r.pending[call.id] = call
			return r.turn([]provider.ToolCall{{ID: call.id, Name: call.name, Arguments: call.arguments}}), nil
		case event, open = <-r.events:
			silence.Reset(limit)
			if !open {
				return provider.Turn{}, phased(fmt.Errorf("%w: it ended without a result (%v)", ErrRun, c.end(input.RunID, true)))
			}
			waiting = false
			if final, turn, err := c.take(r, event, emit); final {
				c.end(input.RunID, err == nil)
				return turn, err
			}
		}
	}
}

func (c *Client) start(input provider.Input) (*run, error) {
	token := rand.Text()
	r := &run{asked: input.Model, tools: input.Tools, events: make(chan streamEvent, 64), calls: make(chan *toolCall),
		gone: make(chan struct{}), exited: make(chan error, 1), pending: make(map[string]*toolCall),
		announced: make(map[string]bool), seen: make(map[string]bool),
		partials: make(map[int]partialBlock), streamed: make(map[string]bool),
		searching: make(map[string]provider.ToolCall),
		dir:       filepath.Join(c.config.Directory, "runs", token), token: token}
	builtin := ""
	if search := input.WebSearch; search != nil {
		r.web = webUse{tools: []string{webSearchTool}, limit: search.Limit, reserve: search.Reserve}
		if search.Fetch {
			r.web.tools = append(r.web.tools, webFetchTool)
		}
		builtin = strings.Join(r.web.tools, ",")
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return nil, err
	}
	system, config := filepath.Join(r.dir, "system.txt"), filepath.Join(r.dir, "mcp.json")
	servers, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"biv": map[string]any{
		"command": c.config.Bridge[0], "args": c.config.Bridge[1:],
		"env": map[string]string{BridgeSocketEnv: c.listener.Addr().String(), BridgeTokenEnv: token}}}})
	if err == nil {
		err = errors.Join(os.WriteFile(system, []byte(input.System), 0o600), os.WriteFile(config, servers, 0o600))
	}
	session, text, refs := conversation(input.Messages)
	resume := session.SessionID
	r.pictures = resume != "" && !session.NoPictures || len(refs) > 0
	message, encodeErr := userMessage(input, text, refs)
	if err = errors.Join(err, encodeErr); err != nil {
		return nil, errors.Join(err, os.RemoveAll(r.dir))
	}
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages",
		"--model", input.Model, "--system-prompt-file", system, "--system-prompt-snapshot", "off",
		"--tools", builtin, "--mcp-config", config,
		"--strict-mcp-config", "--setting-sources", "user",
		"--permission-prompt-tool", "mcp__biv__" + permissionTool, "--replay-user-messages"}
	if len(input.Tools) > 0 {
		names := make([]string, len(input.Tools))
		for i, tool := range input.Tools {
			names[i] = "mcp__biv__" + tool.Name
		}
		args = append(args, "--allowedTools", strings.Join(names, ","))
	}
	if resume != "" {
		args = append(args, "--resume", resume)
	}
	if input.Reasoning.Effort != "" {
		args = append(args, "--effort", input.Reasoning.Effort)
	}
	r.cmd = exec.Command(c.executable(), args...)
	r.cmd.Dir = filepath.Join(c.config.Directory, "work")
	r.cmd.Env = environment(c.config.Directory, input.MaxTokens)
	stdin, err := r.cmd.StdinPipe()
	var stdout io.ReadCloser
	if err == nil {
		stdout, err = r.cmd.StdoutPipe()
	}
	if err == nil {
		err = r.cmd.Start()
	}
	if err != nil {
		return nil, errors.Join(&provider.Detail{Err: fmt.Errorf("%w: it did not start", ErrRun), Phase: provider.PhaseProcessStart},
			os.RemoveAll(r.dir))
	}
	r.stdin = stdin
	c.mu.Lock()
	c.runs[input.RunID], c.tokens[token] = r, r
	c.mu.Unlock()
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64<<10), 32<<20)
		for scanner.Scan() {
			var event streamEvent
			if json.Unmarshal(scanner.Bytes(), &event) != nil || event.Type == "" {
				continue
			}
			select {
			case r.events <- event:
			case <-r.gone:
			}
		}
		r.exited <- r.cmd.Wait()
		close(r.events)
	}()
	if _, err := stdin.Write(append(message, '\n')); err != nil {
		return nil, errors.Join(&provider.Detail{Err: fmt.Errorf("%w: it took no input", ErrRun), Phase: provider.PhaseProcessStart},
			c.end(input.RunID, false))
	}
	r.written = 1
	return r, nil
}

func (c *Client) end(id string, finished bool) error {
	c.mu.Lock()
	r := c.runs[id]
	delete(c.runs, id)
	if r != nil {
		delete(c.tokens, r.token)
	}
	c.mu.Unlock()
	if r == nil {
		return nil
	}
	close(r.gone)
	r.stdin.Close()
	var exit error
	grace := time.NewTimer(10 * time.Second)
	defer grace.Stop()
	if !finished {
		wait := time.Duration(0)
		if r.cmd.Process.Signal(os.Interrupt) == nil {
			wait = interruptGrace
		}
		grace.Reset(wait)
	}
	select {
	case exit = <-r.exited:
	case <-grace.C:
		if err := r.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			exit = err
		}
		exit = errors.Join(exit, <-r.exited)
	}
	return errors.Join(exit, os.RemoveAll(r.dir))
}

func (r *run) call(id, name string, arguments json.RawMessage) toolReply {
	call := &toolCall{id: id, name: name, arguments: arguments, reply: make(chan toolReply, 1)}
	if id == "" {
		call.id, call.unannounced = "mcp_"+rand.Text(), true
	}
	select {
	case r.calls <- call:
	case <-r.gone:
		return toolReply{text: "The run ended before this tool call was taken.", failed: true}
	}
	select {
	case reply := <-call.reply:
		return reply
	case <-r.gone:
		return toolReply{text: "The run ended before this tool call finished.", failed: true}
	}
}

func (r *run) take(event streamEvent, emit func(string) error) (bool, provider.Turn, error) {
	switch event.Type {
	case "system":
		if event.Subtype == "init" && event.SessionID != "" {
			r.session = event.SessionID
		}
	case "rate_limit_event":
		r.limit = event.RateLimit
		if quota := event.RateLimit.quota(); quota != nil {
			r.quota = quota
		}
	case "assistant":
		if m := event.Message; m != nil && m.Usage != nil && m.ID != "" && !r.seen[m.ID] {
			r.seen[m.ID], r.known = true, true
			r.used.Input += m.Usage.Input
			r.used.Output += m.Usage.Output
			r.used.CacheRead += m.Usage.CacheRead
			r.used.CacheWrite += m.Usage.CacheWrite
		}
		if event.IsAPIErrorMessage {
			notice := &apiNotice{code: event.Error, requestID: event.RequestID}
			for _, block := range event.Message.blocks() {
				if block.Type == "text" {
					notice.text += block.Text
				}
			}
			r.notice = notice
			break
		}
		streamed := event.Message != nil && r.streamed[event.Message.ID]
		for _, block := range event.Message.blocks() {
			switch {
			case block.Type == "tool_use":
				r.announced[block.ID] = true
				if event.ParentToolUseID == "" && slices.Contains(r.web.tools, block.Name) {
					r.searching[block.ID] = provider.ToolCall{ID: block.ID, Name: block.Name, Arguments: block.input(), Hosted: true}
				}
			case block.Type == "text" && block.Text != "":
				text := block.Text
				if r.text.Len() > 0 {
					text = "\n\n" + text
				}
				r.text.WriteString(text)
				if emit != nil && !streamed {
					r.emitted = true
					if err := emit(text); err != nil {
						return true, provider.Turn{}, err
					}
				}
			}
		}
	case "stream_event":
		if err := r.partial(event, emit); err != nil {
			return true, provider.Turn{}, err
		}
	case "user":
		if event.IsReplay {
			r.replayed++
		}
		for _, block := range event.Message.blocks() {
			if call, ok := r.searching[block.ToolUseID]; ok && block.Type == "tool_result" {
				delete(r.searching, block.ToolUseID)
				r.hosted = append(r.hosted, provider.HostedCall{Call: call, Result: block.resultText(), Failed: block.IsError})
			}
		}
	case "result":
		if event.IsError || event.Subtype != "success" {
			return true, provider.Turn{}, r.failure(event)
		}
		if r.replayed > 0 && r.replayed < r.written {
			return false, provider.Turn{}, nil
		}
		noticed := r.notice != nil
		turn := r.turn(nil)
		if turn.Text == "" && !noticed {
			turn.Text = event.Result
		}
		return true, turn, nil
	}
	return false, provider.Turn{}, nil
}

func (r *run) turn(calls []provider.ToolCall) provider.Turn {
	turn := provider.Turn{Text: r.text.String(), ToolCalls: calls, Quota: r.quota, Hosted: r.hosted}
	r.hosted = nil
	if r.known {
		turn.Usage = r.used.usage()
	}
	if state, err := json.Marshal(sessionState{"claude_code_session", r.session, r.withheld && !r.pictures}); err == nil && r.session != "" {
		turn.Native = &provider.NativeState{Provider: provider.Anthropic, Blocks: []json.RawMessage{state}}
	}
	r.text.Reset()
	r.used, r.known, r.quota, r.emitted, r.notice = messageUsage{}, false, nil, false, nil
	return turn
}

func (r *run) failure(event streamEvent) error {
	var notice apiNotice
	if r.notice != nil {
		notice = *r.notice
	}
	body, _ := json.Marshal(struct {
		Type           string `json:"type"`
		Subtype        string `json:"subtype"`
		IsError        bool   `json:"is_error"`
		APIErrorStatus int    `json:"api_error_status,omitempty"`
		Result         string `json:"result,omitempty"`
		Error          string `json:"error,omitempty"`
		RequestID      string `json:"request_id,omitempty"`
		Notice         string `json:"notice,omitempty"`
	}{event.Type, event.Subtype, event.IsError, event.APIErrorStatus, event.Result,
		notice.code, notice.requestID, notice.text})
	limited := r.limit != nil && r.limit.Status == "rejected"
	if event.APIErrorStatus == 0 && !limited {
		subtype := "error"
		if slices.Contains([]string{"error_max_turns", "error_during_execution", "error_max_budget_usd"}, event.Subtype) {
			subtype = event.Subtype
		}
		return &provider.Detail{Err: fmt.Errorf("%w: %s", ErrRun, subtype), Code: subtype, Body: body}
	}
	failure := &provider.HTTPError{Status: event.APIErrorStatus, Quota: r.limit.quota(), Body: body,
		ProviderCode: provider.ProviderCode(notice.code), RequestID: provider.CleanRequestID(notice.requestID),
		ModelNamed: notice.code == "" && provider.NamesModel(event.Result)}
	if limited {
		failure.Status, failure.Code, failure.ProviderCode = 429, "usage_limit_reached", "usage_limit_reached"
		if r.limit.ResetsAt > 0 {
			failure.ResetAt = time.Unix(r.limit.ResetsAt, 0).UTC()
		}
	}
	return tooOld(failure, event.Result)
}

func userMessage(input provider.Input, text string, refs []images.Ref) ([]byte, error) {
	var content []any
	if text != "" {
		content = append(content, map[string]string{"type": "text", "text": text})
	}
	for _, ref := range refs {
		data, err := input.ImageBase64(ref)
		if err != nil {
			return nil, err
		}
		content = append(content, map[string]any{"type": "image",
			"source": map[string]string{"type": "base64", "media_type": ref.MediaType, "data": data}})
	}
	return json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
}

type imageBudget struct{ count, bytes int }

func (b *imageBudget) take(refs []images.Ref) []images.Ref {
	var taken []images.Ref
	for _, ref := range refs {
		if b.count < images.MaxImages && b.bytes+ref.Bytes <= images.MaxTotalBytes {
			b.count, b.bytes = b.count+1, b.bytes+ref.Bytes
			taken = append(taken, ref)
		}
	}
	return taken
}

func imageNote(attached, dropped int) string {
	note := ""
	if attached > 0 {
		note += fmt.Sprintf("\n(%d image(s) attached)", attached)
	}
	if dropped > 0 {
		note += fmt.Sprintf("\n(%d image(s) not shown)", dropped)
	}
	return note
}

func resultReply(input provider.Input, result provider.Message) (toolReply, error) {
	attached, note, err := input.ResultImages(result)
	if err != nil {
		return toolReply{}, err
	}
	reply := toolReply{text: result.Content + note, failed: result.IsError}
	for _, ref := range attached {
		data, err := input.ImageBase64(ref)
		if err != nil {
			return toolReply{}, err
		}
		reply.images = append(reply.images, mcpContent{Type: "image", Data: data, MimeType: ref.MediaType})
	}
	return reply, nil
}

func (c *Client) take(r *run, event streamEvent, emit func(string) error) (bool, provider.Turn, error) {
	if event.Type == "system" && event.Subtype == "init" {
		r.model = event.Model
	}
	if window := r.window(event); window > 0 {
		c.mu.Lock()
		if c.windows == nil {
			c.windows = make(map[string]int64)
		}
		c.windows[r.asked] = window
		c.mu.Unlock()
	}
	return r.take(event, emit)
}

func (r *run) window(event streamEvent) int64 {
	if usage, ok := event.ModelUsage[r.model]; ok && r.model != "" {
		return usage.ContextWindow
	}
	if len(event.ModelUsage) == 1 {
		for _, usage := range event.ModelUsage {
			return usage.ContextWindow
		}
	}
	return 0
}

func resultIndex(messages []provider.Message, id string) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == provider.ToolRole && messages[i].ToolCallID == id {
			return i
		}
	}
	return -1
}

func (r *run) send(input provider.Input, messages []provider.Message) error {
	for _, message := range messages {
		if message.Role != provider.User {
			continue
		}
		var budget imageBudget
		taken := budget.take(message.Images)
		line, err := userMessage(input, message.Content+imageNote(0, len(message.Images)-len(taken)), taken)
		if err != nil {
			return err
		}
		if _, err := r.stdin.Write(append(line, '\n')); err != nil {
			return fmt.Errorf("%w: its input closed", ErrRun)
		}
		r.written++
		r.pictures = r.pictures || len(taken) > 0
	}
	return nil
}

func environment(directory string, maxTokens int) []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains([]string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
			"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_MAX_OUTPUT_TOKENS"}, name)
	})
	env = append(env, "CLAUDE_CONFIG_DIR="+directory, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "ENABLE_CLAUDEAI_MCP_SERVERS=false")
	if maxTokens > 0 {
		env = append(env, fmt.Sprintf("CLAUDE_CODE_MAX_OUTPUT_TOKENS=%d", maxTokens))
	}
	return env
}
