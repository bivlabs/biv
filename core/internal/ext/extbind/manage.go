package extbind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func (b *Binder) Manage(ctx context.Context, s extport.Scope, call provider.ToolCall) (string, error) {
	if !s.Write {
		return "", errors.New("extension management requires the write grant")
	}
	switch call.Name {
	case "list_extensions":
		rows, err := b.inventory(ctx, s, true)
		if err != nil {
			return "", err
		}
		current, err := b.resolve(ctx, rows)
		if err != nil {
			return "", err
		}
		return describe(current)
	case "add_plugin":
		var q struct{ Source string }
		if err := json.Unmarshal(call.Arguments, &q); err != nil {
			return "", err
		}
		if q.Source == "" {
			return "", errors.New("select a plugin folder or git URL")
		}
		if !filepath.IsAbs(q.Source) && !strings.Contains(q.Source, "://") {
			q.Source = filepath.Join(s.Workspace, q.Source)
		}
		p, err := b.selectPlugin(ctx, s.DataDir, q.Source)
		if err != nil {
			return "", err
		}
		return b.reviewAdded(ctx, s, trust.KindPlugin, p.Name, call.ID)
	case "add_service":
		var q serviceInput
		if err := json.Unmarshal(call.Arguments, &q); err != nil {
			return "", err
		}
		name, err := b.addService(ctx, s, q, call.ID)
		if err != nil {
			return "", err
		}
		return b.reviewAdded(ctx, s, trust.KindMCPServer, "user/"+name, call.ID)
	default:
		return "", fmt.Errorf("unknown extension tool %q", call.Name)
	}
}

type serviceInput struct {
	Name, URL, Plugin, Server string
	Key                       *struct{ Reason string }
}

type serviceKeeper interface {
	KeepKey(ctx context.Context, resource string, key []byte) error
}

func (b *Binder) addService(ctx context.Context, s extport.Scope, q serviceInput, callID string) (string, error) {
	def := map[string]string{}
	name := q.Name
	var key []byte
	var keeper serviceKeeper
	if q.URL != "" {
		u, err := url.Parse(q.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || q.Plugin != "" || q.Server != "" {
			return "", errors.New("use one HTTP service address without embedded credentials")
		}
		if name == "" {
			name = u.Hostname()
		}
		def["url"] = q.URL
		if q.Key != nil {
			defer func() { clear(key) }()
			if keeper, key, err = askServiceKey(ctx, b, s, u, q.Key.Reason, callID); err != nil {
				return "", err
			}
		}
	} else if q.Key != nil {
		return "", errors.New("a key goes only with a service address")
	} else {
		if q.Plugin == "" || q.Server == "" {
			return "", errors.New("select both an installed plugin and its server")
		}
		if name == "" {
			name = q.Plugin + "-" + q.Server
		}
		def["plugin"], def["server"] = q.Plugin, q.Server
	}
	if strings.TrimSpace(name) == "" || len(name) > 128 || strings.ContainsAny(name, "\x00\r\n") {
		return "", errors.New("invalid service name")
	}
	b.configMu.Lock()
	defer b.configMu.Unlock()
	rows, err := b.inventory(ctx, s, false)
	if err != nil {
		return "", err
	}
	found := false
	for _, r := range rows {
		for _, srv := range r.servers {
			if srv.Config.Name == name {
				return "", fmt.Errorf("service %q is already configured", name)
			}
			if r.plugin != nil && r.plugin.Name == q.Plugin && srv.Config.Name == q.Server {
				found = true
			}
		}
	}
	if q.Plugin != "" && !found {
		return "", errors.New("no such installed plugin server")
	}
	defs, err := userDefinitions(s.DataDir)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return "", err
	}
	defs[name] = raw
	if err := saveConfig(s.DataDir, "mcp.json", map[string]any{"mcpServers": defs}); err != nil || key == nil {
		return name, err
	}
	if keeper.KeepKey(ctx, q.URL, key) != nil {
		delete(defs, name)
		return "", errors.Join(fmt.Errorf("could not keep the key for %s, so the service was not added", def["url"]),
			saveConfig(s.DataDir, "mcp.json", map[string]any{"mcpServers": defs}))
	}
	return name, nil
}

