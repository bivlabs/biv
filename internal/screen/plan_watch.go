package screen

import (
	"context"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type planPeer interface {
	QuotaRead(context.Context) (p.QuotaResult, error)
}

type planWatch struct {
	peer     planPeer
	seen     map[string]planReading
	update   *p.Change
	asking   bool
	asked    bool
	signedIn map[string]bool
	every    time.Duration
	gen      int
}

type planReading struct {
	windows   []p.QuotaWindow
	at        time.Time
	confirmed bool
}

type (
	planTick struct{ gen int }
	planRead struct {
		result p.QuotaResult
		err    error
	}
)

const (
	planPaceWorking = time.Minute
	planPaceIdle    = 5 * time.Minute
)

func subscribed(accounts []p.AuthState, provider string) bool {
	return slices.ContainsFunc(accounts, func(a p.AuthState) bool {
		return a.State == p.SignedIn && (provider == "" || a.Provider == provider)
	})
}

func (w *planWatch) record(reported []p.QuotaWindow, now time.Time, confirmed bool) {
	if w.seen == nil && len(reported) != 0 {
		w.seen = make(map[string]planReading)
	}
	latest := make(map[string][]p.QuotaWindow)
	for _, window := range reported {
		latest[window.Provider] = append(latest[window.Provider], window)
	}
	for name, windows := range latest {
		if _, known := w.seen[name]; confirmed || !known {
			w.seen[name] = planReading{windows: windows, at: now, confirmed: confirmed}
		}
	}
}

func (w *planWatch) forgetSignedOut(accounts []p.AuthState) {
	for _, account := range accounts {
		if account.State != p.SignedIn {
			delete(w.seen, account.Provider)
		}
	}
}

func (w *planWatch) windows() []p.QuotaWindow {
	var shown []p.QuotaWindow
	for _, name := range slices.Sorted(maps.Keys(w.seen)) {
		shown = append(shown, w.seen[name].windows...)
	}
	return shown
}

func (w *planWatch) watch(s view.State, accounts []p.AuthState, now time.Time, working, turnEnded bool) tea.Cmd {
	if s.QuotaUpdate != w.update || w.seen == nil {
		w.record(s.Quota, now, s.QuotaUpdate != nil && s.QuotaUpdate.Seq != 0)
	}
	w.update = s.QuotaUpdate
	w.forgetSignedOut(accounts)
	newly := w.newlySignedIn(accounts)
	if !subscribed(accounts, "") {
		return nil
	}
	var read tea.Cmd
	if !w.asked || turnEnded || newly {
		read = w.read()
	}
	return tea.Batch(read, w.tick(working))
}

func (w *planWatch) newlySignedIn(accounts []p.AuthState) bool {
	now := map[string]bool{}
	newly := false
	for _, a := range accounts {
		if a.State == p.SignedIn {
			now[a.Provider] = true
			newly = newly || w.signedIn != nil && !w.signedIn[a.Provider]
		}
	}
	w.signedIn = now
	return newly
}

func (w *planWatch) read() tea.Cmd {
	if w.peer == nil || w.asking {
		return nil
	}
	w.asking, w.asked = true, true
	peer := w.peer
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := peer.QuotaRead(ctx)
		return planRead{result, err}
	}
}

func (w *planWatch) tick(working bool) tea.Cmd {
	every := planPaceIdle
	if working {
		every = planPaceWorking
	}
	if w.peer == nil || w.every == every {
		return nil
	}
	w.gen++
	w.every = every
	gen := w.gen
	return func() tea.Msg {
		return tea.Tick(every, func(time.Time) tea.Msg { return planTick{gen} })()
	}
}

func (w *planWatch) ticked(v planTick, accounts []p.AuthState, working bool) tea.Cmd {
	if v.gen != w.gen {
		return nil
	}
	w.every = 0
	if !subscribed(accounts, "") {
		return nil
	}
	return tea.Batch(w.read(), w.tick(working))
}

func (w *planWatch) readings(turn *p.Turn, accounts []p.AuthState, now time.Time) []parts.Reading {
	var readings []parts.Reading
	paying := ""
	if turn != nil {
		paying = turn.Provider
		readings = append(readings, w.known(paying, subscribed(accounts, paying), now))
		if paying == "" {
			return readings
		}
	}
	for _, account := range accounts {
		if account.State == p.SignedIn && account.Provider != paying {
			readings = append(readings, w.known(account.Provider, true, now))
		}
	}
	return readings
}

func (w *planWatch) known(provider string, signedIn bool, now time.Time) parts.Reading {
	r := parts.Reading{Provider: provider, Subscribed: signedIn}
	if seen, ok := w.seen[provider]; ok {
		r.Windows = seen.windows
		r.Age = now.Sub(seen.at)
	} else {
		r.Checking = w.peer != nil && (w.asking || !w.asked)
	}
	return r
}
