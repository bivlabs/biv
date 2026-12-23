package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/bivhome"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/oscommand"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/signin"
	"github.com/bivlabs/biv/skills"
)

var errSetupNeedsBivCore = errors.New("biv setup needs Biv Core")

type localPaths struct {
	config       string
	registration string
	socket       string
	bivCore      string
}

func defaultPaths() (localPaths, error) {
	settings, err := bivhome.Settings()
	if err != nil {
		return localPaths{}, err
	}
	core, err := bivhome.Core()
	if err != nil {
		return localPaths{}, err
	}
	return localPaths{config: settings, registration: filepath.Join(settings, "runtime.json"),
		socket: filepath.Join(core, "core.sock"), bivCore: core}, nil
}

func realFolder(dir string, mode os.FileMode) (string, error) {
	if err := os.MkdirAll(dir, mode); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

func packFolder() (string, error) {
	dir, err := bivhome.Skills()
	if err != nil {
		return "", err
	}
	return realFolder(dir, 0o755)
}

func findBivCore(explicit string) (string, error) {
	if explicit != "" {
		path, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return "", fmt.Errorf("%s is not an executable", path)
		}
		return path, nil
	}
	if self, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(self), "biv-core")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	found, err := exec.LookPath("biv-core")
	if err != nil {
		return "", err
	}
	return filepath.Abs(found)
}

