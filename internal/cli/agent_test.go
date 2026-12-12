package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

const (
	agentReceipt = `{"id":"run_1","session_id":"session_1","state":"running","sequence":1}`
	agentState   = `{"sequence":1,"run_id":"run_1","kind":"state","time":"2026-11-14T00:00:00Z","run":{"id":"run_1","state":"running"}}`
	agentToolUse = `{"sequence":2,"run_id":"run_1","kind":"message","message":{"role":"assistant","content":"Reading.","tool_calls":[{"id":"c1","name":"read_file","arguments":"{}"}]}}`
	agentUsage1  = `{"sequence":3,"run_id":"run_1","kind":"usage","usage":{"known":true,"input_tokens":1000,"output_tokens":300,"normalized":{"total_input_tokens":1000,"ordinary_input_tokens":800,"cache_read_tokens":200,"cache_write_tokens":0,"output_tokens":300}}}`
	agentUsage2  = `{"sequence":4,"run_id":"run_1","kind":"usage","purpose":"compaction","usage":{"known":true,"input_tokens":500,"output_tokens":20,"normalized":{"total_input_tokens":500,"ordinary_input_tokens":500,"cache_read_tokens":0,"cache_write_tokens":null,"output_tokens":20}}}`
	agentAnswer  = `{"sequence":5,"run_id":"run_1","kind":"message","message":{"role":"assistant","content":"Tests pass."},"future":{"integer":9007199254740993}}`
)

type agentCore struct {
	events    []string
	snapshot  string
	questions string
	features  string
	submit    func(http.ResponseWriter)
	wait      bool

	mu       sync.Mutex
	receipt  string
	requests []map[string]json.RawMessage
	answers  []protocol.QuestionAnswer
	calls    []string
}

