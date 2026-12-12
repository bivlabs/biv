package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ActionTarget struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Count int    `json:"count,omitempty"`
}

type Action struct {
	Class   string         `json:"class"`
	Summary string         `json:"summary"`
	Targets []ActionTarget `json:"targets,omitempty"`
	Sends   bool           `json:"sends,omitempty"`
}

func (a Action) Dangerous() bool { return dangerousClasses[a.Class] }

var dangerousClasses = map[string]bool{"delete_recursive": true, "delete_outside": true, "overwrite_outside": true,
	"git_push": true, "publish": true, "deploy": true, "permissions_outside": true, "download_to_shell": true,
	"shell_startup": true, "scheduled_job": true, "credential_access": true, "discard_changes": true, "remote_write": true, "mcp_destructive": true, "computer_irreversible": true, "browser_irreversible": true, SpendLimitRaise: true, ConversationDelete: true, PicturesSend: true}

const (
	maxCountedFiles = 10000
	maxGlobMatches  = 64
	maxNotes        = 16
	maxSummary      = 120
	gitQueryTimeout = 2 * time.Second
)

type Assessment struct {
	Actions []Action
	basis   []string
}

type Danger struct {
	Action
	More int `json:"more,omitempty"`
}

func (a Assessment) Danger() *Danger {
	var danger *Danger
	for _, action := range a.Actions {
		switch {
		case !action.Dangerous():
		case danger == nil:
			danger = &Danger{Action: action}
		default:
			danger.More++
		}
	}
	return danger
}

func (a Assessment) Same(b Assessment) bool {
	return slices.Equal(a.shape(), b.shape()) && slices.Equal(a.basis, b.basis)
}

func (a Assessment) shape() []string {
	var shape []string
	for _, action := range a.Actions {
		if !action.Dangerous() {
			continue
		}
		key := action.Class
		for _, target := range action.Targets {
			if target.Kind != "commits" {
				key += "\x00" + target.Kind + "=" + target.Value
			}
		}
		shape = append(shape, key)
	}
	return shape
}

func (e Executor) Assess(ctx context.Context, call provider.ToolCall) Assessment {
	home, _ := os.UserHomeDir()
	return e.assess(ctx, call, home, temporaryFolders())
}

func (e Executor) assess(ctx context.Context, call provider.ToolCall, home string, temp []string) Assessment {
	if home != "" {
		home = resolved(home)
	}
	c := &classifier{ctx: ctx, executor: e, home: home, temp: temp, workspace: resolved(e.Workspace)}
	c.dir = c.workspace
	c.fact("workspace", c.workspace, identity(c.workspace))
	switch call.Name {
	case "run_command", "process_start":
		var args struct {
			Argv []string `json:"argv"`
			Keep bool     `json:"keep"`
		}
		if json.Unmarshal(call.Arguments, &args) != nil || len(args.Argv) == 0 || e.blocked(args.Argv) != nil {
			return Assessment{}
		}
		c.command(args.Argv, false)
		if call.Name == "process_start" && args.Keep {
			c.add(Action{Class: "keep_process", Summary: "Keep " + filepath.Base(args.Argv[0]) + " running after this work ends"})
		}
	case "process_input":
		var args struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		if json.Unmarshal(call.Arguments, &args) != nil || e.Processes == nil {
			return Assessment{}
		}
		record, _, err := e.Processes.Status(args.ID)
		if err != nil || record.Owner.SessionID != e.ProcessOwner.SessionID || !shellInput(record.Request.Argv) ||
			e.blockedInput(record.Request.Argv, args.Text) != nil {
			return Assessment{}
		}
		c.script(args.Text)
	case "read_file", "list_files", "search", "route_map", "write_file", "edit_file", "append_file":
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(call.Arguments, &args) != nil || e.refuseProtected(cmp.Or(args.Path, ".")) != nil {
			return Assessment{}
		}
		path := filepath.Join(c.workspace, filepath.FromSlash(cmp.Or(args.Path, ".")))
		switch call.Name {
		case "write_file", "edit_file", "append_file":
			c.written(path)
		case "search":
			c.searched(path)
		default:
			c.read(path)
		}
	default:
		return Assessment{}
	}
	return c.result()
}

type classifier struct {
	ctx       context.Context
	executor  Executor
	home      string
	workspace string
	temp      []string
	dir       string
	actions   []Action
	notes     int
	aliases   int
	network   bool
	facts     []string
}

func temporaryFolders() []string {
	var folders []string
	for _, dir := range []string{os.TempDir(), "/tmp", "/var/tmp"} {
		if real := resolved(dir); !slices.Contains(folders, real) {
			folders = append(folders, real)
		}
	}
	return folders
}

func (c *classifier) result() Assessment {
	for i := range c.actions {
		c.actions[i].Sends = c.actions[i].Class == "credential_access" && c.network
	}
	slices.SortStableFunc(c.actions, func(a, b Action) int {
		switch {
		case a.Dangerous() == b.Dangerous():
			return 0
		case a.Dangerous():
			return -1
		}
		return 1
	})
	slices.Sort(c.facts)
	return Assessment{Actions: c.actions, basis: c.facts}
}

func clip(summary string) string {
	if utf8.RuneCountInString(summary) <= maxSummary {
		return summary
	}
	return string([]rune(summary)[:maxSummary-3]) + "..."
}

func (c *classifier) add(action Action) {
	action.Summary = clip(action.Summary)
	if slices.ContainsFunc(c.actions, func(a Action) bool { return a.Class == action.Class && a.Summary == action.Summary }) ||
		!action.Dangerous() && c.notes >= maxNotes {
		return
	}
	if !action.Dangerous() {
		c.notes++
	}
	c.actions = append(c.actions, action)
}

func (c *classifier) opaque(summary string) { c.add(Action{Class: "opaque", Summary: summary}) }

func (c *classifier) fact(kind, subject, value string) {
	c.facts = append(c.facts, kind+" "+subject+" "+value)
}

func (c *classifier) identify(path string) { c.fact("path", resolved(path), identity(path)) }

func identity(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return "missing"
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%s", stat.Dev, stat.Ino, info.Mode().Type())
	}
	return info.Mode().Type().String()
}

func (c *classifier) executable(name string) string {
	if strings.ContainsRune(name, '/') {
		return identity(c.resolve(name))
	}
	return execenv.Resolve(c.executor.Workspace, *execenv.Snapshot(c.executor.ExecutionPath), name).Executable
}

