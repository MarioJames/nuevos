// Package installed keeps the plugins of a workspace and serves what they bring
// without a connection: skills, agents and apps.
package installed

import (
	"context"
	"encoding/json"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/server"
)

// Plugin is an installed plugin as lists show it.
type Plugin struct {
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Version     string    `json:"version"`
	Author      string    `json:"author"`
	Source      string    `json:"source" doc:"the address it came from, empty for an uploaded file"`
	Company     bool      `json:"company" doc:"the company provides it: it is always on and cannot be changed"`
	Builtin     bool      `json:"builtin" doc:"first-party plugin shipped with nuevos; can be switched on or off, cannot be removed"`
	Enabled     bool      `json:"enabled"`
	Skills      int       `json:"skills"`
	Servers     int       `json:"servers"`
	Agents      int       `json:"agents"`
	App         bool      `json:"app"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Detail struct {
	Plugin   Plugin      `json:"plugin"`
	Contents pack.Plugin `json:"contents"`
	// Agreed: somebody has agreed to the permissions the plugin asks for.
	// For a plugin of the company that is the operator, by providing it.
	Agreed bool     `json:"agreed"`
	Files  []string `json:"files" nullable:"false"`
}

// Imported is the answer to an import. An archive with several plugins installs
// nothing until the caller names the wanted ones.
type Imported struct {
	Installed []Plugin `json:"installed" nullable:"false"`
	Found     []Choice `json:"found" nullable:"false"`
}

type Choice struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// App is an app that is ready to open.
type App struct {
	Plugin      string        `json:"plugin"`
	Title       string        `json:"title"`
	URL         string        `json:"url"`
	Icon        string        `json:"icon"`
	Area        string        `json:"area" enum:"app,settings"`
	Permissions server.Grants `json:"permissions"`
}

type Service struct {
	DB    *pgxpool.Pool
	Allow []netip.Prefix // see package public
	// Forget removes connections and secrets when a plugin goes.
	Forget func(ctx context.Context, tx pgx.Tx, tenant, plugin string) error
	// Offers resolves the engine's Runner for the block-action proxy. It is
	// wired by the module opener; modules open in any order, so the Runner
	// is looked up when a request comes in, not here.
	Offers *module.Offers
	// Signal tells the open pages of a tenant that the builtin states of
	// this module changed, once their transaction commits.
	Signal func(ctx context.Context, tx pgx.Tx, tenant, subject string) error

	company  []pack.Found
	allow    map[string][]string
	builtins []builtinEntry
}

// Plugins returns what a workspace can use right now: switched on, or the company's.
// Builtin plugins count only while they are enabled for the tenant.
func (s *Service) Plugins(ctx context.Context, tenant string) ([]pack.Installed, error) {
	rows, err := s.dbPlugins(ctx, tenant, true)
	if err != nil {
		return nil, err
	}
	out := make([]pack.Installed, 0, len(rows)+len(s.company)+len(s.builtins))
	for _, p := range rows {
		if _, isBuiltin := s.builtinByName(p.Name); isBuiltin {
			continue
		}
		out = append(out, pack.Installed{Plugin: p.Contents})
	}
	for _, f := range s.company {
		if _, isBuiltin := s.builtinByName(f.Plugin.Name); isBuiltin {
			continue
		}
		if s.companyAllowed(f, tenant) {
			out = append(out, pack.Installed{Plugin: normalize(f.Plugin), Company: true})
		}
	}
	enabled, err := s.enabledBuiltins(ctx, tenant)
	if err != nil {
		return nil, err
	}
	for _, e := range enabled {
		out = append(out, pack.Installed{Plugin: normalize(e.found.Plugin)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Plugin.Name < out[j].Plugin.Name })
	return out, nil
}

// PluginFiles and PluginAgents implement module.Plugins.
func (s *Service) PluginFiles(ctx context.Context, tenant string, grant json.RawMessage) (map[string][]byte, error) {
	files := map[string][]byte{}
	rows, err := s.DB.Query(ctx, `SELECT f.plugin, f.path, f.data FROM plugins.files f
		JOIN plugins.plugins p ON p.tenant = f.tenant AND p.name = f.plugin
		WHERE f.tenant = $1 AND p.enabled ORDER BY f.plugin, f.path`, tenant)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var plugin, path string
		var data []byte
		if err := rows.Scan(&plugin, &path, &data); err != nil {
			rows.Close()
			return nil, err
		}
		if _, isBuiltin := s.builtinByName(plugin); isBuiltin {
			continue
		}
		if !pack.Granted(grant, plugin) {
			continue
		}
		if data == nil {
			data = []byte{}
		}
		files[plugin+"/"+path] = data
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, f := range s.company {
		if _, isBuiltin := s.builtinByName(f.Plugin.Name); isBuiltin {
			continue
		}
		if !s.companyAllowed(f, tenant) || !pack.Granted(grant, f.Plugin.Name) {
			continue
		}
		for path, data := range f.Files {
			if data == nil {
				data = []byte{}
			}
			files[f.Plugin.Name+"/"+path] = data
		}
	}
	enabled, err := s.enabledBuiltins(ctx, tenant)
	if err != nil {
		return nil, err
	}
	for _, e := range enabled {
		if !pack.Granted(grant, e.def.Name) {
			continue
		}
		for path, data := range e.found.Files {
			if data == nil {
				data = []byte{}
			}
			files[e.def.Name+"/"+path] = data
		}
	}
	return files, nil
}

func (s *Service) PluginAgents(ctx context.Context, tenant string) ([]module.PluginAgent, error) {
	out := []module.PluginAgent{}
	rows, err := s.dbPlugins(ctx, tenant, true)
	if err != nil {
		return nil, err
	}
	for _, p := range rows {
		if _, isBuiltin := s.builtinByName(p.Name); isBuiltin {
			continue
		}
		title := titleOf(p.Contents, p.Name)
		for _, a := range p.Contents.Agents {
			var data []byte
			err := s.DB.QueryRow(ctx, `SELECT data FROM plugins.files WHERE tenant = $1 AND plugin = $2 AND path = $3`,
				tenant, p.Name, a.Path).Scan(&data)
			if err != nil && !isNoRows(err) {
				return nil, err
			}
			out = append(out, module.PluginAgent{
				ID: p.Name + ":" + a.Name, Plugin: title, Name: a.Name, Description: a.Description,
				System: pack.Instructions(p.Name, data),
			})
		}
	}
	for _, f := range s.company {
		if _, isBuiltin := s.builtinByName(f.Plugin.Name); isBuiltin {
			continue
		}
		if !s.companyAllowed(f, tenant) {
			continue
		}
		p := normalize(f.Plugin)
		title := titleOf(p, p.Name)
		for _, a := range p.Agents {
			out = append(out, module.PluginAgent{
				ID: p.Name + ":" + a.Name, Plugin: title, Name: a.Name, Description: a.Description,
				System: pack.Instructions(p.Name, f.Files[a.Path]),
			})
		}
	}
	enabled, err := s.enabledBuiltins(ctx, tenant)
	if err != nil {
		return nil, err
	}
	for _, e := range enabled {
		p := normalize(e.found.Plugin)
		title := titleOf(p, p.Name)
		for _, a := range p.Agents {
			out = append(out, module.PluginAgent{
				ID: p.Name + ":" + a.Name, Plugin: title, Name: a.Name, Description: a.Description,
				System: pack.Instructions(p.Name, e.found.Files[a.Path]),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Plugin != out[j].Plugin {
			return out[i].Plugin < out[j].Plugin
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// AppGrants implements server.Apps. It runs on every request for an app and is
// not cached, so switching a plugin off counts at once.
func (s *Service) AppGrants(ctx context.Context, tenant, plugin string) (server.Grants, error) {
	forbidden := server.Fail(403, "forbidden", "this app is not installed")
	p, ok, err := s.dbPlugin(ctx, tenant, plugin)
	if err != nil {
		return nil, err
	}
	if ok {
		if !p.Enabled || !p.Agreed || p.Contents.App == nil {
			return nil, forbidden
		}
		var g server.Grants
		if err := json.Unmarshal([]byte(p.AllowedRaw), &g); err != nil {
			return nil, err
		}
		return nonNilGrants(g), nil
	}
	f, allowed := s.companyAllowedByName(tenant, plugin)
	if !allowed || f.Plugin.App == nil {
		return nil, forbidden
	}
	return nonNilGrants(f.Plugin.Permissions), nil
}

// Allowed returns what a plugin may do in the workspace now, for the plugin
// tokens. A page is not needed for it.
func (s *Service) Allowed(ctx context.Context, tenant, plugin string) (server.Grants, error) {
	forbidden := server.Fail(403, "forbidden", "this plugin is not installed")
	p, ok, err := s.dbPlugin(ctx, tenant, plugin)
	if err != nil {
		return nil, err
	}
	if ok {
		if !p.Enabled {
			return nil, forbidden
		}
		if !p.Agreed {
			return server.Grants{}, nil
		}
		var g server.Grants
		if err := json.Unmarshal([]byte(p.AllowedRaw), &g); err != nil {
			return nil, err
		}
		return nonNilGrants(g), nil
	}
	if f, allowed := s.companyAllowedByName(tenant, plugin); allowed {
		return nonNilGrants(f.Plugin.Permissions), nil
	}
	return nil, forbidden
}

func (s *Service) Page(ctx context.Context, tenant, plugin string) (string, error) {
	p, ok, err := s.dbPlugin(ctx, tenant, plugin)
	if err != nil {
		return "", err
	}
	if ok {
		if !p.Enabled || p.Contents.App == nil {
			return "", nil
		}
		return p.Contents.App.URL, nil
	}
	if f, allowed := s.companyAllowedByName(tenant, plugin); allowed && f.Plugin.App != nil {
		return f.Plugin.App.URL, nil
	}
	return "", nil
}

// Skill is the one tool that skills need. It is absent when there are none.
const Skill = "skill"

func normalize(p pack.Plugin) pack.Plugin {
	if p.Skills == nil {
		p.Skills = []pack.Skill{}
	}
	if p.Servers == nil {
		p.Servers = []pack.Server{}
	} else {
		servers := slices.Clone(p.Servers)
		for i := range servers {
			if servers[i].Headers == nil {
				servers[i].Headers = map[string]string{}
			}
			if servers[i].Values == nil {
				servers[i].Values = []string{}
			}
		}
		p.Servers = servers
	}
	if p.Agents == nil {
		p.Agents = []pack.Agent{}
	}
	if p.Values == nil {
		p.Values = []pack.Value{}
	}
	if p.Skipped == nil {
		p.Skipped = []pack.Skipped{}
	}
	if p.App != nil {
		app := *p.App
		if app.Area == "" {
			app.Area = "app"
		}
		p.App = &app
	}
	return p
}

func nonNilGrants(g server.Grants) server.Grants {
	if g == nil {
		return server.Grants{}
	}
	return maps.Clone(g)
}

func titleOf(p pack.Plugin, fallback string) string {
	if p.Title != "" {
		return p.Title
	}
	if p.Name != "" {
		return p.Name
	}
	return fallback
}

func cleanNames(names []string) []string {
	out := []string{}
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func splitNames(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return cleanNames(strings.Split(s, ","))
}
