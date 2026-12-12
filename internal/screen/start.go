package screen

import "strings"

func startScreen(m *Model, working bool) bool {
	_, failed := m.state.FailedTurns[m.options.Thread]
	return !failed && len(m.state.Order) == 0 && !working && m.waitingSince == nil && m.gates.front() == nil && len(m.gates.unbound) == 0 && !m.headerPrinted && m.state.Threads[m.options.Thread].Turns == 0 &&
		!skillsAskOpen(m)
}

func starterNumber(input string) int {
	s := strings.TrimSpace(input)
	if len(s) == 1 && s[0] >= '1' && s[0] <= '3' {
		return int(s[0] - '0')
	}
	return 0
}

func starterPrompt(m *Model) string {
	f := m.frame.Folder
	n := starterNumber(m.input.text)
	if n == 0 || !f.Known || f.Empty() || !startScreen(m, m.activeTurn() != nil) {
		return ""
	}
	return m.frame.Copy.Start.Cards[f.Kind][n-1].Prompt
}
