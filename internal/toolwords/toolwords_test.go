package toolwords

import (
	"slices"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestReadLimitsOnlyWholeLimitPhrases(t *testing.T) {
	changes, browser, web, outside := []string{p.ToolGroupChanges}, []string{p.ToolGroupBrowser}, []string{p.ToolGroupWeb}, []string{p.ToolGroupOutside}
	for _, c := range []struct {
		text string
		want Limit
	}{
		{"just read, change nothing", Limit{Off: changes}},
		{"Look at the login bug and tell me why it fails, but don't change anything.", Limit{Off: changes}},
		{"Don’t touch anything", Limit{Off: changes}},
		{"just look", Limit{Off: changes}},
		{"Why does the build fail? Read-only please.", Limit{Off: changes}},
		{"look but do not modify the code", Limit{Off: changes}},
		{"make no changes this time", Limit{Off: changes}},
		{"읽기만 해", Limit{Off: changes}},
		{"아무것도 바꾸지 마", Limit{Off: changes}},
		{"고치지 말고 봐만 줘", Limit{Off: changes}},
		{"로그인 버그 원인 찾아 줘. 코드는 건드리지 마세요.", Limit{Off: changes}},
		{"이번엔 수정 없이 설명해 줘", Limit{Off: changes}},
		{"확인만 좀 해 줘", Limit{Off: changes}},
		{"do this without the browser", Limit{Off: browser}},
		{"브라우저 없이 해 줘", Limit{Off: browser}},
		{"브라우저는 띄우지 마", Limit{Off: browser}},
		{"stay offline", Limit{Off: web}},
		{"인터넷 쓰지 마", Limit{Off: web}},
		{"no plugins", Limit{Off: outside}},
		{"외부 서비스 없이 진행해 줘", Limit{Off: outside}},
		{"read only, no browser, no browser", Limit{Off: []string{p.ToolGroupChanges, p.ToolGroupBrowser}}},
		{"answer from what you know", Limit{None: true}},
		{"no tools. just read", Limit{None: true}},
		{"도구 없이 답해 줘", Limit{None: true}},
		{"without the browser tool", Limit{Off: browser}},
		{"without the foo tool", Limit{Unknown: "foo"}},
		{"don't use the lint tool, just read", Limit{Off: changes, Unknown: "lint"}},
		{"foo 도구 없이 해 줘", Limit{Unknown: "foo"}},
		{"make it so it changes nothing when the flag is off", Limit{}},
		{"fix the bug, don't change anything else", Limit{}},
		{"don't change anything in the API", Limit{}},
		{"make it work without the browser", Limit{}},
		{"브라우저 없이 동작하게 만들어 줘", Limit{}},
		{"플래그가 꺼지면 아무것도 바뀌지 않게 해 줘", Limit{}},
		{"버그 고치지 말고 테스트부터 써 줘", Limit{}},
		{"그 파일은 건드리지 마", Limit{}},
		{"read the README and fix the typo", Limit{}},
		{"add a new tool for exports", Limit{}},
		{"", Limit{}},
	} {
		got := Read(c.text)
		if !slices.Equal(got.Off, c.want.Off) || got.None != c.want.None || got.Unknown != c.want.Unknown {
			t.Errorf("%q: got %+v, want %+v", c.text, got, c.want)
		}
	}
}

func TestEveryTableGroupIsAProtocolGroupOrNone(t *testing.T) {
	seen := map[string]bool{}
	for key, group := range phrases {
		if key == "" || group != noTools && !p.ToolGroup(group) {
			t.Fatalf("%q -> %q", key, group)
		}
		seen[group] = true
	}
	for _, group := range []string{noTools, p.ToolGroupChanges, p.ToolGroupBrowser, p.ToolGroupWeb, p.ToolGroupOutside} {
		if !seen[group] {
			t.Fatalf("no phrase for %s", group)
		}
	}
}
