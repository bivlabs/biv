package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/oscommand"
)

type restoreCommand struct {
	out          io.Writer
	registration string
	language     func(context.Context) string
}

const restoreShown = 3

var restoreWords = map[string][2]string{
	"before": {"Stopping Biv for a moment to bring back your backup from %s. Sign-ins aren't in backups.",
		"%s 백업으로 되돌리려고 Biv를 잠깐 멈춰요. 로그인은 백업에 들어 있지 않아요."},
	"done": {"Brought back %d settings, %d memories, %d skill choices and %d conversations.",
		"설정 %d개, 기억 %d개, 스킬 설정 %d개, 대화 %d개를 되돌렸어요."},
	"kept":     {"Kept %d things you changed after the backup: %s.", "백업 뒤에 바꾼 %d가지는 지금 그대로 두었어요: %s."},
	"kept_one": {"Kept %d thing you changed after the backup: %s.", "백업 뒤에 바꾼 %d가지는 지금 그대로 두었어요: %s."},
	"secrets_sign_in": {"Enter %d add-on passwords or keys again, then sign in again.",
		"추가 기능 비밀번호나 키 %d개를 다시 넣고, 다시 로그인해 주세요."},
	"secrets_sign_in_one": {"Enter %d add-on password or key again, then sign in again.",
		"추가 기능 비밀번호나 키 %d개를 다시 넣고, 다시 로그인해 주세요."},
	"sign_in": {"Sign in so Biv can work with your subscription.", "Biv가 구독을 사용할 수 있도록 로그인해요."},
	"damaged": {"This backup changed after Biv made it, so Biv didn't use it. Nothing here changed.",
		"이 백업은 만든 뒤에 바뀌어서 쓰지 않았어요. 이 컴퓨터에서는 아무것도 바뀌지 않았어요."},
	"newer":   {"This backup is from a newer Biv. Update Biv first.", "더 새로운 Biv에서 만든 백업이에요. 먼저 Biv를 업데이트해 주세요."},
	"nothing": {"Everything in this backup is already here.", "백업에 있는 내용이 이미 모두 있어요."},
	"failed": {"Biv couldn't finish. What you had is unchanged. Run the same command again to finish.",
		"끝까지 되돌리지 못했어요. 원래 내용은 그대로예요. 같은 명령을 다시 실행하면 이어서 해요."},
	"busy": {"Biv is working on something right now. Run this again when it's done.",
		"지금 Biv가 작업 중이에요. 끝난 뒤에 백업으로 되돌려 주세요."},
	"before_quiet": {"Bringing back your backup from %s. Sign-ins aren't in backups.", "%s 백업으로 되돌려요. 로그인은 백업에 들어 있지 않아요."},
	"asks_again": {"Biv will ask again before it uses %d sites, apps or add-ons you had allowed.",
		"허락했던 사이트·앱·추가 기능 %d개는 Biv가 쓰기 전에 다시 물어봐요."},
	"asks_again_one": {"Biv will ask again before it uses %d site, app or add-on you had allowed.",
		"허락했던 사이트·앱·추가 기능 %d개는 Biv가 쓰기 전에 다시 물어봐요."},
	"no_room": {"There isn't enough free space on this computer to bring back this backup. Nothing here changed.",
		"이 컴퓨터에 백업으로 되돌릴 빈 공간이 부족해요. 아무것도 바뀌지 않았어요."},
	"secrets":     {"Enter %d add-on passwords or keys again.", "추가 기능 비밀번호나 키 %d개를 다시 넣어 주세요."},
	"secrets_one": {"Enter %d add-on password or key again.", "추가 기능 비밀번호나 키 %d개를 다시 넣어 주세요."},
	"over_fresh": {"These were at their defaults and now have the backup's values: %s.",
		"기본값이던 설정은 백업 값으로 바꿨어요: %s."},
	"kept_removed":     {"%d conversations you removed stay removed.", "지운 대화 %d개는 지운 그대로 두었어요."},
	"kept_removed_one": {"%d conversation you removed stays removed.", "지운 대화 %d개는 지운 그대로 두었어요."},
	"restart_failed": {"Biv didn't start again. What was brought back stays. Run biv setup --repair.",
		"Biv가 다시 켜지지 않았어요. 되돌린 내용은 그대로 있어요. biv setup --repair를 실행해 주세요."},
	"more": {"%s and %d more", "%s 외 %d개"},
}