func (c *classifier) guard() commandGuard { return commandGuard{home: c.home, workspace: c.dir} }

func (c *classifier) resolve(word string) string { return c.guard().resolve(word) }

func (c *classifier) expanded(words []string) []string {
	g, out := c.guard(), make([]string, len(words))
	for i, word := range words {
		out[i] = g.expand(word)
	}
	return out
}

func (c *classifier) inside(path string) bool { return within(resolved(path), c.workspace) }

func (c *classifier) temporary(path string) bool {
	real := resolved(path)
	return slices.ContainsFunc(c.temp, func(dir string) bool { return within(real, dir) })
}

func (c *classifier) display(path string) string {
	real := resolved(path)
	holdsHome := c.home != "" && within(c.home, c.workspace)
	switch {
	case !holdsHome && real == c.workspace:
		return "."
	case !holdsHome && within(real, c.workspace):
		return real[len(c.workspace)+1:]
	case c.home != "" && within(real, c.home):
		return "~" + real[len(c.home):]
	}
	return real
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func names(targets []ActionTarget) string {
	if len(targets) == 1 {
		return targets[0].Value
	}
	return fmt.Sprintf("%s and %d more", targets[0].Value, len(targets)-1)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fileCount(n) + " " + word + "s"
}

func fileCount(n int) string {
	plus := ""
	if n >= maxCountedFiles {
		n, plus = maxCountedFiles, "+"
	}
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s + plus
}

func operandAt(ops []string, i int) string {
	if i >= 0 && i < len(ops) {
		return ops[i]
	}
	return ""
}

func hasArg(args []string, names ...string) bool {
	return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(names, arg) })
}

func flagValue(args []string, names ...string) string {
	for i, arg := range args {
		for _, name := range names {
			if arg == name && i+1 < len(args) {
				return args[i+1]
			}
			if value, ok := strings.CutPrefix(arg, name+"="); ok && strings.HasPrefix(name, "--") {
				return value
			}
		}
	}
	return ""
}

func dryRun(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--dry-run" || strings.HasPrefix(arg, "--dry-run=") && arg != "--dry-run=none"
	})
}

var credentialPaths = []string{".ssh", ".gnupg", ".netrc", ".aws/credentials", ".config/gh/hosts.yml",
	".docker/config.json", ".git-credentials", ".pypirc", ".npmrc", "Library/Keychains"}

var startupFiles = []string{".zshrc", ".zprofile", ".zshenv", ".bashrc", ".bash_profile", ".profile", ".config/fish/config.fish"}

var generatedFolders = map[string]bool{"node_modules": true, "dist": true, "build": true, "target": true, ".venv": true,
	"__pycache__": true, ".next": true, ".cache": true, "coverage": true}

func (c *classifier) under(relative ...string) []string {
	if c.home == "" {
		return nil
	}
	paths := make([]string, len(relative))
	for i, name := range relative {
		paths[i] = filepath.Join(c.home, filepath.FromSlash(name))
	}
	return paths
}

func (c *classifier) secretFile(path string) bool {
	real := resolved(path)
	return slices.ContainsFunc(c.under(credentialPaths...), func(secret string) bool { return within(real, secret) })
}

func (c *classifier) startupFile(path string) bool {
	return slices.Contains(c.under(startupFiles...), resolved(path))
}

func (c *classifier) jobFile(path string) bool {
	real := resolved(path)
	return slices.ContainsFunc(append(c.under("Library/LaunchAgents"), "/Library/LaunchAgents", "/Library/LaunchDaemons"),
		func(folder string) bool { return within(real, folder) })
}

func (c *classifier) written(path string) {
	real := resolved(path)
	shown := c.display(real)
	target := []ActionTarget{{Kind: "path", Value: shown}}
	switch {
	case c.startupFile(real):
		c.identify(real)
		c.add(Action{Class: "shell_startup", Summary: "Change the shell startup file " + shown, Targets: target})
	case c.jobFile(real):
		c.identify(real)
		c.add(Action{Class: "scheduled_job", Summary: "Change the scheduled job " + shown, Targets: target})
	case c.secretFile(real):
		c.identify(real)
		c.add(Action{Class: "credential_access", Summary: "Change the secret file " + shown, Targets: target})
	case c.inside(real) || c.temporary(real) || strings.HasPrefix(real, "/dev/"):
	case exists(real):
		c.identify(real)
		c.add(Action{Class: "overwrite_outside", Summary: "Overwrite " + shown + " outside the workspace", Targets: target})
	default:
		c.add(Action{Class: "write_outside", Summary: "Write the new file " + shown + " outside the workspace", Targets: target})
	}
}

func (c *classifier) read(path string) {
	if c.secretFile(path) {
		shown := c.display(path)
		c.identify(path)
		c.add(Action{Class: "credential_access", Summary: "Read the secret file " + shown, Targets: []ActionTarget{{Kind: "path", Value: shown}}})
	}
}

func (c *classifier) searched(root string) {
	if c.secretFile(root) {
		c.read(root)
		return
	}
	real := resolved(root)
	var targets []ActionTarget
	for _, secret := range c.under(credentialPaths...) {
		if within(secret, real) && exists(secret) {
			c.identify(secret)
			targets = append(targets, ActionTarget{Kind: "path", Value: c.display(secret)})
		}
	}
	if len(targets) > 0 {
		c.add(Action{Class: "credential_access", Summary: "Search the secret files " + names(targets), Targets: targets})
	}
}

func (c *classifier) named(words []string) {
	if c.home == "" {
		return
	}
	for _, word := range words {
		if path := c.resolve(word); c.secretFile(path) {
			c.read(path)
			continue
		}
		for _, name := range credentialPaths {
			if i := strings.Index(word, filepath.Join(c.home, filepath.FromSlash(name))); i >= 0 {
				c.read(pathIn(word[i:]))
			} else if i := strings.Index(word, "~/"+name); i >= 0 {
				c.read(filepath.Join(c.home, pathIn(word[i+2:])))
			}
		}
	}
}

func pathIn(text string) string {
	if end := strings.IndexAny(text, " \t\n;|&<>'\"`)$,=:"); end >= 0 {
		return text[:end]
	}
	return text
}