func (core *agentCore) serve(t *testing.T) harness {
	t.Helper()
	return newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		core.mu.Lock()
		core.calls = append(core.calls, r.Method+" "+r.URL.Path)
		core.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/capabilities":
			features := core.features
			if features == "" {
				features = "[]"
			}
			sendJSON(t, w, `{"product":"biv-core","version":1,"features":`+features+`}`)
		case "POST /v1/runs":
			body, err := io.ReadAll(r.Body)
			var request map[string]json.RawMessage
			if err != nil || json.Unmarshal(body, &request) != nil {
				t.Error(err)
			}
			core.mu.Lock()
			core.requests = append(core.requests, request)
			core.receipt = strings.TrimSuffix(agentReceipt, "}") + `,"request":` + string(body) + "}"
			receipt := core.receipt
			core.mu.Unlock()
			if core.submit != nil {
				core.submit(w)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			sendJSON(t, w, receipt)
		case "GET /v1/runs/run_1/events":
			after, err := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
			if err != nil {
				t.Error(err)
			}
			for _, event := range core.events {
				var head struct{ Sequence uint64 }
				if err := json.Unmarshal([]byte(event), &head); err != nil {
					t.Error(err)
				}
				if head.Sequence > after {
					sendJSON(t, w, event+"\n")
				}
			}
			if core.wait {
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
		case "GET /v1/runs/run_1":
			sendJSON(t, w, core.snapshot)
		case "GET /v1/runs/run_1/questions":
			sendJSON(t, w, core.questions)
		case "POST /v1/runs/run_1/answers":
			var answer protocol.QuestionAnswer
			if err := json.NewDecoder(r.Body).Decode(&answer); err != nil {
				t.Error(err)
			}
			core.mu.Lock()
			core.answers = append(core.answers, answer)
			core.mu.Unlock()
			body, err := json.Marshal(answer)
			if err != nil {
				t.Error(err)
			}
			sendJSON(t, w, `{"sequence":4,"run_id":"run_1","kind":"question_answered","time":"2026-11-14T00:00:01Z","answer":`+string(body)+`}`)
		case "GET /v1/models/slots":
			sendJSON(t, w, `{"slots":[]}`)
		case "GET /v1/skills":
			sendJSON(t, w, `[]`)
		default:
			t.Errorf("unexpected operation: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func completedCore() *agentCore {
	return &agentCore{
		events:    []string{agentState, agentToolUse, agentUsage1, agentUsage2, agentAnswer},
		snapshot:  `{"id":"run_1","session_id":"session_1","state":"completed","sequence":5}`,
		questions: `[]`,
	}
}

var runArgs = []string{"run", "--provider", "openai", "--auth", "oauth", "--model", "m", "--prompt", "fix", "--workspace", "/core/work"}

func lines(t *testing.T, output []byte) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
}

func resultOf(t *testing.T, line string) map[string]json.RawMessage {
	t.Helper()
	var result map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &result); err != nil {
		t.Fatalf("result is not one JSON object: %v: %s", err, line)
	}
	if string(result["kind"]) != `"result"` {
		t.Fatalf("last line is not the result: %s", line)
	}
	return result
}

func TestOutputModesPrintEventsAndOneResult(t *testing.T) {
	wantResult := `{"kind":"result","run_id":"run_1","session_id":"session_1","state":"completed","sequence":5,
		"answer":"Tests pass.","questions":[],"usage":{"events":2,"total_input_tokens":1500,"ordinary_input_tokens":1300,
		"cache_read_tokens":200,"cache_write_tokens":null,"output_tokens":320}}`
	events := []string{agentState, agentToolUse, agentUsage1, agentUsage2, agentAnswer}
	for _, tc := range []struct {
		output string
		want   []string
	}{
		{"text", append([]string{""}, events...)},
		{"stream-json", append(append([]string{}, events...), wantResult)},
		{"json", []string{wantResult}},
	} {
		t.Run(tc.output, func(t *testing.T) {
			core := completedCore()
			output, err := core.serve(t).run(bounded(t), append(runArgs, "--output", tc.output)...)
			if err != nil || cli.ExitCode(err) != cli.ExitCompleted {
				t.Fatalf("completed run: %v", err)
			}
			if tc.output == "text" {
				tc.want[0] = core.receipt
			}
			got := lines(t, output)
			if len(got) != len(tc.want) {
				t.Fatalf("%d lines, want %d:\n%s", len(got), len(tc.want), output)
			}
			for i := range got {
				equalJSON(t, []byte(got[i]), tc.want[i])
			}
		})
	}
}

func TestAttachJSONReadsTheWholeRunButPrintsOnlyLaterEvents(t *testing.T) {
	h := completedCore().serve(t)
	output, err := h.run(bounded(t), "attach", "run_1", "--after", "3", "--output", "stream-json")
	if err != nil {
		t.Fatal(err)
	}
	got := lines(t, output)
	if len(got) != 3 {
		t.Fatalf("want two events after 3 and the result:\n%s", output)
	}
	equalJSON(t, []byte(got[0]), agentUsage2)
	result := resultOf(t, got[2])
	if string(result["answer"]) != `"Tests pass."` || !strings.Contains(string(result["usage"]), `"events":2`) {
		t.Fatalf("result must cover events before --after too: %s", got[2])
	}
}

func TestFailedRunReportsEngineFailureAndExitsSix(t *testing.T) {
	failure := `{"category":"rate_limit","reason":"usage_limit_reached","effects":{"writes":1,"commands":0,"tasks":0},` +
		`"retry_safe":false,"transient":false,"reset_at":"2026-11-18T09:00:00Z","future_field":{"integer":9007199254740993}}`
	for _, state := range []protocol.State{protocol.Failed, protocol.Cancelled, protocol.Interrupted} {
		t.Run(string(state), func(t *testing.T) {
			core := completedCore()
			core.events = []string{agentState, agentToolUse, agentUsage1}
			core.snapshot = `{"id":"run_1","session_id":"session_1","state":"` + string(state) +
				`","sequence":3,"error":"provider usage limit","failure":` + failure + `}`
			output, err := core.serve(t).run(bounded(t), append(runArgs, "--output", "json")...)
			var ended *cli.RunError
			if !errors.As(err, &ended) || cli.ExitCode(err) != cli.ExitRunEnded {
				t.Fatalf("ended run: %v (exit %d)", err, cli.ExitCode(err))
			}
			equalJSON(t, output, `{"kind":"result","run_id":"run_1","session_id":"session_1","state":"`+string(state)+`",
				"sequence":3,"answer":"","questions":[],"usage":{"events":1,"total_input_tokens":1000,"ordinary_input_tokens":800,
				"cache_read_tokens":200,"cache_write_tokens":0,"output_tokens":300},"error":"provider usage limit","failure":`+failure+`}`)
		})
	}
}

func questionCore(t *testing.T) (*agentCore, string) {
	t.Helper()
	record, hash := questionFixture(t)
	var parsed struct {
		Requested json.RawMessage `json:"requested"`
	}
	if err := json.Unmarshal([]byte(record), &parsed); err != nil {
		t.Fatal(err)
	}
	core := &agentCore{
		events:    []string{agentState, agentToolUse, string(parsed.Requested)},
		snapshot:  `{"id":"run_1","session_id":"session_1","state":"running","sequence":3}`,
		questions: "[" + record + "]",
		wait:      true,
	}
	return core, hash
}

func TestReturnModeStopsAtPendingQuestionAndLeavesTheRunWaiting(t *testing.T) {
	_, hash := questionCore(t)
	wantResult := `{"kind":"result","run_id":"run_1","session_id":"session_1","state":"needs_answer","sequence":3,"answer":"",
		"questions":[{"id":"question_1","title":"Format","prompt":"Choose an output","options":[{"id":"html","label":"HTML",
		"description":"Keeps layout; needs a browser."}],"multi_select":false,"required":true,"requested_sequence":3,"sha256":"` + hash + `"}],
		"usage":{"events":0,"total_input_tokens":null,"ordinary_input_tokens":null,"cache_read_tokens":null,
		"cache_write_tokens":null,"output_tokens":null}}`
	for _, tc := range []struct {
		name  string
		args  []string
		lines int
	}{
		{"json default", []string{"--output", "json"}, 1},
		{"stream-json default", []string{"--output", "stream-json"}, 4},
		{"text explicit", []string{"--questions", "return"}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, _ := questionCore(t)
			output, err := core.serve(t).run(bounded(t), append(runArgs, tc.args...)...)
			var wait *cli.QuestionWait
			if !errors.As(err, &wait) || wait.QuestionID != "question_1" || wait.Sequence != 3 ||
				cli.ExitCode(err) != cli.ExitNeedsAnswer {
				t.Fatalf("pending question: %v (exit %d)", err, cli.ExitCode(err))
			}
			got := lines(t, output)
			if len(got) != tc.lines {
				t.Fatalf("%d lines, want %d:\n%s", len(got), tc.lines, output)
			}
			if tc.name != "text explicit" {
				equalJSON(t, []byte(got[len(got)-1]), wantResult)
			} else if strings.Contains(string(output), `"kind":"result"`) {
				t.Fatal("text output gained a result line")
			}
			core.mu.Lock()
			defer core.mu.Unlock()
			for _, call := range core.calls {
				if strings.HasPrefix(call, "POST /v1/runs/run_1/") {
					t.Fatalf("returning a question answered or changed the run: %s", call)
				}
			}
		})
	}
}

