package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestTranslationAndRewriteRepliesAreCheckedLikeExplanations(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, answer, term string
		lang                       present.Lang
	}{
		{"explain", "이 오류 안내가 무슨 뜻이야?", "서버가 제때 대답하지 않았다는 뜻이에요.", "서버", present.Korean},
		{"translate", "이 안내를 영어로 번역해 줘: 오른쪽 위 단추를 누르면 바꿀 수 있어요.",
			"Press the button at the top right to change the config.", "config", present.English},
		{"rewrite", "이 안내를 더 쉽게 풀어 줘: 화면 위 단추로 새 창을 열 수 있어요.",
			"위쪽 단추를 누르면 새 창이 열려요. 이 단추는 프레임워크가 만들어 줘요.", "프레임워크", present.Korean},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", home)
			asked := make(chan []string, 8)
			b := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if !strings.HasSuffix(in.RunID, ":words") {
					return provider.Turn{Text: tc.answer}, nil
				}
				var words struct {
					Choices map[string][]string `json:"choices"`
				}
				if len(in.Messages) != 1 || json.Unmarshal([]byte(in.Messages[0].Content), &words) != nil {
					t.Errorf("wording request: %+v", in.Messages)
					return provider.Turn{}, nil
				}
				picked := map[string]string{}
				var ids []string
				for id, opts := range words.Choices {
					ids = append(ids, id)
					picked[id] = opts[len(opts)-1]
				}
				asked <- ids
				raw, err := json.Marshal(picked)
				return provider.Turn{Text: string(raw)}, err
			}}
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input := request(t)
			input.Prompt, input.Loop = tc.prompt, core.LoopRequest{Version: 1}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("run ended %s", final.State)
			}
			close(asked)
			calls := 0
			for ids := range asked {
				calls++
				if len(ids) != 1 || ids[0] != tc.term {
					t.Fatalf("wording pass asked about %v, want [%s]", ids, tc.term)
				}
			}
			if calls == 0 {
				t.Fatal("the answer never reached the wording pass")
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			chosen := plainwords.Choices([]string{tc.term}, tc.lang == present.Korean)[tc.term]
			want := chosen[len(chosen)-1]
			var notes *plainwords.Notes
			for _, e := range events {
				if e.Kind == "message" && e.Message != nil && e.Message.Role == provider.Assistant && e.Message.Content == tc.answer {
					notes = e.ReplyWords
				}
			}
			if notes == nil || notes.Phrases[tc.term] != want {
				t.Fatalf("final message notes: %+v", notes)
			}
			turn, _, _ := present.Convert(tc.lang, events, nil)
			var shown []string
			for _, item := range turn.Items {
				if item.Role == protocol.RoleBiv && item.Kind == protocol.ItemMessage && item.Text != "" {
					shown = append(shown, item.Text)
				}
			}
			if len(shown) == 0 {
				t.Fatal("no reply shown")
			}
			for _, s := range shown {
				if ids := (plainwords.Policy{}).IDs(s); len(ids) != 0 || !strings.Contains(s, want) {
					t.Fatalf("shown %q holds %v", s, ids)
				}
			}
		})
	}
}