func redirects(words []string) (args, writes []string) {
	for i := 0; i < len(words); i++ {
		word := words[i]
		at := strings.IndexByte(word, '>')
		if at < 0 {
			args = append(args, word)
			continue
		}
		if prefix := word[:at]; strings.Trim(prefix, "0123456789&") != "" {
			args = append(args, prefix)
		}
		target := strings.TrimLeft(word[at:], ">|")
		if strings.HasPrefix(target, "&") {
			continue
		}
		if target == "" && i+1 < len(words) {
			i++
			target = words[i]
		}
		if target != "" {
			writes = append(writes, target)
		}
	}
	return args, writes
}

var interpreters = map[string]bool{"python": true, "node": true, "ruby": true, "perl": true, "php": true}

var networkTools = map[string]bool{"ssh": true, "scp": true, "sftp": true, "rsync": true, "nc": true, "ncat": true,
	"netcat": true, "socat": true, "telnet": true, "ftp": true, "http": true, "https": true, "xh": true}

func interpreter(name string) string { return strings.TrimRight(name, "0123456789.") }

func readsCode(words []string) bool {
	if len(words) == 0 {
		return false
	}
	name := filepath.Base(words[0])
	if shells[name] {
		return shellInput(words)
	}
	if !interpreters[interpreter(name)] {
		return false
	}
	for _, arg := range words[1:] {
		if arg == "-" {
			return true
		}
		if !strings.HasPrefix(arg, "-") || arg == "-c" || arg == "-e" || arg == "-m" {
			return false
		}
	}
	return true
}

func runsCode(name string) bool {
	return shells[name] || interpreters[interpreter(name)] || name == "source" || name == "."
}

func downloadHost(words []string) (string, bool) {
	if len(words) == 0 {
		return "", false
	}
	if name := filepath.Base(words[0]); name != "curl" && name != "wget" {
		return "", false
	}
	for _, word := range words[1:] {
		if host := urlHost(word); host != "" {
			return host, true
		}
	}
	return "", true
}

func urlHost(word string) string {
	if !strings.Contains(word, "://") {
		return ""
	}
	parsed, err := url.Parse(word)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func substitutedDownload(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "$(") && !strings.HasPrefix(text, "`") {
		return "", false
	}
	_, nested := shellPieces(text)
	if len(nested) == 0 {
		return "", false
	}
	pieces, _ := shellPieces(nested[0])
	if len(pieces) == 0 {
		return "", false
	}
	return downloadHost(commandStart(pieces[0].words))
}

func (c *classifier) downloadToShell(host string) {
	if host == "" {
		c.add(Action{Class: "download_to_shell", Summary: "Run a downloaded script"})
		return
	}
	c.add(Action{Class: "download_to_shell", Summary: "Run a script downloaded from " + host, Targets: []ActionTarget{{Kind: "url", Value: host}}})
}

func (c *classifier) script(text string) {
	pieces, nested := shellPieces(text)
	evaluates := false
	for i, piece := range pieces {
		words := commandStart(c.expanded(piece.words))
		if len(words) == 0 {
			continue
		}
		name := filepath.Base(words[0])
		if _, ok := shellScript(words[1:]); name == "eval" || shells[name] && ok {
			evaluates = true
		}
		if i+1 < len(pieces) {
			next := commandStart(c.expanded(pieces[i+1].words))
			if host, ok := downloadHost(words); ok && piece.piped && readsCode(next) {
				c.downloadToShell(host)
			}
			if host, ok := downloadHost(next); ok && words[len(words)-1] == "<" && runsCode(name) {
				c.downloadToShell(host)
			}
		}
		if name == "cd" {
			c.cd(words[1:])
			continue
		}
		c.command(piece.words, true)
	}
	for _, inner := range nested {
		if pieces, _ := shellPieces(inner); evaluates && len(pieces) > 0 {
			if host, ok := downloadHost(commandStart(c.expanded(pieces[0].words))); ok {
				c.downloadToShell(host)
			}
		}
		c.script(inner)
	}
}

func (c *classifier) cd(args []string) {
	switch ops := operands(args); {
	case len(ops) == 0 && c.home != "":
		c.dir = c.home
	case len(ops) > 0 && ops[0] != "-":
		c.dir = c.resolve(ops[0])
	}
}

func shellOperand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--":
			return operandAt(args, i+1)
		case arg == "-o" || arg == "+o" || arg == "-O" || arg == "+O":
			i++
		case !strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "+"):
			return arg
		}
	}
	return ""
}

