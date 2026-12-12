package claudecode_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

func TestMain(m *testing.M) {
	if socket := os.Getenv(claudecode.BridgeSocketEnv); socket != "" {
		if claudecode.Pipe(socket, os.Getenv(claudecode.BridgeTokenEnv), os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if scenario := os.Getenv("PP_FAKE_CLAUDE"); scenario != "" {
		os.Exit(fakeClaude(scenario))
	}
	os.Exit(m.Run())
}

type fakeLog struct {
	Args      []string `json:"args"`
	Prompt    string   `json:"prompt"`
	Dir       string   `json:"dir"`
	ConfigDir string   `json:"config_dir"`
	APIKey    string   `json:"api_key"`
	MaxOutput string   `json:"max_output"`
	System    string   `json:"system"`
	PID       int      `json:"pid"`
	Tools     []string `json:"tools"`
	Images    []string `json:"images"`
	Exe       string   `json:"exe"`
}

const fakeUsage = "You are currently using your subscription to power your Claude Code usage\n\n" +
	"Current session: 12% used · resets 10:59pm (Asia/Seoul)\n" +
	"Current week (all models): 74% used · resets Nov 18 at 5:59pm (Asia/Seoul)\n" +
	"Current week (Fable): 100% used · resets Nov 18 at 5:59pm (Asia/Seoul)\n\n" +
	"What's contributing to your limits usage?\n  39%  Turn off biv-core when you don't need it\n"

func fakeClaude(scenario string) int {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("2.1.308 (Claude Code)")
		return 0
	}
	if len(os.Args) == 3 && os.Args[1] == "auth" && os.Args[2] == "status" {
		if scenario == "signed-out" {
			fmt.Println(`{"loggedIn":false,"authMethod":"none"}`)
			return 1
		}
		fmt.Println(`{"loggedIn":true,"email":"owner@example.test","orgId":"org-1"}`)
		return 0
	}
	if slices.Contains(os.Args, "/usage") {
		if path := os.Getenv("PP_FAKE_LOG"); path != "" {
			entry, err := json.Marshal(fakeLog{Args: os.Args[1:], ConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"),
				APIKey: os.Getenv("ANTHROPIC_API_KEY"), PID: os.Getpid()})
			if err != nil {
				return 2
			}
			file, err := os.OpenFile(path+".usage", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return 2
			}
			_, err = file.Write(append(entry, '\n'))
			if errors.Join(err, file.Close()) != nil {
				return 2
			}
		}
		turns := 0
		if scenario == "usage-model" {
			turns = 1
		}
		answer, err := json.Marshal(map[string]any{"type": "result", "subtype": "success", "is_error": false,
			"num_turns": turns, "total_cost_usd": 0, "result": fakeUsage})
		if err != nil {
			return 2
		}
		fmt.Println(string(answer))
		return 0
	}
	value := func(flag string) string {
		if i := slices.Index(os.Args, flag); i >= 0 && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
		return ""
	}
	in := bufio.NewReader(os.Stdin)
	read := func() (text string, shown []string, ok bool) {
		line, err := in.ReadBytes('\n')
		var message struct {
			Message struct {
				Content []struct {
					Type   string `json:"type"`
					Text   string `json:"text"`
					Source struct {
						Type      string `json:"type"`
						MediaType string `json:"media_type"`
						Data      string `json:"data"`
					} `json:"source"`
				} `json:"content"`
			} `json:"message"`
		}
		if err != nil || json.Unmarshal(line, &message) != nil || len(message.Message.Content) == 0 {
			return "", nil, false
		}
		for _, block := range message.Message.Content {
			switch {
			case block.Type == "text":
				text += block.Text
			case block.Type == "image" && block.Source.Type == "base64" && block.Source.Data != "":
				shown = append(shown, block.Source.MediaType)
			default:
				return "", nil, false
			}
		}
		return text, shown, true
	}
	prompt, shown, ok := read()
	if !ok {
		return 2
	}
	out := json.NewEncoder(os.Stdout)
	emit := func(event map[string]any) {
		if out.Encode(event) != nil {
			os.Exit(2)
		}
	}
	replay := func(text string) {
		if slices.Contains(os.Args, "--replay-user-messages") {
			emit(map[string]any{"type": "user", "isReplay": true,
				"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}}})
		}
	}
	session := value("--resume")
	if session == "" {
		session = "session-1"
	}
	if scenario == "stuck" {
		emit(map[string]any{"type": "system", "subtype": "init", "session_id": session})
		time.Sleep(time.Hour)
		return 0
	}
	var config struct {
		Servers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	data, err := os.ReadFile(value("--mcp-config"))
	if err != nil || json.Unmarshal(data, &config) != nil {
		return 2
	}
	server := config.Servers["biv"]
	bridge := exec.Command(server.Command, server.Args...)
	bridge.Env = os.Environ()
	for name, value := range server.Env {
		bridge.Env = append(bridge.Env, name+"="+value)
	}
	toBridge, err := bridge.StdinPipe()
	if err != nil {
		return 2
	}
	fromBridge, err := bridge.StdoutPipe()
	if err != nil || bridge.Start() != nil {
		return 2
	}
	replies := bufio.NewScanner(fromBridge)
	replies.Buffer(make([]byte, 64<<10), 4<<20)
	request := func(id int, method string, params any) map[string]any {
		line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err != nil {
			os.Exit(2)
		}
		if _, err := toBridge.Write(append(line, '\n')); err != nil {
			os.Exit(2)
		}
		for replies.Scan() {
			var reply struct {
				ID     int            `json:"id"`
				Result map[string]any `json:"result"`
			}
			if json.Unmarshal(replies.Bytes(), &reply) == nil && reply.ID == id {
				return reply.Result
			}
		}
		os.Exit(2)
		return nil
	}
	request(1, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	var tools []string
	for _, tool := range request(2, "tools/list", map[string]any{})["tools"].([]any) {
		tools = append(tools, tool.(map[string]any)["name"].(string))
	}
	system, err := os.ReadFile(value("--system-prompt-file"))
	if err != nil {
		return 2
	}
	dir, err := os.Getwd()
	if err != nil {
		return 2
	}
	if path := os.Getenv("PP_FAKE_LOG"); path != "" {
		entry, err := json.Marshal(fakeLog{Args: os.Args[1:], Prompt: prompt, Dir: dir, ConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"),
			APIKey: os.Getenv("ANTHROPIC_API_KEY"), MaxOutput: os.Getenv("CLAUDE_CODE_MAX_OUTPUT_TOKENS"),
			System: string(system), PID: os.Getpid(), Tools: tools, Images: shown, Exe: os.Args[0]})
		if err != nil || os.WriteFile(path, entry, 0o600) != nil {
			return 2
		}
	}
	usage := map[string]any{"input_tokens": 3, "output_tokens": 5, "cache_read_input_tokens": 7, "cache_creation_input_tokens": 11}
	assistant := func(id string, block map[string]any) {
		emit(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []any{block}, "usage": usage}})
	}
	resolved := value("--model")
	if resolved == "opus" {
		resolved = "claude-opus-5-5-20261101"
	}
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": session, "model": resolved})
	replay(prompt)
	switch scenario {
	case "tool", "tool-steer":
		emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed",
			"unifiedWindows": map[string]any{"five_hour": map[string]any{"utilization": 0.25, "resetsAt": 1794992400},
				"seven_day": map[string]any{"utilization": 0.68}}}})
		assistant("msg_1", map[string]any{"type": "text", "text": "Checking."})
		assistant("msg_1", map[string]any{"type": "tool_use", "id": "toolu_1", "name": "mcp__biv__echo", "input": map[string]any{"text": "ping"}})
		result := request(3, "tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": "ping"},
			"_meta": map[string]any{"claudecode/toolUseId": "toolu_1"}})
		text := result["content"].([]any)[0].(map[string]any)["text"].(string)
		if scenario == "tool-steer" {
			n := 1
			fmt.Sscan(os.Getenv("PP_FAKE_STEERS"), &n)
			for range n {
				steer, attached, ok := read()
				if !ok {
					return 2
				}
				replay(steer)
				text += " | then: " + steer
				if len(attached) > 0 {
					text += " [" + strings.Join(attached, ",") + "]"
				}
			}
		}
		denied := request(4, "tools/call", map[string]any{"name": "permission_prompt", "arguments": map[string]any{"tool_name": "x"}})
		answer := fmt.Sprintf("Tool said: %s (failed %v) | asked: %s", text, result["isError"], denied["content"].([]any)[0].(map[string]any)["text"])
		assistant("msg_2", map[string]any{"type": "text", "text": answer})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": answer, "session_id": session})
	case "partial":
		partial := func(event map[string]any) {
			emit(map[string]any{"type": "stream_event", "event": event, "parent_tool_use_id": nil, "session_id": session})
		}
		delta := func(index int, kind, field, value string) {
			partial(map[string]any{"type": "content_block_delta", "index": index, "delta": map[string]any{"type": kind, field: value}})
		}
		block := func(index int, content map[string]any) {
			partial(map[string]any{"type": "content_block_start", "index": index, "content_block": content})
		}
		stop := func(index int) { partial(map[string]any{"type": "content_block_stop", "index": index}) }
		partial(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1"}})
		block(0, map[string]any{"type": "thinking", "thinking": ""})
		delta(0, "thinking_delta", "thinking", "Look first")
		stop(0)
		block(1, map[string]any{"type": "text", "text": ""})
		delta(1, "text_delta", "text", "Check")
		emit(map[string]any{"type": "stream_event", "parent_tool_use_id": "toolu_sub", "session_id": session,
			"event": map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": "SUBAGENT"}}})
		delta(1, "text_delta", "text", "ing.")
		stop(1)
		block(2, map[string]any{"type": "tool_use", "id": "toolu_1", "name": "mcp__biv__echo", "input": map[string]any{}})
		delta(2, "input_json_delta", "partial_json", `{"text":`)
		delta(2, "input_json_delta", "partial_json", `"ping"}`)
		stop(2)
		assistant("msg_1", map[string]any{"type": "text", "text": "Checking."})
		assistant("msg_1", map[string]any{"type": "tool_use", "id": "toolu_1", "name": "mcp__biv__echo", "input": map[string]any{"text": "ping"}})
		result := request(3, "tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": "ping"},
			"_meta": map[string]any{"claudecode/toolUseId": "toolu_1"}})
		answer := "Got " + result["content"].([]any)[0].(map[string]any)["text"].(string)
		partial(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_2"}})
		block(0, map[string]any{"type": "text", "text": ""})
		delta(0, "text_delta", "text", answer)
		stop(0)
		assistant("msg_2", map[string]any{"type": "text", "text": answer})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": answer, "session_id": session})
	case "tool-image":
		assistant("msg_1", map[string]any{"type": "tool_use", "id": "toolu_1", "name": "mcp__biv__browser_screenshot", "input": map[string]any{"kind": "viewport"}})
		result := request(3, "tools/call", map[string]any{"name": "browser_screenshot", "arguments": map[string]any{"kind": "viewport"},
			"_meta": map[string]any{"claudecode/toolUseId": "toolu_1"}})
		var kinds []string
		for _, item := range result["content"].([]any) {
			block := item.(map[string]any)
			kind, _ := block["type"].(string)
			if data, _ := block["data"].(string); kind == "image" && data != "" {
				kind += ":" + block["mimeType"].(string)
			}
			kinds = append(kinds, kind)
		}
		answer := "Tool gave: " + strings.Join(kinds, ",")
		assistant("msg_2", map[string]any{"type": "text", "text": answer})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": answer, "session_id": session})
	case "web":
		ask := func(id int, tool string) string {
			reply := request(id, "tools/call", map[string]any{"name": "permission_prompt", "arguments": map[string]any{
				"tool_name": tool, "input": map[string]any{"query": "go release"}, "tool_use_id": "toolu_w1"}})
			return reply["content"].([]any)[0].(map[string]any)["text"].(string)
		}
		assistant("msg_1", map[string]any{"type": "tool_use", "id": "toolu_w1", "name": "WebSearch", "input": map[string]any{"query": "go release"}})
		first := ask(3, "WebSearch")
		emit(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": "toolu_w1",
			"content": []any{map[string]any{"type": "text", "text": "Links: https://go.dev/doc/devel/release Go 1.30 shipped in August."}}}}}})
		emit(map[string]any{"type": "assistant", "parent_tool_use_id": "toolu_task", "message": map[string]any{"id": "msg_s",
			"content": []any{map[string]any{"type": "tool_use", "id": "toolu_sub", "name": "WebSearch", "input": map[string]any{"query": "nested"}}}}})
		emit(map[string]any{"type": "user", "parent_tool_use_id": "toolu_task", "message": map[string]any{"role": "user",
			"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_sub", "content": "nested result"}}}})
		second := ask(4, "WebSearch")
		fetch := ask(5, "WebFetch")
		answer := strings.Join([]string{first, second, fetch}, " | ")
		assistant("msg_2", map[string]any{"type": "text", "text": answer})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": answer, "session_id": session})
	case "plain":
		window := 200000
		if strings.HasSuffix(resolved, "[1m]") {
			window = 1000000
		}
		usage := map[string]any{resolved: map[string]any{"inputTokens": 3, "contextWindow": window},
			"claude-haiku-5-5": map[string]any{"inputTokens": 1, "contextWindow": 200000}}
		switch resolved {
		case "fallback-one":
			usage = map[string]any{"claude-sonnet-5-5": map[string]any{"inputTokens": 3, "contextWindow": 300000}}
		case "fallback-two":
			delete(usage, resolved)
			usage["claude-sonnet-5-5"] = map[string]any{"inputTokens": 3, "contextWindow": 300000}
		}
		assistant("msg_1", map[string]any{"type": "text", "text": "Heard: " + prompt})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": session,
			"modelUsage": usage})
	case "late":
		assistant("msg_1", map[string]any{"type": "tool_use", "id": "toolu_1", "name": "mcp__biv__echo", "input": map[string]any{"text": "ping"}})
		result := request(3, "tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": "ping"},
			"_meta": map[string]any{"claudecode/toolUseId": "toolu_1"}})
		assistant("msg_2", map[string]any{"type": "text", "text": "Tool said: " + result["content"].([]any)[0].(map[string]any)["text"].(string)})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": session})
		later, _, ok := read()
		if !ok {
			return 2
		}
		replay(later)
		assistant("msg_3", map[string]any{"type": "text", "text": "Then: " + later})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": session})
	case "limit":
		emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "rejected",
			"rateLimitType": "seven_day", "utilization": 1, "resetsAt": 1794992400}})
		emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "api_error_status": 429})
	case "hang":
		assistant("msg_1", map[string]any{"type": "text", "text": "started"})
		select {}
	case "interrupt":
		interrupted := make(chan os.Signal, 1)
		signal.Notify(interrupted, os.Interrupt)
		assistant("msg_1", map[string]any{"type": "text", "text": "started"})
		<-interrupted
		if os.WriteFile(os.Getenv("PP_FAKE_LOG")+".interrupted", nil, 0o600) != nil {
			return 2
		}
		emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": session})
	case "silent":
		return 3
	}
	if _, err := io.Copy(io.Discard, in); err != nil {
		return 2
	}
	if toBridge.Close() != nil || bridge.Wait() != nil {
		return 2
	}
	return 0
}

