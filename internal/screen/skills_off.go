package screen

import (
	p "github.com/bivlabs/biv/core/protocol"
)

func skillsOffOptions(m *Model) (*p.TurnOptions, string) {
	if m.options.SkillsOff == nil {
		return nil, ""
	}
	options, err := m.options.SkillsOff()
	if err != nil {
		return nil, m.words("Couldn't read the list of switched-off skills, so every skill is on for this request.",
			"꺼 둔 스킬 목록을 읽지 못해서 이번 요청에는 모든 스킬이 켜져 있어요.")
	}
	return options, ""
}