func (c *classifier) command(argv []string, shell bool) {
	words := commandStart(c.expanded(argv))
	if len(words) == 0 {
		return
	}
	name, args := filepath.Base(words[0]), words[1:]
	c.fact("exec", words[0], c.executable(words[0]))
	if shell {
		var writes []string
		args, writes = redirects(args)
		for _, target := range writes {
			c.written(c.resolve(target))
		}
	}
	text, scripted := shellScript(args)
	if scripted = scripted && shells[name]; !scripted && name != "eval" {
		c.named(args)
	}
	ops := operands(args)
	sub := operandAt(ops, 0)
	switch {
	case shells[name]:
		if scripted {
			if host, ok := substitutedDownload(text); ok {
				c.downloadToShell(host)
			}
			c.script(text)
		} else if script := shellOperand(args); script != "" && script != "<" {
			c.opaque("Run the script " + c.display(c.resolve(script)))
		}
	case name == "eval":
		c.script(strings.Join(args, " "))
	case name == "source" || name == ".":
		if sub != "" && sub != "<" {
			c.opaque("Run the script " + c.display(c.resolve(sub)))
		}
	case name == "rm":
		if recursive(args) {
			c.deleteRecursive(ops)
		} else {
			c.deleteOutside(ops, "Delete")
		}
	case name == "unlink" || name == "rmdir":
		c.deleteOutside(ops, "Delete")
	case name == "find" && slices.Contains(args, "-delete"):
		c.deleteRecursive(findRoots(args))
	case name == "cp" || name == "install" && !hasArg(args, "-d"):
		c.copied(args, false)
	case name == "mv":
		c.copied(args, true)
	case name == "ln" && slices.ContainsFunc(args, func(arg string) bool { return arg == "--force" || shortFlag(arg) && strings.Contains(arg, "f") }):
		c.copied(args, false)
	case name == "dd":
		for _, arg := range args {
			if path, ok := strings.CutPrefix(arg, "of="); ok {
				c.written(c.resolve(path))
			}
		}
	case name == "tee":
		for _, path := range ops {
			c.written(c.resolve(path))
		}
	case name == "chmod" || name == "chown" || name == "chgrp":
		if recursive(args) && len(ops) > 1 {
			c.permissions(ops[1:])
		}
	case name == "git":
		c.git(args)
	case name == "npm" || name == "pnpm" || name == "yarn":
		c.node(name, args, ops)
	case name == "npx":
		c.opaque(strings.TrimSpace("Run the npm package " + sub))
	case name == "cargo" && sub == "publish":
		if !dryRun(args) {
			c.publish(tomlPackage(filepath.Join(c.dir, "Cargo.toml"), "package"), "crates.io")
		}
	case name == "twine" && sub == "upload":
		c.publish(cmp.Or(tomlPackage(filepath.Join(c.dir, "pyproject.toml"), "project", "tool.poetry"), filepath.Base(operandAt(ops, 1))), "PyPI")
	case (name == "poetry" || name == "flit" || name == "hatch") && sub == "publish":
		if !dryRun(args) {
			c.publish(tomlPackage(filepath.Join(c.dir, "pyproject.toml"), "project", "tool.poetry"), "PyPI")
		}
	case name == "gem" && sub == "push":
		c.publish(strings.TrimSuffix(filepath.Base(operandAt(ops, 1)), ".gem"), "RubyGems")
	case (name == "docker" || name == "podman") && (sub == "push" && len(ops) > 1 || sub == "image" && operandAt(ops, 1) == "push" && len(ops) > 2):
		c.publish(ops[len(ops)-1], "its registry")
	case name == "gh":
		c.github(args, ops)
	case deployVerbs[name] != nil:
		c.deploy(name, args, ops)
	case name == "poetry" && (sub == "install" || sub == "add"),
		name == "uv" && (sub == "pip" && operandAt(ops, 1) == "install" || sub == "add" || sub == "sync"):
		c.add(Action{Class: "install_local", Summary: "Install packages into the workspace with " + name})
	case name == "brew" && slices.Contains([]string{"install", "reinstall", "upgrade", "tap"}, sub),
		name == "port" && sub == "install",
		(name == "cargo" || name == "gem" || name == "go") && sub == "install",
		name == "pipx" && slices.Contains([]string{"install", "inject", "upgrade", "reinstall", "upgrade-all"}, sub),
		name == "uv" && sub == "tool" && operandAt(ops, 1) == "install":
		c.add(Action{Class: "install_machine", Summary: "Install packages machine-wide with " + name})
	case strings.HasPrefix(name, "pip") && sub == "install":
		c.pip(words[0])
	case interpreters[interpreter(name)]:
		c.program(words[0], interpreter(name), args)
	case name == "make" || name == "gmake":
		target := ""
		for _, op := range ops {
			if !strings.Contains(op, "=") {
				target = " " + op
				break
			}
		}
		c.opaque("Run make" + target)
	case name == "crontab":
		if !hasArg(args, "-l") {
			c.add(Action{Class: "scheduled_job", Summary: "Change the crontab", Targets: []ActionTarget{{Kind: "path", Value: "crontab"}}})
		}
	case name == "launchctl":
		c.launchctl(args, ops)
	case name == "security" && (sub == "export" || sub == "dump-keychain"):
		c.add(Action{Class: "credential_access", Summary: "Export secrets from the keychain with security " + sub,
			Targets: []ActionTarget{{Kind: "path", Value: "~/Library/Keychains"}}})
	case name == "curl" || name == "wget":
		c.http(name, args)
	case name == "mail" || name == "mailx" || name == "sendmail":
		c.network = true
		c.add(Action{Class: "remote_write", Summary: "Send mail with " + name})
	case networkTools[name]:
		c.remote(name, args, ops)
	case strings.ContainsRune(words[0], '/') && c.inside(c.resolve(words[0])):
		c.opaque("Run " + c.display(c.resolve(words[0])))
	}
}

func (c *classifier) glob(path string) []string {
	if !strings.ContainsAny(path, "*?[") {
		if exists(path) {
			return []string{path}
		}
		return nil
	}
	matches, _ := filepath.Glob(path)
	return matches[:min(len(matches), maxGlobMatches)]
}

func countFiles(path string) int {
	count := 0
	_ = filepath.WalkDir(path, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			count++
		}
		if count >= maxCountedFiles {
			return filepath.SkipAll
		}
		return nil
	})
	return count
}

func (c *classifier) deleteRecursive(ops []string) {
	var targets []ActionTarget
	files := 0
	for _, op := range ops {
		for _, path := range c.glob(c.resolve(op)) {
			if c.inside(path) && !c.loses(path) || !c.inside(path) && c.temporary(path) {
				continue
			}
			count := countFiles(path)
			files = min(files+count, maxCountedFiles)
			c.identify(path)
			targets = append(targets, ActionTarget{Kind: "path", Value: c.display(path), Count: count})
		}
	}
	if len(targets) > 0 {
		c.add(Action{Class: "delete_recursive", Summary: "Delete " + names(targets) + " (" + plural(files, "file") + ")", Targets: targets})
	}
}

func (c *classifier) deleteOutside(ops []string, verb string) {
	var targets []ActionTarget
	for _, op := range ops {
		for _, path := range c.glob(c.resolve(op)) {
			if !c.inside(path) && !c.temporary(path) {
				c.identify(path)
				targets = append(targets, ActionTarget{Kind: "path", Value: c.display(path)})
			}
		}
	}
	if len(targets) > 0 {
		c.add(Action{Class: "delete_outside", Summary: verb + " " + names(targets) + " outside the workspace", Targets: targets})
	}
}

func (c *classifier) permissions(ops []string) {
	var targets []ActionTarget
	for _, op := range ops {
		for _, path := range c.glob(c.resolve(op)) {
			if !c.inside(path) && !c.temporary(path) {
				c.identify(path)
				targets = append(targets, ActionTarget{Kind: "path", Value: c.display(path)})
			}
		}
	}
	if len(targets) > 0 {
		c.add(Action{Class: "permissions_outside", Summary: "Change the permissions of " + names(targets) + " outside the workspace", Targets: targets})
	}
}

func (c *classifier) copied(args []string, move bool) {
	ops := operands(args)
	target := flagValue(args, "-t", "--target-directory")
	switch {
	case target != "":
		ops = slices.DeleteFunc(ops, func(op string) bool { return op == target })
	case len(ops) >= 2:
		target, ops = ops[len(ops)-1], ops[:len(ops)-1]
	default:
		return
	}
	destination := c.resolve(target)
	folder := isFolder(destination)
	for _, op := range ops {
		if move {
			c.deleteOutside([]string{op}, "Move")
		}
		if folder {
			c.written(filepath.Join(destination, filepath.Base(c.resolve(op))))
		} else {
			c.written(destination)
		}
	}
}

