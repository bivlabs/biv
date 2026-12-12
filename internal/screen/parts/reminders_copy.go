package parts

type ReminderLabels struct {
	Heading                          [2]string
	StateHeld, StateFailed           string
	StateNotRun, StateLate, StateRan string
	LateCovered                      [2]string
	RepeatedFailure, Recovered       [2]string
	ReasonNotAllowed, ReasonSignIn   string
	ReasonError, ReasonFailedError   string
	ApprovalHint                     string
	More                             [2]string
	Untitled                         string
	TinySummary                      [2]string
	TinyCount                        [2]string
	TinyHeld, TinyFailed, TinyNotRun [2]string
	TinyHeldTag, TinyFailedTag       [2]string
	TinyNotRunTag                    [2]string
}

var koReminders = ReminderLabels{
	Heading:           [2]string{"자리를 비운 사이 알림 1건의 시간이 되었어요", "자리를 비운 사이 알림 %d건의 시간이 되었어요"},
	StateHeld:         "승인 대기",
	StateFailed:       "실패",
	StateNotRun:       "실행 안 됨",
	StateLate:         "늦게 실행",
	StateRan:          "실행됨",
	LateCovered:       [2]string{"Biv가 다시 켜졌을 때 %d회분을 묶어 한 번 실행했어요."},
	RepeatedFailure:   [2]string{"%d번 연달아 실패했어요."},
	Recovered:         [2]string{"%d번 실패한 뒤 다시 잘 됐어요."},
	ReasonNotAllowed:  "설정한 기기나 스크립트가 더는 작업을 시작할 수 없어요.",
	ReasonSignIn:      "구독에 다시 로그인해야 해요.",
	ReasonError:       "문제가 생겨 시작하지 못했어요.",
	ReasonFailedError: "실행 중 문제가 생겨 마치지 못했어요.",
	ApprovalHint:      "승인 카드에서 확인해 주세요.",
	More:              [2]string{"외 %d건 더"},
	Untitled:          "예정된 알림",
	TinySummary:       [2]string{"알림 %d건 처리됨"},
	TinyCount:         [2]string{"알림 %d건"},
	TinyHeld:          [2]string{"알림 승인 대기 %d건"},
	TinyFailed:        [2]string{"알림 실패 %d건"},
	TinyNotRun:        [2]string{"알림 실행 안 됨 %d건"},
	TinyHeldTag:       [2]string{"승인 대기 %d건"},
	TinyFailedTag:     [2]string{"실패 %d건"},
	TinyNotRunTag:     [2]string{"실행 안 됨 %d건"},
}

var enReminders = ReminderLabels{
	Heading:           [2]string{"While you were away, 1 reminder came due", "While you were away, %d reminders came due"},
	StateHeld:         "Needs approval",
	StateFailed:       "Failed",
	StateNotRun:       "Not run",
	StateLate:         "Ran late",
	StateRan:          "Ran",
	LateCovered:       [2]string{"Ran once when Biv started again, covering %d due times."},
	RepeatedFailure:   [2]string{"Failed %d times in a row."},
	Recovered:         [2]string{"Failed once, then worked again.", "Failed %d times, then worked again."},
	ReasonNotAllowed:  "The device or script that set it can no longer run work.",
	ReasonSignIn:      "Your subscription needs signing in again.",
	ReasonError:       "Couldn't start because of an error.",
	ReasonFailedError: "Stopped because of an error.",
	ApprovalHint:      "Review in the approval card.",
	More:              [2]string{"+%d more"},
	Untitled:          "Scheduled reminder",
	TinySummary:       [2]string{"1 reminder ran", "%d reminders ran"},
	TinyCount:         [2]string{"1 reminder", "%d reminders"},
	TinyHeld:          [2]string{"1 reminder needs approval", "%d reminders need approval"},
	TinyFailed:        [2]string{"1 reminder failed", "%d reminders failed"},
	TinyNotRun:        [2]string{"1 reminder not run", "%d reminders not run"},
	TinyHeldTag:       [2]string{"1 needs approval", "%d need approval"},
	TinyFailedTag:     [2]string{"1 failed", "%d failed"},
	TinyNotRunTag:     [2]string{"1 not run", "%d not run"},
}
