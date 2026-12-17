// Package plugins installs plugins in a workspace. A plugin is a folder that can
// bring skills, remote servers, agents and an app. See https://agent-plugins.org.
package plugins

import (
	"context"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/connect"
	"github.com/MarioJames/nuevos/modules/plugins/internal/installed"
	"github.com/MarioJames/nuevos/modules/plugins/internal/store"
	"github.com/MarioJames/nuevos/platform/config"
	"github.com/MarioJames/nuevos/platform/public"
)

func Open(ctx context.Context, d module.Deps) (module.Parts, error) {
	var cfg struct {
		Dir   string              `json:"dir"`   // a folder with one folder for each plugin of the company
		Allow map[string][]string `json:"allow"` // plugin in dir to the workspaces that may use it, or "*"
	}
	if err := config.Read(d.Config, &cfg); err != nil {
		return module.Parts{}, err
	}
	if err := d.Migrate(ctx, store.Migrations); err != nil {
		return module.Parts{}, err
	}
	networks, err := public.Networks()
	if err != nil {
		return module.Parts{}, err
	}
	own := &installed.Service{DB: d.DB, Allow: networks}
	if err := own.Company(cfg.Dir, cfg.Allow); err != nil {
		return module.Parts{}, err
	}
	remote := &connect.Service{DB: d.DB, Secrets: d.Secrets, Allow: networks, Plugins: own.Plugins}
	own.Forget = remote.Forget
	own.Routes(d.API)
	remote.Routes(d.API)
	d.Offers.Add(own)
	return module.Parts{Tools: toolset{own, remote}, Close: remote.Close}, nil
}

// toolset puts the skills and the tools of remote servers together.
type toolset struct {
	own    *installed.Service
	remote *connect.Service
}

func (t toolset) Tools(ctx context.Context, s module.Scope) ([]module.Tool, error) {
	own, err := t.own.Tools(ctx, s)
	if err != nil {
		return nil, err
	}
	remote, err := t.remote.Tools(ctx, s)
	return append(own, remote...), err
}

func (t toolset) Brief(ctx context.Context, s module.Scope) (string, error) {
	return t.remote.Brief(ctx, s)
}

func (t toolset) Call(ctx context.Context, s module.Scope, name, arguments string) (string, error) {
	if name == installed.Skill {
		return t.own.Call(ctx, s, name, arguments)
	}
	return t.remote.Call(ctx, s, name, arguments)
}