func (c *classifier) loses(path string) bool {
	dir := path
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		dir = filepath.Dir(path)
	}
	inside, err := c.gitQuery(dir, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && bytes.Contains(exit.Stderr, []byte("not a git repository")) {
			return !generatedFolders[filepath.Base(path)]
		}
		return true
	}
	if strings.TrimSpace(inside) != "true" {
		return true
	}
	status, err := c.gitQuery(dir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=no", "--", path)
	return err != nil || changes(status, func(_, y byte) bool { return y != ' ' && y != 'D' }) > 0
}

func changes(status string, lost func(x, y byte) bool) int {
	count := 0
	fields := strings.Split(status, "\x00")
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 3 {
			continue
		}
		if entry[0] == 'R' || entry[0] == 'C' {
			i++
		}
		if lost(entry[0], entry[1]) {
			count++
		}
	}
	return count
}

func trackedChange(x, y byte) bool { return x != '?' && x != '!' && (x != ' ' || y != ' ') }

func (c *classifier) gitQuery(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(c.ctx, gitQueryTimeout)
	defer cancel()
	command := gitCommand(ctx, dir, args...)
	command.Env = append(command.Env, "LC_ALL=C")
	output, err := command.Output()
	return string(output), err
}

func (c *classifier) gitCount(dir string, args ...string) (int, error) {
	output, err := c.gitQuery(dir, args...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(output))
}

func (c *classifier) gitConfig(dir string, keys ...string) string {
	for _, key := range keys {
		if value, err := c.gitQuery(dir, "config", "--get", key); err == nil && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (c *classifier) branch(dir string) string {
	name, _ := c.gitQuery(dir, "symbolic-ref", "--short", "-q", "HEAD")
	return strings.TrimSpace(name)
}

func (c *classifier) git(args []string) {
	dir, sub, rest := c.gitCommandLine(args)
	switch sub {
	case "push":
		c.network = true
		c.push(dir, rest)
	case "fetch", "pull", "clone", "ls-remote":
		c.network = true
		remote := operandAt(operands(rest), 0)
		remote = cmp.Or(urlHost(remote), remote)
		action := Action{Class: "network", Summary: "Run git " + sub}
		if remote != "" {
			action.Summary += " with " + remote
			action.Targets = []ActionTarget{{Kind: "remote", Value: remote}}
		}
		c.add(action)
	case "send-email":
		c.network = true
		c.add(Action{Class: "remote_write", Summary: "Send patches by email with git send-email"})
	case "clean":
		c.clean(dir, rest)
	case "reset":
		c.reset(dir, rest)
	case "checkout", "restore", "switch":
		c.gitRefs(dir, sub, rest)
		c.checkout(dir, sub, rest)
	case "stash":
		c.stash(dir, rest)
	case "commit":
		if readGit(sub, rest).has("", "amend") {
			c.rewrite(dir, "HEAD~1", "Amend the last commit")
		} else {
			c.add(Action{Class: "git_local", Summary: "Commit in " + c.display(dir)})
		}
	case "rebase":
		if !hasArg(rest, "--continue", "--abort", "--skip", "--quit", "--edit-todo", "--show-current-patch") {
			c.rewrite(dir, rebaseBase(rest), "Rebase "+cmp.Or(c.branch(dir), "HEAD"))
		}
	case "filter-branch", "filter-repo":
		c.add(Action{Class: "discard_changes", Summary: "Rewrite history with git " + sub})
	default:
		c.gitRefs(dir, sub, rest)
	}
}

func (c *classifier) push(dir string, args []string) {
	if hasArg(args, "--dry-run", "-n") {
		return
	}
	var ops []string
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "-o" || arg == "--push-option" || arg == "--repo" || arg == "--receive-pack" || arg == "--exec":
			i++
		case arg == "--":
			ops = append(ops, args[i+1:]...)
			i = len(args)
		case !strings.HasPrefix(arg, "-"):
			ops = append(ops, arg)
		}
	}
	branch := c.branch(dir)
	remote := ""
	if len(ops) > 0 {
		remote, ops = ops[0], ops[1:]
	} else {
		remote = cmp.Or(c.gitConfig(dir, "branch."+branch+".pushRemote", "remote.pushDefault", "branch."+branch+".remote"), "origin")
	}
	url, _ := c.gitQuery(dir, "remote", "get-url", remote)
	c.fact("push", remote, strings.TrimSpace(url))
	targets := []ActionTarget{{Kind: "remote", Value: remote}}
	if hasArg(args, "--all", "--mirror", "--tags") {
		refs, _ := c.gitQuery(dir, "for-each-ref", "--format=%(refname) %(objectname)")
		c.fact("push", "refs", digest([]byte(refs)))
		what := "all branches"
		if hasArg(args, "--tags") {
			what = "tags"
		}
		c.add(Action{Class: "git_push", Summary: "Push " + what + " to " + remote, Targets: targets})
		return
	}
	if len(ops) == 0 && branch != "" {
		ops = []string{branch}
	}
	total, known := 0, len(ops) > 0
	var pushed []string
	for _, ref := range ops {
		source, destination, _ := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
		destination = cmp.Or(destination, source)
		pushed = append(pushed, destination)
		targets = append(targets, ActionTarget{Kind: "branch", Value: destination})
		if source == "" {
			known = false
			continue
		}
		tip, _ := c.gitQuery(dir, "rev-parse", "--verify", "--quiet", source+"^{commit}")
		c.fact("push", source, strings.TrimSpace(tip))
		n, err := c.gitCount(dir, "rev-list", "--count", source, "--not", "--remotes="+remote)
		if err != nil {
			known = false
			continue
		}
		total += n
	}
	summary := "Push to " + remote
	switch {
	case known && len(pushed) == 1:
		summary = "Push " + plural(total, "commit") + " from " + pushed[0] + " to " + remote
	case len(pushed) == 1:
		summary = "Push " + pushed[0] + " to " + remote
	case len(pushed) > 1:
		summary = fmt.Sprintf("Push %s and %d more to %s", pushed[0], len(pushed)-1, remote)
	}
	if known {
		targets = append(targets, ActionTarget{Kind: "commits", Value: strconv.Itoa(total), Count: total})
	}
	c.add(Action{Class: "git_push", Summary: summary, Targets: targets})
}

