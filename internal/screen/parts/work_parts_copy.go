package parts

type WorkPartsLabels struct {
	Heading                                  [2]string
	AllDone                                  [2]string
	EndedHeading                             string
	CountDone, CountFailed, CountStopped     [2]string
	StateRunning, StateDone                  string
	StateFailed, StateStopped, StateFallback string
	More                                     [2]string
	MoreAbove                                [2]string
	Untitled                                 string
	TinyRunning, TinyAllDone                 [2]string
	TinyEnded                                string
}

func (c WorkPartsLabels) EndedSummary(done, failed, stopped int) string {
	parts := []string{c.EndedHeading}
	if done > 0 {
		parts = append(parts, formatCount(c.CountDone, done))
	}
	if failed > 0 {
		parts = append(parts, formatCount(c.CountFailed, failed))
	}
	if stopped > 0 {
		parts = append(parts, formatCount(c.CountStopped, stopped))
	}
	return joinMiddleDot(parts)
}

func joinMiddleDot(items []string) string {
	if len(items) == 0 {
		return ""
	}
	out := items[0]
	for _, s := range items[1:] {
		out += " · " + s
	}
	return out
}

func (c WorkPartsLabels) StateLabel(state string) string {
	switch state {
	case "running":
		return c.StateRunning
	case "done":
		return c.StateDone
	case "failed":
		return c.StateFailed
	case "stopped":
		return c.StateStopped
	default:
		return c.StateFallback
	}
}

var koWorkParts = WorkPartsLabels{
	Heading:       [2]string{"Biv가 일을 나눠서 하고 있어요", "Biv가 일을 %d개로 나눠서 하고 있어요"},
	AllDone:       [2]string{"나눠서 하던 일을 마쳤어요.", "나눠서 하던 일 %d개를 모두 마쳤어요."},
	EndedHeading:  "나눠서 하던 일이 끝났어요",
	CountDone:     [2]string{"%d개 완료"},
	CountFailed:   [2]string{"%d개 실패"},
	CountStopped:  [2]string{"%d개 멈춤"},
	StateRunning:  "진행 중",
	StateDone:     "완료",
	StateFailed:   "실패",
	StateStopped:  "멈춤",
	StateFallback: "진행 중",
	More:          [2]string{"외 %d개"},
	MoreAbove:     [2]string{"위에 %d개 더"},
	Untitled:      "작업을 진행하고 있어요",
	TinyRunning:   [2]string{"나눠서 진행 중", "나눠서 진행 중 (%d개)"},
	TinyAllDone:   [2]string{"나눈 일 완료", "나눈 일 %d개 완료"},
	TinyEnded:     "나눈 일 끝남",
}

var enWorkParts = WorkPartsLabels{
	Heading:       [2]string{"Biv is working on a separate part", "Biv split the work into %d parts"},
	AllDone:       [2]string{"Finished the separate part of the work.", "Finished all %d parts of the work."},
	EndedHeading:  "Split work ended",
	CountDone:     [2]string{"%d done"},
	CountFailed:   [2]string{"%d failed"},
	CountStopped:  [2]string{"%d stopped"},
	StateRunning:  "running",
	StateDone:     "done",
	StateFailed:   "failed",
	StateStopped:  "stopped",
	StateFallback: "working",
	More:          [2]string{"+%d more"},
	MoreAbove:     [2]string{"%d more above"},
	Untitled:      "Working on this part",
	TinyRunning:   [2]string{"1 part running", "%d parts running"},
	TinyAllDone:   [2]string{"1 part done", "All %d parts done"},
	TinyEnded:     "Split work ended",
}
