package parts

import "time"

const Beat = 120 * time.Millisecond

var runningFrames = [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func RunningMark(n int, motion bool) string {
	if !motion {
		return "◌"
	}
	return runningFrames[n%len(runningFrames)]
}
