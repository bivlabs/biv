package screen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/charmbracelet/x/ansi"
)

func startRows(m *Model, width int) []string {
	t := m.frame.Theme
	var rows []string
	for _, n := range m.startNotes {
		text, warn := startNote(m, n)
		if text == "" {
			continue
		}
		lead := t.Info.Render("· ")
		if warn {
			lead = t.Warn.Render("! ")
		}
		lines := []string{text}
		if width > 2 {
			lines = strings.Split(ansi.Wrap(text, width-2, ""), "\n")
		}
		for _, line := range lines {
			rows = append(rows, lead+t.Dim.Render(line))
			lead = "  "
		}
	}
	return slices.Concat(rows, lastTimeRows(m, width), reminderNoteRows(m, width), movedNoteRows(m, width))
}

func startNote(m *Model, n activation.Note) (text string, warn bool) {
	switch n.Kind {
	case activation.NoteUpdated:
		return m.words("Biv has been updated to the latest version.", "Biv가 최신 버전으로 업데이트됐어요."), false
	case activation.NoteUpdateWaits:
		if n.Count == 1 {
			return m.words("Biv will update once the current task finishes.", "진행 중인 작업이 끝나면 Biv가 자동으로 업데이트돼요."), false
		}
		return m.words(fmt.Sprintf("Biv will update once the %d running tasks finish.", n.Count),
			fmt.Sprintf("진행 중인 작업 %d개가 끝나면 Biv가 자동으로 업데이트돼요.", n.Count)), false
	case activation.NoteConnectionEnds:
		if n.Count == 1 {
			return m.words("Biv's connection ends within a day. Leave Biv and run biv setup to renew.",
				"Biv 연결이 하루 안에 끊겨요. Biv를 나간 뒤 biv setup을 실행해 주세요."), true
		}
		return m.words(fmt.Sprintf("Biv's connection ends in %d days. Leave Biv and run biv setup to renew.", n.Count),
			fmt.Sprintf("Biv 연결이 %d일 뒤에 끊겨요. Biv를 나간 뒤 biv setup을 실행해 주세요.", n.Count)), true
	case activation.NoteConnectionEnded:
		return m.words("Biv's connection ended. Leave Biv and run biv setup to reconnect.",
			"Biv 연결이 끊겼어요. Biv를 나간 뒤 biv setup을 실행해 다시 연결해 주세요."), true
	}
	return "", false
}
