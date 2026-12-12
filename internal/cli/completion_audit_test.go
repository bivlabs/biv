package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

const auditEvent = `{"sequence":6,"run_id":"run_1","kind":"completion_audit","time":"2026-11-14T00:00:02Z","audit":{"findings":[` +
	`{"kind":"unbacked_claim","claim":"test","text":"Tests pass.","reason":"claims tests pass, but no test command passed in this run"},` +
	`{"kind":"placeholder","file":"notes.txt","line":2,"text":"TODO: finish this.","reason":"adds a TODO, FIXME or XXX marker"}],"future":9007199254740993}}`

func TestTheCompletionAuditIsOneStderrLineAndTheResultCarriesIt(t *testing.T) {
	audited := func(extra ...string) *agentCore {
		core := completedCore()
		core.events = append(core.events, extra...)
		core.snapshot = fmt.Sprintf(`{"id":"run_1","session_id":"session_1","state":"completed","sequence":%d}`, len(core.events))
		return core
	}
	run := func(t *testing.T, core *agentCore, output string, extra ...string) ([]string, string) {
		t.Helper()
		h := core.serve(t)
		var out, errs bytes.Buffer
		args := append([]string{"--core-socket", h.socket}, append(append(append([]string{}, runArgs...), "--output", output), extra...)...)
		if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errs}); err != nil {
			t.Fatalf("completed run: %v", err)
		}
		return lines(t, out.Bytes()), errs.String()
	}
	auditObject := func(t *testing.T) string {
		t.Helper()
		var event map[string]json.RawMessage
		if err := json.Unmarshal([]byte(auditEvent), &event); err != nil {
			t.Fatal(err)
		}
		return string(event["audit"])
	}
	t.Run("text", func(t *testing.T) {
		out, errs := run(t, audited(auditEvent), "text")
		if errs != "audit · 1 unbacked claim · 1 new TODO\n" {
			t.Fatalf("stderr: %q", errs)
		}
		equalJSON(t, []byte(out[len(out)-1]), auditEvent)
		if _, errs := run(t, audited(auditEvent), "text", "--questions", "return"); errs != "audit · 1 unbacked claim · 1 new TODO\n" {
			t.Fatalf("text that returns at questions: stderr %q", errs)
		}
	})
	t.Run("json", func(t *testing.T) {
		out, errs := run(t, audited(auditEvent), "json")
		if errs != "" || len(out) != 1 {
			t.Fatalf("json printed more than its result: %q %q", out, errs)
		}
		equalJSON(t, resultOf(t, out[0])["audit"], auditObject(t))
	})
	t.Run("stream-json", func(t *testing.T) {
		out, errs := run(t, audited(auditEvent), "stream-json")
		if errs != "" {
			t.Fatalf("stream-json said the audit on stderr: %q", errs)
		}
		equalJSON(t, []byte(out[len(out)-2]), auditEvent)
		equalJSON(t, resultOf(t, out[len(out)-1])["audit"], auditObject(t))
	})
	t.Run("clean or absent", func(t *testing.T) {
		clean := `{"sequence":6,"run_id":"run_1","kind":"completion_audit","audit":{"findings":[]}}`
		if _, errs := run(t, audited(clean), "text"); errs != "" {
			t.Fatalf("a clean audit said something: %q", errs)
		}
		out, _ := run(t, completedCore(), "json")
		if _, ok := resultOf(t, out[0])["audit"]; ok {
			t.Fatalf("a run without an audit got one: %s", out[0])
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		bad := `{"sequence":6,"run_id":"run_1","kind":"completion_audit","audit":{"findings":[{"text":"no kind","reason":"r"}]}}`
		if _, errs := run(t, audited(bad), "text"); !strings.HasPrefix(errs, "audit: the record could not be read") {
			t.Fatalf("an unreadable audit was not said: %q", errs)
		}
	})
}
