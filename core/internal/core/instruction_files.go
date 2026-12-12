package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const instructionsFile = "AGENTS.md"

const (
	instructionFileLimit   = 64 << 10
	instructionTotalLimit  = 128 << 10
	instructionImportLimit = 1 << 10
)

const readPermission = 0x4

var instructionNames = []string{instructionsFile, "CLAUDE.md", ".claude/CLAUDE.md", "CLAUDE.local.md"}

type InstructionFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Size   *int64 `json:"size,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Reason string `json:"reason,omitempty"`
	UsedBy string `json:"used_by,omitempty"`
}

type instructionSection struct {
	file InstructionFile
	text string
	body string
}

type fileVocabularyKey struct{}

func appendToolResultWithWords(ctx context.Context, j *journal, call provider.ToolCall, result *provider.Message) error {
	if err := j.appendToolResult(call, result); err != nil {
		return err
	}
	v, ok := ctx.Value(fileVocabularyKey{}).(plainwords.Vocabulary)
	if !ok || v == nil || call.Hosted || call.Name != "read_file" || result.IsError {
		return nil
	}
	var args tools.ReadArguments
	if json.Unmarshal(call.Arguments, &args) != nil || !filepath.IsLocal(args.Path) {
		return nil
	}
	j.mu.Lock()
	_, changed := j.index.loop.files[filepath.Clean(args.Path)]
	person := j.run.ParentRunID == "" && j.run.Request.Import == nil && j.run.Request.Goal == nil
	prompt := j.run.Request.Prompt
	j.mu.Unlock()
	if changed || !person {
		return nil
	}
	named := strings.FieldsFunc(prompt, func(r rune) bool { return strings.ContainsRune(" \n\r\t`\"'()[]<>:,", r) })
	if !slices.Contains(named, args.Path) {
		return nil
	}
	body := result.Content
	if args.Ranged() {
		var page struct{ Text string }
		if json.Unmarshal([]byte(body), &page) != nil {
			return nil
		}
		body = page.Text
	}
	v.Learn(body)
	return nil
}

func runInstructions(ctx context.Context, request Request) (context.Context, string, error) {
	var words plainwords.Vocabulary
	if request.Loop.Version == 1 {
		words = make(plainwords.Vocabulary)
		ctx = context.WithValue(ctx, fileVocabularyKey{}, words)
	}
	system, err := instructions(request, words)
	return ctx, system, err
}

func instructions(request Request, words ...plainwords.Vocabulary) (string, error) {
	sections, err := workspaceInstructions(request.Workspace, true)
	if err != nil {
		return "", fmt.Errorf("open workspace instructions: %w", err)
	}
	text := turnpolicy.BaseInstructions(request.ApprovalPolicy)
	for _, section := range sections {
		text += "\n\n" + section.text
		if len(words) != 0 && words[0] != nil {
			words[0].Learn(section.body)
		}
	}
	return text, nil
}

func requestPolicy(system string, r Request) string {
	if r.Instructions != "" && (r.Loop.Version != 1 || r.Instructions != turnpolicy.InteractiveInstructions) {
		system += "\n\nApplication instructions:\n" + r.Instructions
	}
	system += r.Once.section()
	if r.Loop.Version == 1 {
		return system + "\n\n" + turnpolicy.InteractiveInstructions
	}
	return system + "\n\nCurrent mode: " + r.Mode + "."
}

type instructionCandidate struct {
	root    *os.Root
	base    string
	target  string
	name    string
	folder  string
	display string
	inside  bool
	info    os.FileInfo
	reason  string
	usedBy  string
}

func workspaceInstructions(workspace string, read bool) (_ []instructionSection, err error) {
	base, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, err
	}
	var roots []*os.Root
	defer func() {
		for _, root := range roots {
			err = errors.Join(err, root.Close())
		}
	}()
	own, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	roots = append(roots, own)
	tree, above := workTreeRoot(base), own
	if tree != base {
		if root, err := os.OpenRoot(tree); err != nil {
			tree = base
		} else {
			roots, above = append(roots, root), root
		}
	}
	home := userHome()
	var candidates []instructionCandidate
	for _, folder := range foldersDown(tree, base) {
		root, boundary := above, tree
		if folder == base {
			root, boundary = own, base
		}
		candidates = append(candidates, folderInstructions(root, boundary, folder, base, folder == home)...)
	}
	sections := make([]instructionSection, len(candidates))
	room := instructionTotalLimit
	for i := len(candidates) - 1; i >= 0; i-- {
		sections[i] = candidates[i].section(read, &room)
	}
	return sections, nil
}

func workTreeRoot(base string) string {
	for folder := base; ; {
		if _, err := os.Lstat(filepath.Join(folder, ".git")); err == nil {
			return folder
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return base
		}
		folder = parent
	}
}

