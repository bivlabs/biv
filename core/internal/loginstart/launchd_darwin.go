package loginstart

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type launchd struct {
	agents string
	uid    int
	run    func(ctx context.Context, args ...string) error
}

func New() (Registrar, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate the home folder: %w", err)
	}
	return &launchd{agents: filepath.Join(home, "Library", "LaunchAgents"), uid: os.Getuid(), run: launchctl}, nil
}

func launchctl(ctx context.Context, args ...string) error {
	if err := exec.CommandContext(ctx, "/bin/launchctl", args...).Run(); err != nil {
		return fmt.Errorf("launchctl %s: %w", args[0], err)
	}
	return nil
}

func (l *launchd) path() string    { return filepath.Join(l.agents, Label+".plist") }
func (l *launchd) domain() string  { return "gui/" + strconv.Itoa(l.uid) }
func (l *launchd) service() string { return l.domain() + "/" + Label }

func (l *launchd) loaded(ctx context.Context) bool { return l.run(ctx, "print", l.service()) == nil }

func (l *launchd) State(ctx context.Context, job Job) (State, error) {
	data, err := os.ReadFile(l.path())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Off, nil
	case err != nil:
		return "", fmt.Errorf("read the login item: %w", err)
	case bytes.Equal(data, plist(job)) && l.loaded(ctx):
		return On, nil
	}
	return Stale, nil
}

func (l *launchd) Install(ctx context.Context, job Job) (bool, error) {
	if !filepath.IsAbs(job.Executable) || !filepath.IsAbs(job.Directory) {
		return false, errors.New("a login item needs absolute paths")
	}
	data := plist(job)
	current, err := os.ReadFile(l.path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read the login item: %w", err)
	}
	loaded := l.loaded(ctx)
	if err == nil && bytes.Equal(current, data) && loaded {
		return false, nil
	}
	if loaded {
		if err := l.run(ctx, "bootout", l.service()); err != nil {
			return false, err
		}
	}
	if err := writeAgent(l.agents, l.path(), data); err != nil {
		return false, err
	}
	return true, l.run(ctx, "bootstrap", l.domain(), l.path())
}

func (l *launchd) Remove(ctx context.Context) (bool, error) {
	changed := false
	if l.loaded(ctx) {
		if err := l.run(ctx, "bootout", l.service()); err != nil {
			return false, err
		}
		changed = true
	}
	switch err := os.Remove(l.path()); {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return changed, nil
	default:
		return changed, fmt.Errorf("remove the login item: %w", err)
	}
}

func writeAgent(dir, path string, data []byte) (err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create the LaunchAgents folder: %w", err)
	}
	file, err := os.CreateTemp(dir, "."+Label+"-*")
	if err != nil {
		return fmt.Errorf("write the login item: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	if _, err := file.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write the login item: %w", err), file.Close())
	}
	if err := file.Chmod(0o644); err != nil {
		return errors.Join(fmt.Errorf("write the login item: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("write the login item: %w", err)
	}
	return os.Rename(file.Name(), path)
}

func plist(job Job) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header + "<plist version=\"1.0\">\n<dict>\n")
	key := func(k string) { fmt.Fprintf(&b, "\t<key>%s</key>\n", k) }
	str := func(s string) {
		b.WriteString("\t<string>")
		_ = xml.EscapeText(&b, []byte(s))
		b.WriteString("</string>\n")
	}
	log := filepath.Join(job.Directory, LogName)
	key("Label")
	str(Label)
	key("ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, arg := range []string{job.Executable, "--data-dir", job.Directory, "start"} {
		str(arg)
	}
	b.WriteString("\t</array>\n")
	key("RunAtLoad")
	b.WriteString("\t<true/>\n")
	key("ProcessType")
	str("Background")
	key("AbandonProcessGroup")
	b.WriteString("\t<true/>\n")
	key("StandardOutPath")
	str(log)
	key("StandardErrorPath")
	str(log)
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}
