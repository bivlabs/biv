package parts

import (
	"fmt"
	"strings"
	"time"
)

const (
	recKO      = "(추천)"
	recEN      = "(Recommended)"
	delegateKO = "Biv에게 맡기기"
	delegateEN = "Let Biv decide"
)

func ChoiceLabel(s string) (string, bool) {
	for _, suffix := range []string{recKO, recEN} {
		if label, ok := strings.CutSuffix(s, suffix); ok {
			return strings.TrimSpace(label), true
		}
	}
	return s, false
}

func DelegateLabel(s string) bool { return s == delegateKO || s == delegateEN }

type QuestionLabels struct{ Badge, Recommendation, Select, Move, Skip, Delegate, Left, Required string }

func QuestionWords(language string) QuestionLabels {
	if language == "ko" {
		return QuestionLabels{"시작 전 확인 · %d", "추천", "Enter 선택", "↑↓ 이동", "Esc 건너뛰기", "Esc " + delegateKO, "Biv에게 맡김", "이 질문은 답이 필요해요."}
	}
	return QuestionLabels{"Quick check · %d", "Recommended", "Enter Select", "↑↓ Move", "Esc Skip", "Esc " + delegateEN, "Left to Biv", "This question needs an answer."}
}

func (q QuestionLabels) Esc(required bool, interview int) string {
	if required {
		return ""
	}
	if interview > 0 {
		return q.Delegate
	}
	return q.Skip
}

const brand = "Biv"

type Copy struct {
	SendHint, StartHint    string
	Start                  *StartCopy
	Hello, About, Examples string
	Requests               [3]string
	WideAbout              string
	WideRequests           [3]string
	Safe, SafeNext         string
	Prompt, Ready, Working string
	Recent, Help, Limits   string
	Widen, WidenShort      string
	Approval, Question     string
	AllowCancel, PickSkip  string
	StopControl            string
	Evidence               EvidenceLabels
	Detail                 DetailLabels
	OpenResult             string
	OpenFailed             string
	Leave, StopAndLeave    string
	StopFailed             string
	Exit                   ExitLabels
	MemoryErase            MemoryEraseLabels
	MemoryList             MemoryListLabels
	MemoryUsed             [2]string
	MemoryUsedHint         [2]string
	Handoff                HandoffLabels
	GoBack                 GoBackLabels
	Next                   NextLabels
	Find                   FindLabels
	Mention                MentionLabels
	Clipboard              ClipboardLabels
	WorkParts              WorkPartsLabels
	Quiet                  QuietLineLabels
	PlanChange             PlanChangeLabels
	PlanChoice             PlanChoiceLabels
	RouteReport            RouteReportLabels
	Reminders              ReminderLabels
	MovedFolder            MovedFolderLabels
	ConversationRemove     ConversationRemoveLabels
	Trial                  TrialLabels
	SkillsAnswer           SkillsAnswerLabels
	PrivateValue           PrivateValueLabels
	Pictures               PictureLabels
	HelpView               HelpLabels
	Time                   TimeLabels
	Browser                BrowserLabels
	Repeat                 string
	Footer                 FooterLabels
	Usage                  UsageLabels
	Used                   UsedLabels
	Plan                   PlanLabels
	Stages                 [6]string
}

type ExitLabels struct {
	Nothing  string
	Detached string
	Stopped  [2]string
	Paused   [2]string
	Finished [2]string
}

func (l ExitLabels) Receipt(stopped, paused, finished int) string {
	var clauses []string
	if stopped > 0 {
		clauses = append(clauses, formatCount(l.Stopped, stopped))
	}
	if paused > 0 {
		clauses = append(clauses, formatCount(l.Paused, paused))
	}
	if finished > 0 {
		clauses = append(clauses, formatCount(l.Finished, finished))
	}
	if len(clauses) == 0 {
		return l.Nothing
	}
	return strings.Join(clauses, " · ") + "."
}

