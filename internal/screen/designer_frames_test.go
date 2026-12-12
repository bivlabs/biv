package screen

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestDesignerChrome(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("REDUCED_MOTION", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "bookshop")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	background := regexp.MustCompile(`\x1b\[(?:[0-9]+[;:])*(?:7|4[0-8]|10[0-7])(?:[;:][0-9]+)*m`)
	for _, size := range []struct {
		lang string
		w, h int
	}{{"ko", 80, 24}, {"ko", 120, 36}, {"en", 80, 24}} {
		now := time.Unix(3600, 0).UTC()
		fresh := func() *Model {
			m := New(Options{Workspace: dir, Language: size.lang, DraftDir: t.TempDir(), Clock: func() time.Time { return now }}, nil)
			m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
			return m
		}
		save := func(scene string, m *Model) {
			t.Helper()
			name := fmt.Sprintf("%s-%s-%dx%d", scene, size.lang, size.w, size.h)
			t.Run(name, func(t *testing.T) {
				raw := m.View().Content
				if sgr := background.FindString(raw); sgr != "" {
					t.Fatalf("background in no-color frame: %q", sgr)
				}
				checkGolden(t, "chrome-"+name, ansi.Strip(raw))
				writeDesignerFrame(t, name, m, ansi.Strip(raw))
			})
			m.Update(tea.ColorProfileMsg{Profile: colorprofile.ASCII})
		}
		t.Setenv("BIV_MOTION", "")
		m := fresh()
		base := view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}},
			Quota: []p.QuotaWindow{{Provider: "openai", UsedPercent: 7}, {Provider: "anthropic", UsedPercent: 19}}}
		m.Update(base)
		save("idle-one", m)
		base.Auth = append(base.Auth, p.AuthState{Provider: "anthropic", State: p.SignedIn})
		m.Update(base)
		save("idle-two", m)
		m.input.insert("2")
		save("start-number", m)
		m.input = editor{}

		fixture := conversation(size.lang)
		req, plan := fixture.Items[fixture.Order[0]], fixture.Items[fixture.Order[2]]
		checks := checkTrial(t, size.lang)
		req.Turn, plan.Turn = checks[0].Turn, checks[0].Turn
		plan.Detail.Plan.Stage = "check"
		plan.Detail.Plan.Goal = req.Text
		plan.Detail.Plan.DoneWhen = []string{plan.Detail.Plan.Steps[0].Title}
		prefix := []p.Item{req, plan}
		state := func(active bool, rows []p.Item) view.State {
			st := checkTurn(active, rows)
			st.Auth, st.Quota = base.Auth, base.Quota
			st.Threads = map[p.ThreadID]p.Thread{"": {Title: plan.Display.Title}}
			if active {
				st.ActiveTurns[req.Turn] = p.Turn{ID: req.Turn, Provider: "openai", StartedAt: now.Add(-135 * time.Second)}
			}
			return st
		}
		m.Update(state(true, append(prefix, checks[:7]...)))
		save("working", m)
		result := fixture.Items[fixture.Order[7]]
		result.Turn = req.Turn
		result.Detail.Evidence.Files = []string{"index.html"}
		result.Detail.Evidence.Lines = result.Detail.Evidence.Lines[:1]
		m.Update(state(false, append(append(prefix, checks...), result)))
		save("finished", m)
		g, _, _, gs := gateFixture(t, size.lang)
		g.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
		gs.Approvals = nil
		gs.Order = gs.Order[1:]
		gs.Auth, gs.Quota = base.Auth, base.Quota
		g.Update(gs)
		save("question-gate", g)
	}
}

func writeDesignerFrame(t *testing.T, name string, m *Model, plain string) {
	t.Helper()
	dir := os.Getenv("BIV_SCREEN_ANSI_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	save := func(suffix, frame string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+"-"+suffix), []byte(frame+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	save("no-color.txt", plain)
	t.Setenv("NO_COLOR", "")
	for _, mode := range []string{"dark", "light"} {
		t.Setenv("BIV_THEME", mode)
		for _, profile := range []struct {
			name  string
			value colorprofile.Profile
		}{{"truecolor", colorprofile.TrueColor}, {"256", colorprofile.ANSI256}} {
			m.Update(tea.ColorProfileMsg{Profile: profile.value})
			save(mode+"-"+profile.name+".ansi", m.View().Content)
		}
	}
}
