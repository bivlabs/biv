package screen

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/computerhost"
	"github.com/bivlabs/biv/internal/screen/view"
)

type computerHostFake struct {
	languages []string
	exits     []chan computerhost.Exit
	err       error
}

func (f *computerHostFake) Start(language string) (<-chan computerhost.Exit, error) {
	f.languages = append(f.languages, language)
	if f.err != nil {
		return nil, f.err
	}
	exit := make(chan computerhost.Exit, 1)
	f.exits = append(f.exits, exit)
	return exit, nil
}

func computerHostScreen(t *testing.T, thread p.ThreadID, host ComputerHost) *Model {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	opts := Options{Thread: thread, Workspace: "/fixture", Language: "ko", DraftDir: t.TempDir()}
	if host != nil {
		opts.Computer = host
	}
	return New(opts, nil)
}

func computerHostWants(m *Model, c p.Computer) {
	m.Update(view.State{Computer: &c})
}

func computerHostSwitch(m *Model, thread p.ThreadID) {
	m.request = &conversationRequest{action: "open", cancel: func() {}}
	m.Update(conversationReply{owner: m.request, history: p.ThreadReadResult{Thread: p.Thread{ID: thread, Workspace: "/fixture"}}})
}

func computerHostExit(m *Model, wait tea.Cmd, exit chan computerhost.Exit, code int) {
	computerHostExitWith(m, wait, exit, computerhost.Exit{Code: code})
}

func computerHostExitWith(m *Model, wait tea.Cmd, exit chan computerhost.Exit, left computerhost.Exit) {
	exit <- left
	m.Update(wait())
}

func computerHostRecorded(t *testing.T, m *Model, thread p.ThreadID) (string, bool) {
	t.Helper()
	path, err := draftFile(m.options.DraftDir, thread)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path + ".computer")
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

func TestComputerHostStartsOnlyForThisConversation(t *testing.T) {
	fake := &computerHostFake{}
	m := computerHostScreen(t, "a", fake)
	computerHostWants(m, p.Computer{Wanted: "b"})
	if len(fake.languages) != 0 {
		t.Fatalf("another conversation's want started %d", len(fake.languages))
	}
	for range 3 {
		computerHostWants(m, p.Computer{Wanted: "a"})
	}
	computerHostWants(m, p.Computer{Wanted: "a", Available: true})
	if !slices.Equal(fake.languages, []string{"ko"}) || m.notice != "" {
		t.Fatalf("one want started %q, notice %q", fake.languages, m.notice)
	}
	computerHostWants(m, p.Computer{Available: false})
	computerHostWants(m, p.Computer{Wanted: "a"})
	if len(fake.languages) != 2 || m.notice != "" {
		t.Fatalf("a new want started %d in all, notice %q", len(fake.languages), m.notice)
	}
}

func TestComputerHostStartsWhenSwitchedIn(t *testing.T) {
	fake := &computerHostFake{}
	m := computerHostScreen(t, "a", fake)
	computerHostWants(m, p.Computer{Wanted: "b"})
	computerHostSwitch(m, "b")
	if m.options.Thread != "b" || len(fake.languages) != 1 {
		t.Fatalf("on %s after the switch, started %d", m.options.Thread, len(fake.languages))
	}
	computerHostSwitch(m, "a")
	computerHostSwitch(m, "b")
	if len(fake.languages) != 1 {
		t.Fatalf("switching back started %d for one want", len(fake.languages))
	}
}

func TestComputerHostWithoutHostSaysSoOncePerWant(t *testing.T) {
	m := computerHostScreen(t, "a", nil)
	computerHostWants(m, p.Computer{Wanted: "b"})
	if m.notice != "" {
		t.Fatalf("another conversation's want: %q", m.notice)
	}
	computerHostWants(m, p.Computer{Wanted: "a"})
	said := m.notice
	m.notice = ""
	computerHostWants(m, p.Computer{Wanted: "a"})
	if said == "" || m.notice != "" {
		t.Fatalf("said %q, then %q", said, m.notice)
	}
	computerHostWants(m, p.Computer{})
	computerHostWants(m, p.Computer{Wanted: "a"})
	if m.notice != said {
		t.Fatalf("a new want said %q", m.notice)
	}
}

func TestComputerHostMissingProgramSaysSoAndStartsNoMore(t *testing.T) {
	for _, tc := range []struct {
		err     error
		missing bool
	}{{computerhost.ErrMissing, true}, {errors.New("exec format error"), false}} {
		fake := &computerHostFake{err: tc.err}
		m := computerHostScreen(t, "a", fake)
		computerHostWants(m, p.Computer{Wanted: "a"})
		said := m.notice
		computerHostWants(m, p.Computer{Wanted: "a"})
		if said == "" || len(fake.languages) != 1 || (said == computerHostFailed(m)) == tc.missing {
			t.Fatalf("%v: said %q, attempts %d", tc.err, said, len(fake.languages))
		}
	}
}