func formatCount(pair [2]string, n int) string {
	format := pair[0]
	if n != 1 && pair[1] != "" {
		format = pair[1]
	}
	if !strings.Contains(format, "%") {
		return format
	}
	return fmt.Sprintf(format, n)
}

type TimeLabels struct {
	JustNow, MinutesAgo, Yesterday string
	Korean                         bool
}

func formatRelativeTime(at, now time.Time, c TimeLabels) string {
	if at.IsZero() {
		return ""
	}
	if !now.IsZero() {
		at = at.In(now.Location())
		ny, nm, nd := now.Date()
		ay, am, ad := at.Date()
		if ny == ay && nm == am && nd == ad {
			if diff := now.Sub(at); diff >= 0 {
				if diff < time.Minute {
					return c.JustNow
				}
				if diff < time.Hour {
					return fmt.Sprintf(c.MinutesAgo, int(diff/time.Minute))
				}
			}
			return at.Format("15:04")
		}
		yy, ym, yd := now.AddDate(0, 0, -1).Date()
		if yy == ay && ym == am && yd == ad {
			return c.Yesterday + " " + at.Format("15:04")
		}
		if ny != ay {
			if c.Korean {
				return fmt.Sprintf("%d년 %d월 %d일", ay, int(am), ad)
			}
			return at.Format("Jan 2, 2006")
		}
	}
	if c.Korean {
		return fmt.Sprintf("%d월 %d일 %s", int(at.Month()), at.Day(), at.Format("15:04"))
	}
	return at.Format("Jan 2, 15:04")
}

type MemoryEraseLabels struct {
	Title, DoneTitle, StoppedTitle                                 string
	ScopeUser, ScopeFolder, ScopeAll, ScopeDefault                 string
	Irreversible                                                   string
	NotesHeading, MoreNotes                                        [2]string
	UntitledNote                                                   string
	Affected, Unreachable, Unsupported                             [2]string
	ConfirmBy, Expired                                             string
	EraseChoice, CancelChoice                                      string
	SelectAction, ConfirmAction, CloseAction                       string
	MoveHint, CancelEsc, BackEsc, CloseEsc                         string
	StatusConfirm, StatusDone, StatusStopped                       string
	FooterErase, FooterCancel, FooterConfirm                       string
	ErasedCount, RemainingCount                                    [2]string
	ErasedNone                                                     string
	StopScopeChanged, StopExpired, StopUnconfirmed, StopUnexpected string
	Preparing, NothingToErase, Kept, Unavailable                   string
}

type BrowserLabels struct {
	Live, Clear, Unread, Issue, Issues                                          [2]string
	CompactAgain, Desktop, Mobile, Both, Keyboard, KeyboardMissed, Step, Checks string
}

type PlanLabels struct{ Understood, Goal, For, DoneWhen, Steps string }

type FooterLabels struct {
	Seconds, Remaining, Reset, Hour, Stop, Details, Steer, Plan, Minutes string
	Checking, CheckingPlan, Unknown, UnknownShort, Ago, AgoHours         string
	Planning, NotKept                                                    string
}

func (l FooterLabels) Elapsed(sec int) string {
	if sec < 60 {
		return fmt.Sprintf(l.Seconds, sec)
	}
	return fmt.Sprintf(l.Minutes, sec/60, sec%60)
}

type DetailLabels struct {
	Title, Item, Back, Scroll, Loading, Unavailable string
	Tool, Path, Input, Output, Exit, Change         string
	Before, After, Gaps, Sources, Steps, Files      string
	Passed, Failed, Unknown, Attachments            string
	UnderSecond                                     string
}

type EvidenceLabels struct {
	Checked, NotChecked, Failed                       string
	Done, Made, Trouble, Details, Open, More          string
	UsageLabel, UsageUsed, UsageUnderOne, UsageCaveat string
	UsageEstimate, UsageEstimateUnderOne              string
	UsageEstimateWide, UsageEstimateUnderOneWide      string
}