func client(t *testing.T, scenario string, changes ...func(*claudecode.Config)) (*claudecode.Client, string, func() fakeLog) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ppcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	log := filepath.Join(dir, "fake.json")
	t.Setenv("PP_FAKE_CLAUDE", scenario)
	t.Setenv("PP_FAKE_LOG", log)
	t.Setenv("ANTHROPIC_API_KEY", "must-not-reach-claude-code")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	config := claudecode.Config{Executable: os.Args[0], Directory: dir, Bridge: []string{os.Args[0]}}
	for _, change := range changes {
		change(&config)
	}
	c, err := claudecode.New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c, dir, func() fakeLog {
		t.Helper()
		var entry fakeLog
		data, err := os.ReadFile(log)
		if err != nil || json.Unmarshal(data, &entry) != nil {
			t.Fatalf("the fake left no record: %v", err)
		}
		return entry
	}
}

func TestPlanWindowsComeFromClaudeCodesOwnUsageCommandWithoutAModelCall(t *testing.T) {
	c, dir, _ := client(t, "plain")
	quota, err := c.ReadQuota(t.Context(), provider.Credential{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, window := range quota.Windows {
		got = append(got, fmt.Sprintf("%s %v %d %t", window.Name, window.UsedPercent, window.Minutes, window.ResetAt.IsZero()))
	}
	if want := []string{"five_hour 12 300 false", "seven_day 74 10080 false", "seven_day_fable 100 10080 false"}; !slices.Equal(got, want) {
		t.Fatalf("the /usage answer became %v", got)
	}
	asked := func() []fakeLog {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "fake.json.usage"))
		if err != nil {
			t.Fatal(err)
		}
		var entries []fakeLog
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var entry fakeLog
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatal(err)
			}
			entries = append(entries, entry)
		}
		return entries
	}
	first := asked()[0]
	if p := slices.Index(first.Args, "-p"); p < 0 || p+1 >= len(first.Args) || first.Args[p+1] != "/usage" ||
		!slices.Contains(first.Args, "--no-session-persistence") || !slices.Contains(first.Args, "--strict-mcp-config") ||
		first.ConfigDir != dir || first.APIKey != "" {
		t.Fatalf("/usage was asked as %+v", first)
	}
	t.Setenv("PP_FAKE_CLAUDE", "usage-model")
	for range 2 {
		if _, err := c.ReadQuota(t.Context(), provider.Credential{}); !errors.Is(err, claudecode.ErrUsageUnavailable) {
			t.Fatalf("an answer that took a model turn was taken: %v", err)
		}
	}
	if n := len(asked()); n != 2 {
		t.Fatalf("/usage was asked %d times; after a model call it must not be asked again", n)
	}
}

