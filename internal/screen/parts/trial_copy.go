package parts

type TrialLabels struct {
	Making, Ready, Opened string
	Kept                  string
	PutAway               [2]string
}

var trialKO = TrialLabels{
	Making:  "시안 만드는 중",
	Ready:   "시안 준비됨",
	Opened:  "브라우저에서 열림",
	Kept:    "“%s” 시안을 남겼어요",
	PutAway: [2]string{"%d개는 치워 뒀어요"},
}

var trialEN = TrialLabels{
	Making:  "Making trial",
	Ready:   "Trial ready",
	Opened:  "opened in browser",
	Kept:    "Kept “%s”",
	PutAway: [2]string{"put away %d other trial", "put away %d other trials"},
}