func Words(language string) Copy {
	if language == "ko" {
		return Copy{
			Start: &koStart, SendHint: "Enter 보내기", StartHint: "Enter 바로 시작",
			Hello: "원하는 일을 편하게 말씀해 주세요.", About: "어려운 말 없이, 실제로 되는지 확인하고 결과를 알려 드려요.",
			Examples:     "이런 식으로 편하게 말해 보세요",
			Requests:     [3]string{"이 폴더의 사진들을 날짜별 폴더로 정리해 줘", "우리 가게 영업시간과 오시는 길 안내 페이지를 만들어 줘", "이번 달 지출 표에서 항목별 합계를 정리해 줘"},
			WideAbout:    "어려운 말 없이, 스스로 판단해 끝까지 짓고 실제로 되는지 확인해 드려요.",
			WideRequests: [3]string{"우리 동네 작은 서점 소개 페이지를 만들고 영업시간과 오시는 길을 넣어 줘", "이 폴더의 사진들을 촬영 날짜별 폴더로 깔끔하게 정리해 줘", "이번 달 지출 표에서 항목별 합계를 뽑아 보기 좋게 정리해 줘"},
			Safe:         "안전을 위해 ~/Biv 폴더에서 작업해요.", SafeNext: "특정 프로젝트는 그 폴더로 이동한 뒤 Biv를 실행해 주세요.",
			Prompt: "원하는 일을 편하게 말씀해 주세요...", Ready: "준비됨", Working: "작업 중",
			Recent: "이전 대화", Help: "도움말", Limits: "한도",
			Widen: "창을 조금만 넓혀 주세요 (권장 80칸 이상).", WidenShort: "창을 넓혀 주세요.",
			Approval: "! 승인 필요: ", Question: "? 질문: ", AllowCancel: "Enter 허용 · Esc 취소", PickSkip: "Enter 선택 · Esc 건너뛰기", StopControl: "Esc 조작 멈추기",
			Evidence: EvidenceLabels{Checked: "확인함", NotChecked: "미확인", Failed: "실패",
				UsageLabel: "이번 작업 사용량", UsageUsed: "%s %d%% → %d%% (%d%% 사용)", UsageUnderOne: "%s %d%% → %d%% (1%% 미만)", UsageCaveat: "다른 곳에서도 이 구독을 쓰고 있어 섞였을 수 있어요",
				UsageEstimate: "Biv 추정 약 %d%%", UsageEstimateUnderOne: "Biv 추정 1% 미만",
				UsageEstimateWide: "Biv 사용 추정 약 %d%%", UsageEstimateUnderOneWide: "Biv 사용 추정 1% 미만",
				Done: "완성했어요", Made: "만들었어요", Trouble: "문제가 남아 있어요", Details: "Ctrl+O 자세히", Open: "Ctrl+P 바로 열기", More: "%s 외 %d개"},
			Browser: BrowserLabels{
				Live: [2]string{"브라우저에서 확인하는 중", "수정한 페이지를 다시 확인하는 중"}, CompactAgain: "다시 확인하는 중",
				Clear:   [2]string{"브라우저에서 화면과 동작을 확인했어요 · 오류 없음", "수정한 페이지를 다시 확인했어요 · 오류 없음"},
				Unread:  [2]string{"브라우저에서 화면과 동작을 살펴봤어요", "수정한 페이지를 다시 확인했어요"},
				Issue:   [2]string{"브라우저에서 확인하다 문제 %d건을 찾았어요", "다시 확인하다 문제 %d건을 찾았어요"},
				Desktop: "PC", Mobile: "모바일", Both: "PC·모바일", Keyboard: "키보드", KeyboardMissed: "키보드 문제", Step: "%d단계", Checks: "%d단계",
			},
			OpenResult: "Ctrl+P 결과 열기", OpenFailed: "결과를 열지 못했어요.", Repeat: "%d번",
			Leave: "Ctrl+C를 한 번 더 누르면 Biv를 나가요", StopAndLeave: "Ctrl+C를 한 번 더 누르면 진행 중인 작업을 멈추고 나가요",
			StopFailed: "작업을 멈추지 못했어요.",
			Exit: ExitLabels{
				Nothing:  "이 폴더에 진행 중인 작업이 없어 Biv에서 나왔어요.",
				Detached: "작업을 멈추지 않고 Biv에서 나왔어요.",
				Stopped:  [2]string{"작업 %d건을 멈췄어요"},
				Paused:   [2]string{"작업 %d건을 보류했어요"},
				Finished: [2]string{"작업 %d건은 이미 끝났어요"},
			},
			MemoryErase: MemoryEraseLabels{
				Title:            "기억한 내용 모두 지우기",
				DoneTitle:        "기억한 내용을 지웠어요",
				StoppedTitle:     "기억 삭제를 중간에 멈췄어요",
				ScopeUser:        "개인 기억",
				ScopeFolder:      "이 폴더 기억",
				ScopeAll:         "모든 기억",
				ScopeDefault:     "선택한 기억",
				Irreversible:     "한 번 지우면 되돌릴 수 없어요.",
				NotesHeading:     [2]string{"지워질 기억 %d개"},
				MoreNotes:        [2]string{"외 %d개 더 있어요"},
				UntitledNote:     "저장된 기억 (내용 없음)",
				Affected:         [2]string{"관련 대화 기록 %d건도 함께 정리돼요"},
				Unreachable:      [2]string{"확인하지 못한 대화 기록 %d건은 그대로 남아요"},
				Unsupported:      [2]string{"지울 수 없는 기억 %d개는 제외돼요"},
				ConfirmBy:        "%s까지 확인할 수 있어요",
				Expired:          "확인 시간이 지났어요. 다시 요청해 주세요.",
				EraseChoice:      "모두 지우기",
				CancelChoice:     "취소",
				SelectAction:     "Enter 선택",
				ConfirmAction:    "한 번 더 Enter로 모두 지우기",
				CloseAction:      "Enter 닫기",
				MoveHint:         "↑↓ 이동",
				CancelEsc:        "Esc 취소",
				BackEsc:          "Esc 돌아가기",
				CloseEsc:         "Esc 닫기",
				StatusConfirm:    "! 기억 전체 삭제 확인",
				StatusDone:       "○ 기억 삭제 완료",
				StatusStopped:    "! 기억 삭제 멈춤",
				FooterErase:      "Enter 모두 지우기",
				FooterCancel:     "Enter 취소",
				FooterConfirm:    "Enter 삭제 확정",
				ErasedCount:      [2]string{"기억 %d개를 지웠어요."},
				RemainingCount:   [2]string{"기억 %d개는 아직 남아 있어요."},
				ErasedNone:       "지워진 기억은 없어요.",
				StopScopeChanged: "확인하는 사이에 기억한 내용이 바뀌어 안전하게 멈췄어요.",
				StopExpired:      "확인 시간이 지나 지우지 않고 멈췄어요. 필요하면 다시 요청해 주세요.",
				StopUnconfirmed:  "최종 확인이 완료되지 않아 지우지 않았어요.",
				StopUnexpected:   "예상하지 못한 문제로 삭제를 멈췄어요.",
				Preparing:        "지울 기억을 확인하는 중…",
				NothingToErase:   "지울 기억이 없어요.",
				Kept:             "지우지 않았어요. 기억은 그대로 있어요.",
				Unavailable:      "지금은 기억을 지울 수 없어요. 잠시 뒤에 다시 말해 주세요.",
			},
			MemoryList:         koMemoryList,
			MemoryUsed:         [2]string{"기억 %d건을 참고했어요"},
			MemoryUsedHint:     [2]string{"“뭘 기억하고 있어?”라고 물으면 볼 수 있어요."},
			Handoff:            HandoffLabels{LastTime: "지난번", NextWas: "다음 할 일"},
			GoBack:             koGoBack,
			Next:               koNext,
			Find:               koFind,
			Mention:            koMention,
			Clipboard:          koClipboard,
			WorkParts:          koWorkParts,
			Quiet:              koQuietLines,
			PlanChange:         koPlanChange,
			PlanChoice:         koPlanChoice,
			RouteReport:        koRouteReport,
			Reminders:          koReminders,
			MovedFolder:        koMovedFolder,
			ConversationRemove: koConversationRemove,
			Trial:              trialKO,
			SkillsAnswer:       skillsAnswerKO,
			PrivateValue:       privateValueKO,
			Pictures:           picturesKO,
			HelpView:           koHelp,
			Time:               TimeLabels{JustNow: "방금 전", MinutesAgo: "%d분 전", Yesterday: "어제", Korean: true},
			Footer: FooterLabels{"%d초", "%d%% 남음", "%s에 채워짐", "%d시", "멈추기", "자세히", "방향을 바꾸려면 지금 바로 적어 주세요...", "구독", "%d분 %d초",
				"확인 중", "사용량 확인 중", "잔여량 미확인", "미확인", "%d분 전", "%d시간 전", "계획만 진행", "남기지 않음"},
			Plan:   PlanLabels{"이렇게 이해했어요", "목표", "대상", "기준", "작업 순서"},
			Stages: [6]string{"이해", "찾아보기", "계획", "만들기", "확인", "결과"},
			Usage:  UsageLabels{"구독 남은 사용량", "지금 사용 중", "%s까지 휴식", "5시간", "주간", "아직 사용량 정보를 받아오지 못했어요.", "Esc 닫기", true},
			Used:   koUsed,
			Detail: DetailLabels{
				Title: "자세히 보기", Item: "항목", Back: "Esc 대화로", Scroll: "↑↓ 이동", Loading: "불러오는 중…", Unavailable: "상세 내용을 불러오지 못했어요.",
				Tool: "도구", Path: "경로", Input: "입력", Output: "출력", Exit: "종료 코드", Change: "변경", Before: "이전", After: "이후",
				Gaps: "확인하지 못한 점", Sources: "출처", Steps: "단계", Files: "파일", Passed: "통과", Failed: "실패", Unknown: "미확인", Attachments: "첨부",
				UnderSecond: "1초 미만",
			},
		}
	}
	return Copy{
		Start: &enStart, SendHint: "Enter Send", StartHint: "Enter Start",
		Hello: "Tell Biv what you want done.", About: "No technical jargon. Biv checks what works and tells you the result.",
		Examples:     "Try asking something like this",
		Requests:     [3]string{"Sort the photos in this folder by date", "Build a simple page with our shop hours and directions", "Summarize this month's expenses by category"},
		WideAbout:    "No technical jargon. Biv works out the steps, builds what you ask for and checks it.",
		WideRequests: [3]string{"Make a page for our neighborhood bookshop with opening hours and directions", "Organize the photos in this folder by the date they were taken", "Add up this month's expenses by category and lay out the totals clearly"},
		Safe:         "Working in ~/Biv to keep your other files safe.", SafeNext: "Open Biv inside a project folder to work there.",
		Prompt: "What would you like to do?", Ready: "Ready", Working: "Working",
		Recent: "Past conversations", Help: "Help", Limits: "Limits",
		Widen: "Please widen this window (80 columns or more recommended).", WidenShort: "Please widen this window (80+ columns).",
		Approval: "! Approval needed: ", Question: "? Question: ", AllowCancel: "Enter Allow · Esc Cancel", PickSkip: "Enter Select · Esc Skip", StopControl: "Esc Stop control",
		Evidence: EvidenceLabels{Checked: "Checked", NotChecked: "Not checked", Failed: "Failed",
			UsageLabel: "Plan usage", UsageUsed: "%s %d%% → %d%% (%d%% used)", UsageUnderOne: "%s %d%% → %d%% (under 1%%)", UsageCaveat: "Other activity on this plan may be mixed into the change",
			UsageEstimate: "Biv est. ~%d%%", UsageEstimateUnderOne: "Biv est. <1%",
			UsageEstimateWide: "Biv estimate about %d%%", UsageEstimateUnderOneWide: "Biv estimate under 1%",
			Done: "Done", Made: "Built", Trouble: "Something still needs fixing", Details: "Ctrl+O Details", Open: "Ctrl+P Open", More: "%s +%d more"},
		Browser: BrowserLabels{
			Live:    [2]string{"Checking in browser", "Rechecking updated page"},
			Clear:   [2]string{"Checked page in browser · no errors", "Rechecked updated page · no errors"},
			Unread:  [2]string{"Checked page and actions in browser", "Rechecked updated page in browser"},
			Issue:   [2]string{"Found %d issue in browser", "Found %d issue on recheck"},
			Issues:  [2]string{"Found %d issues in browser", "Found %d issues on recheck"},
			Desktop: "Desktop", Mobile: "Mobile", Both: "Desktop & mobile", Keyboard: "keyboard", KeyboardMissed: "keyboard issue", Step: "step %d", Checks: "%d checks",
		},
		OpenResult: "Ctrl+P Open result", OpenFailed: "Couldn't open this result.", Repeat: "%d times",
		Leave: "Press Ctrl+C again to leave Biv", StopAndLeave: "Press Ctrl+C again to stop the work and leave Biv",
		StopFailed: "Couldn't stop this work.",
		Exit: ExitLabels{
			Nothing:  "Left Biv; no active work in this folder.",
			Detached: "Left Biv without stopping any work.",
			Stopped:  [2]string{"Stopped %d task", "Stopped %d tasks"},
			Paused:   [2]string{"Paused %d queued task", "Paused %d queued tasks"},
			Finished: [2]string{"%d task already finished", "%d tasks already finished"},
		},
		MemoryErase: MemoryEraseLabels{
			Title:            "Erase all remembered notes",
			DoneTitle:        "Remembered notes erased",
			StoppedTitle:     "Stopped erasing notes",
			ScopeUser:        "Personal notes",
			ScopeFolder:      "This folder's notes",
			ScopeAll:         "All remembered notes",
			ScopeDefault:     "Selected notes",
			Irreversible:     "This cannot be undone.",
			NotesHeading:     [2]string{"%d note to erase", "%d notes to erase"},
			MoreNotes:        [2]string{"+%d more note", "+%d more notes"},
			UntitledNote:     "Remembered note (no text)",
			Affected:         [2]string{"%d conversation record affected", "%d conversation records affected"},
			Unreachable:      [2]string{"%d conversation record could not be reached", "%d conversation records could not be reached"},
			Unsupported:      [2]string{"%d note cannot be erased and will stay", "%d notes cannot be erased and will stay"},
			ConfirmBy:        "Confirm by %s",
			Expired:          "This preview expired. Please request a new one.",
			EraseChoice:      "Erase all",
			CancelChoice:     "Cancel",
			SelectAction:     "Enter Select",
			ConfirmAction:    "Press Enter again to erase all",
			CloseAction:      "Enter Close",
			MoveHint:         "↑↓ Move",
			CancelEsc:        "Esc Cancel",
			BackEsc:          "Esc Back",
			CloseEsc:         "Esc Close",
			StatusConfirm:    "! Confirm erase all",
			StatusDone:       "○ Notes erased",
			StatusStopped:    "! Erase stopped",
			FooterErase:      "Enter Erase all",
			FooterCancel:     "Enter Cancel",
			FooterConfirm:    "Enter Confirm erase",
			ErasedCount:      [2]string{"Erased %d note.", "Erased %d notes."},
			RemainingCount:   [2]string{"%d note still remains.", "%d notes still remain."},
			ErasedNone:       "No notes were erased.",
			StopScopeChanged: "Remembered notes changed after the preview, so Biv stopped safely.",
			StopExpired:      "The confirmation window expired before erasing. Request a new preview to try again.",
			StopUnconfirmed:  "Final confirmation could not be verified, so nothing further was erased.",
			StopUnexpected:   "Biv stopped erasing because of an unexpected problem.",
			Preparing:        "Checking which notes to erase…",
			NothingToErase:   "There are no remembered notes to erase.",
			Kept:             "Nothing was erased. Your remembered notes are still here.",
			Unavailable:      "Remembered notes can't be erased right now. Please ask again in a moment.",
		},
		MemoryList:         enMemoryList,
		MemoryUsed:         [2]string{"Used %d remembered note", "Used %d remembered notes"},
		MemoryUsedHint:     [2]string{"Ask “what do you remember?” to see it.", "Ask “what do you remember?” to see them."},
		Handoff:            HandoffLabels{LastTime: "Last time", NextWas: "Next was"},
		GoBack:             enGoBack,
		Next:               enNext,
		Find:               enFind,
		Mention:            enMention,
		Clipboard:          enClipboard,
		WorkParts:          enWorkParts,
		Quiet:              enQuietLines,
		PlanChange:         enPlanChange,
		PlanChoice:         enPlanChoice,
		RouteReport:        enRouteReport,
		Reminders:          enReminders,
		MovedFolder:        enMovedFolder,
		ConversationRemove: enConversationRemove,
		Trial:              trialEN,
		SkillsAnswer:       skillsAnswerEN,
		PrivateValue:       privateValueEN,
		Pictures:           picturesEN,
		HelpView:           enHelp,
		Time:               TimeLabels{JustNow: "just now", MinutesAgo: "%dm ago", Yesterday: "Yesterday", Korean: false},
		Footer: FooterLabels{"%ds", "%d%% left", "resets %s", "%02d:00", "Stop", "Details", "Type anytime to steer this work...", "Plan", "%dm %ds",
			"checking…", "Checking plan…", "usage unavailable", "n/a", "%dm ago", "%dh ago", "Planning only", "Not kept"},
		Plan:   PlanLabels{"Here's what I understood", "Goal", "For", "Done when", "Steps"},
		Stages: [6]string{"Understand", "Research", "Plan", "Build", "Check", "Result"},
		Usage:  UsageLabels{"Plan usage remaining", "Active", "Resting until %s", "5-hour", "Weekly", "No recent usage reading yet.", "Esc Close", false},
		Used:   enUsed,
		Detail: DetailLabels{
			Title: "Details", Item: "Item", Back: "Esc Back", Scroll: "↑↓ Scroll", Loading: "Loading…", Unavailable: "Could not load the details.",
			Tool: "Tool", Path: "Path", Input: "Input", Output: "Output", Exit: "exit code", Change: "Change", Before: "Before", After: "After",
			Gaps: "Not checked", Sources: "Sources", Steps: "Steps", Files: "Files", Passed: "Passed", Failed: "Failed", Unknown: "Unconfirmed", Attachments: "Attachments",
			UnderSecond: "under 1s",
		},
	}
}

type Command struct{ Name, Description string }

func Commands(language string) []Command {
	var commands []Command
	for _, row := range [...]struct{ name, en, ko string }{
		{"/new", "Start a conversation", "새 대화 시작"},
		{"/resume", "Continue a past conversation", "이전 대화 이어 하기"},
		{"/stop", "Stop this work", "진행 중인 작업 멈추기"},
		{"/login", "Connect an account", "계정 연결하기"},
		{"/logout", "Disconnect an account", "계정 연결 끊기"},
		{"/limits", "See remaining usage", "남은 사용량 보기"},
		{"/model", "Choose plan for this conversation", "이 대화에서 쓸 구독 고르기"},
		{"/export", "Save a conversation", "대화 내보내기"},
		{"/language", "Choose a language", "언어 선택"},
		{"/help", "See what Biv can do", "Biv 사용법 보기"},
		{"/quit", "Leave screen (work keeps running)", "화면만 나가기 (작업은 계속 진행)"},
	} {
		label := row.en
		if language == "ko" {
			label = row.ko
		}
		commands = append(commands, Command{row.name, label})
	}
	return commands
}
