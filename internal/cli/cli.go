package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/computerhost"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/skillsoff"
)

func terminalPath() *string {
	path := os.Getenv("PATH")
	if !p.ValidExecutionPath(path) {
		return nil
	}
	return &path
}

type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type command struct {
	answerEndpoint   func() (conn.Config, string, error)
	reviewTerminal   func(io.Reader) (io.ReadWriteCloser, error)
	approvalEndpoint func() (approvalEndpoint, error)
	io               Streams
	client           *client.Client
	management       *client.Client
	upkeep           *startUpkeep
	executionPath    *string
	loginStart       loginStartService
	mac              *setupMacPlace
	undo             *setupUndoToolsOnMac
}

type startUpkeep struct {
	once sync.Once
	run  func(context.Context) error
	err  error
}

func (u *startUpkeep) do(ctx context.Context) error {
	if u == nil {
		return nil
	}
	u.once.Do(func() { u.err = u.run(ctx) })
	return u.err
}

var errUsage = errors.New("invalid command; use 'biv help'")

var openScreen = screen.Run

func Run(ctx context.Context, args []string, streams Streams) error {
	return run(ctx, args, streams, nil)
}

func RunWithInterrupt(ctx context.Context, args []string, streams Streams) error {
	return run(ctx, args, streams, ctx.Done())
}