func TestAttachPassesAnsweredQuestionsAndReportsTheEnd(t *testing.T) {
	core, hash := questionCore(t)
	record, _ := questionFixture(t)
	answered := `{"sequence":4,"run_id":"run_1","kind":"question_answered","time":"2026-11-14T00:00:01Z","answer":{"request_id":"r1",` +
		`"question_id":"question_1","requested_sequence":3,"sha256":"` + hash + `","choices":["html"]}}`
	core.questions = "[" + strings.Replace(strings.Replace(record, `"state":"pending"`, `"state":"answered"`, 1),
		`"unknown_record":true`, `"answered":`+answered, 1) + "]"
	core.events = append(core.events, answered, agentAnswer)
	core.snapshot = `{"id":"run_1","session_id":"session_1","state":"completed","sequence":5}`
	core.wait = false
	output, err := core.serve(t).run(bounded(t), "attach", "run_1", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	result := resultOf(t, string(output))
	if string(result["state"]) != `"completed"` || string(result["questions"]) != `[]` || string(result["answer"]) != `"Tests pass."` {
		t.Fatalf("answered question was not passed: %s", output)
	}
}

func TestAnswerReadsSequenceAndDigestAndRetriesIdempotently(t *testing.T) {
	core, hash := questionCore(t)
	h := core.serve(t)
	for range 2 {
		output, err := h.run(bounded(t), "answer", "run_1", "--question", "question_1", "--choice", "html",
			"--text", "Include sources.", "--output", "json")
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]json.RawMessage
		if err := json.Unmarshal(output, &result); err != nil || string(result["state"]) != `"answered"` ||
			string(result["sequence"]) != "4" || string(result["requested_sequence"]) != "3" {
			t.Fatalf("answer result: %s %v", output, err)
		}
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if len(core.answers) != 2 || core.answers[0].RequestID != core.answers[1].RequestID ||
		!strings.HasPrefix(core.answers[0].RequestID, "answer-") {
		t.Fatalf("an identical retry must reuse its request ID: %+v", core.answers)
	}
	got := core.answers[0]
	if got.QuestionID != "question_1" || got.RequestedSequence != 3 || got.SHA256 != hash ||
		len(got.Choices) != 1 || got.Choices[0] != "html" || got.Text != "Include sources." || got.Skipped {
		t.Fatalf("posted answer differs: %+v", got)
	}
}

func TestAnswerTextOutputIsTheCommittedEvent(t *testing.T) {
	core, _ := questionCore(t)
	output, err := core.serve(t).run(bounded(t), "answer", "--question", "question_1", "--text", "Plain HTML", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output, []byte(`"kind":"question_answered"`)) || !bytes.Contains(output, []byte(`"text":"Plain HTML"`)) {
		t.Fatalf("text output is not the committed event: %s", output)
	}
}

func TestAnswerRefusesInvalidInputBeforePosting(t *testing.T) {
	for _, args := range [][]string{
		{"--question", "question_1", "--skip"},
		{"--question", "question_1", "--choice", "pdf"},
		{"--question", "question_9", "--text", "x"},
		{"--text", "x"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			core, _ := questionCore(t)
			_, err := core.serve(t).run(bounded(t), append([]string{"answer", "run_1"}, args...)...)
			if cli.ExitCode(err) != cli.ExitUsage {
				t.Fatalf("invalid answer: %v (exit %d)", err, cli.ExitCode(err))
			}
			core.mu.Lock()
			defer core.mu.Unlock()
			if len(core.answers) != 0 {
				t.Fatalf("an invalid answer was posted: %+v", core.answers)
			}
		})
	}
}

