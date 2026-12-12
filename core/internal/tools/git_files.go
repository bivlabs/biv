package tools

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
)

func GitFiles(ctx context.Context, dir string) ([]string, error) {
	return gitFileList(func(args ...string) ([]string, error) {
		output, err := gitCommand(ctx, dir, append([]string{"ls-files", "-z"}, args...)...).Output()
		if err != nil {
			return nil, err
		}
		return strings.FieldsFunc(string(output), func(r rune) bool { return r == 0 }), nil
	})
}

type inventoryBuffer struct {
	buf  bytes.Buffer
	over bool
}

func (b *inventoryBuffer) Write(data []byte) (int, error) {
	if len(data) > inventoryBytes-b.buf.Len() {
		b.over = true
		return 0, errScopeTooLarge
	}
	return b.buf.Write(data)
}
func boundedGitFiles(ctx context.Context, dir string) ([]string, error) {
	return gitFileList(func(args ...string) ([]string, error) {
		var out inventoryBuffer
		cmd := gitCommand(ctx, dir, append([]string{"ls-files", "-z"}, args...)...)
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			if out.over {
				return nil, errScopeTooLarge
			}
			return nil, err
		}
		if bytes.Count(out.buf.Bytes(), []byte{0}) > inventoryCount {
			return nil, errScopeTooLarge
		}
		return strings.FieldsFunc(out.buf.String(), func(r rune) bool { return r == 0 }), nil
	})
}
func gitFileList(list func(...string) ([]string, error)) ([]string, error) {
	files, err := list("--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	deleted, err := list("--deleted")
	if err != nil {
		return nil, err
	}
	gone := make(map[string]bool, len(deleted))
	for _, file := range deleted {
		gone[file] = true
	}
	files = slices.DeleteFunc(files, func(file string) bool { return gone[file] })
	slices.SortFunc(files, walkOrder)
	return files, nil
}

func GitWorkTree(ctx context.Context, dir string) (root, branch string, ok bool) {
	output, err := gitCommand(ctx, dir, "rev-parse", "--show-toplevel").Output()
	root = strings.TrimSuffix(string(output), "\n")
	if err != nil || root == "" {
		return "", "", false
	}
	if output, err := gitCommand(ctx, dir, "branch", "--show-current").Output(); err == nil {
		if branch = strings.TrimSuffix(string(output), "\n"); branch == "" {
			branch = "detached HEAD"
		}
	}
	return root, branch, true
}

func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return command
}

func walkOrder(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] == '/' {
				return -1
			}
			if b[i] == '/' {
				return 1
			}
			return cmp.Compare(a[i], b[i])
		}
	}
	return cmp.Compare(len(a), len(b))
}

var gitCommands = func() map[string]bool {
	commands := map[string]bool{}
	for _, name := range strings.Fields(`push fetch pull clone ls-remote send-email clean reset checkout restore switch
		stash commit rebase filter-branch filter-repo branch merge tag revert update-ref reflog gc prune worktree add am
		apply archive bisect blame bundle cat-file check-ignore cherry cherry-pick config describe diff difftool
		for-each-ref format-patch fsck grep hash-object help init log ls-files ls-tree maintenance merge-base mergetool
		mv notes range-diff remote repack replace rev-list rev-parse rm shortlog show show-ref sparse-checkout status
		submodule symbolic-ref var version whatchanged`) {
		commands[name] = true
	}
	return commands
}()

func (c *classifier) gitCommandLine(args []string) (dir, sub string, rest []string) {
	var globals []string
	globals, sub, rest = gitArgs(args)
	for depth := 0; sub != "" && !gitCommands[sub]; depth++ {
		value, known := c.gitAlias(c.gitFolder(globals), globals, sub)
		switch {
		case known && value == "":
			return c.gitFolder(globals), sub, rest
		case !known || depth == 4 || strings.HasPrefix(value, "!") && c.aliases == 4:
			c.add(Action{Class: "discard_changes", Summary: "Run git " + sub + ", an alias whose command cannot be read"})
			return c.gitFolder(globals), "", nil
		case strings.HasPrefix(value, "!"):
			c.aliases++
			c.script(value[1:] + " " + strings.Join(rest, " "))
			c.aliases--
			return c.gitFolder(globals), "", nil
		}
		var words []string
		pieces, _ := shellPieces(value)
		for _, piece := range pieces {
			words = append(words, piece.words...)
		}
		more, next, after := gitArgs(append(words, rest...))
		globals, sub, rest = append(slices.Clip(globals), more...), next, after
	}
	return c.gitFolder(globals), sub, rest
}