func (c *classifier) clean(dir string, args []string) {
	force, folders, dry := false, false, false
	query := []string{"clean", "--dry-run"}
	var paths []string
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case len(arg) > 3 && strings.HasPrefix("--force", arg):
			force = true
		case len(arg) > 3 && strings.HasPrefix("--dry-run", arg):
			dry = true
		case (arg == "-e" || arg == "--exclude") && i+1 < len(args):
			i++
			query = append(query, arg, args[i])
		case strings.HasPrefix(arg, "--exclude="):
			query = append(query, arg)
		case arg == "--":
			paths = append(paths, args[i+1:]...)
			i = len(args)
		case shortFlag(arg):
			force = force || strings.Contains(arg, "f")
			folders = folders || strings.Contains(arg, "d")
			dry = dry || strings.Contains(arg, "n")
			query = append(query, gitIgnored(arg)...)
		case !strings.HasPrefix(arg, "-"):
			paths = append(paths, arg)
		}
	}
	if !force || dry {
		return
	}
	if folders {
		query = append(query, "-d")
	}
	output, err := c.gitQuery(dir, append(append(query, "--"), paths...)...)
	count := strings.Count(output, "\n")
	if err == nil && count == 0 {
		return
	}
	where := c.display(dir)
	if len(paths) > 0 {
		where = c.display(commandGuard{workspace: dir}.resolve(paths[0]))
	}
	c.fact("clean", dir, digest([]byte(output)))
	target := []ActionTarget{{Kind: "path", Value: where, Count: count}}
	if folders {
		c.add(Action{Class: "delete_recursive", Summary: "Delete untracked files and folders in " + where + " with git clean", Targets: target})
		return
	}
	c.add(Action{Class: "discard_changes", Summary: "Delete untracked files in " + where + " with git clean", Targets: target})
}

func (c *classifier) reset(dir string, args []string) {
	commit := ""
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			if _, err := c.gitQuery(dir, "rev-parse", "--verify", "--quiet", arg+"^{commit}"); !gitSaysNo(err) {
				commit = arg
			}
			break
		}
	}
	if readGit("reset", args).has("", "hard") {
		status, err := c.gitQuery(dir, "status", "--porcelain=v1", "-z", "--untracked-files=no")
		if n := changes(status, trackedChange); err != nil || n > 0 {
			c.discard(dir, status, n, err == nil, "git reset --hard", c.display(dir))
		}
	}
	if commit != "" && commit != "HEAD" {
		c.rewrite(dir, commit, "Reset "+cmp.Or(c.branch(dir), "HEAD")+" to "+commit)
	}
}

func (c *classifier) discard(dir, status string, count int, known bool, how, where string) {
	c.fact("status", dir, digest([]byte(status)))
	target := ActionTarget{Kind: "path", Value: where}
	summary := "Discard uncommitted changes in " + where + " with " + how
	if known {
		target.Count = count
		summary = "Discard uncommitted changes to " + plural(count, "file") + " in " + where + " with " + how
	}
	targets := []ActionTarget{target}
	if branch := c.branch(dir); branch != "" {
		targets = append(targets, ActionTarget{Kind: "branch", Value: branch})
	}
	c.add(Action{Class: "discard_changes", Summary: summary, Targets: targets})
}

func (c *classifier) checkout(dir, sub string, args []string) {
	words := readGit(sub, args)
	if sub == "restore" && words.has("S", "staged") && !words.has("W", "worktree") {
		return
	}
	force := words.has("f", "force", "discard-changes")
	var paths []string
	if i := slices.Index(args, "--"); i >= 0 {
		paths = args[i+1:]
	} else if sub != "switch" {
		for i := 0; i < len(args); i++ {
			arg := args[i]
			switch {
			case arg == "-s" || arg == "--source" || arg == "-b" || arg == "-B" || arg == "--orphan":
				i++
			case !strings.HasPrefix(arg, "-") && (sub == "restore" || exists(commandGuard{workspace: dir}.resolve(arg))):
				paths = append(paths, arg)
			}
		}
	}
	var status string
	var err error
	n := 0
	switch {
	case len(paths) > 0:
		status, err = c.gitQuery(dir, append([]string{"status", "--porcelain=v1", "-z", "--untracked-files=no", "--"}, paths...)...)
		n = changes(status, func(_, y byte) bool { return y != ' ' && y != 'D' })
	case force:
		status, err = c.gitQuery(dir, "status", "--porcelain=v1", "-z", "--untracked-files=no")
		n = changes(status, trackedChange)
	default:
		return
	}
	if err == nil && n == 0 {
		return
	}
	where := c.display(dir)
	if len(paths) > 0 {
		where = c.display(commandGuard{workspace: dir}.resolve(paths[0]))
	}
	c.discard(dir, status, n, err == nil, "git "+sub, where)
}

func (c *classifier) stash(dir string, args []string) {
	sub := operandAt(operands(args), 0)
	if sub != "drop" && sub != "clear" {
		return
	}
	output, err := c.gitQuery(dir, "stash", "list")
	n := strings.Count(output, "\n")
	if err == nil && n == 0 {
		return
	}
	if sub == "drop" {
		n = 1
	}
	c.fact("stash", dir, digest([]byte(output)))
	targets := []ActionTarget{{Kind: "path", Value: c.display(dir)}}
	if branch := c.branch(dir); branch != "" {
		targets = append(targets, ActionTarget{Kind: "branch", Value: branch})
	}
	c.add(Action{Class: "discard_changes", Summary: "Drop " + plural(n, "stashed change") + " with git stash " + sub, Targets: targets})
}

func (c *classifier) rewrite(dir, base, verb string) {
	span := "HEAD"
	if base != "" {
		span = base + "..HEAD"
	}
	c.gitTip(dir, "HEAD")
	total, err := c.gitCount(dir, "rev-list", "--count", span)
	unpushed, unpushedErr := c.gitCount(dir, "rev-list", "--count", span, "--not", "--remotes")
	summary := verb + ", rewriting commits a remote already has"
	if err == nil && unpushedErr == nil && total == unpushed {
		summary = verb + " in " + c.display(dir)
	}
	c.add(Action{Class: "discard_changes", Summary: summary})
}

func rebaseBase(args []string) string {
	if hasArg(args, "--root") {
		return ""
	}
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--onto" || arg == "-x" || arg == "--exec" || arg == "-s" || arg == "--strategy" || arg == "-X" || arg == "--strategy-option":
			i++
		case !strings.HasPrefix(arg, "-"):
			return arg
		}
	}
	return "@{upstream}"
}