func TestComputerHostLeftAtOnceSaysSoOnce(t *testing.T) {
	for _, tc := range []struct {
		code int
		said bool
	}{{1, true}, {2, true}, {-1, true}, {0, false}, {3, false}} {
		fake := &computerHostFake{}
		m := computerHostScreen(t, "a", fake)
		m.state.Computer = &p.Computer{Wanted: "a"}
		wait := computerHostCheck(m)
		computerHostExit(m, wait, fake.exits[0], tc.code)
		computerHostWants(m, p.Computer{Wanted: "a"})
		if (m.notice != "") != tc.said || len(fake.languages) != 1 {
			t.Fatalf("code %d: notice %q, starts %d", tc.code, m.notice, len(fake.languages))
		}
	}
}

func TestComputerHostExitCodesSayWhatHelps(t *testing.T) {
	said := map[int]string{}
	for _, code := range []int{0, 1, 2, 3, 4, 5, -1} {
		fake := &computerHostFake{}
		m := computerHostScreen(t, "a", fake)
		m.state.Computer = &p.Computer{Wanted: "a"}
		wait := computerHostCheck(m)
		computerHostExit(m, wait, fake.exits[0], code)
		said[code] = m.notice
	}
	failed := computerHostFailed(computerHostScreen(t, "a", nil))
	if said[0] != "" || said[3] != "" || said[1] != failed || said[5] != failed || said[-1] != failed {
		t.Fatalf("said %v", said)
	}
	if said[2] == "" || said[4] == "" || said[2] == failed || said[4] == failed || said[2] == said[4] {
		t.Fatalf("code 2 said %q, code 4 said %q", said[2], said[4])
	}
}

func TestComputerHostRecordsTheReasonOffScreen(t *testing.T) {
	const reason = "biv-computer: fixture reason"
	for _, answered := range []bool{false, true} {
		fake := &computerHostFake{}
		m := computerHostScreen(t, "a", fake)
		m.state.Computer = &p.Computer{Wanted: "a"}
		wait := computerHostCheck(m)
		if answered {
			computerHostWants(m, p.Computer{Wanted: "a", Available: true})
		}
		computerHostExitWith(m, wait, fake.exits[0], computerhost.Exit{Code: 4, Line: reason})
		kept, ok := computerHostRecorded(t, m, "a")
		if !ok || !strings.Contains(kept, reason) || !strings.Contains(kept, "4") || strings.Contains(m.notice, reason) {
			t.Fatalf("answered %v: kept %q (%v), notice %q", answered, kept, ok, m.notice)
		}
		if _, ok := computerHostRecorded(t, m, "b"); ok {
			t.Fatal("another conversation kept a record")
		}
	}
	for _, left := range []computerhost.Exit{{Code: 1}, {Code: 0, Line: reason}} {
		fake := &computerHostFake{}
		m := computerHostScreen(t, "a", fake)
		m.state.Computer = &p.Computer{Wanted: "a"}
		computerHostExitWith(m, computerHostCheck(m), fake.exits[0], left)
		if kept, ok := computerHostRecorded(t, m, "a"); ok {
			t.Fatalf("exit %+v kept %q", left, kept)
		}
	}
	failing := &computerHostFake{err: errors.New("fixture start error")}
	m := computerHostScreen(t, "a", failing)
	computerHostWants(m, p.Computer{Wanted: "a"})
	if kept, ok := computerHostRecorded(t, m, "a"); !ok || !strings.Contains(kept, "fixture start error") || strings.Contains(m.notice, "fixture") {
		t.Fatalf("start error kept %q (%v), notice %q", kept, ok, m.notice)
	}
}

func TestComputerHostAnsweredWantStaysQuiet(t *testing.T) {
	for _, answer := range []p.Computer{{Wanted: "a", Available: true}, {}, {Wanted: "b"}} {
		fake := &computerHostFake{}
		m := computerHostScreen(t, "a", fake)
		m.state.Computer = &p.Computer{Wanted: "a"}
		wait := computerHostCheck(m)
		computerHostWants(m, answer)
		computerHostExit(m, wait, fake.exits[0], 1)
		if m.notice != "" {
			t.Fatalf("after %+v the losing program said %q", answer, m.notice)
		}
	}
	fake := &computerHostFake{}
	m := computerHostScreen(t, "a", fake)
	m.state.Computer = &p.Computer{Wanted: "a"}
	first := computerHostCheck(m)
	computerHostWants(m, p.Computer{})
	computerHostWants(m, p.Computer{Wanted: "a"})
	computerHostExit(m, first, fake.exits[0], 1)
	if m.notice != "" || len(fake.languages) != 2 {
		t.Fatalf("an earlier want's program said %q, starts %d", m.notice, len(fake.languages))
	}
}
