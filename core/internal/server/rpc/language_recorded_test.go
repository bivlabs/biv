package rpc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type languageModel struct{ provider.Backend }

func (languageModel) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	hasLanguage := slices.ContainsFunc(in.Tools, func(tool provider.Tool) bool { return tool.Name == "language_set" })
	if last.Role == provider.User && last.Content == "Legacy request." && hasLanguage {
		return provider.Turn{}, fmt.Errorf("language_set leaked into the non-loop offer")
	}
	if last.Role == provider.User && last.Content == "영어로 바꿔 줘." {
		if !hasLanguage {
			return provider.Turn{}, fmt.Errorf("language_set missing from model offer")
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "switch", Name: "language_set", Arguments: json.RawMessage(`{"language":"en"}`)}}}, nil
	}
	if last.Role == provider.ToolRole && (last.IsError || last.Content != `{"saved":true}`) {
		return provider.Turn{}, fmt.Errorf("language_set failed: %s", last.Content)
	}
	return provider.Turn{Text: "A short answer."}, nil
}

func TestRecordedLanguage(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	dir := t.TempDir()
	if err := control.Initialize(filepath.Join(dir, "control")); err != nil {
		t.Fatal(err)
	}
	r := newRecording(t, bootRecording(t, dir, languageModel{}, flowCredentials{}, flowSettings{lang: present.English, interactive: true, settings: true}))
	r.run(t, "language")

	c := r.dial(t)
	c.initialize(t, r.issued.Token, p.Version)
	watch, _ := benchRPC(t, r.flowServer, p.AttachParams{})
	thread := p.ThreadID(r.engine.List()[0].SessionID)
	start := func(key, text string) p.Turn {
		t.Helper()
		return reply[p.TurnResult](t, c, key, "turn/start", p.TurnStartParams{Thread: thread, RequestKey: key, Text: text}).Turn
	}
	finish := func(wantChanges ...string) {
		t.Helper()
		var changed []string
		for {
			m := flowRead(t, watch, "")
			switch m.Method {
			case "settings/updated":
				var u p.SettingsUpdated
				if err := json.Unmarshal(m.Params, &u); err != nil {
					t.Fatal(err)
				}
				changed = append(changed, u.Language)
			case "approval/requested", "question/requested":
				t.Fatal("changing the language asked for approval")
			case "turn/completed":
				var u p.TurnChanged
				if json.Unmarshal(m.Params, &u) != nil || u.Turn.State != "completed" ||
					!slices.Equal(changed, wantChanges) {
					t.Fatalf("completion %s, language notifications %v", m.Params, changed)
				}
				return
			}
		}
	}
	if turn := start("switch", "영어로 바꿔 줘."); turn.Display.Title != "요청하신 일" {
		t.Fatal(turn)
	}
	finish()
	reply[p.Empty](t, c, "retry", "settings/language", p.SettingsLanguageParams{RequestKey: "choose", Language: "ko"})
	if turn := start("after", "Hello"); turn.Display.Title != "Your request" {
		t.Fatal(turn)
	}
	finish("en")
	legacy, err := core.ParseRequest(core.Request{RequestID: "legacy", Prompt: "Legacy request.", Mode: "work", Workspace: r.ws,
		Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", MaxTokens: 100, MaxTurns: 1, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.engine.Submit(r.ctx, legacy); err != nil {
		t.Fatal(err)
	}
	finish()
	for _, tc := range []struct {
		key, language string
		conflict      bool
	}{{"choose", "en", true}, {"bad", "fr", false}, {"", "en", false}} {
		c.send(t, "bad", "settings/language", p.SettingsLanguageParams{RequestKey: tc.key, Language: tc.language})
		fault := c.receive(t).Error
		if fault == nil || tc.conflict && (fault.Data == nil || fault.Data.Kind != p.ErrConflict) || !tc.conflict && fault.Code != p.CodeInvalidParams {
			t.Fatalf("language %q with key %q: %v", tc.language, tc.key, fault)
		}
	}
}
