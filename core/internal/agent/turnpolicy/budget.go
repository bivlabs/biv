package turnpolicy

type RoundDebit struct {
	RunID string `json:"run_id"`
	Turn  int    `json:"turn"`
	Used  int    `json:"used"`
	Limit int    `json:"limit"`
}

func NextRound(run string, turn, used, limit int) (RoundDebit, bool) {
	return RoundDebit{run, turn, used + 1, limit}, limit == 0 || used < limit
}