func (c *classifier) gitFolder(globals []string) string {
	dir, tree, gitDir := c.dir, "", ""
	for i := 0; i < len(globals); i++ {
		name, value, given := strings.Cut(globals[i], "=")
		if !given && gitValued[name] && i+1 < len(globals) {
			i++
			value = globals[i]
		}
		switch name {
		case "-C":
			dir = commandGuard{workspace: dir}.resolve(value)
		case "--work-tree":
			tree = value
		case "--git-dir":
			gitDir = value
		}
	}
	return commandGuard{workspace: dir}.resolve(cmp.Or(gitDir, tree, "."))
}

func (c *classifier) gitAlias(dir string, globals []string, sub string) (value string, known bool) {
	var config []string
	for i, word := range globals {
		if strings.HasPrefix(word, "--config-env") {
			return "", false
		}
		if word == "-c" && i+1 < len(globals) {
			config = append(config, "-c", globals[i+1])
		}
	}
	for i := len(config) - 1; i > 0; i -= 2 {
		if key, value, _ := strings.Cut(config[i], "="); strings.EqualFold(key, "alias."+sub) {
			return value, true
		}
	}
	value, err := c.gitQuery(dir, append(config, "config", "--get", "alias."+sub)...)
	if gitSaysNo(err) {
		return "", true
	}
	return strings.TrimSpace(value), err == nil
}