func run(ctx context.Context, args []string, streams Streams, interrupt <-chan struct{}) error {
	if len(args) > 0 && args[0] == "goal-step" {
		if len(args) != 1 {
			return errUsage
		}
		return goalStep(ctx, streams)
	}
	flags := flag.NewFlagSet("biv", flag.ContinueOnError)
	flags.Usage = func() {}
	printMode := flags.Bool("p", false, "run one unattended request")
	jsonMode := flags.Bool("json", false, "print a single receipt")
	streamJSON := flags.Bool("stream-json", false, "with -p, print the run's own notifications one per line, then the receipt")
	var images []string
	flags.Func("image", "with -p, attach a local PNG, JPEG, GIF or WebP picture; repeatable, at most eight", func(path string) error {
		images = append(images, path)
		return nil
	})
	var names printFlags
	flags.StringVar(&names.name, "name", "", "with -p, name the run: at most 120 characters on one line")
	flags.StringVar(&names.cameFrom, "came-from", "", "with -p, say where the run came from, such as cron")
	flags.StringVar(&names.requestID, "request-id", "", "with -p, a stable ID: sending it again starts and renames nothing")
	flags.Func("tools", "with -p, offer only these tools, comma-separated, for this request alone", func(list string) error {
		names.tools, names.toolsSet = append(names.tools, strings.Split(list, ",")...), true
		return nil
	})
	flags.BoolVar(&names.noTools, "no-tools", false, "with -p, offer no tools for this request alone")
	flags.BoolVar(&names.noKeep, "no-keep", false, "with -p, remove the conversation this run starts once it ends; it can be brought back for 7 days")
	socket := flags.String("core-socket", "", "Biv Core Unix socket (default: ~/.biv/core/core.sock)")
	capabilityFile := flags.String("capability-file", "", "private client capability for the explicitly selected core socket")
	managementFile := flags.String("management-capability-file", "", "private management delivery for an explicit core socket")
	session := flags.String("session", "", "open this conversation by its ID")
	continueNewest := flags.Bool("continue", false, "open the newest conversation in this folder (the default; kept for scripts)")
	flags.BoolVar(continueNewest, "c", false, "shorthand for --continue")
	resume := flags.Bool("resume", false, "open the list of past conversations in this folder to pick one")
	flags.BoolVar(resume, "r", false, "shorthand for --resume")
	workspace := flags.String("workspace", "", "explicit core-machine workspace for the screen; disables local Git inspection")
	version := flags.Bool("version", false, "show the local Biv build identity")
	if err := parse(flags, args, streams.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return (command{io: streams}).help()
		}
		return err
	}
	args = flags.Args()
	sessionSet, continueSet, resumeSet, workspaceSet, socketSet, managementSet := false, false, false, false, false, false
	jsonSet := false
	flags.Visit(func(value *flag.Flag) {
		if value.Name == "json" {
			jsonSet = true
		}
		if value.Name == "session" {
			sessionSet = true
		}
		if value.Name == "continue" || value.Name == "c" {
			continueSet = true
		}
		if value.Name == "resume" || value.Name == "r" {
			resumeSet = true
		}
		if value.Name == "workspace" {
			workspaceSet = true
		}
		if value.Name == "core-socket" {
			socketSet = true
		}
		if value.Name == "management-capability-file" {
			managementSet = true
		}
	})
	configShow := len(args) == 2 && args[0] == "config" && args[1] == "show"
	doctor := len(args) > 0 && args[0] == "doctor"
	if *printMode {
		if *version || sessionSet || workspaceSet || managementSet || resumeSet && continueSet ||
			socketSet && (*socket == "" || !filepath.IsAbs(*socket)) || *capabilityFile != "" && (!socketSet || !filepath.IsAbs(*capabilityFile)) ||
			*streamJSON && *jsonMode || len(images) != 0 && resumeSet ||
			resumeSet && (names.name != "" || names.cameFrom != "" || names.toolsSet || names.noTools || names.noKeep) ||
			names.toolsSet && names.noTools ||
			names.requestID != "" && (resumeSet || continueSet || len(images) != 0) {
			return errUsage
		}
		names.cont, names.resume, names.json, names.stream, names.images = *continueNewest, *resume, *jsonMode, *streamJSON, images
		return printCommand(ctx, streams, args, *socket, *capabilityFile, names, interrupt)
	}
	if jsonSet || *streamJSON || len(images) != 0 || names.name != "" || names.cameFrom != "" || names.requestID != "" ||
		names.toolsSet || names.noTools || names.noKeep {
		return errUsage
	}
	if sessionSet && (*session == "" || len(args) != 0 && !configShow) {
		return errUsage
	}
	if continueSet && (sessionSet || len(args) != 0) {
		return errUsage
	}
	if resumeSet && (sessionSet || continueSet || len(args) != 0) {
		return errUsage
	}
	if workspaceSet && (!filepath.IsAbs(*workspace) || len(args) != 0 && !configShow && !doctor) {
		return errUsage
	}
	if *capabilityFile != "" && (!socketSet || !filepath.IsAbs(*capabilityFile)) {
		return errUsage
	}
	if socketSet && *socket == "" || managementSet && (!socketSet || !filepath.IsAbs(*socket) ||
		!filepath.IsAbs(*managementFile) || filepath.Clean(*managementFile) != *managementFile) {
		return errUsage
	}
	if *version {
		if len(args) != 0 || sessionSet || continueSet || resumeSet || workspaceSet {
			return errUsage
		}
		_, err := fmt.Fprintln(streams.Out, "Biv "+protocol.ClientVersion())
		return err
	}
	if len(args) > 0 && args[0] == "help" {
		if len(args) > 2 {
			return errUsage
		}
		return (command{io: streams}).help(args[1:]...)
	}
	if len(args) > 0 && args[0] == "completion" {
		if len(args) != 2 {
			return errUsage
		}
		return (command{io: streams}).completion(args[1])
	}
	if len(args) > 0 && args[0] == "setup" {
		if socketSet || managementSet || *capabilityFile != "" || workspaceSet || sessionSet || continueSet || resumeSet {
			return errUsage
		}
		paths, err := defaultPaths()
		if err != nil {
			return err
		}
		return (command{io: streams}).setup(ctx, args[1:], paths)
	}
	if len(args) > 0 && args[0] == "restore" {
		if socketSet || managementSet || *capabilityFile != "" || workspaceSet || sessionSet || continueSet || resumeSet {
			return errUsage
		}
		paths, err := defaultPaths()
		if err != nil {
			return err
		}
		return restoreBackup(ctx, newRestoreCommand(streams.Out, paths), args[1:])
	}
	if len(args) == 0 && !interactive(streams) {
		return errNoTerminal
	}
	var registrationPath string
	var paths localPaths
	if *socket == "" || !socketSet {
		var err error
		if paths, err = defaultPaths(); err != nil {
			return err
		}
		*socket, registrationPath = paths.socket, paths.registration
	}
	if len(args) > 0 && args[0] == "config" {
		if !configShow {
			return errUsage
		}
		return (command{io: streams}).configShow(*socket, registrationPath, *capabilityFile, *managementFile, *workspace, *session, socketSet, workspaceSet)
	}
	doctorConfig := client.DoctorConfig{
		Socket: *socket, RegistrationPath: registrationPath, CapabilityFile: *capabilityFile,
		Workspace: *workspace, ExplicitSocket: socketSet, RemoteWorkspace: workspaceSet,
	}
	if doctor {
		return (command{io: streams}).doctor(ctx, args[1:], doctorConfig)
	}
	if len(args) == 0 {
		if *session != "" {
			if err := protocol.ValidateID(*session); err != nil {
				return err
			}
		}
		opts := screen.Options{Workspace: *workspace, Thread: p.ThreadID(*session), Resume: *resume, SkillsOff: skillsoff.Options}
		cfg := conn.Config{Socket: *socket, Client: p.ClientInfo{Name: "biv", Version: protocol.ClientVersion()}}
		if !socketSet {
			reg, err := activation.ReadRegistration(registrationPath)
			if err != nil {
				return registrationFault(err, registrationPath)
			}
			if reg == nil || reg.RPCCapabilityFile == "" {
				return activation.ErrNotSetUp
			}
			result, err := activation.Upkeep(ctx, registrationPath, upkeepOptions(paths))
			if err != nil {
				return err
			}
			opts.StartNotes = result.Notes
			if !result.Prepared {
				if err := activation.Prepare(ctx, *reg); err != nil {
					return openFault(err, cfg.Socket)
				}
			}
			cfg.Socket = filepath.Join(reg.Directory, "core-rpc.sock")
			*capabilityFile, *managementFile = reg.RPCCapabilityFile, reg.RPCManagementCapabilityFile
			opts.Learn, opts.Skills = memoryLearner(*reg), packSkills(*reg)
			opts.ExecutionPath = terminalPath()
			if host := computerhost.New(reg.Directory); host != nil {
				opts.Computer = host
				defer host.Close()
			}
		}
		if !workspaceSet {
			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("locate workspace: %w", err)
			}
			opts.Workspace, opts.RedirectedFromHome, err = defaultWorkspace(cwd)
			if err != nil {
				return err
			}
		}
		cfg.Pairing, cfg.Workspace, cfg.DecisionFile = true, filepath.Clean(opts.Workspace), *managementFile
		c, err := conn.Open(ctx, cfg, *capabilityFile, p.AttachParams{})
		if err != nil {
			return openFault(err, cfg.Socket)
		}
		defer c.Close()
		opts.Workspace = filepath.Clean(opts.Workspace)
		opts.Connection, opts.ManagementCapability = c, *managementFile
		return openFault(openScreen(ctx, opts, streams.In, streams.Out), cfg.Socket)
	}
	cmd := command{io: streams, client: client.New(*socket)}
	if managementSet {
		cmd.management = client.NewManagementWithCapability(
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", *socket)
			},
			func(context.Context) (string, error) { return activation.ReadCapability(*managementFile, *socket) })
	}
	if *capabilityFile != "" {
		cmd.client = client.NewWithCapability(
			func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", *socket)
			},
			func(context.Context) (string, error) { return activation.ReadCapability(*capabilityFile, *socket) })
	}
	if !socketSet {
		connection := activation.New(registrationPath, *socket)
		cmd.executionPath = terminalPath()
		keep := func(ctx context.Context) ([]activation.Note, error) {
			result, err := activation.Upkeep(ctx, registrationPath, upkeepOptions(paths))
			if err == nil && result.Prepared {
				err = connection.MarkPrepared(ctx)
			}
			return result.Notes, err
		}
		if args[0] == "run" || args[0] == "plan" && !planShow(args) {
			cmd.upkeep = &startUpkeep{run: func(ctx context.Context) error {
				notes, err := keep(ctx)
				for _, note := range notes {
					fmt.Fprintln(streams.Err, note)
				}
				return err
			}}
		}
		cmd.client = client.NewWithCapability(connection.DialContext, connection.Capability)
		cmd.management = client.NewManagementWithCapability(connection.DialContext, connection.ManagementCapability)
		if args[0] == "auth" {
			configured, err := connection.ManagementConfigured(ctx)
			if err != nil {
				return err
			}
			if !configured {
				cmd.management = nil
			}
		}
	}
	switch args[0] {
	case "auth":
		return cmd.auth(ctx, args[1:])
	case "run":
		return cmd.submit(ctx, args)
	case "attach":
		return cmd.attach(ctx, args[1:])
	case "status":
		return cmd.status(ctx, args[1:])
	case "cancel":
		return cmd.cancel(ctx, args[1:])
	case "steer":
		return cmd.steer(ctx, args[1:])
	case "plan":
		if planShow(args) {
			return cmd.plan(ctx, args[2:])
		}
		return cmd.submit(ctx, args)
	case "review":
		return cmd.review(ctx, args[1:], false)
	case "accept":
		return cmd.review(ctx, args[1:], true)
	case "draft":
		return cmd.draft(ctx, args[1:])
	case "terminal":
		return cmd.terminal(ctx, args[1:])
	case "skills":
		return cmd.skills(ctx, args[1:])
	case "lsp":
		return cmd.lsp(ctx, args[1:])
	case "approvals":
		cmd.approvalEndpoint = func() (approvalEndpoint, error) {
			cfg := conn.Config{Socket: *socket, Client: p.ClientInfo{Name: "biv", Version: protocol.ClientVersion()}, Pairing: true}
			if socketSet {
				return approvalFiles(cfg, *capabilityFile, *managementFile), nil
			}
			reg, err := activation.ReadRegistration(registrationPath)
			if err != nil {
				return approvalEndpoint{}, err
			}
			if reg == nil {
				return approvalEndpoint{}, activation.ErrNotSetUp
			}
			cfg.Socket = filepath.Join(reg.Directory, "core-rpc.sock")
			return approvalFiles(cfg, reg.RPCCapabilityFile, reg.RPCManagementCapabilityFile), nil
		}
		return cmd.approvals(ctx, args[1:])
	case "questions":
		return cmd.questions(ctx, args[1:])
	case "answer":
		if !socketSet {
			cmd.answerEndpoint = func() (conn.Config, string, error) {
				return registeredTask(ctx, registrationPath)
			}
		}
		return cmd.answer(ctx, args[1:])
	case "diagnostics":
		return cmd.diagnostics(ctx, args[1:], func(ctx context.Context) (conn.Config, string, error) {
			return diagnosticsEndpoint(ctx, registrationPath, *socket, *managementFile, socketSet)
		})
	case "reminders":
		return remindersCommand(ctx, cmd, args[1:], func(ctx context.Context) (conn.Config, string, error) {
			if socketSet {
				return taskEndpoint(*socket), *capabilityFile, nil
			}
			return registeredTask(ctx, registrationPath)
		})
	case "secret":
		return cmd.secret(ctx, args[1:])
	case "queue":
		return cmd.queues(ctx, args[1:])
	case "sessions":
		if len(args) > 1 && args[1] == "list" {
			return sessionsList(ctx, streams, args[2:], *socket, *capabilityFile, registrationPath)
		}
		return cmd.sessions(ctx, args[1:])
	case "import":
		return cmd.importSession(ctx, args[1:])
	case "intent":
		return cmd.intents(ctx, args[1:])
	case "goal":
		return cmd.goals(ctx, args[1:])
	case "memory":
		return cmd.memory(ctx, args[1:])
	case "proposals":
		return cmd.proposals(ctx, args[1:])
	case "compare":
		return cmd.compare(ctx, args[1:])
	case "graph":
		return cmd.graphs(ctx, args[1:])
	case "models":
		return cmd.models(ctx, args[1:])
	case "usage", "resources":
		return cmd.observations(ctx, args[0], args[1:])
	default:
		return errUsage
	}
}

func (c command) print(value any) error {
	encoder := json.NewEncoder(c.io.Out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("write JSON output: %w", err)
	}
	return nil
}

func executableSHA() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
