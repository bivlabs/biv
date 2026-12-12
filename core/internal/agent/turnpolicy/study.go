package turnpolicy

var StudyRoles = []string{"cases", "system-design", "design-directions"}

const StudyTeamNext = "Hand the study to three helpers at once: call task_team once with three members, " +
	"roles cases, system-design and design-directions, none with allow_write, allow_exec or allow_delegate. " +
	"cases looks up comparable products and returns each one's name, its takeaway and the address of the page read; " +
	"system-design looks up how such a product is built and returns its sources; " +
	"design-directions looks up current design directions and returns dated sources. " +
	"Then record the study in the brief from their results; the pages they read count as read in this run."