var restoreLabels = map[string][2]string{
	"user_language": {"language", "언어"}, "roster_default": {"default model", "기본 모델"},
	"roster_slot": {"model choices by task", "작업별 모델"}, "default_effort": {"how hard Biv thinks", "생각하는 정도"},
	"default_plan_switch":  {"moving work to your other subscription", "다른 구독으로 넘기기"},
	"user_picture_setting": {"keeping pictures on this computer", "사진을 이 컴퓨터에 두기"},
	"consent":              {"permission for %s", "%s 사용 허락"}, "ext_trust_records": {"trusting %s", "%s 신뢰"},
	"ext_plugin_selection": {"add-on %s", "추가 기능 %s"}, "ext_spend_limits": {"spending limit for %s", "%s 지출 한도"},
	"conversation_route": {"a conversation's model", "대화별 모델"}, "conversation_effort": {"a conversation's thinking", "대화별 생각하는 정도"},
	"conversation_plan_switch": {"a conversation's subscription switch", "대화별 구독 넘기기"},
	"skills_catalog":           {"skill choices", "스킬 설정"}, "memory": {"what Biv remembers (%s)", "기억한 내용 (%s)"},
	"runs": {"a conversation", "대화"}, "ext": {"add-on settings", "추가 기능 설정"}, "policies": {"work rules", "작업 규칙"},
	"history": {"conversation records", "대화 기록"},
}

func restoreBackup(ctx context.Context, r restoreCommand, args []string) error {
	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	jsonMode := flags.Bool("json", false, "print the full receipt as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 || flags.Arg(0) == "" {
		return errUsage
	}
	file, err := filepath.Abs(flags.Arg(0))
	if err != nil {
		return err
	}
	reg, err := activation.ReadRegistration(r.registration)
	if err != nil {
		return err
	}
	if reg == nil {
		return activation.ErrNotSetUp
	}
	lang := r.language(ctx)
	say := func(line string, a ...any) {
		w := restoreWords[line][0]
		if lang == "ko" {
			w = restoreWords[line][1]
		}
		fmt.Fprintf(r.out, w+"\n", a...)
	}
	check, checkErr := activation.RestoreBackup(ctx, *reg, file, true)
	if kind := restoreRefusal(check, checkErr); kind != "" {
		return restoreRefused(r, check, kind, *jsonMode, checkErr, lang)
	}
	if !*jsonMode {
		say(restoreOpening(check), restoreDay(check.Created))
	}
	receipt, runErr := activation.RestoreBackup(ctx, *reg, file, false)
	if *jsonMode {
		if receipt.State != "" {
			if err := json.NewEncoder(r.out).Encode(receipt); err != nil {
				return err
			}
		}
	} else {
		for _, line := range restoreLines(lang, receipt) {
			say(line.key, line.args...)
		}
	}
	if kind := restoreRefusal(receipt, runErr); kind != "" {
		return &openError{kind: kind, text: restorePick(lang, restoreWords[kind]), cause: errors.Join(runErr, errors.New(kind))}
	}
	return runErr
}

func restoreRefused(r restoreCommand, check activation.RestoreReceipt, kind string, jsonMode bool, cause error, lang string) error {
	if jsonMode && check.State != "" {
		if err := json.NewEncoder(r.out).Encode(check); err != nil {
			return err
		}
	}
	return &openError{kind: kind, text: restorePick(lang, restoreWords[kind]), cause: errors.Join(cause, errors.New(kind))}
}

func restoreOpening(check activation.RestoreReceipt) string {
	if check.Running {
		return "before"
	}
	return "before_quiet"
}

func restoreDay(created string) string {
	t, err := time.Parse(time.RFC3339, created)
	if err != nil {
		return created
	}
	return t.Local().Format(time.DateOnly)
}

