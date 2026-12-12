package extbind

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/plugins"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/protocol"
)

type entry struct {
	subject trust.Subject
	digest  trust.Fingerprint
	prompt  protocol.ExtensionNotice
	hooks   []hooks.Hook
	servers []Server
	parent  *entry
	plugin  *plugins.Installed
}

func serverItem(config mcpclient.Config, id string, digest trust.Fingerprint) *entry {
	prompt := protocol.ExtensionNotice{PromptKind: "remote", Name: config.Name}
	if address, err := url.Parse(config.URL); err == nil && address.Host != "" {
		prompt.PromptKind, prompt.Host = "host", address.Host
	}
	if config.Transport == "stdio" {
		prompt.PromptKind, prompt.Host = "local", ""
	}
	return &entry{subject: trust.Subject{Kind: trust.KindMCPServer, Origin: trust.Origin(config.Origin), ID: id}, digest: digest, prompt: prompt, servers: []Server{{config, id, digest}}}
}

func (b *Binder) inventory(ctx context.Context, s extport.Scope, injectedHooks bool) ([]*entry, error) {
	var rows []*entry
	path := filepath.Join(s.DataDir, "ext", "hooks.json")
	raw, err := configFile(s.DataDir, "hooks.json")
	if err != nil {
		return nil, err
	}
	if raw != nil {
		set, err := hooks.Parse(raw, hooks.User)
		if err != nil {
			return nil, err
		}
		fp, err := trust.DefinitionFingerprint(raw)
		if err != nil {
			return nil, err
		}
		if len(set) > 0 {
			rows = append(rows, &entry{subject: trust.Subject{Kind: trust.KindHook, Origin: trust.OriginUser, ID: path}, digest: fp, hooks: set, prompt: protocol.ExtensionNotice{PromptKind: "user_hooks", Name: path}})
		}
	}
	var src HookSources
	var project projectDefinition
	if injectedHooks && b.options.HookSources != nil {
		src, err = b.options.HookSources(ctx, s.Workspace)
		if err != nil {
			return nil, err
		}
		project.Root, err = filepath.EvalSymlinks(s.Workspace)
		if err != nil {
			return nil, err
		}
		project.Digest = src.ProjectFingerprint
		if len(src.ProjectHooks) > 0 {
			project.Hooks, err = hooks.Parse(src.ProjectHooks, hooks.Project)
			if err != nil {
				return nil, err
			}
		}
	} else {
		project, err = readProject(s.Workspace)
		if err != nil {
			if noticeErr := s.Notice(protocol.ExtensionNotice{Event: "project_off", Name: s.Workspace}, err.Error()); noticeErr != nil {
				return nil, noticeErr
			}
			project = projectDefinition{}
		}
	}
	var parent *entry
	if project.Digest != "" {
		parent = &entry{subject: trust.Subject{Kind: trust.KindProject, Origin: trust.OriginProject, ID: project.Root}, digest: project.Digest, hooks: project.Hooks, prompt: protocol.ExtensionNotice{PromptKind: "project", Name: project.Root}}
		for _, cfg := range project.Servers {
			parent.servers = append(parent.servers, Server{cfg, project.Root, project.Digest})
		}
		rows = append(rows, parent)
	}
	pins, err := b.pluginPins(ctx)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(pins)) {
		src.Plugins = append(src.Plugins, HookPlugin{Name: name, Subject: trust.Subject{Kind: trust.KindPlugin, Origin: trust.OriginUser, ID: name}, Digest: pins[name]})
	}
	installed := map[string]*entry{}
	for _, pin := range src.Plugins {
		if pin.Subject.Kind != trust.KindPlugin || (pin.Subject.Origin != trust.OriginUser && !(pin.Subject.Origin == trust.OriginProject && parent != nil)) {
			continue
		}
		p, err := plugins.Load(s.DataDir, pin.Name, pin.Digest)
		if err != nil {
			return nil, err
		}
		item := &entry{subject: pin.Subject, digest: p.Digest, plugin: &p, hooks: p.Hooks}
		if pin.Subject.Origin == trust.OriginProject {
			item.parent = parent
		}
		if p.NeedsTrustQuestion() {
			item.prompt = protocol.ExtensionNotice{PromptKind: "plugin_program", Name: p.Name}
		} else if len(p.Servers) > 0 {
			item.prompt = protocol.ExtensionNotice{PromptKind: "plugin_services", Name: p.Name}
		}
		for _, cfg := range p.Servers {
			item.servers = append(item.servers, Server{cfg, p.Name, p.Digest})
		}
		rows = append(rows, item)
		if pin.Subject.Origin == trust.OriginUser {
			installed[p.Name] = item
		}
	}
	defs, err := userDefinitions(s.DataDir)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		raw := defs[name]
		var ref struct{ Plugin, Server string }
		if err := json.Unmarshal(raw, &ref); err != nil {
			return nil, err
		}
		var cfg mcpclient.Config
		var dep *entry
		if ref.Plugin != "" {
			dep = installed[ref.Plugin]
			if dep == nil {
				return nil, fmt.Errorf("unknown installed plugin %q", ref.Plugin)
			}
			i := slices.IndexFunc(dep.servers, func(v Server) bool { return v.Config.Name == ref.Server })
			if i < 0 {
				return nil, fmt.Errorf("plugin %q has no server %q", ref.Plugin, ref.Server)
			}
			cfg = dep.servers[i].Config
			cfg.Name, cfg.Origin = name, "user"
			raw, err = json.Marshal([]any{raw, dep.digest})
			if err != nil {
				return nil, err
			}
		} else {
			cfg, err = plugins.ReadServer(name, raw, s.DataDir, "user")
			if err != nil {
				return nil, err
			}
		}
		fp, err := trust.DefinitionFingerprint(raw)
		if err != nil {
			return nil, err
		}
		item := serverItem(cfg, "user/"+name, fp)
		item.parent = dep
		rows = append(rows, item)
	}
	if b.options.Resolve != nil {
		extra, err := b.options.Resolve(ctx, s.Workspace)
		if err != nil {
			return nil, err
		}
		for _, srv := range extra {
			rows = append(rows, serverItem(srv.Config, srv.ID, srv.Fingerprint))
		}
	}
	return rows, nil
}
