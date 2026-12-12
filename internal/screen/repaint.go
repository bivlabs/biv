package screen

import tea "charm.land/bubbletea/v2"

func init() {
	register(feature{name: "repaint", rank: 30, claim: repaintClaim})
}

func repaintClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	if k.String() != "ctrl+l" {
		return false, nil
	}
	m.notice = m.words("Redrew the screen.", "화면을 다시 그렸어요.")
	return true, tea.ClearScreen
}