func TestCodeMapFollowsTheEngineFeatures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		features string
		args     []string
		want     bool
		asked    bool
	}{
		{"advertised", `["` + protocol.CodeMapFeature + `"]`, nil, true, true},
		{"not advertised", `["runtime.other.v1"]`, nil, false, true},
		{"no capabilities endpoint", "", nil, false, true},
		{"turned off", `["` + protocol.CodeMapFeature + `"]`, []string{"--code-map=false"}, false, true},
		{"explicit", `["` + protocol.CodeMapFeature + `"]`, []string{"--code-map"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := completedCore()
			core.features = tc.features
			args := append([]string{"plan", "--provider", "openai", "--auth", "oauth", "--model", "m",
				"--prompt", "where is Parse used", "--workspace", "/core/work", "--detach"}, tc.args...)
			if _, err := core.serve(t).run(bounded(t), args...); err != nil {
				t.Fatal(err)
			}
			core.mu.Lock()
			defer core.mu.Unlock()
			request := core.requests[0]
			var instructions string
			if err := json.Unmarshal(request["instructions"], &instructions); err != nil {
				t.Fatal(err)
			}
			_, set := request["code_map"]
			withText := strings.HasSuffix(instructions, protocol.CodeMapInstructions())
			if set != tc.want || withText != tc.want || set && string(request["code_map"]) != "true" {
				t.Fatalf("code_map %v (instructions %v), want %v", set, withText, tc.want)
			}
			if asked := core.calls[0] == "GET /v1/capabilities"; asked != tc.asked {
				t.Fatalf("capabilities read %v, want %v: %v", asked, tc.asked, core.calls)
			}
		})
	}
}

