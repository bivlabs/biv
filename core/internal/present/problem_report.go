package present

import (
	"strconv"
	"strings"
)

type ProblemReportText struct {
	Title, Asked, Said, Did, Wrong, Saw, Input string
	Nothing, NoFailure, Bodies                 string
	dropped, droppedOne                        string
}

func (t ProblemReportText) Dropped(n int) string {
	s := t.dropped
	if n == 1 {
		s = t.droppedOne
	}
	return strings.ReplaceAll(s, "#1", strconv.Itoa(n))
}

func ProblemReportWords(lang Lang) ProblemReportText {
	words := &en
	if lang == Korean {
		words = &ko
	}
	return ProblemReportText{Title: words[problemReportTitle].Title, Asked: words[problemReportAsked].Title,
		Said: words[problemReportSaid].Title, Did: words[problemReportDid].Title, Wrong: words[problemReportWrong].Title,
		Saw: words[problemReportSaw].Title, Input: words[problemReportInput].Title, Nothing: words[problemReportNothing].Title,
		NoFailure: words[problemReportNoFailure].Summary, Bodies: words[problemReportBodies].Summary,
		dropped: words[problemReportDropped].Summary, droppedOne: words[problemReportDroppedOne].Summary}
}