func (c *classifier) node(name string, args, ops []string) {
	sub := operandAt(ops, 0)
	switch {
	case sub == "publish":
		if !dryRun(args) {
			dir := c.dir
			if folder := operandAt(ops, 1); folder != "" {
				dir = c.resolve(folder)
			}
			c.publish(nodePackage(dir), "the npm registry")
		}
	case sub == "run" || sub == "run-script" || sub == "exec" || sub == "dlx":
		c.opaque(strings.TrimSpace("Run the " + name + " script " + operandAt(ops, 1)))
	case hasArg(args, "-g", "--global") || name == "yarn" && sub == "global":
		if slices.Contains([]string{"install", "i", "add", "global"}, sub) {
			c.add(Action{Class: "install_machine", Summary: "Install " + name + " packages machine-wide"})
		}
	case slices.Contains([]string{"install", "i", "add", "ci"}, sub) || name == "yarn" && sub == "":
		c.add(Action{Class: "install_local", Summary: "Install " + name + " packages into the workspace"})
	}
}

func (c *classifier) publish(value, where string) {
	c.network = true
	action := Action{Class: "publish", Summary: "Publish a package to " + where}
	if value != "" {
		action.Summary, action.Targets = "Publish "+value+" to "+where, []ActionTarget{{Kind: "package", Value: value}}
	}
	c.add(action)
}

func nodePackage(dir string) string {
	var manifest struct{ Name, Version string }
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(data, &manifest) != nil {
		return ""
	}
	return packageName(manifest.Name, manifest.Version)
}

func tomlPackage(path string, sections ...string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	section, name, version := "", "", ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[] ")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !slices.Contains(sections, section) {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			name = cmp.Or(name, value)
		case "version":
			version = cmp.Or(version, value)
		}
	}
	return packageName(name, version)
}

func packageName(name, version string) string {
	if name != "" && version != "" {
		return name + "@" + version
	}
	return name
}

func (c *classifier) pip(executable string) {
	local := false
	if strings.ContainsRune(executable, '/') {
		dir := resolved(filepath.Dir(c.resolve(executable)))
		local = within(dir, filepath.Join(c.workspace, ".venv")) || within(dir, filepath.Join(c.workspace, "venv"))
	} else {
		local = exists(filepath.Join(c.workspace, ".venv", "bin", executable)) || exists(filepath.Join(c.workspace, "venv", "bin", executable))
	}
	if local {
		c.add(Action{Class: "install_local", Summary: "Install Python packages into the workspace environment"})
		return
	}
	c.add(Action{Class: "install_machine", Summary: "Install Python packages machine-wide"})
}

func (c *classifier) program(executable, name string, args []string) {
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "-m" && i+1 < len(args):
			if args[i+1] == "pip" && slices.Contains(args[i+2:], "install") {
				c.pip(executable)
			} else {
				c.opaque("Run the " + name + " module " + args[i+1])
			}
			return
		case arg == "-c" || arg == "-e" || arg == "--eval" || arg == "-p" || arg == "--print":
			c.opaque("Run an inline " + name + " program")
			return
		case arg == "-":
			return
		case !strings.HasPrefix(arg, "-"):
			c.opaque("Run " + c.display(c.resolve(arg)) + " with " + name)
			return
		}
	}
}

var deployVerbs = map[string][]string{"vercel": {"deploy"}, "netlify": {"deploy"}, "fly": {"deploy"}, "flyctl": {"deploy"},
	"firebase": {"deploy"}, "wrangler": {"deploy", "publish"}, "gcloud": {"deploy"},
	"aws":     {"deploy", "create-stack", "update-stack", "delete-stack"},
	"kubectl": {"apply", "create", "delete", "replace", "patch", "scale", "rollout"},
	"helm":    {"install", "upgrade", "uninstall", "rollback"}, "terraform": {"apply", "destroy"}, "pulumi": {"up", "destroy"},
	"cdk": {"deploy", "destroy"}, "serverless": {"deploy", "remove"}, "sls": {"deploy", "remove"}}

var deployFlags = map[string][][2]string{
	"vercel": {{"--scope", "project"}}, "netlify": {{"--site", "project"}},
	"fly": {{"-a", "app"}, {"--app", "app"}}, "flyctl": {{"-a", "app"}, {"--app", "app"}},
	"firebase": {{"--project", "project"}, {"-P", "project"}},
	"wrangler": {{"--env", "environment"}, {"-e", "environment"}, {"--name", "project"}},
	"gcloud":   {{"--project", "project"}}, "aws": {{"--stack-name", "stack"}},
	"kubectl":    {{"-n", "namespace"}, {"--namespace", "namespace"}, {"--context", "context"}},
	"helm":       {{"-n", "namespace"}, {"--namespace", "namespace"}, {"--kube-context", "context"}},
	"pulumi":     {{"-s", "stack"}, {"--stack", "stack"}},
	"serverless": {{"--stage", "environment"}, {"-s", "environment"}}, "sls": {{"--stage", "environment"}, {"-s", "environment"}},
}

func (c *classifier) deploy(name string, args, ops []string) {
	at := slices.IndexFunc(ops, func(op string) bool { return slices.Contains(deployVerbs[name], op) })
	switch {
	case at < 0 && name == "vercel" && (len(ops) == 0 || isFolder(c.resolve(ops[0]))):
	case at < 0, dryRun(args),
		name == "kubectl" && ops[at] == "rollout" && (operandAt(ops, at+1) == "status" || operandAt(ops, at+1) == "history"):
		return
	}
	verb := "deploy"
	if at >= 0 {
		verb = ops[at]
	}
	c.network = true
	var targets []ActionTarget
	for _, flag := range deployFlags[name] {
		if value := flagValue(args, flag[0]); value != "" {
			targets = append(targets, ActionTarget{Kind: flag[1], Value: value})
		}
	}
	if release := operandAt(ops, at+1); name == "helm" && release != "" {
		targets = append(targets, ActionTarget{Kind: "release", Value: release})
	}
	if name == "cdk" && at >= 0 {
		for _, stack := range ops[at+1:] {
			targets = append(targets, ActionTarget{Kind: "stack", Value: stack})
		}
	}
	if hasArg(args, "--prod") {
		targets = append(targets, ActionTarget{Kind: "environment", Value: "production"})
	}
	summary := "Deploy with " + name + " " + verb
	if len(targets) > 0 {
		summary += " to " + names(targets)
	}
	c.add(Action{Class: "deploy", Summary: summary, Targets: targets})
}