func askServiceKey(ctx context.Context, b *Binder, s extport.Scope, u *url.URL, reason, callID string) (serviceKeeper, []byte, error) {
	keeper, ok := b.options.Tokens.(serviceKeeper)
	if !ok || s.PrivateValue == nil {
		return nil, nil, errors.New("a service key cannot be taken in this conversation")
	}
	if u.Scheme != "https" && !(net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")) {
		return nil, nil, errors.New("a key is kept only for an https address")
	}
	key, err := s.PrivateValue(ctx, extport.PrivateAsk{CallID: callID, Where: u.Host, Reason: reason})
	if err == nil && len(key) == 0 {
		err = fmt.Errorf("the person did not give the key for %s, so the service was not added", u.Host)
	}
	if err != nil {
		clear(key)
		return nil, nil, err
	}
	return keeper, key, nil
}

func (b *Binder) reviewAdded(ctx context.Context, s extport.Scope, kind trust.Kind, id, callID string) (string, error) {
	rows, err := b.inventory(ctx, s, true)
	if err != nil {
		return "", err
	}
	for _, r := range rows {
		if r.subject.Kind == kind && r.subject.ID == id && r.subject.Origin == trust.OriginUser {
			if r.parent != nil {
				state, _, err := b.consent(ctx, s, r.parent, callID)
				if err != nil {
					return "", err
				}
				if state != trust.Allowed {
					break
				}
			}
			if _, _, err := b.consent(ctx, s, r, callID); err != nil {
				return "", err
			}
			break
		}
	}
	rows, err = b.inventory(ctx, s, true)
	if err != nil {
		return "", err
	}
	current, err := b.resolve(ctx, rows)
	if err != nil {
		return "", err
	}
	for _, r := range current {
		if r.subject.Kind == kind && r.subject.ID == id && r.subject.Origin == trust.OriginUser {
			if err := b.syncSkills(ctx, s, r); err != nil {
				return "", err
			}
			return describe([]resolved{r})
		}
	}
	return "", errors.New("add-on changed during review")
}
func (b *Binder) syncSkills(ctx context.Context, s extport.Scope, r resolved) error {
	if r.plugin == nil {
		return nil
	}
	cat, err := skills.OpenSQL(ctx, b.db, filepath.Join(s.DataDir, "skills"))
	if err != nil {
		return err
	}
	path := ""
	if r.state == trust.Allowed {
		path = r.plugin.SkillRoot
	}
	project := ""
	if r.parent != nil {
		project = r.parent.subject.ID
	}
	return cat.SetPluginRoot(ctx, project, r.plugin.Name, path)
}
func describe(rows []resolved) (string, error) {
	type listing struct {
		Kind    trust.Kind   `json:"kind"`
		Origin  trust.Origin `json:"origin"`
		Name    string       `json:"name"`
		State   string       `json:"state"`
		Servers []string     `json:"servers,omitempty"`
		Skills  []string     `json:"skills,omitempty"`
		Hooks   int          `json:"hooks,omitempty"`
		From    string       `json:"from,omitempty"`
	}
	out := make([]listing, 0, len(rows))
	for _, r := range rows {
		state := "waiting for a decision"
		if r.state == trust.Allowed {
			state = "on"
		} else if r.state == trust.Declined {
			state = "off"
		}
		name := r.subject.ID
		if r.subject.Kind == trust.KindMCPServer {
			name = r.servers[0].Config.Name
		}
		v := listing{Kind: r.subject.Kind, Origin: r.subject.Origin, Name: name, State: state, Hooks: len(r.hooks)}
		for _, srv := range r.servers {
			v.Servers = append(v.Servers, srv.Config.Name)
		}
		if r.plugin != nil {
			v.Skills = r.plugin.Skills
		}
		out = append(out, v)
		if r.plugin != nil {
			for _, service := range r.servers {
				out = append(out, listing{Kind: trust.KindMCPServer, Origin: trust.OriginPlugin, Name: service.Config.Name, State: state, From: r.plugin.Name})
			}
		}
	}
	data, err := json.Marshal(out)
	return string(data), err
}
