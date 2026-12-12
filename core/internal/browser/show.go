package browser

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type Visits struct {
	mu   sync.Mutex
	seen map[[32]byte]struct{}
}

func (v *Visits) Record(raw string) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil {
		v.seen = make(map[[32]byte]struct{})
	}
	if len(v.seen) < 4096 {
		v.seen[sha256.Sum256([]byte(raw))] = struct{}{}
	}
}

type ShowRequest struct {
	URL, Workspace string
	Pages          map[string]string
	Visits         *Visits
	OwnsPort       func(context.Context, int) bool
	Open           func(context.Context, string) error
}

func Show(ctx context.Context, r ShowRequest) error {
	raw := r.URL
	invalid := errors.New("choose this run's dev server, a page this run visited, or a workspace .html file")
	if raw == "" || strings.HasPrefix(raw, "-") || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\\\x00\r\n\t") {
		return invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return invalid
	}
	switch u.Scheme {
	case "https", "http":
		if u.Hostname() == "" || u.Opaque != "" {
			return invalid
		}
		if IsDevURL(raw) {
			_, port, err := DevTarget(raw)
			if err != nil || r.OwnsPort == nil || !r.OwnsPort(ctx, port) {
				return invalid
			}
		} else {
			if u.Scheme != "https" || r.Visits == nil {
				return invalid
			}
			r.Visits.mu.Lock()
			_, ok := r.Visits.seen[sha256.Sum256([]byte(raw))]
			r.Visits.mu.Unlock()
			if !ok {
				return invalid
			}
		}
	case "", "file":
		if u.Host != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.HasPrefix(raw, "//") || !strings.EqualFold(filepath.Ext(u.Path), ".html") {
			return invalid
		}
		root, err := filepath.EvalSymlinks(r.Workspace)
		if err != nil {
			return err
		}
		path := u.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		inside := err == nil && filepath.IsLocal(rel)
		if !inside && !listedPage(r.Pages, path) || !strings.EqualFold(filepath.Ext(path), ".html") {
			return invalid
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
			return invalid
		}
		raw = (&url.URL{Scheme: "file", Path: path}).String()
	default:
		return invalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.Open(ctx, raw)
}

func listedPage(pages map[string]string, path string) bool {
	for page, folder := range pages {
		listed, err := filepath.EvalSymlinks(page)
		if err != nil || listed != path {
			continue
		}
		if dir, err := filepath.EvalSymlinks(folder); err == nil {
			if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	return false
}