func TestUsageLinesBecomePlanWindowsWithTheirResetTimes(t *testing.T) {
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 12, 18, 30, 0, 0, seoul)
	got := claudecode.UsageWindows("Current session: 12% used · resets 10:59pm (Asia/Seoul)\n"+
		"Current week (all models): 74% used · resets Nov 18 at 5:59pm (Asia/Seoul)\n"+
		"Current week (Sonnet only): 3.5% used · resets Jan 2 at 9am (Asia/Seoul)\n"+
		"Current week (Fable): 100% used\n"+
		"  39%  Turn off biv-core when you don't need it", now)
	want := []provider.QuotaWindow{
		{Name: "five_hour", UsedPercent: 12, Minutes: 300, ResetAt: time.Date(2026, 11, 12, 22, 59, 0, 0, seoul)},
		{Name: "seven_day", UsedPercent: 74, Minutes: 10080, ResetAt: time.Date(2026, 11, 18, 17, 59, 0, 0, seoul)},
		{Name: "seven_day_fable", UsedPercent: 100, Minutes: 10080},
		{Name: "seven_day_sonnet", UsedPercent: 3.5, Minutes: 10080, ResetAt: time.Date(2027, 1, 2, 9, 0, 0, 0, seoul)},
	}
	same := func(a, b provider.QuotaWindow) bool {
		return a.Name == b.Name && a.UsedPercent == b.UsedPercent && a.Minutes == b.Minutes && a.ResetAt.Equal(b.ResetAt)
	}
	if !slices.EqualFunc(got, want, same) {
		t.Fatalf("the usage lines became %+v", got)
	}
	if late := claudecode.UsageWindows("Current session: 1% used · resets 9am (Asia/Seoul)", now); len(late) != 1 ||
		!late[0].ResetAt.Equal(time.Date(2026, 11, 13, 9, 0, 0, 0, seoul)) {
		t.Fatalf("a session reset already past today was read as %+v", late)
	}
}

