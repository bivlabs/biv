package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const signinPrefix = "site-"

var ErrNoSignin = errors.New("Biv keeps no sign-in for that site")

type KeptSite struct {
	Site   string `json:"site"`
	Origin string `json:"origin"`
}

type signinTarget struct {
	dir, data, origin, site string
	profile                 Profile
}

func signinProfile(origin string) string {
	sum := sha256.Sum256([]byte(origin))
	return signinPrefix + hex.EncodeToString(sum[:8])
}

func signinHost(origin string) string { return strings.TrimPrefix(origin, "https://") }

func signinName(raw string) string {
	name := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "https://"), "/")
	if name == "" || strings.ContainsAny(name, "/?#@\\ ") || !strings.Contains(name, ".") {
		return ""
	}
	return signinHost(siteOrigin("https://" + name))
}

func signinSite(said, origin string) (string, error) {
	host := signinHost(origin)
	if strings.TrimSpace(said) == "" {
		return host, nil
	}
	name := signinName(said)
	if name != "" && (name == host || strings.HasSuffix(host, "."+name)) {
		return name, nil
	}
	return "", errors.New("site must name the open page's site")
}

func keptOrigins(origin string) []string {
	if origin == "" {
		return nil
	}
	return []string{origin}
}

func keptFolder(m *Manager, raw string) (origin, dir string, ok bool) {
	origin = siteOrigin(raw)
	if origin == "" {
		return "", "", false
	}
	p, dir, err := m.profile(signinProfile(origin))
	return origin, dir, err == nil && p.Ready && keptProfile(p, origin)
}

func keptWindow(m *Manager, raw string) string {
	if origin, _, ok := keptFolder(m, raw); ok {
		return origin
	}
	return ""
}

func keptProfile(p Profile, origin string) bool {
	return p.Kept && len(p.Origins) == 1 && p.Origins[0] == origin && p.Name == signinProfile(origin)
}

func lockWindow(m *Manager, request OpenRequest, masked bool) (dir, kept string, unlock func() error, err error) {
	if masked {
		if origin, profileDir, ok := keptFolder(m, request.URL); ok {
			dir = filepath.Join(profileDir, "data")
			unlock, err = lockWindowFolder(m.root, profileDir, dir)
			return dir, origin, unlock, err
		}
	}
	dir, unlock, err = m.lockBivProfile()
	return dir, "", unlock, err
}

func switchWindowFolder(root string, owned func() error, lease, data string) (func() error, error) {
	if err := owned(); err != nil {
		return nil, err
	}
	return lockWindowFolder(root, lease, data)
}

func prepareSignin(m *Manager, origin, said string) (*signinTarget, error) {
	if origin == "" {
		return nil, errors.New("keeping a sign-in needs an open HTTPS page")
	}
	site, err := signinSite(said, origin)
	if err != nil {
		return nil, err
	}
	name := signinProfile(origin)
	p, dir, err := m.profile(name)
	switch {
	case errors.Is(err, os.ErrNotExist):
		p = Profile{Name: name, Origins: []string{origin}, Kept: true, Site: site}
		if err := m.CreateProfile(p); err != nil {
			return nil, err
		}
		dir = filepath.Join(m.root, "profiles", name)
	case err != nil:
		return nil, err
	case !keptProfile(p, origin):
		return nil, errors.New("another browser profile already uses this site's name")
	}
	return &signinTarget{dir: dir, data: filepath.Join(dir, "data"), origin: origin, site: site, profile: p}, nil
}

func (t *signinTarget) ready() error {
	p := t.profile
	p.Ready, p.Site = true, t.site
	return saveJSON(filepath.Join(t.dir, "profile.json"), p)
}

func (t *signinTarget) dropNew() error {
	if t == nil || t.profile.Ready {
		return nil
	}
	return os.RemoveAll(t.dir)
}

func (m *Manager) KeepSite(ctx context.Context, workspace, runID, site, reason string, ask func(context.Context, string) (bool, error)) (HandoffResult, error) {
	return m.handoff(ctx, workspace, runID, reason, ask, func(origin string) (*signinTarget, error) {
		return prepareSignin(m, origin, site)
	})
}

func (m *Manager) KeptSites() ([]KeptSite, error) {
	return signins(m, false)
}

func signins(m *Manager, pending bool) ([]KeptSite, error) {
	entries, err := os.ReadDir(filepath.Join(m.root, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return []KeptSite{}, nil
	}
	if err != nil {
		return nil, err
	}
	sites := []KeptSite{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), signinPrefix) {
			continue
		}
		p, _, err := m.profile(e.Name())
		if err != nil || len(p.Origins) != 1 || !keptProfile(p, p.Origins[0]) || !p.Ready && !pending {
			continue
		}
		site := p.Site
		if site == "" {
			site = signinHost(p.Origins[0])
		}
		sites = append(sites, KeptSite{Site: site, Origin: p.Origins[0]})
	}
	slices.SortFunc(sites, func(a, b KeptSite) int { return strings.Compare(a.Site, b.Site) })
	return sites, nil
}

func (m *Manager) ForgetSite(workspace, runID, said string) (_ []KeptSite, err error) {
	name := signinName(said)
	if name == "" {
		return nil, errors.New("forget needs a site name such as example.com")
	}
	root, err := lockBrowserRoot(m.root)
	if own := signinOwnWindow(m, workspace, runID); errors.Is(err, errBrowserBusy) && own != "" {
		if _, err := signinForgettable(m, name, own); err != nil {
			return nil, err
		}
		m.closePage(workspace, runID)
		root, err = lockBrowserRoot(m.root)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoSignin
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	sites, err := signinForgettable(m, name, "")
	if err != nil {
		return nil, err
	}
	for _, s := range sites {
		if err := removeSignin(filepath.Join(m.root, "profiles", signinProfile(s.Origin))); err != nil {
			return nil, err
		}
	}
	return sites, nil
}

func (m *Manager) ClearShared() (err error) {
	root, err := lockBrowserRoot(m.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	errs := append([]error{clearSharedFolder(filepath.Join(m.root, "biv"))}, clearPendingSignins(m)...)
	return errors.Join(append(errs, root.Close())...)
}
