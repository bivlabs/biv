package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/computerhost"
)

type setupMacPlace struct {
	program string
	starter computerhost.Starter
	anyCore bool
}

func thisMac() setupMacPlace {
	return setupMacPlace{program: computerhost.Path(), starter: computerhost.System()}
}

var computerWords = map[string][2]string{
	"unavailable": {"Biv can't use this Mac yet. Part of Biv changed after it was installed.",
		"아직 Biv가 이 컴퓨터를 사용할 수 없어요. 설치한 뒤에 바뀐 부분이 있어요."},
	"unresponsive": {"Biv can't use this Mac yet. Part of Biv didn't answer when setup checked it.",
		"아직 Biv가 이 컴퓨터를 사용할 수 없어요. 확인할 때 Biv 일부가 응답하지 않았어요."},
	"mismatched": {"Biv can't use this Mac yet. It's set up with a copy of Biv from another folder.",
		"아직 Biv가 이 컴퓨터를 사용할 수 없어요. 다른 폴더에 있는 Biv와 연결돼 있어요."},
	"unsupported": {"Biv can't use this Mac from this terminal. Open Biv in a terminal app on this Mac instead.",
		"이 터미널에서는 Biv가 이 컴퓨터를 사용할 수 없어요. 이 컴퓨터의 터미널 앱에서 Biv를 열면 돼요."},
}

func setupComputer(env setupEnv) error {
	state := computerState(env.ctx, env.mac, env.release.Computer, env.reg.Executable)
	repair := env.release.installStep()
	switch state {
	case "unsupported":
		repair = "open_mac_terminal"
	case "unresponsive":
		repair = "biv setup --repair"
	case "mismatched":
		dir := ""
		if env.reg.Directory != env.paths.bivCore {
			dir = env.reg.Directory
		}
		repair = setupAgain("", dir)
	}
	env.report.set("computer", state, repair)
	switch state {
	case "ready":
		return talkTell(env.talk, setupAppsChecked)
	case "unsupported":
		return nil
	}
	return errSetupDependencies
}

func computerState(ctx context.Context, mac setupMacPlace, pin, core string) string {
	if mac.starter == nil {
		return "unsupported"
	}
	info, err := os.Lstat(mac.program)
	switch {
	case mac.program == "" || errors.Is(err, fs.ErrNotExist):
		return "missing"
	case err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0:
		return "unavailable"
	}
	if pin != "" {
		if digest, err := activation.ExecutableDigest(mac.program); err != nil || digest != pin {
			return "unavailable"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	where, err := computerhost.Placement(ctx, mac.starter, mac.program)
	if err != nil {
		return "unresponsive"
	}
	pair := ""
	if !mac.anyCore {
		pair = computerPair(mac.program, core)
	}
	switch {
	case where.CoreBeside != nil && !*where.CoreBeside:
		return "missing"
	case pair != "":
		return pair
	case where.Placement != "ok":
		return "unsupported"
	}
	return "ready"
}

func computerPair(program, core string) string {
	self, err := filepath.EvalSymlinks(program)
	if err != nil {
		return "mismatched"
	}
	beside, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(self), "biv-core"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "missing"
	case err != nil:
		return "mismatched"
	}
	if actual, err := filepath.EvalSymlinks(core); err != nil || actual != beside {
		return "mismatched"
	}
	return ""
}
