package evidence

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
)

type scan struct {
	ctx      context.Context
	root     *os.Root
	scope    Scope
	contents bool
	entries  []Entry
	problems []string
	facts    []string
	nodes    map[string]os.FileInfo
	visited  map[string]bool
	total    int64
	planned  *inventoryScan
}

func newScan(ctx context.Context, root *os.Root, scope Scope, contents bool) *scan {
	return &scan{
		ctx: ctx, root: root, scope: scope, contents: contents,
		entries: []Entry{}, problems: []string{},
		nodes: make(map[string]os.FileInfo), visited: make(map[string]bool),
	}
}

func (s *scan) problem(site, name string, err error) {
	if len(s.problems) == MaxScopePaths {
		s.problems = append(s.problems, "additional observation problems omitted")
		s.facts = append(s.facts, "omitted")
	}
	if len(s.problems) > MaxScopePaths {
		return
	}
	message, _ := boundedString(fmt.Sprintf("%s: %v", name, err), 2*MaxPathBytes)
	s.note(site, name, err, message)
}

func (s *scan) note(site, name string, err error, message string) {
	s.problems = append(s.problems, message)
	class := "io"
	var b streamBudget
	var errno syscall.Errno
	switch {
	case errors.As(err, &b):
		class = fmt.Sprintf("stream:%s:%d:%d:%d", b.category, b.used, b.next, b.limit)
	case errors.Is(err, ErrLimit):
		class = "limit"
	case errors.Is(err, ErrScope):
		class = "scope"
	case errors.Is(err, ErrUnsupported):
		class = "unsupported"
	case errors.Is(err, ErrUnstable):
		class = "unstable"
	case errors.As(err, &errno):
		class = fmt.Sprintf("errno:%d", errno)
	}
	s.facts = append(s.facts, fmt.Sprintf("%s:%q:%s", site, name, class))
}

func (s *scan) run(priority ...string) {
	if _, err := s.inspect("."); err != nil {
		s.problem("root", ".", err)
		return
	}
	if s.planned != nil {
		s.walkFiles(priority)
		for _, p := range priority {
			s.walk(p, true)
		}
		s.walkFiles(s.scope.Paths)
	}
	for _, name := range s.scope.Paths {
		s.walk(name, true)
	}
	if s.planned != nil {
		for _, name := range s.scope.GraphPlan.ArtifactPaths {
			s.walk(name, true)
		}
	}
	names := make([]string, 0, len(s.nodes))
	for name := range s.nodes {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := s.ctx.Err(); err != nil {
			s.problem("cancel", name, err)
			break
		}
		if _, err := s.inspect(name); err != nil && !(errors.Is(err, os.ErrNotExist) && s.nodes[name] == nil) {
			s.problem("revalidate", name, err)
		}
	}
	slices.SortFunc(s.entries, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
}

func (s *scan) walkFiles(paths []string) {
	for _, name := range paths {
		if !s.visited[name] {
			info, err := s.inspect(name)
			if err != nil || !info.IsDir() {
				s.walk(name, true)
			}
		}
	}
}

func (s *scan) inspect(name string) (os.FileInfo, error) {
	parts := strings.Split(name, "/")
	current := "."
	for i := -1; i < len(parts); i++ {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		if i >= 0 {
			current = path.Join(current, parts[i])
		}
		info, err := s.root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if previous, seen := s.nodes[current]; seen && previous != nil {
				return nil, ErrUnstable
			}
			s.nodes[current] = nil
			return nil, os.ErrNotExist
		}
		if err != nil {
			return nil, err
		}
		link := info.Mode()&os.ModeSymlink != 0 && s.planned != nil && i == len(parts)-1
		if info.Mode()&os.ModeSymlink != 0 && !link || (!info.IsDir() && i < len(parts)-1) {
			return nil, ErrUnsupported
		}
		if previous, seen := s.nodes[current]; seen && !s.sameObservedNode(current, previous, info) {
			return nil, ErrUnstable
		}
		s.nodes[current] = info
		if !info.IsDir() && !info.Mode().IsRegular() && !link {
			return nil, ErrUnsupported
		}
		if i == len(parts)-1 {
			return info, nil
		}
	}
	return nil, os.ErrInvalid
}

func (s *scan) walk(name string, explicit bool) {
	if s.ctx.Err() != nil || excluded(name, s.scope) || s.visited[name] {
		return
	}
	if s.planned == nil && len(s.visited) >= MaxEntries {
		s.problem("entries", name, fmt.Errorf("%w: at most %d entries", ErrLimit, MaxEntries))
		return
	}
	if s.planned != nil {
		s.planned.metadata += int64(192 + len(name))
		if s.planned.metadata > 64<<20 {
			s.problem("metadata", name, fmt.Errorf("%w: inventory metadata exceeds 64 MiB", ErrLimit))
			return
		}
	}
	s.visited[name] = true
	info, err := s.inspect(name)
	if errors.Is(err, os.ErrNotExist) && explicit {
		s.entries = append(s.entries, Entry{Path: name, Kind: "missing"})
		return
	}
	if err != nil {
		s.problem("inspect", name, err)
		return
	}
	entry := Entry{Path: name, Mode: uint32(info.Mode())}
	if s.planned != nil && info.Mode()&os.ModeSymlink != 0 {
		target, err := s.root.Readlink(name)
		if err == nil {
			err = s.planned.checkLink(s.root, name, target)
		}
		if err != nil {
			s.problem("link", name, err)
			return
		}
		entry.Kind, entry.LinkTarget = "symlink", target
		entry.SHA256 = digest([]byte(target))
		s.entries = append(s.entries, entry)
		return
	}
	if info.IsDir() {
		entry.Kind = "directory"
		s.entries = append(s.entries, entry)
		s.walkDirectory(name, info)
		return
	}
	entry.Kind, entry.Size = "file", info.Size()
	if s.planned != nil {
		if err := s.hashEntry(&entry, info); err != nil {
			s.problem("hash", name, err)
		}
		s.entries = append(s.entries, entry)
		return
	}
	data, err := s.readFile(name, info)
	if err != nil {
		s.problem("read", name, err)
	} else {
		entry.SHA256 = digest(data)
		if s.contents {
			entry.Content = data
		}
	}
	s.entries = append(s.entries, entry)
}

func (s *scan) walkDirectory(name string, info os.FileInfo) {
	file, err := s.open(name, info)
	if err != nil {
		s.problem("open-directory", name, err)
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			s.problem("close-directory", name, err)
		}
	}()
	limit := MaxEntries + 1
	if s.planned != nil {
		limit = 256
	}
	for {
		children, err := file.ReadDir(limit)
		if err != nil && !errors.Is(err, io.EOF) {
			s.problem("read-directory", name, err)
			return
		}
		if s.planned == nil && len(children) > MaxEntries {
			s.problem("directory-limit", name, fmt.Errorf("%w: directory listing exceeds %d entries", ErrLimit, MaxEntries))
			return
		}
		slices.SortFunc(children, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, child := range children {
			childPath := path.Join(name, child.Name())
			if !validPath(childPath) {
				s.problem("child-path", childPath, ErrUnsupported)
				continue
			}
			s.walk(childPath, false)
			if s.ctx.Err() != nil {
				return
			}
		}
		if s.planned == nil || len(children) < limit || len(s.problems) != 0 {
			break
		}
	}
	after, err := file.Stat()
	if err != nil {
		s.problem("stat-directory", name, err)
	} else if !sameNode(info, after) {
		s.problem("stat-directory", name, ErrUnstable)
	}
}