func gitSaysNo(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

type gitWords struct {
	letters string
	long    []string
	valued  map[string]string
	ops     []string
}

var gitValues = map[string]struct {
	short string
	long  []string
}{
	"branch":     {"u", []string{"--set-upstream-to", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at", "--format", "--sort"}},
	"tag":        {"mFu", []string{"--message", "--file", "--local-user", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at", "--format", "--sort", "--cleanup", "--trailer"}},
	"checkout":   {"bB", []string{"--orphan"}},
	"switch":     {"cC", []string{"--create", "--force-create", "--orphan"}},
	"restore":    {"s", []string{"--source"}},
	"commit":     {"mFCct", []string{"--message", "--file", "--reuse-message", "--reedit-message", "--template", "--author", "--date", "--fixup", "--squash", "--cleanup", "--trailer"}},
	"update-ref": {"m", nil},
	"worktree":   {"bB", []string{"--reason"}},
	"rm":         {"", []string{"--pathspec-from-file"}},
}

func readGit(sub string, args []string) gitWords {
	values := gitValues[sub]
	w := gitWords{valued: map[string]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			w.ops = append(w.ops, args[i+1:]...)
			return w
		case strings.HasPrefix(arg, "--"):
			name, value, given := strings.Cut(arg, "=")
			w.long = append(w.long, name)
			if !given && slices.Contains(values.long, name) && i+1 < len(args) {
				i++
				value, given = args[i], true
			}
			if given {
				w.valued[name] = value
			}
		case len(arg) > 1 && arg[0] == '-':
			for j := 1; j < len(arg); j++ {
				w.letters += arg[j : j+1]
				if !strings.ContainsRune(values.short, rune(arg[j])) {
					continue
				}
				value := arg[j+1:]
				if value == "" && i+1 < len(args) {
					i++
					value = args[i]
				}
				w.valued[arg[j:j+1]] = value
				break
			}
		default:
			w.ops = append(w.ops, arg)
		}
	}
	return w
}

func (w gitWords) has(letters string, names ...string) bool {
	return strings.ContainsAny(w.letters, letters) || slices.ContainsFunc(w.long, func(given string) bool {
		return len(given) > 2 && slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix("--"+name, given) })
	})
}

func gitIgnored(arg string) []string {
	var flags []string
	for _, letter := range []string{"x", "X"} {
		if strings.Contains(arg, letter) {
			flags = append(flags, "-"+letter)
		}
	}
	return flags
}

func (c *classifier) gitTip(dir, ref string) {
	tip, _ := c.gitQuery(dir, "rev-parse", "--verify", "--quiet", ref)
	c.fact("ref", dir+" "+ref, strings.TrimSpace(tip))
}

func (c *classifier) gitRefs(dir, sub string, args []string) {
	w := readGit(sub, args)
	how := "git " + sub
	switch created := cmp.Or(w.valued["B"], w.valued["C"], w.valued["--force-create"]); {
	case sub == "branch" && w.has("dD", "delete"):
		prefix := "refs/heads/"
		if w.has("r", "remotes") {
			prefix = "refs/remotes/"
		}
		c.refsLost(dir, "Delete", how, gitRefNames(prefix, w.ops))
	case sub == "branch" && w.has("mMCf", "move", "force"):
		verb, names := "Overwrite", w.ops
		if w.has("mM", "move") {
			verb = "Rename"
		}
		if !w.has("mMC", "move", "copy") {
			names = names[:min(len(names), 1)]
		}
		c.refsLost(dir, verb, how, gitRefNames("refs/heads/", names))
	case sub == "tag" && w.has("d", "delete"):
		c.refsLost(dir, "Delete", how, gitRefNames("refs/tags/", w.ops))
	case sub == "tag" && w.has("f", "force"):
		c.refsLost(dir, "Overwrite", how, gitRefNames("refs/tags/", w.ops[:min(len(w.ops), 1)]))
	case (sub == "checkout" || sub == "switch") && created != "":
		if _, err := c.gitQuery(dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+created); !gitSaysNo(err) {
			c.refsLost(dir, "Reset", how, []string{"refs/heads/" + created})
		}
	case sub == "update-ref":
		verb := "Move"
		if w.has("d", "delete") {
			verb = "Delete"
		}
		c.refsLost(dir, verb, how, w.ops[:min(len(w.ops), 1)])
	case sub == "reflog" && (operandAt(w.ops, 0) == "expire" || operandAt(w.ops, 0) == "delete"):
		c.add(Action{Class: "discard_changes", Summary: "Drop reflog entries with git reflog " + w.ops[0]})
	case sub == "gc" && w.has("", "prune"), sub == "prune" && !w.has("n", "dry-run"):
		c.add(Action{Class: "discard_changes", Summary: "Prune unreachable commits with " + how})
	case sub == "worktree" && operandAt(w.ops, 0) == "remove" && w.has("f", "force"):
		shown := c.display(commandGuard{workspace: dir}.resolve(operandAt(w.ops, 1)))
		c.add(Action{Class: "discard_changes", Summary: "Remove the worktree " + shown + " and its changes with git worktree remove",
			Targets: []ActionTarget{{Kind: "path", Value: shown}}})
	case sub == "rm" && w.has("f", "force") && !w.has("", "cached") && !w.has("n", "dry-run"):
		status, _ := c.gitQuery(dir, append([]string{"status", "--porcelain=v1", "-z", "--"}, w.ops...)...)
		c.fact("status", dir, digest([]byte(status)))
		shown := c.display(commandGuard{workspace: dir}.resolve(operandAt(w.ops, 0)))
		c.add(Action{Class: "discard_changes", Summary: "Remove " + shown + " and its uncommitted changes with git rm -f",
			Targets: []ActionTarget{{Kind: "path", Value: shown}}})
	case sub == "branch" || sub == "tag" || sub == "merge" || sub == "revert" && c.executor.RecordGitRevert:
		c.add(Action{Class: "git_local", Summary: "Run git " + sub + " in " + c.display(dir)})
	}
}

func gitRefNames(prefix string, names []string) []string {
	refs := make([]string, len(names))
	for i, name := range names {
		refs[i] = name
		if !strings.HasPrefix(name, "refs/") {
			refs[i] = prefix + name
		}
	}
	return refs
}

func (c *classifier) refsLost(dir, verb, how string, refs []string) {
	var targets []ActionTarget
	for _, ref := range refs {
		c.gitTip(dir, ref)
		if name, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
			targets = append(targets, ActionTarget{Kind: "tag", Value: name})
		} else {
			targets = append(targets, ActionTarget{Kind: "branch", Value: strings.TrimPrefix(ref, "refs/heads/")})
		}
	}
	summary := verb + " refs with " + how
	if len(targets) > 0 {
		summary = verb + " the " + targets[0].Kind + " " + names(targets) + " with " + how
	}
	c.add(Action{Class: "discard_changes", Summary: summary, Targets: targets})
}