func (c command) setup(ctx context.Context, args []string, paths localPaths) error {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	explicit := flags.String("biv-core", "", "Biv Core executable (default: next to biv, then PATH)")
	dataDir := flags.String("data-dir", paths.bivCore, "Biv Core data folder")
	noInput := flags.Bool("no-input", false, "connect only and ask nothing")
	jsonMode := flags.Bool("json", false, "report component readiness without opening the screen")
	repair := flags.Bool("repair", false, "restore missing parts of this installation")
	signInOnly := flags.Bool("sign-in", false, "finish connecting a subscription")
	loginStart := flags.String("login-start", "", "on or off: whether Biv starts when you log in")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *repair && *signInOnly || !filepath.IsAbs(*dataDir) || filepath.Clean(*dataDir) != *dataDir ||
		*loginStart != "" && *loginStart != "on" && *loginStart != "off" {
		return errUsage
	}
	config, err := realFolder(paths.config, 0o700)
	if err != nil {
		return fmt.Errorf("create the Biv configuration folder: %w", err)
	}
	paths.config, paths.registration = config, filepath.Join(config, "runtime.json")
	report := newSetupReceipt()
	lang := setupLanguage(ctx, runtime.GOOS, oscommand.Output, os.Getenv)
	talk := newSetupTalk(c.io.Out, lang, *jsonMode)
	if os.Getenv(talkFromInstaller) == "" {
		if err := talkTitle(talk); err != nil {
			return err
		}
	}
	release, err := localSetupRelease(config)
	if err != nil {
		return err
	}
	if release.Source != "" {
		digest, err := activation.ExecutableDigest(filepath.Join(release.Directory, "biv"))
		video, videoErr := activation.ExecutableDigest(filepath.Join(release.Directory, "biv-video"))
		if err != nil || digest != release.Biv || videoErr != nil || video != release.Video {
			report.set("biv", "unavailable", release.installStep())
			return c.finishSetup(ctx, talk, report, false, errSetupDependencies)
		}
	}
	report.set("biv", "ready", "")
	dataArg := ""
	if *dataDir != paths.bivCore {
		dataArg = *dataDir
	}
	retry := setupAgain(*explicit, dataArg)
	allowUndoOffer := !*signInOnly && *loginStart == "" && os.Getenv(talkFromInstaller) == ""
	if *repair || *signInOnly {
		reg, err := activation.ReadRegistration(paths.registration)
		if err != nil {
			return err
		}
		if reg != nil && (dataArg == "" || reg.Directory == dataArg) && (*explicit == "" || reg.Executable == *explicit) {
			observed, err := activation.ExecutableDigest(reg.Executable)
			if err != nil || observed != reg.SHA256 {
				report.set("biv-core", "unavailable", release.installStep())
				return c.finishSetup(ctx, talk, report, false, errSetupNeedsBivCore)
			}
			report.set("biv-core", "ready", "")
			if err := activation.Prepare(ctx, *reg); err != nil {
				report.set("biv-core", "unavailable", retry)
				return c.finishSetup(ctx, talk, report, false, err)
			}
			return c.setupComponents(ctx, paths, *reg, release, report, talk,
				!*jsonMode && !*noInput && interactive(c.io), *signInOnly, true, allowUndoOffer, *loginStart)
		}
	}
	selected := *explicit
	if selected == "" && release.Directory != "" {
		selected = filepath.Join(release.Directory, "biv-core")
	}
	bivCore, err := findBivCore(selected)
	if err != nil {
		report.set("biv-core", "missing", release.installStep())
		return c.finishSetup(ctx, talk, report, false, errSetupNeedsBivCore)
	}
	if release.Source != "" && bivCore == filepath.Join(release.Directory, "biv-core") {
		if hash, err := activation.ExecutableDigest(bivCore); err != nil || hash != release.Core {
			report.set("biv-core", "unavailable", release.installStep())
			return c.finishSetup(ctx, talk, report, false, errSetupNeedsBivCore)
		}
	}
	folder, err := packFolder()
	if err != nil {
		return err
	}
	pack, err := skills.Unpack(folder)
	if err != nil {
		return fmt.Errorf("unpack the skill pack: %w", err)
	}
	plan := activation.SetupPlan{BivCore: bivCore, DataDir: *dataDir, RegistrationPath: paths.registration,
		CapabilityFile: filepath.Join(paths.config, "client.json"), ManagementCapabilityFile: filepath.Join(paths.config, "management.json"),
		RPCCapabilityFile: filepath.Join(paths.config, "rpc-client.json"), RPCManagementCapabilityFile: filepath.Join(paths.config, "rpc-management.json"),
		SkillPack: pack, InitialLanguage: lang}
	if self, err := os.Executable(); err == nil {
		if digest, err := executableSHA(); err == nil {
			plan.Biv, plan.BivSHA256 = self, digest
		}
	}
	if previous, err := activation.ReadRegistration(paths.registration); err == nil && previous != nil &&
		previous.Directory == *dataDir && previous.BivSHA256 != "" && previous.BivSHA256 == plan.BivSHA256 {
		plan.Biv = ""
	}
	result, err := activation.Setup(ctx, plan)
	if err != nil {
		step := retry
		if errors.Is(err, activation.ErrSetupUnsupported) {
			step, err = release.installStep(), errSetupNeedsBivCore
		}
		report.set("biv-core", "unavailable", step)
		report.Details["biv-core"] = err.Error()
		return c.finishSetup(ctx, talk, report, false, err)
	}
	report.set("biv-core", "ready", "")
	return c.setupComponents(ctx, paths, result.Registration, release, report, talk,
		!*jsonMode && !*noInput && interactive(c.io), false, false, allowUndoOffer, *loginStart)
}

