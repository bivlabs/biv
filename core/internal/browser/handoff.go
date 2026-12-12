package browser

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/desktop/screen"
	"github.com/bivlabs/biv/core/internal/provider"
)

type HandoffResult struct {
	Notice      string    `json:"notice"`
	Snapshot    Snapshot  `json:"snapshot"`
	Kept        *KeptSite `json:"kept,omitempty"`
	SessionOnly string    `json:"-"`
}

const ownerPrompt = "Please finish signing in (or the check) in the Biv browser window, then choose Continue."

func (m *Manager) Handoff(ctx context.Context, workspace, runID, reason string, ask func(context.Context, string) (bool, error)) (HandoffResult, error) {
	return m.handoff(ctx, workspace, runID, reason, ask, nil)
}

func (m *Manager) handoff(ctx context.Context, workspace, runID, reason string, ask func(context.Context, string) (bool, error),
	keep func(origin string) (*signinTarget, error)) (result HandoffResult, err error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2048 || ask == nil {
		return result, errors.New("browser_handoff needs an owner question and a reason of 1..2048 bytes")
	}
	m.pagesMu.Lock()
	p := m.pages[pageKey(workspace, runID)]
	m.pagesMu.Unlock()
	if p == nil {
		return result, ErrNoPage
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.window || !p.Masked {
		return result, errors.New("browser_handoff needs an open public page in the Biv window")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopRun := context.AfterFunc(p.runCtx, cancel)
	defer stopRun()
	stopManager := context.AfterFunc(m.ctx, cancel)
	defer stopManager()

	op, end := context.WithTimeout(ctx, actionTimeout)
	where, err := p.documentLocation(op)
	end()
	if err != nil {
		return result, err
	}
	if err := m.checkURL(where.URL, nil); err != nil {
		return result, err
	}
	origin := siteOrigin(where.URL)
	var target *signinTarget
	if keep != nil {
		if target, err = keep(origin); err != nil {
			return result, err
		}
	}
	m.pagesMu.Lock()
	if m.pages[p.key] != p || !p.idle.Stop() {
		m.pagesMu.Unlock()
		return result, errors.Join(ErrNoPage, target.dropNew())
	}
	delete(m.pages, p.key)
	unlock, release := p.unlock, p.release
	p.unlock, p.release = nil, nil
	m.pagesMu.Unlock()
	windowOpen := false
	defer func() {
		if result.Kept == nil && !windowOpen {
			err = errors.Join(err, target.dropNew())
		}
		if unlock != nil {
			err = errors.Join(err, unlock())
		}
		if release != nil {
			release()
		}
	}()
	if err := p.close(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	dataDir, kept, subject := p.dataDir, p.kept, ""
	if target != nil {
		subject = target.origin
		if target.data != dataDir {
			owned := unlock
			unlock = nil
			if unlock, err = switchWindowFolder(m.root, owned, target.dir, target.data); err != nil {
				return result, err
			}
			dataDir, kept = target.data, target.origin
		}
	}
	cmd := loginCommand(context.WithoutCancel(ctx), p.executable, dataDir, where.URL, mockKeychain)
	proc, err := m.owner.start(cmd)
	if err != nil {
		return result, err
	}
	continued, answerErr := ask(screen.Question(ctx, "handoff_waiting", subject), ownerPrompt+"\n\n"+reason)
	askQuit := func(ctx context.Context, prompt string) (bool, error) {
		answer, err := ask(screen.Question(ctx, "handoff_quit", ""), prompt)
		continued = continued && answer
		return answer, err
	}
	if closeErr := m.owner.close(ctx, proc, askQuit); closeErr != nil {
		go func(unlock func() error, exited func()) {
			<-proc.done
			_ = errors.Join(target.dropNew(), unlock())
			if exited != nil {
				exited()
			}
		}(unlock, m.owner.signinExited)
		unlock, windowOpen = nil, true
		if errors.Is(closeErr, errWindowOpen) {
			closeErr = errors.Join(closeErr, p.site.Notice.Emit("handoff_open", "", ""))
		}
		return result, errors.Join(closeErr, answerErr)
	}
	if err := errors.Join(answerErr, ctx.Err()); err != nil {
		return result, err
	}
	if target != nil {
		switch {
		case continued:
			if err := target.ready(); err != nil {
				return result, err
			}
			result.Kept = &KeptSite{Site: target.site, Origin: target.origin}
		case !target.profile.Ready:
			if err := target.dropNew(); err != nil {
				return result, err
			}
			shared := filepath.Join(m.root, "biv")
			owned := unlock
			unlock = nil
			if unlock, err = switchWindowFolder(m.root, owned, shared, shared); err != nil {
				return result, err
			}
			dataDir, kept = shared, ""
		}
	}
	gen := 0
	if p.snap != nil {
		gen = p.snap.gen
	}
	req := OpenRequest{URL: where.URL, Visible: true, Masked: true, Site: p.site, Visits: p.visits,
		Workspace: workspace, RunID: runID, SaveDownloads: p.downloadDir != "", kept: kept}
	info := PageInfo{Mode: "fresh", View: p.view}
	op, end = context.WithTimeout(ctx, actionTimeout)
	defer end()
	ownedUnlock, ownedRelease := unlock, release
	unlock, release = nil, nil
	if err := m.openLeased(p.runCtx, op, req, &info, p.executable, dataDir, ownedUnlock, ownedRelease, gen, &result.Snapshot); err != nil {
		return result, err
	}
	event := "handoff_finished"
	result.Notice = "The user chose Continue."
	if !continued {
		event = "handoff_cancelled"
		result.Notice = "The user cancelled."
	} else if kept == "" {
		result.SessionOnly = origin
	}
	return result, p.site.Notice.Emit(event, "", "")
}

func HandoffQuestion(callID string, question func(context.Context, provider.ToolCall) (string, error)) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, prompt string) (bool, error) {
		spec := decisions.QuestionSpec{Title: "Biv browser sign-in", Prompt: prompt, Required: true,
			Options: []decisions.QuestionOption{{ID: "continue", Label: "Continue"}, {ID: "cancel", Label: "Cancel"}}}
		args, err := json.Marshal(spec)
		if err != nil {
			return false, err
		}
		raw, err := question(ctx, provider.ToolCall{ID: callID, Name: "ask_user", Arguments: args})
		if err != nil {
			return false, err
		}
		var answer decisions.QuestionAnswer
		if err := json.Unmarshal([]byte(raw), &answer); err != nil {
			return false, err
		}
		return !answer.Skipped && answer.Text == "" && slices.Equal(answer.Choices, []string{"continue"}), nil
	}
}
