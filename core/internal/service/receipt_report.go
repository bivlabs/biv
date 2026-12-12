package service

import (
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

var receiptNamed = map[string]string{"try_later": string(turnpolicy.RetryLater), "sign_in": string(turnpolicy.SignIn)}

func routeWords(out *p.TurnReceipt, r core.Run, zone *time.Location) {
	if out.Route == nil || present.RouteQuiet(*out.Route) {
		return
	}
	shown := *out.Route
	shown.Choices = slices.DeleteFunc(slices.Clone(shown.Choices), func(c string) bool {
		return receiptNamed[c] != "" && slices.Contains(out.NextChoices, receiptNamed[c])
	})
	text := present.RouteReportText(present.RouteReportWords(present.Lang(r.DisplayLanguage), zone, r.UpdatedAt, shown))
	if out.Report != "" {
		text = out.Report + "\n\n" + text
	}
	out.Report = text
}

func describeReceipt(r *p.TurnReceipt, lang string) {
	local := func(en, ko string) string {
		if lang == "ko" {
			return ko
		}
		return en
	}
	switch r.Outcome {
	case p.RunNeedsOwner:
		r.Report = local("Waiting for your approval. The requested action has not run.", "승인을 기다리고 있어요. 요청한 작업은 아직 실행하지 않았어요.")
	case p.RunNeedsAnswer:
		if len(r.OpenQuestions) > 0 {
			r.Report = r.OpenQuestions[0].Text
		}
	case p.RunDenied:
		r.Report = local("Approval was refused or expired. The requested action did not run.", "승인이 거절되었거나 기한이 지났어요. 요청한 작업은 실행하지 않았어요.")
	case p.RunLimit, p.RunCancelled, p.RunFailed:
		if r.Progress == nil {
			r.Progress = &p.ReceiptProgress{Cut: "unknown"}
		}
		var lines []string
		switch {
		case r.Reason == "continuation_unavailable":
			lines = append(lines, local("The original run cannot continue after restart.", "다시 시작한 뒤에는 원래 작업을 그대로 이어갈 수 없어요."))
		case r.Reason == turnpolicy.Restarted:
			lines = append(lines, local("Biv restarted, so this work ended where it was.", "Biv가 다시 시작해서 이 작업은 멈춘 자리에서 끝났어요."))
		case r.Outcome == p.RunLimit:
			lines = append(lines, local("Work stopped at its limit.", "한도에 닿아 작업을 멈췄어요."))
		case r.Outcome == p.RunCancelled:
			lines = append(lines, local("The run was stopped.", "작업을 중단했어요."))
		case r.Reason == "bad_request":
			lines = append(lines, local("The service rejected the request.", "서비스가 요청을 거절했어요."))
		default:
			lines = append(lines, local("Work stopped before completion.", "작업을 마치기 전에 멈췄어요."))
		}
		switch r.Impact {
		case "partial_output":
			lines = append(lines, local("The reply was incomplete.", "답변을 끝까지 받지 못했어요."))
		case "effect_unknown":
			lines = append(lines, local("Not all effects could be confirmed.", "일부 작업이 반영됐는지 확인할 수 없어요."))
		}
		if len(r.Changes) > 0 {
			lines = append(lines, local("Recorded changes: ", "기록된 변경: ")+strings.Join(r.Changes, ", "))
		}
		for _, choice := range r.NextChoices {
			switch choice {
			case string(turnpolicy.Continue):
				lines = append(lines, local("Continue the remaining checklist in a new linked turn.", "이 대화에서 새 작업을 시작해 남은 항목을 이어갈 수 있어요."))
			case string(turnpolicy.StartNew):
				lines = append(lines, local("Start the work again in a new turn of this conversation.", "이 대화에서 새 작업으로 다시 시작할 수 있어요."))
			case "inspect_progress":
				lines = append(lines, local("Inspect the recorded progress before trying again.", "다시 시도하기 전에 기록된 진행 상황을 확인해 주세요."))
			case "revise_request":
				lines = append(lines, local("Revise the request before retrying.", "요청을 고친 뒤 다시 시도해 주세요."))
			case "retry_same_route_later":
				lines = append(lines, local("Try the same service again later.", "나중에 같은 서비스로 다시 시도해 주세요."))
			case "return_after_reset":
				lines = append(lines, local("Return after the allowance resets.", "한도가 갱신된 뒤에 다시 시도해 주세요."))
			case "check_sign_in":
				lines = append(lines, local("Check sign-in before retrying.", "로그인 상태를 확인하고 다시 시도해 주세요."))
			}
		}
		r.Report = strings.Join(lines, "\n")
	}
}
