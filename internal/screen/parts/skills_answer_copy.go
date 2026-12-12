package parts

type SkillsAnswerLabels struct {
	Title    string
	Lead     string
	Everyday string
	Hint     string
	Empty    string
	More     string
}

var skillsAnswerKO = SkillsAnswerLabels{
	Title:    "Biv의 스킬",
	Lead:     "Biv가 따로 익혀 둔 스킬이에요.",
	Everyday: "만들고 고치고 찾아보는 평소 일은 스킬 없이도 바로 해요.",
	Hint:     `하나만 쓰려면 "이번엔 ○○ 스킬만 써"처럼 말해 주세요.`,
	Empty:    "켜 둔 스킬이 없어요. 만들고 고치고 찾아보는 평소 일은 스킬 없이도 해요.",
	More:     "… 외 %d개 더 있어요",
}

var skillsAnswerEN = SkillsAnswerLabels{
	Title:    "Biv skills",
	Lead:     "Biv has these extra skills turned on:",
	Everyday: "Building, fixing, and finding answers need no skill.",
	Hint:     `To use just one, say "only use the … one this time".`,
	Empty:    "No extra skills are on. Building, fixing, and finding answers need none.",
	More:     "… and %d more",
}