func TestAResultLineGivesTheAskedModelItsWindow(t *testing.T) {
	c, _, _ := client(t, "plain")
	for i, test := range []struct {
		asked  string
		window int64
	}{{"opus", 200_000}, {"claude-opus-5-5[1m]", 1_000_000}, {"fallback-one", 300_000}, {"fallback-two", 0}} {
		if info := c.DescribeName(test.asked); info.ContextWindowTokens != nil {
			t.Fatalf("%s had a window before any result line", test.asked)
		}
		input := provider.Input{RunID: fmt.Sprintf("run-%d", i), Model: test.asked, System: "Be brief.", MaxTokens: 1234,
			Messages: []provider.Message{{Role: provider.User, Content: "hi"}}}
		if _, err := c.Complete(t.Context(), input, func(string) error { return nil }); err != nil {
			t.Fatal(err)
		}
		info := c.DescribeName(test.asked)
		if test.window == 0 && info.ContextWindowTokens != nil ||
			test.window > 0 && (info.ContextWindowTokens == nil || *info.ContextWindowTokens != test.window) {
			t.Fatalf("%s got window %v, want %d", test.asked, info.ContextWindowTokens, test.window)
		}
	}
	for _, key := range []string{"claude-opus-5-5-20261101", "claude-opus-5-5", "claude-haiku-5-5", "claude-sonnet-5-5"} {
		if info := c.DescribeName(key); info.ContextWindowTokens != nil {
			t.Fatalf("a window was kept under Claude Code's own key %s", key)
		}
	}
	if limiter, ok := any(c).(provider.ToolResultLimiter); !ok || limiter.MaxToolResultBytes() != 500_000 {
		t.Fatal("the route does not bound tool results at the 500,000 its tools declare")
	}
}

