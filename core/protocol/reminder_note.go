package protocol

import "time"

const ThreadRemindersMethod = "thread/reminders"

type ReminderOutcome string

const (
	ReminderHeld   ReminderOutcome = "held"
	ReminderNotRun ReminderOutcome = "not_run"
	ReminderLate   ReminderOutcome = "late"
	ReminderRan    ReminderOutcome = "ran"
)

type ReminderReason string

const (
	ReminderNotAllowed ReminderReason = "not_allowed"
	ReminderSignIn     ReminderReason = "sign_in"
	ReminderError      ReminderReason = "error"
)

type ThreadRemindersParams struct {
	Thread ThreadID   `json:"thread"`
	Since  *time.Time `json:"since,omitempty"`
}

type ThreadRemindersResult struct {
	Through time.Time       `json:"through"`
	Fired   []ReminderFired `json:"fired"`
}

type ReminderFired struct {
	Reminder       string          `json:"reminder"`
	Text           string          `json:"text,omitempty"`
	Due            time.Time       `json:"due"`
	Missed         int             `json:"missed"`
	Outcome        ReminderOutcome `json:"outcome" wirevalues:"[\"held\",\"not_run\",\"late\",\"ran\"]"`
	Reason         ReminderReason  `json:"reason,omitempty" wirevalues:"[\"not_allowed\",\"sign_in\",\"error\"]"`
	Turn           TurnID          `json:"turn,omitempty"`
	Repeats        int             `json:"repeats,omitempty"`
	RecoveredAfter int             `json:"recovered_after,omitempty"`
	RunFailed      bool            `json:"run_failed,omitempty"`
}
