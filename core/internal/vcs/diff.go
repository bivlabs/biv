package vcs

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

const DiffTotalBytes = 24 << 10

const (
	diffFileBytes = 8 << 10
	diffMaxLines  = 2000
	diffMaxFiles  = 100
)

type Diff struct {
	Files   []DiffFile `json:"files"`
	Cut     bool       `json:"cut,omitempty"`
	LeftOut int        `json:"left_out,omitempty"`
	Notice  string     `json:"notice,omitempty"`
	Bytes   int        `json:"-"`
}

type DiffFile struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Binary  bool   `json:"binary,omitempty"`
	Added   int    `json:"lines_added"`
	Removed int    `json:"lines_removed"`
	Text    string `json:"text,omitempty"`
	Cut     bool   `json:"cut,omitempty"`
}

var diffStatus = map[string]string{"A": "added", "M": "modified", "D": "deleted", "T": "type_changed"}

func (s *systemGit) Diff(parent context.Context, c Change, budget int) (Diff, error) {
	d := Diff{Files: []DiffFile{}}
	if c.Point.Root == "" || c.End == "" || c.Commits == 0 || len(c.Files) == 0 {
		return d, nil
	}
	if !objectID(c.End) || c.Start != "" && !objectID(c.Start) {
		return d, errors.New("invalid save point")
	}
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	g, err := s.executable(ctx)
	if err != nil {
		return d, err
	}
	g.dir = c.Point.Root
	base := c.Start
	if base == "" {
		if base, err = g.run(ctx, "hash-object", "-t", "tree", "--stdin"); err != nil {
			return d, err
		}
		base = strings.TrimSpace(base)
	}
	files := c.Files
	if len(files) > diffMaxFiles {
		files, d.LeftOut, d.Cut = files[:diffMaxFiles], len(files)-diffMaxFiles, true
	}
	diff := func(view string, paths ...string) (string, error) {
		args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames",
			"--src-prefix=a/", "--dst-prefix=b/", "--diff-algorithm=myers", "-z", view, base, c.End, "--"}
		return g.run(ctx, append(args, paths...)...)
	}
	nameOut, err := diff("--name-status", files...)
	if err != nil {
		return d, err
	}
	countOut, err := diff("--numstat", files...)
	if err != nil {
		return d, err
	}
	names, counts := records(nameOut), records(countOut)
	status := map[string]string{}
	for i := 0; i+1 < len(names); i += 2 {
		status[names[i+1]] = diffStatus[names[i]]
	}
	for _, record := range counts {
		fields := strings.SplitN(record, "\t", 3)
		if len(fields) != 3 {
			return d, errors.New("unexpected diff summary")
		}
		f := DiffFile{Path: fields[2], Status: status[fields[2]], Binary: fields[0] == "-"}
		f.Added, _ = strconv.Atoi(fields[0])
		f.Removed, _ = strconv.Atoi(fields[1])
		room := min(diffFileBytes, budget-d.Bytes)
		if f.Binary || f.Added+f.Removed > diffMaxLines || room <= 0 {
			f.Cut = !f.Binary
			d.Files, d.Cut = append(d.Files, f), d.Cut || f.Cut
			continue
		}
		out, err := diff("-U3", f.Path)
		if err != nil {
			return d, err
		}
		if len(out) > room {
			out, f.Cut = out[:strings.LastIndexByte(out[:room], '\n')+1], true
		}
		f.Text, d.Bytes = out, d.Bytes+len(out)
		d.Files, d.Cut = append(d.Files, f), d.Cut || f.Cut
	}
	return d, nil
}