func TestARunPausesAtEachToolCallAndGoesOnWithItsResult(t *testing.T) {
	c, dir, seen := client(t, "tool")
	input := provider.Input{WorkDisposition: true, RunID: "run-1", Model: "sonnet", System: "Be brief.", MaxTokens: 1234,
		Reasoning: provider.Reasoning{Effort: "high"}, Messages: []provider.Message{{Role: provider.User, Content: "hi"}},
		Tools: []provider.Tool{{Name: "echo", Description: "Returns its text.", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	var shown []string
	emit := func(text string) error { shown = append(shown, text); return nil }
	first, err := c.Complete(t.Context(), input, emit)
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkDisposition != nil || first.Text != "Checking." || len(first.ToolCalls) != 1 || first.ToolCalls[0].ID != "toolu_1" ||
		first.ToolCalls[0].Name != "echo" || string(first.ToolCalls[0].Arguments) != `{"text":"ping"}` {
		t.Fatalf("the first step was %+v", first)
	}
	if !first.Usage.Known || first.Usage.InputTokens != 3 || first.Usage.OutputTokens != 5 ||
		*first.Usage.Normalized.TotalInputTokens != 21 || first.Native == nil ||
		string(first.Native.Blocks[0]) != `{"type":"claude_code_session","session_id":"session-1"}` {
		t.Fatalf("usage %+v or session state %+v was not carried", first.Usage, first.Native)
	}
	if q := first.Quota; q == nil || len(q.Windows) != 2 || q.Windows[0].Name != "five_hour" || q.Windows[0].UsedPercent != 25 ||
		q.Windows[0].Minutes != 300 || q.Windows[0].ResetAt.Unix() != 1794992400 || q.Windows[1].Name != "seven_day" ||
		q.Windows[1].UsedPercent != 68 || q.Windows[1].Minutes != 10080 || !q.Windows[1].ResetAt.IsZero() {
		t.Fatalf("plan windows read as %+v", first.Quota)
	}
	input.Messages = append(input.Messages,
		provider.Message{Role: provider.Assistant, Content: first.Text, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "toolu_1", Content: "pong", IsError: true})
	second, err := c.Complete(t.Context(), input, emit)
	want := `Tool said: pong (failed true) | asked: {"behavior":"deny","message":"This tool is not offered in this run."}`
	if err != nil || second.Text != want || len(second.ToolCalls) != 0 || second.Quota != nil ||
		!slices.Equal(shown, []string{"Checking.", want}) {
		t.Fatalf("the answer was %+v after showing %q: %v", second, shown, err)
	}
	fake := seen()
	args := strings.Join(fake.Args, " ")
	for _, part := range []string{"-p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --model sonnet",
		"--tools  --mcp-config", "--strict-mcp-config --setting-sources user", "--allowedTools mcp__biv__echo", "--effort high",
		"--replay-user-messages"} {
		if !strings.Contains(args, part) {
			t.Fatalf("Claude Code was started without %q: %s", part, args)
		}
	}
	work, err := filepath.EvalSymlinks(filepath.Join(dir, "work"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(args, provider.WorkDispositionName) || second.WorkDisposition != nil || strings.Contains(args, "--resume") || fake.Prompt != "hi" || fake.System != "Be brief." || fake.ConfigDir != dir ||
		fake.Dir != work || fake.APIKey != "" || fake.MaxOutput != "1234" ||
		!slices.Equal(fake.Tools, []string{"permission_prompt", "echo"}) {
		t.Fatalf("Claude Code was started in %q with config %q, key %q, output %q, tools %v, prompt %q, system %q",
			fake.Dir, fake.ConfigDir, fake.APIKey, fake.MaxOutput, fake.Tools, fake.Prompt, fake.System)
	}
	if left, err := os.ReadDir(filepath.Join(dir, "runs")); err != nil || len(left) != 0 {
		t.Fatalf("the run's files were left behind: %v, %v", left, err)
	}
}

func TestALaterRunResumesItsSessionWithOnlyWhatThatSessionHasNotSeen(t *testing.T) {
	c, _, seen := client(t, "plain")
	state := &provider.NativeState{Provider: provider.Anthropic,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"claude_code_session","session_id":"session-7"}`)}}
	turn, err := c.Complete(t.Context(), provider.Input{WorkDisposition: true, RunID: "run-2", Model: "sonnet", System: "Now build.", Messages: []provider.Message{
		{Role: provider.User, Content: "one"}, {Role: provider.Assistant, Content: "first answer", Native: state},
		{Role: provider.User, Content: "two"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)}}},
		{Role: provider.ToolRole, ToolCallID: "call-1", Content: "contents"},
		{Role: provider.Assistant, Content: "second answer"}, {Role: provider.User, Content: "three"}}}, nil)
	want := "Earlier in this conversation, outside this session:\n[user] two\n[assistant called read_file with {\"path\":\"a\"}]\n" +
		"[tool result] contents\n[assistant] second answer\n\nCurrent request:\nthree"
	fake := seen()
	args := strings.Join(fake.Args, " ")
	if err != nil || turn.Text != "Heard: "+want || !strings.Contains(args, "--resume session-7") ||
		!strings.Contains(args, "--system-prompt-snapshot off") || fake.System != "Now build." ||
		string(turn.Native.Blocks[0]) != `{"type":"claude_code_session","session_id":"session-7"}` {
		t.Fatalf("the session was continued as %q with %v and instructions %q: %v", turn.Text, fake.Args, fake.System, err)
	}
}

func TestAUsedUpPlanWindowAndABrokenRunAreToldApart(t *testing.T) {
	c, _, _ := client(t, "limit")
	input := provider.Input{RunID: "run-3", Model: "sonnet", Messages: []provider.Message{{Role: provider.User, Content: "hi"}}}
	_, err := c.Complete(t.Context(), input, nil)
	var limited *provider.HTTPError
	if !errors.As(err, &limited) || limited.Status != 429 || limited.Code != "usage_limit_reached" ||
		limited.ResetAt.Unix() != 1794992400 || limited.Quota == nil || limited.Quota.Windows[0].UsedPercent != 100 ||
		provider.Classify(err).Category != "rate_limit" {
		t.Fatalf("a used-up window was reported as %+v (%v)", limited, err)
	}
	t.Setenv("PP_FAKE_CLAUDE", "silent")
	if _, err := c.Complete(t.Context(), input, nil); !errors.Is(err, claudecode.ErrRun) {
		t.Fatalf("a process that ended without a result was reported as %v", err)
	}
}

func TestCancellingARunStopsItsProcess(t *testing.T) {
	c, _, seen := client(t, "hang")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := c.Complete(ctx, provider.Input{RunID: "run-4", Model: "sonnet",
		Messages: []provider.Message{{Role: provider.User, Content: "hi"}}}, func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the cancelled turn returned %v", err)
	}
	if err := syscall.Kill(seen().PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the process outlived its run: %v", err)
	}
}

func pictures(t *testing.T, n int) ([]images.Ref, map[string][]byte) {
	t.Helper()
	refs, data := make([]images.Ref, n), make(map[string][]byte)
	for i := range n {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, i+1, 1))); err != nil {
			t.Fatal(err)
		}
		ref, err := images.Inspect(b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		refs[i], data[ref.ID] = ref, b.Bytes()
	}
	return refs, data
}

func TestImagesGoToClaudeCodeWithTheRequestAndTheTurnsItHasNotSeen(t *testing.T) {
	c, _, seen := client(t, "plain")
	refs, data := pictures(t, 11)
	state := &provider.NativeState{Provider: provider.Anthropic,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"claude_code_session","session_id":"session-7"}`)}}
	messages := []provider.Message{{Role: provider.User, Content: "one"}, {Role: provider.Assistant, Content: "first", Native: state},
		{Role: provider.User, Content: "look", Images: refs[:1]}, {Role: provider.Assistant, Content: "seen"},
		{Role: provider.User, Content: "and these", Images: refs[1:3]}}
	if _, err := c.Complete(t.Context(), provider.Input{RunID: "run-7", Model: "sonnet", Messages: messages, ImageData: data}, nil); err != nil {
		t.Fatal(err)
	}
	fake := seen()
	if !slices.Equal(fake.Images, []string{"image/png", "image/png", "image/png"}) ||
		!strings.Contains(fake.Prompt, "[user] look\n[user] 1 image(s) attached\n") || !strings.HasSuffix(fake.Prompt, "Current request:\nand these") {
		t.Fatalf("Claude Code was sent %v with %q", fake.Images, fake.Prompt)
	}
	messages[2].Images, messages[4].Images = refs[8:11], refs[:8]
	if _, err := c.Complete(t.Context(), provider.Input{RunID: "run-8", Model: "sonnet", Messages: messages, ImageData: data}, nil); err != nil {
		t.Fatal(err)
	}
	if fake = seen(); len(fake.Images) != 8 || !strings.Contains(fake.Prompt, "[user] look\n[user] 3 image(s) not shown\n") {
		t.Fatalf("over the limit Claude Code was sent %d images with %q", len(fake.Images), fake.Prompt)
	}
}

func TestAScreenshotReachesClaudeCodeAsAnMCPImageInTheToolResult(t *testing.T) {
	c, _, _ := client(t, "tool-image")
	refs, data := pictures(t, 1)
	input := provider.Input{RunID: "run-9", Model: "sonnet", Messages: []provider.Message{{Role: provider.User, Content: "look"}},
		Tools: []provider.Tool{{Name: "browser_screenshot", Description: "Captures the page.", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	first, err := c.Complete(t.Context(), input, nil)
	if err != nil || len(first.ToolCalls) != 1 || first.ToolCalls[0].Name != "browser_screenshot" {
		t.Fatalf("the first step was %+v: %v", first, err)
	}
	input.Messages = append(input.Messages,
		provider.Message{Role: provider.Assistant, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "toolu_1", Content: `{"kind":"viewport"}`, ResultImages: refs})
	input.ImageData = data
	second, err := c.Complete(t.Context(), input, nil)
	if err != nil || second.Text != "Tool gave: text,image:image/png" {
		t.Fatalf("Claude Code got the tool result as %q: %v", second.Text, err)
	}
}

func TestInputThatArrivesDuringAToolCallReachesClaudeCodeAsTheUsersMessage(t *testing.T) {
	c, _, seen := client(t, "tool-steer")
	t.Setenv("PP_FAKE_STEERS", "2")
	refs, data := pictures(t, 2)
	input := provider.Input{RunID: "run-5", Model: "sonnet", System: "Be brief.", ImageData: data,
		Messages: []provider.Message{{Role: provider.User, Content: "hi"}},
		Tools:    []provider.Tool{{Name: "echo", Description: "Returns its text.", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	first, err := c.Complete(t.Context(), input, nil)
	if err != nil || len(first.ToolCalls) != 1 {
		t.Fatalf("the first step was %+v: %v", first, err)
	}
	input.Messages = append(input.Messages,
		provider.Message{Role: provider.Assistant, Content: first.Text, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "toolu_1", Content: "pong"},
		provider.Message{Role: provider.User, Content: "Also check the README.", Images: refs},
		provider.Message{Role: provider.User, Content: "Task 2 finished: ok"})
	second, err := c.Complete(t.Context(), input, nil)
	want := "Tool said: pong | then: Also check the README. [image/png,image/png] | then: Task 2 finished: ok (failed false) | asked: " +
		`{"behavior":"deny","message":"This tool is not offered in this run."}`
	if err != nil || second.Text != want || len(second.ToolCalls) != 0 || seen().System != "Be brief." {
		t.Fatalf("Claude Code answered %q: %v", second.Text, err)
	}
}

func TestInputThatMissesTheToolBoundaryGetsItsOwnTurnBeforeTheRunAnswers(t *testing.T) {
	c, _, _ := client(t, "late")
	input := provider.Input{RunID: "run-9", Model: "sonnet", Messages: []provider.Message{{Role: provider.User, Content: "hi"}},
		Tools: []provider.Tool{{Name: "echo", Description: "Returns its text.", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	first, err := c.Complete(t.Context(), input, nil)
	if err != nil || len(first.ToolCalls) != 1 {
		t.Fatalf("the first step was %+v: %v", first, err)
	}
	input.Messages = append(input.Messages,
		provider.Message{Role: provider.Assistant, Content: first.Text, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "toolu_1", Content: "pong"},
		provider.Message{Role: provider.User, Content: "Also check the README."})
	second, err := c.Complete(t.Context(), input, nil)
	if err != nil || second.Text != "Tool said: pong\n\nThen: Also check the README." || len(second.ToolCalls) != 0 {
		t.Fatalf("the run answered %+v before Claude Code took the input in: %v", second, err)
	}
}

func TestStoppingARunInterruptsClaudeCodeBeforeItsProcessEnds(t *testing.T) {
	c, dir, seen := client(t, "interrupt")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := c.Complete(ctx, provider.Input{RunID: "run-6", Model: "sonnet",
		Messages: []provider.Message{{Role: provider.User, Content: "hi"}}}, func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the stopped turn returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fake.json.interrupted")); err != nil {
		t.Fatalf("Claude Code was not interrupted before its process ended: %v", err)
	}
	if err := syscall.Kill(seen().PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the process outlived its run: %v", err)
	}
}

func TestTheSignedInAccountIsReportedAsADigestAndTheRouteSettingIsKept(t *testing.T) {
	c, dir, _ := client(t, "plain")
	binding, err := c.Login(t.Context())
	if err != nil || len(binding) != 32 || strings.Contains(binding, "owner") || strings.Contains(binding, "org") {
		t.Fatalf("the login was reported as %q: %v", binding, err)
	}
	if !claudecode.SignedIn(t.Context(), os.Args[0], dir) {
		t.Fatal("a signed-in folder was reported as signed out")
	}
	t.Setenv("PP_FAKE_CLAUDE", "signed-out")
	if claudecode.SignedIn(t.Context(), os.Args[0], dir) {
		t.Fatal("a signed-out folder was reported as signed in")
	}

}

func TestTheSignInCommandIsQuotedForTheShellAndModelsAreTakenByName(t *testing.T) {
	if got := claudecode.SignInCommand("/opt/claude", "/data/it's here"); got != `CLAUDE_CONFIG_DIR='/data/it'\''s here' /opt/claude auth login` {
		t.Fatalf("the sign-in command was %s", got)
	}
	if info := new(claudecode.Client).DescribeName("claude-x"); info.Model != "claude-x" ||
		!slices.Equal(info.ReasoningEfforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("a model was described by name as %+v", info)
	}
}