func TestExitCodes(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.sock")
	refusal := func(status int, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}
	for _, tc := range []struct {
		name   string
		core   func(*agentCore)
		args   []string
		socket string
		want   int
	}{
		{"completed", nil, append(runArgs, "--output", "json"), "", cli.ExitCompleted},
		{"unknown output", nil, append(runArgs, "--output", "yaml"), "", cli.ExitUsage},
		{"unknown questions mode", nil, append(runArgs, "--questions", "later"), "", cli.ExitUsage},
		{"detach with json", nil, append(runArgs, "--output", "json", "--detach"), "", cli.ExitUsage},
		{"unknown flag", nil, append(runArgs, "--colour"), "", cli.ExitUsage},
		{"unknown command", nil, []string{"launch"}, "", cli.ExitUsage},
		{"unreachable", nil, append(runArgs, "--output", "json"), missing, cli.ExitUnreachable},
		{"engine error", func(c *agentCore) { c.submit = refusal(503, `{"error":"starting"}`) }, runArgs, "", cli.ExitUnreachable},
		{"explicit code map unsupported", nil, append(runArgs, "--code-map"), "", cli.ExitUnsupported},
		{"not implemented", func(c *agentCore) { c.submit = refusal(501, `{"error":"no"}`) }, runArgs, "", cli.ExitUnsupported},
		{"client run limit", func(c *agentCore) {
			c.submit = refusal(429, `{"error":"too many runs","code":"client_run_limit"}`)
		}, runArgs, "", cli.ExitRefused},
		{"client quota floor", func(c *agentCore) {
			c.submit = refusal(429, `{"error":"quota floor","code":"client_quota_floor"}`)
		}, runArgs, "", cli.ExitRefused},
		{"conflict", func(c *agentCore) { c.submit = refusal(409, `{"error":"conflict"}`) }, runArgs, "", cli.ExitRefused},
		{"failed", func(c *agentCore) {
			c.snapshot = `{"id":"run_1","state":"failed","sequence":5,"error":"x"}`
		}, append(runArgs, "--output", "json"), "", cli.ExitRunEnded},
		{"failed text", func(c *agentCore) {
			c.snapshot = `{"id":"run_1","state":"failed","sequence":5,"error":"x"}`
		}, runArgs, "", cli.ExitRunEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := completedCore()
			if tc.core != nil {
				tc.core(core)
			}
			h := core.serve(t)
			if tc.socket != "" {
				h.socket = tc.socket
			}
			_, err := h.run(bounded(t), tc.args...)
			if got := cli.ExitCode(err); got != tc.want {
				t.Fatalf("exit %d, want %d: %v", got, tc.want, err)
			}
		})
	}
	core, _ := questionCore(t)
	if _, err := core.serve(t).run(bounded(t), append(runArgs, "--output", "json")...); cli.ExitCode(err) != cli.ExitNeedsAnswer {
		t.Fatalf("pending question exit %d: %v", cli.ExitCode(err), err)
	}
}