func foldersDown(tree, base string) []string {
	folders := []string{base}
	for folder := base; folder != tree; {
		parent := filepath.Dir(folder)
		if parent == folder {
			break
		}
		folder = parent
		folders = append(folders, folder)
	}
	slices.Reverse(folders)
	return folders
}

func userHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if canonical, err := filepath.EvalSymlinks(home); err == nil {
		return canonical
	}
	return home
}

func folderInstructions(root *os.Root, base, folder, workspace string, home bool) []instructionCandidate {
	var found []instructionCandidate
	for _, name := range instructionNames {
		if home && name == ".claude/CLAUDE.md" {
			continue
		}
		path := filepath.Join(folder, name)
		under, err := filepath.Rel(base, path)
		if err != nil {
			continue
		}
		c, ok := classifyInstruction(root, base, under)
		if !ok {
			continue
		}
		c.name, c.folder, c.inside = name, folder, folder == workspace
		c.display, _ = filepath.Rel(workspace, path)
		if len(found) > 0 && c.reason == "" {
			used := found[0]
			switch {
			case used.info != nil && os.SameFile(used.info, c.info),
				used.name == instructionsFile && importsOnly(c, filepath.Join(folder, instructionsFile)):
				continue
			case used.name == instructionsFile || name != "CLAUDE.local.md":
				c.reason, c.usedBy = "shadowed", used.display
			}
		}
		found = append(found, c)
	}
	return found
}

func classifyInstruction(root *os.Root, base, name string) (instructionCandidate, bool) {
	c := instructionCandidate{root: root, base: base, target: name}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return c, false
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		resolved, rerr := filepath.EvalSymlinks(filepath.Join(base, name))
		switch {
		case err != nil && errors.Is(rerr, os.ErrNotExist):
			return c, false
		case rerr != nil:
			c.reason = "unreadable"
			return c, true
		}
		if c.target, rerr = filepath.Rel(base, resolved); rerr != nil || !filepath.IsLocal(c.target) {
			c.reason = "outside_link"
			return c, true
		}
		if info, err = root.Stat(c.target); err != nil {
			c.reason = "unreadable"
			return c, true
		}
	}
	if !info.Mode().IsRegular() {
		c.reason = "not_regular"
		return c, true
	}
	c.info = info
	return c, true
}

func importsOnly(c instructionCandidate, agents string) bool {
	if c.info == nil || c.info.Size() > instructionImportLimit {
		return false
	}
	file, err := c.root.OpenFile(c.target, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return false
	}
	content, err := io.ReadAll(io.LimitReader(file, instructionImportLimit+1))
	if err != nil || len(content) > instructionImportLimit {
		return false
	}
	from := filepath.Dir(filepath.Join(c.folder, c.name))
	imports := 0
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "@") || strings.ContainsAny(line, " \t") || filepath.Join(from, line[1:]) != agents {
			return false
		}
		imports++
	}
	return imports > 0
}

func (c instructionCandidate) section(read bool, room *int) instructionSection {
	section := instructionSection{file: InstructionFile{Path: c.display}}
	var size int64
	if c.info != nil {
		size = c.info.Size()
		section.file.Size = &size
	}
	skip := func(reason string) instructionSection {
		section.file.Status, section.file.Reason = "skipped", reason
		if reason == "shadowed" {
			section.file.UsedBy = c.usedBy
		}
		section.text = c.skippedNotice(reason, size)
		return section
	}
	if c.reason != "" {
		return skip(c.reason)
	}
	allowance := min(instructionFileLimit, *room)
	var content []byte
	available := size
	if !read {
		if syscall.Access(filepath.Join(c.base, c.target), readPermission) != nil {
			return skip("unreadable")
		}
	} else {
		file, err := c.root.OpenFile(c.target, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return skip("unreadable")
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return skip("unreadable")
		}
		if !info.Mode().IsRegular() {
			section.file.Size = nil
			return skip("not_regular")
		}
		size = info.Size()
		if content, err = io.ReadAll(io.LimitReader(file, int64(allowance)+1)); err != nil {
			return skip("unreadable")
		}
		available = int64(len(content))
	}
	header := "Workspace instructions from " + c.display + ":\n"
	shown := content
	switch {
	case available <= int64(allowance):
		*room -= int(available)
		section.file.Status, section.text = "loaded", header+string(content)
	case allowance == 0:
		return skip("total_limit")
	default:
		*room -= allowance
		reason := "too_large"
		if allowance < instructionFileLimit {
			reason = "total_limit"
		}
		section.file.Status, section.file.Limit, section.file.Reason = "partial", allowance, reason
		if read {
			text, cut, lines, closed := cutInstructions(content[:allowance], allowance)
			shown = content[:cut]
			section.text = header + text + "\n" + c.partialNotice(reason, allowance, lines, cut, closed, max(size, available))
		}
	}
	if imports := instructionImports(string(shown)); len(imports) > 0 {
		section.text = withNotice(section.text, c.importNotice(imports))
	}
	section.body = string(shown)
	return section
}

