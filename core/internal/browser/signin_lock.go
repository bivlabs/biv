package browser

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

var errSigninWindowOpen = errors.New("a Biv sign-in window is still open on it")

func signinLockPID(target string) (int, bool) {
	i := strings.LastIndexByte(target, '-')
	if i < 0 {
		return 0, false
	}
	pid, err := strconv.Atoi(target[i+1:])
	return pid, err == nil && pid > 0
}

func signinWindowLive(data string) bool {
	target, err := os.Readlink(filepath.Join(data, "SingletonLock"))
	if err != nil {
		return false
	}
	pid, ok := signinLockPID(target)
	if !ok {
		return false
	}
	err = syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func removeSignin(dir string) error {
	if signinWindowLive(filepath.Join(dir, "data")) {
		return fmt.Errorf("%s: %w", dir, errSigninWindowOpen)
	}
	unlock, err := lockProfile(dir)
	if err != nil {
		return err
	}
	return errors.Join(os.RemoveAll(dir), unlock())
}

func signinForgettable(m *Manager, name, own string) ([]KeptSite, error) {
	sites, err := signins(m, true)
	if err != nil {
		return nil, err
	}
	sites = slices.DeleteFunc(sites, func(s KeptSite) bool {
		host := signinHost(s.Origin)
		return s.Site != name && host != name && host != "www."+name
	})
	if len(sites) == 0 {
		return nil, ErrNoSignin
	}
	for _, s := range sites {
		if data := filepath.Join(m.root, "profiles", signinProfile(s.Origin), "data"); data != own && signinWindowLive(data) {
			return nil, fmt.Errorf("Biv cannot forget its sign-in to %s yet: %w; quit that window first", s.Site, errSigninWindowOpen)
		}
	}
	return sites, nil
}

func signinOwnWindow(m *Manager, workspace, runID string) string {
	m.pagesMu.Lock()
	defer m.pagesMu.Unlock()
	if p := m.pages[pageKey(workspace, runID)]; p != nil && p.window {
		return p.dataDir
	}
	return ""
}

func clearSharedFolder(dir string) (err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if signinWindowLive(dir) {
		return fmt.Errorf("%s: %w", dir, errSigninWindowOpen)
	}
	unlock, err := lockProfile(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	for _, e := range entries {
		if e.Name() == "lease" || strings.HasPrefix(e.Name(), "workspace-") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func clearPendingSignins(m *Manager) []error {
	entries, err := os.ReadDir(filepath.Join(m.root, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), signinPrefix) {
			continue
		}
		if p, dir, err := m.profile(e.Name()); err == nil && p.Kept && !p.Ready {
			errs = append(errs, removeSignin(dir))
		}
	}
	return errs
}

func signinClosing(err error) error {
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	return errors.Join(slices.DeleteFunc(errs, func(e error) bool {
		return errors.Is(e, errSigninWindowOpen) || errors.Is(e, errBrowserBusy)
	})...)
}
