package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

var profileName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

var (
	ErrNotConfigured  = errors.New("Chromium is not configured; use biv-core browser configure")
	ErrProfile        = errors.New("browser profile is not configured; use biv-core browser profile")
	ErrProfileBusy    = errors.New("browser profile is already in use")
	ErrProfilePending = errors.New("profile setup pending; owner sign-in and biv-core browser profile ready are required")
	ErrConfiguration  = errors.New("browser configuration is unreadable or invalid")
	ErrExecutable     = errors.New("configured browser executable is unavailable")
)

type Config struct {
	Executable string `json:"executable"`
}

type Profile struct {
	Name    string   `json:"name"`
	Origins []string `json:"origins"`
	Ready   bool     `json:"ready"`
	Kept    bool     `json:"kept,omitempty"`
	Site    string   `json:"site,omitempty"`
}

type Manager struct {
	Installed  bool
	home       func() (string, error)
	apps       string
	launch     launchDriver
	owner      ownerWindows
	root       string
	ctx        context.Context
	cancel     context.CancelFunc
	pool       *admission.Pool
	allowLocal bool
	pagesMu    sync.Mutex
	pages      map[string]*Page
	previews   previewPages
	proxy      refusingProxy
}

func New(root string) *Manager {
	return NewWithAdmission(context.Background(), root, admission.New(admission.Limits{
		Total: 2, PerWorkspace: 1, QueueTotal: 64, QueuePerWorkspace: 16,
	}))
}

func NewWithAdmission(ctx context.Context, root string, pool *admission.Pool) *Manager {
	ctx, cancel := context.WithCancel(ctx)
	return &Manager{root: root, ctx: ctx, cancel: cancel, pool: pool, launch: launchPipe, owner: systemOwnerWindows(),
		home: os.UserHomeDir, apps: "/Applications"}
}

func (m *Manager) Scheduling(workspace string) (admission.Snapshot, <-chan struct{}) {
	return m.pool.Snapshot(workspace)
}

func (m *Manager) Close() error {
	m.cancel()
	m.pagesMu.Lock()
	open := make([]*Page, 0, len(m.pages))
	for _, p := range m.pages {
		open = append(open, p)
	}
	m.pagesMu.Unlock()
	for _, p := range open {
		_ = p.close()
	}
	previews := m.previews.close()
	m.pool.Close()
	drained := m.pool.Drain(context.Background())
	return errors.Join(previews, drained, m.proxy.close(), signinClosing(m.ClearShared()))
}

func (m *Manager) Configure(config Config) error {
	if !filepath.IsAbs(config.Executable) {
		return errors.New("Chromium executable must be an absolute path")
	}
	info, err := os.Stat(config.Executable)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("Chromium path must name an executable file")
	}
	return saveJSON(filepath.Join(m.root, "config.json"), config)
}

func (m *Manager) Configuration() (_ Config, err error) {
	var config Config
	file, err := os.OpenFile(filepath.Join(m.root, "config.json"), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return config, ErrNotConfigured
	}
	if err != nil {
		return config, ErrConfiguration
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return config, ErrConfiguration
	}
	data, err := io.ReadAll(io.LimitReader(file, (16<<10)+1))
	if err != nil || len(data) > 16<<10 {
		return config, ErrConfiguration
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return config, ErrConfiguration
	}
	if !filepath.IsAbs(config.Executable) {
		return config, ErrNotConfigured
	}
	return config, nil
}

type Readiness struct {
	Configured bool `json:"configured"`
	Executable bool `json:"executable"`
}

func (m *Manager) Inspect() (Readiness, error) {
	if err := m.ctx.Err(); err != nil {
		return Readiness{}, err
	}
	config, err := m.Configuration()
	if err != nil {
		return Readiness{}, err
	}
	state := Readiness{Configured: true}
	info, err := os.Stat(config.Executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return state, ErrExecutable
	}
	state.Executable = true
	return state, nil
}

func (m *Manager) CreateProfile(profile Profile) error {
	if !profileName.MatchString(profile.Name) || len(profile.Origins) == 0 || len(profile.Origins) > 16 {
		return errors.New("profile requires a short lowercase name and 1..16 HTTPS origins")
	}
	seen := make(map[string]bool)
	for _, origin := range profile.Origins {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
			u.String() != u.Scheme+"://"+u.Host || seen[origin] {
			return errors.New("profile origins must be unique HTTPS origins without paths")
		}
		seen[origin] = true
	}
	path := filepath.Join(m.root, "profiles", profile.Name)
	if profile.Ready {
		return errors.New("new profiles start with owner setup pending")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return err
	}
	return saveJSON(filepath.Join(path, "profile.json"), profile)
}

func (m *Manager) MarkReady(name string) (err error) {
	profile, directory, err := m.profile(name)
	if err != nil {
		return err
	}
	unlock, err := lockProfile(directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	profile.Ready = true
	return saveJSON(filepath.Join(directory, "profile.json"), profile)
}

func (m *Manager) profile(name string) (Profile, string, error) {
	if !profileName.MatchString(name) {
		return Profile{}, "", ErrProfile
	}
	directory := filepath.Join(m.root, "profiles", name)
	data, err := os.ReadFile(filepath.Join(directory, "profile.json"))
	if err != nil {
		return Profile{}, "", errors.Join(ErrProfile, err)
	}
	var profile Profile
	if json.Unmarshal(data, &profile) != nil || profile.Name != name || len(profile.Origins) == 0 {
		return Profile{}, "", ErrProfile
	}
	return profile, directory, nil
}

func lockProfile(directory string) (func() error, error) {
	file, err := os.OpenFile(filepath.Join(directory, "lease"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(ErrProfileBusy, file.Close())
	}
	return file.Close, nil
}

func (m *Manager) Login(ctx context.Context, name string) (err error) {
	config, err := m.Configuration()
	if err != nil {
		return err
	}
	profile, directory, err := m.profile(name)
	if err != nil {
		return err
	}
	unlock, err := lockProfile(directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	cmd := loginCommand(ctx, config.Executable, filepath.Join(directory, "data"), profile.Origins[0])
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Run()
}

func saveJSON(path string, value any) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	_, writeErr := file.Write(append(data, '\n'))
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("save browser configuration: %w", err)
	}
	return nil
}
