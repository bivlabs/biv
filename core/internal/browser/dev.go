package browser

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

var devHosts = map[string]bool{"127.0.0.1": true, "localhost": true}

const devResolverRules = "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1"

func IsDevURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && devHosts[strings.ToLower(u.Hostname())]
}

func DevTarget(raw string) (origin string, port int, err error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.User != nil || u.Scheme != "http" && u.Scheme != "https" ||
		!devHosts[strings.ToLower(u.Hostname())] || u.Port() == "" {
		return "", 0, errors.New("a dev-server page needs an http(s) URL on 127.0.0.1 or localhost with an explicit port and no credentials")
	}
	port, err = strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return "", 0, errors.New("the dev-server port must be 1..65535")
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + u.Port(), port, nil
}

func (p *Page) allowDev(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme == "data" || u.Scheme == "blob" {
		return true
	}
	want, err := url.Parse(p.origin)
	return err == nil && u.User == nil && u.Scheme == want.Scheme && u.Port() == want.Port() &&
		devHosts[strings.ToLower(u.Hostname())]
}

func ownedDevDocument(ctx context.Context, p *Page, raw string) bool {
	if p.checkDevOwner == nil {
		return true
	}
	origin, _, err := DevTarget(raw)
	return err == nil && origin == p.origin && p.checkDevOwner(ctx) == nil
}

func liveOwnedDev(ctx context.Context, p *Page) bool {
	where, err := p.documentLocation(ctx)
	return err == nil && ownedDevDocument(ctx, p, where.URL)
}
