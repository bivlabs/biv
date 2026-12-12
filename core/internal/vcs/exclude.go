package vcs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const ProblemReportPattern = "biv-problem-report-*.md"

func ExcludeLocally(dir, pattern string) error {
	common, ok, err := excludeCommonDir(dir)
	if err != nil || !ok {
		return err
	}
	path := filepath.Join(common, "info", "exclude")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(line) == pattern {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	line := pattern + "\n"
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		line = "\n" + line
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}

func excludeCommonDir(dir string) (string, bool, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", false, err
	}
	for {
		dot := filepath.Join(dir, ".git")
		info, err := os.Stat(dot)
		if errors.Is(err, os.ErrNotExist) {
			parent := filepath.Dir(dir)
			if parent == dir {
				return "", false, nil
			}
			dir = parent
			continue
		}
		if err != nil {
			return "", false, err
		}
		gitDir := dot
		if !info.IsDir() {
			data, err := os.ReadFile(dot)
			if err != nil {
				return "", false, err
			}
			named, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
			if !ok {
				return "", false, errors.New("unreadable .git file at " + dot)
			}
			gitDir = excludeJoin(dir, strings.TrimSpace(named))
		}
		common, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
		if errors.Is(err, os.ErrNotExist) {
			return gitDir, true, nil
		}
		if err != nil {
			return "", false, err
		}
		return excludeJoin(gitDir, strings.TrimSpace(string(common))), true, nil
	}
}

func leaveOutReports(ctx context.Context, w git) error {
	out, err := w.run(ctx, "diff", "--cached", "--name-only", "--no-renames", "-z", "--diff-filter=A")
	if err != nil {
		return err
	}
	var reports []string
	for _, p := range records(out) {
		matched, err := path.Match(ProblemReportPattern, path.Base(p))
		if err != nil {
			return err
		}
		if matched {
			reports = append(reports, p)
		}
	}
	if len(reports) == 0 {
		return nil
	}
	_, err = w.run(ctx, append([]string{"rm", "--cached", "-q", "--"}, reports...)...)
	return err
}

func excludeJoin(base, named string) string {
	if filepath.IsAbs(named) {
		return filepath.Clean(named)
	}
	return filepath.Join(base, named)
}
