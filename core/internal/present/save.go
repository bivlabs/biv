package present

import (
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func (p *Run) fileNotice(seq uint64, title phrase, lines []string, paths []string, n protocol.NoticeDetail) {
	i := p.start(seq, protocol.Item{Kind: protocol.ItemNotice, Text: strings.Join(lines, "\n"), Display: p.words[title],
		Detail: &protocol.ItemDetail{Paths: paths, Notice: &n}})
	p.finish(i, protocol.ItemCompleted)
}

func (p *Run) saveNotice(e core.Event) {
	if p.loop == nil {
		return
	}
	title := startSaved
	var files, excluded []string
	switch {
	case e.Kind == "save_point" && e.SavePoint != nil:
		s := e.SavePoint
		excluded = s.LeftOut
		if s.Notice != "" {
			title = undoUnavailable
		} else if s.UserCommit != "" {
			title = ownSaved
		}
	case e.Kind == "turn_range" && e.TurnRange != nil:
		r := e.TurnRange
		files, excluded = r.Files, r.LeftOut
		p.loop.checks.Files = files
		switch {
		case r.Branch != "":
			p.keptNotice(e.Sequence, r)
			return
		case r.Notice != "":
			title = undoUnavailable
		case r.Commits > 0:
			title = changesSaved
		case len(excluded) > 0:
			title = leftOut
		default:
			return
		}
	default:
		return
	}
	if (title == startSaved || title == changesSaved) && len(excluded) == 0 {
		return
	}
	lines := []string{p.words[title].Title}
	if title == changesSaved && len(files) != 0 {
		lines = append(lines, strings.Join(files, ", "))
	}
	if len(excluded) > 0 {
		if title != leftOut {
			lines = append(lines, p.words[leftOut].Title)
		}
		lines[len(lines)-1] += ": " + strings.Join(excluded, ", ")
	}
	p.fileNotice(e.Sequence, title, lines, files, protocol.NoticeDetail{Kind: "save_point", LeftOut: excluded})
}

func (p *Run) keptNotice(seq uint64, r *core.TurnRange) {
	title, kept, failed := keepFailed, p.words[keptOnBranch], p.words[keepFailed]
	lines := []string{failed.Title, failed.Next}
	if len(r.Files) > 0 {
		title, lines = keptOnBranch, []string{kept.Title + ": " + r.Branch, strings.Join(r.Files, ", "), kept.Next}
	}
	if len(r.LeftOut) > 0 {
		lines = append(lines, p.words[stayedInFolder].Title+": "+strings.Join(r.LeftOut, ", "))
	}
	p.fileNotice(seq, title, lines, r.Files, protocol.NoticeDetail{Kind: "save_point", LeftOut: r.LeftOut})
}

func (p *Run) undoNotice(e core.Event) {
	r := e.TurnUndo
	if p.loop == nil || r == nil {
		return
	}
	title := undoUnavailable
	var paths []string
	n := protocol.NoticeDetail{Kind: "undo"}
	switch {
	case len(r.Conflicts) > 0:
		title, paths = undoConflict, r.Conflicts
		manual := p.words[undoManually]
		n.Choices = []string{p.words[undoEarlier].Title, prose(manual.Title, manual.Next), p.words[leaveAlone].Title}
	case r.Commit != "":
		title, paths = filesRestored, r.Files
		p.loopObservation(e)
	case r.Notice == "Undo covers files only. The files already match.":
		title = alreadyMatch
	}
	lines := []string{p.words[title].Title}
	if len(paths) > 0 {
		lines = append(lines, strings.Join(paths, ", "))
	}
	lines = append(lines, p.words[filesOnly].Title)
	lines = append(lines, n.Choices...)
	p.fileNotice(e.Sequence, title, lines, paths, n)
}