func (c command) setupComponents(ctx context.Context, paths localPaths, reg activation.Registration, release setupRelease,
	report setupReceipt, talk *setupTalk, ask, signInOnly, repairing, allowUndoOffer bool, loginStart string) error {
	connection := activation.New(paths.registration, paths.socket)
	if err := connection.MarkPrepared(ctx); err != nil {
		return err
	}
	task := client.NewWithCapability(connection.DialContext, connection.Capability)
	manage := client.NewManagementWithCapability(connection.DialContext, connection.ManagementCapability)
	if _, err := task.Features(ctx); err != nil {
		report.set("biv-core", "unavailable", setupAgain(reg.Executable, reg.Directory))
		report.Details["connection"] = err.Error()
		return c.finishSetup(ctx, talk, report, false, err)
	}
	_ = talkTell(talk, setupCoreRunning)
	in := bufio.NewReader(c.in())
	if !repairing {
		removed := replaceOldPacks(ctx, manage, reg.SkillPack)
		report.Details["replaced_packs"] = strings.Join(removed, "\n")
		_ = talkTell(talk, setupSkillsRegistered)
	}
	tools := c.undo
	if tools == nil {
		tools = &setupUndoToolsOnMac{detectGit, func(ctx context.Context) error {
			return exec.CommandContext(ctx, "/usr/bin/xcode-select", "--install").Run()
		}}
	}
	setupUndo(ctx, &report, talk, ask && allowUndoOffer, in, *tools)
	accountAsk := ask && (!repairing || signInOnly)
	chatgpt := c.setupChatGPT(ctx, manage, talk, accountAsk, in)
	claude := c.setupClaudeCode(ctx, manage, talk, accountAsk, in)
	report.Details["chatgpt"], report.Details["claude"] = chatgpt, claude
	if !repairing || signInOnly {
		report.Details["slots"] = setupModelSlots(ctx, task)
	}
	tellOldClaudeCode(ctx, talk, task, manage)
	env := setupEnv{ctx: ctx, reg: reg, release: release, signInOnly: signInOnly, talk: talk, report: &report, paths: paths}
	if c.mac != nil {
		env.mac = *c.mac
	} else {
		env.mac = thisMac()
	}
	fetchErr := runSetupSteps(env)
	signIn := "missing"
	if chatgpt == "ready" || claude == "ready" {
		signIn = "ready"
	} else if chatgpt == "unchecked" || claude == "unchecked" {
		signIn = "unchecked"
	}
	signInStep := "biv setup --sign-in"
	if signIn == "unchecked" {
		signInStep = setupAgain(reg.Executable, reg.Directory)
		fetchErr = errors.Join(fetchErr, errSetupDependencies)
	}
	report.set("sign-in", signIn, signInStep)
	if ask && signIn != "ready" && fetchErr == nil {
		fetchErr = errSetupDependencies
	}
	loginStartSetup(ctx, talk, c.loginStart, paths, reg, loginStart, report)
	return c.finishSetup(ctx, talk, report, ask, fetchErr)
}

func detectGit(ctx context.Context) (available, offer bool) {
	bin, err := exec.LookPath("git")
	if runtime.GOOS == "darwin" {
		real, _ := filepath.EvalSymlinks(bin)
		if err != nil || real == "/usr/bin/git" {
			out, err := exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p").Output()
			if err != nil {
				return false, true
			}
			bin = filepath.Join(strings.TrimSpace(string(out)), "usr", "bin", "git")
		}
	}
	return bin != "" && exec.CommandContext(ctx, bin, "--version").Run() == nil, false
}

type setupUndoToolsOnMac struct {
	detect  func(context.Context) (available, offer bool)
	install func(context.Context) error
}

func setupUndo(ctx context.Context, report *setupReceipt, talk *setupTalk, ask bool, in *bufio.Reader, tools setupUndoToolsOnMac) {
	available, offer := tools.detect(ctx)
	if available {
		report.set("undo", "ready", "")
		_ = talkTell(talk, setupGitReady)
		return
	}
	row := setupComponent{State: "missing", Reason: "git_missing", Repair: "biv setup --repair"}
	if offer {
		row.Reason = "apple_tools_missing"
	}
	report.Components["undo"] = row
	if !ask || !offer {
		return
	}
	line := setupUndoOff
	if talkAsk(talk, in, setupUndoTools) {
		if err := tools.install(ctx); err != nil {
			line = setupUndoInstallFailed
		} else {
			row.Reason = "apple_tools_installing"
			report.Components["undo"] = row
			line = setupUndoInstalling
		}
	}
	_ = talkTell(talk, line)
}

func (c command) in() io.Reader {
	if c.io.In == nil {
		return os.Stdin
	}
	return c.io.In
}