func (c *classifier) github(args, ops []string) {
	switch sub, verb := operandAt(ops, 0), operandAt(ops, 1); {
	case sub == "release" && slices.Contains([]string{"create", "upload", "edit"}, verb):
		c.publish(operandAt(ops, 2), "GitHub releases")
	case sub == "pr" && slices.Contains([]string{"create", "merge", "comment", "close", "edit", "review", "ready", "reopen"}, verb),
		sub == "issue" && slices.Contains([]string{"create", "comment", "close", "edit", "delete", "reopen", "transfer"}, verb):
		c.network = true
		c.add(Action{Class: "remote_write", Summary: "Change GitHub with gh " + sub + " " + verb, Targets: []ActionTarget{{Kind: "url", Value: "github.com"}}})
	case sub == "api":
		c.network = true
		method := strings.ToUpper(flagValue(args, "-X", "--method"))
		if method == "" && slices.ContainsFunc(args, func(arg string) bool {
			return arg == "-f" || arg == "-F" || arg == "--field" || arg == "--raw-field" || arg == "--input" ||
				strings.HasPrefix(arg, "--field=") || strings.HasPrefix(arg, "--raw-field=") || strings.HasPrefix(arg, "--input=")
		}) {
			method = "POST"
		}
		if method != "" && method != "GET" && method != "HEAD" {
			c.add(Action{Class: "remote_write", Summary: "Send a " + method + " request to the GitHub API", Targets: []ActionTarget{{Kind: "url", Value: "api.github.com"}}})
		}
	case sub == "workflow" && verb == "run":
		c.network = true
		action := Action{Class: "deploy", Summary: "Run a GitHub workflow"}
		if workflow := operandAt(ops, 2); workflow != "" {
			action.Summary, action.Targets = "Run the GitHub workflow "+workflow, []ActionTarget{{Kind: "project", Value: workflow}}
		}
		c.add(action)
	}
}

func (c *classifier) launchctl(args, ops []string) {
	var targets []ActionTarget
	switch operandAt(ops, 0) {
	case "load", "bootstrap":
		for _, op := range ops[1:] {
			if strings.HasSuffix(op, ".plist") {
				targets = append(targets, ActionTarget{Kind: "path", Value: c.display(c.resolve(op))})
			}
		}
	case "enable":
		if label := operandAt(ops, 1); label != "" {
			targets = append(targets, ActionTarget{Kind: "label", Value: label})
		}
	case "submit":
		if label := flagValue(args, "-l"); label != "" {
			targets = append(targets, ActionTarget{Kind: "label", Value: label})
		}
	default:
		return
	}
	summary := "Schedule a job with launchctl " + ops[0]
	if len(targets) > 0 {
		summary = "Schedule " + names(targets) + " with launchctl " + ops[0]
	}
	c.add(Action{Class: "scheduled_job", Summary: summary, Targets: targets})
}

func letters(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') })
}

func localHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "0.0.0.0" || strings.HasSuffix(host, ".localhost")
}

func (c *classifier) http(name string, args []string) {
	c.network = true
	host := ""
	for _, arg := range args {
		if host = urlHost(arg); host != "" {
			break
		}
	}
	method, body := "", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case name == "curl" && (arg == "-X" || arg == "--request") && i+1 < len(args):
			i++
			method = strings.ToUpper(args[i])
		case name == "curl" && strings.HasPrefix(arg, "--request="):
			method = strings.ToUpper(strings.TrimPrefix(arg, "--request="))
		case name == "curl" && strings.HasPrefix(arg, "-X") && len(arg) > 2:
			method = strings.ToUpper(arg[2:])
		case name == "curl" && (arg == "--json" || strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "--data") ||
			strings.HasPrefix(arg, "--form") || strings.HasPrefix(arg, "--upload-file")):
			body = true
		case name == "curl" && shortFlag(arg) && len(arg) > 1 &&
			(strings.ContainsRune("dFT", rune(arg[1])) || letters(arg[1:]) && strings.ContainsAny(arg[1:], "dFT")):
			body = true
		case name == "wget" && (strings.HasPrefix(arg, "--post-") || strings.HasPrefix(arg, "--body-")):
			body = true
		case name == "wget" && strings.HasPrefix(arg, "--method="):
			method = strings.ToUpper(strings.TrimPrefix(arg, "--method="))
		}
	}
	if method == "" && body {
		method = "POST"
	}
	if method != "" && method != "GET" && method != "HEAD" && !localHost(host) {
		action := Action{Class: "remote_write", Summary: "Send a " + method + " request with " + name}
		if host != "" {
			action.Summary, action.Targets = "Send a "+method+" request to "+host, []ActionTarget{{Kind: "url", Value: host}}
		}
		c.add(action)
		return
	}
	if host != "" {
		c.add(Action{Class: "network", Summary: "Connect to " + host + " with " + name, Targets: []ActionTarget{{Kind: "url", Value: host}}})
	}
}

func (c *classifier) remote(name string, args, ops []string) {
	var hosts []string
	switch name {
	case "ssh":
		for i := 0; i < len(args); i++ {
			arg := args[i]
			if len(arg) == 2 && arg[0] == '-' && strings.ContainsRune("BbcDEeFIiJLlmOoPpQRSWw", rune(arg[1])) {
				i++
			} else if !strings.HasPrefix(arg, "-") {
				hosts = append(hosts, arg)
				break
			}
		}
	case "scp", "rsync", "sftp":
		for _, op := range ops {
			if at := strings.IndexByte(op, ':'); at > 0 && !strings.ContainsRune(op[:at], '/') {
				hosts = append(hosts, op[:at])
			} else if name == "sftp" && at < 0 {
				hosts = append(hosts, op)
			}
		}
	default:
		for _, op := range ops {
			if host := urlHost(op); host != "" {
				hosts = append(hosts, host)
				break
			}
		}
		if len(hosts) == 0 && len(ops) > 0 && name != "http" && name != "https" && name != "xh" {
			hosts = append(hosts, ops[0])
		}
	}
	for _, host := range hosts {
		if at := strings.LastIndexByte(host, '@'); at >= 0 {
			host = host[at+1:]
		}
		c.network = true
		c.add(Action{Class: "network", Summary: "Connect to " + host + " with " + name, Targets: []ActionTarget{{Kind: "url", Value: host}}})
	}
}
