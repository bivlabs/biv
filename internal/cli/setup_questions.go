package cli

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

type setupEnter int

const (
	setupSays setupEnter = iota
	setupEnterNo
	setupEnterYes
	setupSaysDone
	setupSaysStarting
	setupSaysNote
)

type setupLine struct {
	enter  setupEnter
	en, ko string
}

var (
	setupUndoTools = setupLine{setupEnterNo,
		"Undo needs Apple's free Command Line Tools. Open the installer now?\n  y: open installer\n  Enter: skip for now — undo stays off until the tools are installed.\n         Biv will ask again next time you run biv setup. > ",
		"파일을 되돌리려면 Apple의 무료 Command Line Tools가 필요해요.\n지금 설치 창을 열까요?\n  y: 설치 창 열기\n  Enter: 지금은 건너뛰기 — 설치할 때까지 파일을 되돌릴 수 없어요.\n         다음에 biv setup을 실행하면 Biv가 다시 물어봐요. > "}
	setupUndoOff = setupLine{setupSaysNote,
		"Undo is off until Apple's Command Line Tools are installed. Run biv setup --repair to install them.",
		"Apple의 Command Line Tools를 설치해야 파일을 되돌릴 수 있어요. 설치하려면 biv setup --repair를 실행해요."}
	setupUndoInstallFailed = setupLine{setupSaysNote,
		"The installer didn't open. Undo stays off until the tools are installed. Try again with biv setup --repair.",
		"설치 창을 열지 못했어요. 도구를 설치할 때까지 파일을 되돌릴 수 없어요. biv setup --repair로 다시 시도해요."}
	setupUndoInstalling = setupLine{setupSaysNote,
		"Finish installing Apple's tools to turn on undo. Then run biv setup --repair to check.",
		"Apple 도구 설치를 마치면 파일을 되돌릴 수 있어요. 그런 다음 biv setup --repair로 확인해요."}
	setupChatGPTSignIn = setupLine{setupEnterYes,
		"Sign in to ChatGPT in your browser now?\n  Enter: sign in (recommended) · n: later > ",
		"지금 브라우저에서 ChatGPT에 로그인할까요?\n  Enter: 로그인 (추천) · n: 나중에 > "}
	setupSignInOpened = setupLine{setupSays,
		"The sign-in page opened in your browser.",
		"브라우저에서 로그인 페이지를 열었어요."}
	setupSignInPage = setupLine{setupSays,
		"Open this page to sign in:",
		"이 페이지를 열어 로그인해 주세요:"}
	setupClaudeCodeTerms = setupLine{setupEnterNo,
		"Accept these terms and connect Claude through Claude Code?\n  y: accept and connect · Enter: skip > ",
		"약관에 동의하고 Claude Code로 Claude를 연결할까요?\n  y: 동의하고 연결 · Enter: 건너뛰기 > "}
	setupClaudeCodeSignIn = setupLine{setupEnterYes,
		"Sign in to Claude Code now?\n  Enter: sign in (recommended) · n: later > ",
		"지금 Claude Code에 로그인할까요?\n  Enter: 로그인 (추천) · n: 나중에 > "}
)

var (
	talkTitleLine         = setupLine{setupSays, "Biv · Setup", "Biv · 준비"}
	setupCoreRunning      = setupLine{setupSaysDone, "Biv Core is running", "Biv Core를 켜고 연결했어요"}
	setupSkillsRegistered = setupLine{setupSaysDone, "Built-in skills registered", "기본 스킬을 등록했어요"}
	setupGitReady         = setupLine{setupSaysDone, "Git is ready for undo", "되돌리기에 쓸 Git을 확인했어요"}
	setupAppsChecked      = setupLine{setupSaysDone, "Checked that Biv can use apps on this computer", "이 컴퓨터의 앱을 쓸 수 있는지 확인했어요"}
	setupDepsFetching     = setupLine{setupSaysStarting, "Downloading the browser and tool runners…", "브라우저와 실행 도구를 받는 중이에요…"}
	setupDepsDownloaded   = setupLine{setupSaysDone, "Browser and tool runners downloaded", "브라우저와 실행 도구를 받았어요"}
	setupDepsHere         = setupLine{setupSaysDone, "Browser and tool runners are already here", "브라우저와 실행 도구는 이미 있어요"}
	setupPythonFetching   = setupLine{setupSaysStarting, "Downloading Python %s for calculations (~%s MB)…",
		"계산에 쓸 Python %s(약 %s MB)를 받는 중이에요…"}
	setupPythonReady = setupLine{setupSaysDone, "Python %s is ready for calculations", "계산에 쓸 Python %s 준비를 마쳤어요"}
	setupHintsAdded  = setupLine{setupSaysDone, "Added Tab completion for biv to %s\nWorks in new terminal windows",
		"%s에 biv 자동 완성을 넣었어요\n새 터미널 창부터 Tab으로 쓸 수 있어요"}
	setupHintsUnsupported = setupLine{setupSaysNote, "Didn't set up Tab completion for this shell", "이 셸에서는 biv 자동 완성을 설정하지 않았어요"}
	setupHintsLeft        = setupLine{setupSaysNote, "Left %s as it is (no Tab completion added)", "%s 파일은 그대로 두어 자동 완성을 넣지 않았어요"}
	setupLoginStartOn     = setupLine{setupSaysDone, "Starts when you log in (reminders run if window closes)\nTurn off: biv setup --login-start off",
		"이 컴퓨터에 로그인하면 Biv가 함께 켜져요\n창을 닫아도 알림 실행 · 끄기: biv setup --login-start off"}
	setupLoginStartOff = setupLine{setupSaysDone, "Biv no longer starts when you log in\nTurn back on: biv setup --login-start on",
		"이 컴퓨터에 로그인해도 Biv가 켜지지 않아요\n다시 켜기: biv setup --login-start on"}
)

func setupSay(lang string, line setupLine) string {
	if lang == "ko" {
		return line.ko
	}
	return line.en
}

func setupAsk(out io.Writer, in *bufio.Reader, lang string, question setupLine) bool {
	fmt.Fprint(out, setupSay(lang, question))
	answer, err := in.ReadString('\n')
	if err != nil && answer == "" {
		fmt.Fprintln(out)
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "":
		return question.enter == setupEnterYes
	case "y", "yes":
		return true
	}
	return false
}