func replaceOldPacks(ctx context.Context, manage *client.Client, current string) []string {
	roots, err := manage.SkillPacks(ctx)
	if err != nil {
		return nil
	}
	var removed []string
	for _, root := range roots {
		if root == current {
			continue
		}
		if only, err := skills.Only(root); err != nil || !only {
			continue
		}
		if _, err := manage.ChangeSkillPack(ctx, "remove", root); err == nil {
			removed = append(removed, root)
		}
	}
	return removed
}

func (c command) setupChatGPT(ctx context.Context, manage *client.Client, talk *setupTalk, ask bool, in *bufio.Reader) string {
	entries, err := manage.AuthStatus(ctx)
	if err != nil {
		return "unchecked"
	}
	i := slices.IndexFunc(entries, func(e protocol.AuthEntry) bool { return e.Provider == "openai" && e.Mode == "oauth" })
	switch {
	case i < 0:
		return "unavailable"
	case entries[i].Configured && entries[i].AuthState != "reauth_required" && entries[i].AuthState != "recovery_required":
		return "ready"
	case !ask:
		return "missing"
	case !talkAsk(talk, in, setupChatGPTSignIn):
		return "missing"
	}
	info, err := manage.StartLogin(ctx, protocol.LoginStart{Provider: "openai", RequestID: strings.ToLower(rand.Text()),
		ExpectedAuthRevision: entries[i].Revision})
	if err != nil {
		return "unavailable"
	}
	if info.Browser == "opened" {
		fmt.Fprintln(c.io.Out, setupSay(talk.lang, setupSignInOpened))
	} else if info.AuthorizationURL != "" {
		fmt.Fprintln(c.io.Out, setupSay(talk.lang, setupSignInPage), info.AuthorizationURL)
	}
	if !info.Terminal() {
		_ = manage.LoginEvents(ctx, info.LoginID, info.Sequence, func(event protocol.LoginEvent) error {
			info = event.Info
			return nil
		})
	}
	if info.State == "completed" {
		return "ready"
	}
	return "missing"
}

func (c command) setupClaudeCode(ctx context.Context, manage *client.Client, talk *setupTalk, ask bool, in *bufio.Reader) string {
	status, err := manage.ClaudeCode(ctx)
	if err != nil {
		return "unchecked"
	}
	if !status.Installed && claudeCodeHere() == "" {
		if status.InstallURL != "" {
			_ = talkTell(talk, claudeCodeMissing, status.InstallURL)
		}
		return "unavailable"
	}
	if !status.Enabled || !status.Installed {
		if !ask {
			return "off"
		}
		talkQuestions(talk)
		fmt.Fprintln(c.io.Out, status.TermsNotice)
		if status.TermsURL != "" {
			fmt.Fprintln(c.io.Out, status.TermsURL)
		}
		if !talkAsk(talk, in, setupClaudeCodeTerms) {
			return "off"
		}
		if status, err = turnClaudeCodeOn(ctx, manage); err != nil {
			return "unavailable"
		}
	}
	if !status.SignedIn && ask && talkAsk(talk, in, setupClaudeCodeSignIn) {
		if argv, env, err := status.SignInProgram(); err == nil {
			if program, err := signin.New(argv, env); err == nil {
				program.SetStdin(c.in())
				program.SetStdout(c.io.Out)
				program.SetStderr(c.io.Err)
				_ = program.Run()
			}
		}
		if again, err := manage.ClaudeCode(ctx); err == nil {
			status = again
		}
	}
	if status.SignedIn {
		return "ready"
	}
	return "missing"
}

func setupModelSlots(ctx context.Context, task *client.Client) string {
	slots, err := task.ModelSlots(ctx)
	switch {
	case err != nil:
		return "unchecked"
	case len(slots) > 0:
		return "retained"
	}
	recommended := protocol.RecommendedModelSlots()
	if _, err := task.SetModelSlots(ctx, recommended); err != nil {
		return "refused"
	}
	return "configured"
}