func cutInstructions(content []byte, limit int) (shown string, cut, lines int, closed bool) {
	fence, closing := "", ""
	for start, count := 0, 0; ; {
		end := bytes.IndexByte(content[start:], '\n')
		if end < 0 || start+end+1 > limit {
			break
		}
		fence = fenceAfter(fence, string(content[start:start+end]))
		start, count = start+end+1, count+1
		if start+len(fence) <= limit {
			cut, lines, closing = start, count, fence
		}
	}
	return string(content[:cut]) + closing, cut, lines, closing != ""
}

func fenceAfter(open, line string) string {
	line = strings.TrimSuffix(line, "\r")
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 || rest == "" || rest[0] != '`' && rest[0] != '~' {
		return open
	}
	marker := rest[:len(rest)-len(strings.TrimLeft(rest, rest[:1]))]
	after := rest[len(marker):]
	switch {
	case len(marker) < 3:
		return open
	case open == "":
		if marker[0] == '`' && strings.Contains(after, "`") {
			return ""
		}
		return marker + "\n"
	case marker[0] == open[0] && len(marker) >= len(open)-1 && strings.TrimRight(after, " \t") == "":
		return ""
	}
	return open
}

func instructionImports(content string) []string {
	var imports []string
	fence := ""
	for _, line := range strings.Split(content, "\n") {
		if words := strings.Fields(line); fence == "" && len(words) > 0 && len(words[0]) > 1 &&
			words[0][0] == '@' && !slices.Contains(imports, words[0]) {
			imports = append(imports, words[0])
		}
		fence = fenceAfter(fence, line)
	}
	return imports
}

func withNotice(text, notice string) string {
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + "\n" + notice
}

func (c instructionCandidate) partialNotice(reason string, limit, lines, cut int, closed bool, size int64) string {
	over := fmt.Sprintf("over the %d KiB limit", limit>>10)
	if reason == "total_limit" {
		over = fmt.Sprintf("over the %d bytes left of the %d KiB all instruction files share", limit, instructionTotalLimit>>10)
	}
	if lines == 0 {
		head := fmt.Sprintf("Note: %s is %d bytes, %s, and its first line alone is longer than that, so none of it is shown. ",
			c.display, size, over)
		if c.inside {
			return head + "It may hold rules for this work: before acting on anything it may govern, read it with read_file " +
				"from line 1 (offset_bytes 0)."
		}
		return head + c.unreadWhole()
	}
	shown := fmt.Sprintf("Only lines 1-%d are shown above", lines)
	if closed {
		shown += ", with a closing fence added for the code block they leave open"
	}
	head := fmt.Sprintf("Note: %s is %d bytes, %s. %s; the %d bytes after line %d are not shown. ",
		c.display, size, over, shown, size-int64(cut), lines)
	if c.inside {
		return head + fmt.Sprintf("They may hold rules for this work: before acting on anything they may govern, "+
			"read them with read_file from line %d (offset_bytes %d).", lines+1, cut)
	}
	return head + "Your tools cannot read the rest because the file is outside the workspace: follow the rules shown, " +
		"and when the work may depend on the rest, say in your reply that part of " + c.display + " was not read."
}

func (c instructionCandidate) unreadWhole() string {
	return "Your tools cannot read it because the file is outside the workspace: when the work may depend on it, " +
		"say in your reply that " + c.display + " was not read."
}

func (c instructionCandidate) skippedNotice(reason string, size int64) string {
	switch reason {
	case "shadowed":
		return fmt.Sprintf("Note: %s was not read because %s in the same folder is used instead.", c.display, c.usedBy)
	case "total_limit":
		head := fmt.Sprintf("Note: %s (%d bytes) was not read because the instruction files nearer the workspace use all "+
			"of the %d KiB they share. ", c.display, size, instructionTotalLimit>>10)
		if c.inside {
			return head + "It may hold rules for this work: before acting on anything it may govern, read it with read_file."
		}
		return head + c.unreadWhole()
	}
	why := map[string]string{"not_regular": "it is not a regular file", "unreadable": "it could not be read",
		"outside_link": "it is a link to a path outside the workspace"}[reason]
	if reason == "outside_link" && !c.inside {
		why = "it is a link to a path outside the repository"
	}
	return "Note: " + c.display + " was not read because " + why + "."
}

func (c instructionCandidate) importNotice(imports []string) string {
	more := ""
	if len(imports) > 8 {
		imports, more = imports[:8], fmt.Sprintf(" and %d more", len(imports)-8)
	}
	return fmt.Sprintf("Note: %s imports %s%s; imported files are not loaded yet. When the work may depend on them, "+
		"read the ones inside the workspace with read_file.", c.display, strings.Join(imports, ", "), more)
}