func restoreRefusal(receipt activation.RestoreReceipt, err error) string {
	switch {
	case receipt.Reason == "damaged" || receipt.Reason == "newer" || receipt.Reason == "busy" || receipt.Reason == "no_room":
		return receipt.Reason
	case receipt.State == "failed" || err != nil && receipt.State == "":
		return "failed"
	}
	return ""
}

type restoreLine struct {
	key  string
	args []any
}

func restoreLines(lang string, receipt activation.RestoreReceipt) []restoreLine {
	var lines []restoreLine
	add := func(key string, args ...any) { lines = append(lines, restoreLine{key, args}) }
	counted := func(key string, n int) {
		if n == 1 {
			key += "_one"
		}
		add(key, n)
	}
	switch receipt.State {
	case "nothing_to_do":
		add("nothing")
	case "restored":
		c := receipt.Counts
		add("done", c["setting"]["brought_back"], c["memory"]["brought_back"], c["skill"]["brought_back"], c["conversation"]["brought_back"])
		var fresh, kept []activation.RestoreItem
		removed := 0
		for _, item := range receipt.Items {
			switch {
			case item.Outcome == "brought_back" && item.OverFresh:
				fresh = append(fresh, item)
			case item.Outcome == "kept":
				kept = append(kept, item)
			case item.Outcome == "kept_removed":
				removed++
			}
		}
		if len(fresh) > 0 {
			add("over_fresh", restoreList(lang, fresh))
		}
		switch len(kept) {
		case 0:
		case 1:
			add("kept_one", 1, restoreList(lang, kept))
		default:
			add("kept", len(kept), restoreList(lang, kept))
		}
		if removed > 0 {
			counted("kept_removed", removed)
		}
		if n := c["setting"]["asks_again"]; n > 0 {
			counted("asks_again", n)
		}
		switch {
		case receipt.RetypeSecrets > 0 && !receipt.SignedIn:
			counted("secrets_sign_in", receipt.RetypeSecrets)
		case receipt.RetypeSecrets > 0:
			counted("secrets", receipt.RetypeSecrets)
		case !receipt.SignedIn:
			add("sign_in")
		}
	}
	if receipt.Restart == "failed" {
		add("restart_failed")
	}
	return lines
}

func restoreNames(lang string, items []activation.RestoreItem) ([]string, int) {
	var shown []string
	more := 0
	for _, item := range items {
		name := restoreName(lang, item)
		switch {
		case slices.Contains(shown, name):
		case len(shown) == restoreShown:
			more++
		default:
			shown = append(shown, name)
		}
	}
	return shown, more
}

func restoreList(lang string, items []activation.RestoreItem) string {
	shown, more := restoreNames(lang, items)
	list := strings.Join(shown, ", ")
	if more > 0 {
		return fmt.Sprintf(restorePick(lang, restoreWords["more"]), list, more)
	}
	return list
}

func restoreName(lang string, item activation.RestoreItem) string {
	var label, detail string
	switch {
	case item.Kind == "memory":
		label, detail = "memory", item.Key[strings.LastIndex(item.Key, ":")+1:]
	case item.Kind == "conversation" || item.Kind == "history":
		label = map[string]string{"conversation": "runs", "history": "history"}[item.Kind]
	case strings.HasPrefix(item.Key, "ext/"), strings.HasPrefix(item.Key, "policies/"):
		label, _, _ = strings.Cut(item.Key, "/")
	default:
		var keys string
		label, keys, _ = strings.Cut(item.Key, ":")
		detail = keys[strings.LastIndex(keys, "/")+1:]
	}
	words, ok := restoreLabels[label]
	switch {
	case !ok:
		return item.Key
	case strings.Contains(words[0], "%s"):
		return fmt.Sprintf(restorePick(lang, words), detail)
	}
	return restorePick(lang, words)
}

func restorePick(lang string, words [2]string) string {
	if lang == "ko" {
		return words[1]
	}
	return words[0]
}

func newRestoreCommand(out io.Writer, paths localPaths) restoreCommand {
	return restoreCommand{out: out, registration: paths.registration, language: func(ctx context.Context) string {
		return setupLanguage(ctx, runtime.GOOS, oscommand.Output, os.Getenv)
	}}
}
