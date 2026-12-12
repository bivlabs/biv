package screen

import (
	"regexp"
	"strings"

	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

var actionLabels = []struct {
	action string
	words  *regexp.Regexp
}{
	{"pay", regexp.MustCompile(`(?i)\b(pay|payment|purchase|buy|order|checkout)\b|결제|구매|지불|주문`)},
	{"delete", regexp.MustCompile(`(?i)\b(delete|remove|erase)\b|삭제|지우`)},
	{"send", regexp.MustCompile(`(?i)\b(send|post|publish|submit)\b|보내|전송|발송|게시|발행|올리기`)},
}

func Approval(d *tools.Danger) *protocol.ComputerNotice {
	if d == nil || d.Class != "browser_irreversible" && d.Class != "computer_irreversible" {
		return nil
	}
	n := &protocol.ComputerNotice{Event: "action_waiting", Subject: strings.TrimSuffix(d.Class, "_irreversible")}
	for _, t := range d.Targets {
		if t.Kind != "label" && t.Kind != "control" && t.Kind != "form" {
			continue
		}
		for _, a := range actionLabels {
			if a.words.MatchString(t.Value) {
				n.Outcome = a.action
				return n
			}
		}
	}
	return n
}
