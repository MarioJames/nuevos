package installed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/server"
)

const dbColumns = `name, source, contents::text, enabled, allowed IS NOT NULL, coalesce(allowed::text, ''), updated_at`

type dbPlugin struct {
	Name       string
	Source     string
	Contents   pack.Plugin
	Enabled    bool
	Agreed     bool
	AllowedRaw string
	UpdatedAt  time.Time
}

func scanDBPlugin(scan func(...any) error) (dbPlugin, error) {
	var p dbPlugin
	var contents string
	err := scan(&p.Name, &p.Source, &contents, &p.Enabled, &p.Agreed, &p.AllowedRaw, &p.UpdatedAt)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal([]byte(contents), &p.Contents); err != nil {
		return p, err
	}
	// Rows saved before permissions belonged to the plugin hold them in
	// contents.app.permissions. Read those as the permissions of the plugin.
	if len(p.Contents.Permissions) == 0 {
		var legacy struct {
			App *struct {
				Permissions server.Grants `json:"permissions"`
			} `json:"app"`
		}
		if err := json.Unmarshal([]byte(contents), &legacy); err == nil && legacy.App != nil {
			p.Contents.Permissions = legacy.App.Permissions
		}
	}
	p.Contents = normalize(p.Contents)
	return p, nil
}

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func getDBPlugin(ctx context.Context, q rowQuerier, tenant, name string) (dbPlugin, bool, error) {
	p, err := scanDBPlugin(q.QueryRow(ctx, `SELECT `+dbColumns+` FROM plugins.plugins WHERE tenant = $1 AND name = $2`, tenant, name).Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return dbPlugin{}, false, nil
	}
	if err != nil {
		return dbPlugin{}, false, err
	}
	return p, true, nil
}

func (s *Service) dbPlugin(ctx context.Context, tenant, name string) (dbPlugin, bool, error) {
	return getDBPlugin(ctx, s.DB, tenant, name)
}

func (s *Service) dbPlugins(ctx context.Context, tenant string, enabledOnly bool) ([]dbPlugin, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+dbColumns+` FROM plugins.plugins WHERE tenant = $1 AND (NOT $2 OR enabled)`, tenant, enabledOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dbPlugin{}
	for rows.Next() {
		p, err := scanDBPlugin(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func installedPlugin(p dbPlugin) Plugin {
	return Plugin{
		Name: p.Name, Title: titleOf(p.Contents, p.Name), Description: p.Contents.Description,
		Version: p.Contents.Version, Author: p.Contents.Author, Source: p.Source,
		Enabled: p.Enabled, Skills: len(p.Contents.Skills), Servers: len(p.Contents.Servers),
		Agents: len(p.Contents.Agents), App: p.Contents.App != nil, UpdatedAt: p.UpdatedAt,
	}
}

func companyPlugin(f pack.Found) Plugin {
	p := normalize(f.Plugin)
	return Plugin{
		Name: p.Name, Title: titleOf(p, p.Name), Description: p.Description,
		Version: p.Version, Author: p.Author, Company: true, Enabled: true,
		Skills: len(p.Skills), Servers: len(p.Servers), Agents: len(p.Agents), App: p.App != nil,
	}
}

func (s *Service) listItems(ctx context.Context, tenant string) (server.List[Plugin], error) {
	rows, err := s.dbPlugins(ctx, tenant, false)
	if err != nil {
		return server.List[Plugin]{}, err
	}
	items := make([]Plugin, 0, len(rows)+len(s.company)+len(s.builtins))
	for _, p := range rows {
		if _, isBuiltin := s.builtinByName(p.Name); isBuiltin {
			continue
		}
		items = append(items, installedPlugin(p))
	}
	for _, f := range s.company {
		if _, isBuiltin := s.builtinByName(f.Plugin.Name); isBuiltin {
			continue
		}
		if s.companyAllowed(f, tenant) {
			items = append(items, companyPlugin(f))
		}
	}
	builtins, err := s.builtinItems(ctx, tenant)
	if err != nil {
		return server.List[Plugin]{}, err
	}
	items = append(items, builtins...)
	// Company plugins first, then the builtin ones, then the installed ones;
	// within each group by title.
	rank := func(p Plugin) int {
		switch {
		case p.Company:
			return 0
		case p.Builtin:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if rank(items[i]) != rank(items[j]) {
			return rank(items[i]) < rank(items[j])
		}
		a, b := strings.ToLower(items[i].Title), strings.ToLower(items[j].Title)
		if a != b {
			return a < b
		}
		if items[i].Title != items[j].Title {
			return items[i].Title < items[j].Title
		}
		return items[i].Name < items[j].Name
	})
	return server.List[Plugin]{Items: items, Total: len(items)}, nil
}

func (s *Service) detail(ctx context.Context, tenant, name string) (Detail, error) {
	if e, isBuiltin := s.builtinByName(name); isBuiltin {
		return s.builtinDetail(ctx, tenant, e)
	}
	p, ok, err := s.dbPlugin(ctx, tenant, name)
	if err != nil {
		return Detail{}, err
	}
	if ok {
		paths := []string{}
		rows, err := s.DB.Query(ctx, `SELECT path FROM plugins.files WHERE tenant = $1 AND plugin = $2 ORDER BY path`, tenant, name)
		if err != nil {
			return Detail{}, err
		}
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				rows.Close()
				return Detail{}, err
			}
			paths = append(paths, path)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Detail{}, err
		}
		rows.Close()
		return Detail{
			Plugin: installedPlugin(p), Contents: p.Contents,
			Agreed: p.Agreed, Files: paths,
		}, nil
	}
	if f, allowed := s.companyAllowedByName(tenant, name); allowed {
		contents := normalize(f.Plugin)
		paths := make([]string, 0, len(f.Files))
		for path := range f.Files {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		return Detail{
			Plugin: companyPlugin(f), Contents: contents,
			Agreed: true, Files: paths,
		}, nil
	}
	return Detail{}, server.NotFound("plugin")
}

func sameApp(old, next *pack.App) bool {
	if old == nil || next == nil {
		return old == nil && next == nil
	}
	return old.URL == next.URL
}

// sameServers tells whether what people saved for a plugin still goes to the same places.
func sameServers(old, next []pack.Server) bool {
	return slices.EqualFunc(old, next, func(a, b pack.Server) bool {
		return a.Name == b.Name && a.URL == b.URL && a.SSE == b.SSE && maps.Equal(a.Headers, b.Headers)
	})
}

func (s *Service) save(ctx context.Context, me *server.Caller, source string, found []pack.Found) ([]Plugin, error) {
	if len(found) == 0 {
		return []Plugin{}, nil
	}
	seen := map[string]bool{}
	for _, f := range found {
		name := f.Plugin.Name
		if name == "" {
			return nil, server.Invalid("a plugin has no name")
		}
		if name == "callback" {
			return nil, server.Invalid(`a plugin cannot be named "callback"`)
		}
		if seen[name] {
			return nil, server.Invalid(fmt.Sprintf("two plugins are named %q", name))
		}
		seen[name] = true
		if _, ok := s.companyByName(name); ok {
			return nil, server.Conflict(fmt.Sprintf("a plugin named %q is provided by the company", name))
		}
		if _, ok := s.builtinByName(name); ok {
			return nil, server.Conflict(fmt.Sprintf("a plugin named %q is a built-in plugin", name))
		}
	}
	installed := []Plugin{}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		for _, f := range found {
			p := normalize(f.Plugin)
			contents, err := json.Marshal(p)
			if err != nil {
				return err
			}
			old, exists, err := getDBPlugin(ctx, tx, me.Tenant, p.Name)
			if err != nil {
				return err
			}
			// The keys and sign-ins of people must not go to an address that they
			// did not see when they entered them.
			if s.Forget != nil && (!exists || !sameServers(old.Contents.Servers, p.Servers)) {
				if err := s.Forget(ctx, tx, me.Tenant, p.Name); err != nil {
					return err
				}
			}
			if !exists {
				if _, err := tx.Exec(ctx, `INSERT INTO plugins.plugins (tenant, name, source, contents, installed_by)
					VALUES ($1, $2, $3, $4, $5)`, me.Tenant, p.Name, source, string(contents), me.Subject); err != nil {
					return err
				}
			} else {
				query := `UPDATE plugins.plugins SET source = $3, contents = $4, installed_by = $5, allowed = NULL, updated_at = now()
					WHERE tenant = $1 AND name = $2`
				if sameApp(old.Contents.App, p.App) && maps.Equal(nonNilGrants(old.Contents.Permissions), nonNilGrants(p.Permissions)) {
					query = `UPDATE plugins.plugins SET source = $3, contents = $4, installed_by = $5, updated_at = now()
						WHERE tenant = $1 AND name = $2`
				}
				if _, err := tx.Exec(ctx, query, me.Tenant, p.Name, source, string(contents), me.Subject); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `DELETE FROM plugins.files WHERE tenant = $1 AND plugin = $2`, me.Tenant, p.Name); err != nil {
				return err
			}
			for path, data := range f.Files {
				if data == nil {
					data = []byte{}
				}
				if _, err := tx.Exec(ctx, `INSERT INTO plugins.files (tenant, plugin, path, data) VALUES ($1, $2, $3, $4)`,
					me.Tenant, p.Name, path, data); err != nil {
					return err
				}
			}
			row, ok, err := getDBPlugin(ctx, tx, me.Tenant, p.Name)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("the saved plugin is missing")
			}
			installed = append(installed, installedPlugin(row))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return installed, nil
}

func appOf(name string, p pack.Plugin, app *pack.App) App {
	area := app.Area
	if area == "" {
		area = "app"
	}
	return App{
		Plugin: name, Title: titleOf(p, name), URL: app.URL, Icon: app.Icon, Area: area,
		Permissions: nonNilGrants(p.Permissions),
	}
}

func (s *Service) apps(ctx context.Context, tenant string) (server.List[App], error) {
	rows, err := s.dbPlugins(ctx, tenant, true)
	if err != nil {
		return server.List[App]{}, err
	}
	items := []App{}
	for _, p := range rows {
		if p.Agreed && p.Contents.App != nil {
			items = append(items, appOf(p.Name, p.Contents, p.Contents.App))
		}
	}
	for _, f := range s.company {
		if !s.companyAllowed(f, tenant) {
			continue
		}
		p := normalize(f.Plugin)
		if p.App != nil {
			items = append(items, appOf(p.Name, p, p.App))
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := strings.ToLower(items[i].Title), strings.ToLower(items[j].Title)
		if a != b {
			return a < b
		}
		return items[i].Plugin < items[j].Plugin
	})
	return server.List[App]{Items: items, Total: len(items)}, nil
}

func (s *Service) setEnabled(ctx context.Context, tenant, name string, enabled bool) (Plugin, error) {
	if e, isBuiltin := s.builtinByName(name); isBuiltin {
		return s.setBuiltinEnabled(ctx, tenant, e, enabled)
	}
	_, ok, err := getDBPlugin(ctx, s.DB, tenant, name)
	if err != nil {
		return Plugin{}, err
	}
	if !ok {
		if _, allowed := s.companyAllowedByName(tenant, name); allowed {
			return Plugin{}, server.Conflict("plugins provided by the company cannot be changed")
		}
		return Plugin{}, server.NotFound("plugin")
	}
	if _, err := s.DB.Exec(ctx, `UPDATE plugins.plugins SET enabled = $3, updated_at = now() WHERE tenant = $1 AND name = $2`,
		tenant, name, enabled); err != nil {
		return Plugin{}, err
	}
	row, _, err := getDBPlugin(ctx, s.DB, tenant, name)
	if err != nil {
		return Plugin{}, err
	}
	return installedPlugin(row), nil
}

func (s *Service) remove(ctx context.Context, me *server.Caller, name string) error {
	if _, isBuiltin := s.builtinByName(name); isBuiltin {
		return server.Fail(409, "conflict", "a built-in plugin cannot be removed")
	}
	if _, allowed := s.companyAllowedByName(me.Tenant, name); allowed {
		return server.Conflict("plugins provided by the company cannot be removed")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM plugins.plugins WHERE tenant = $1 AND name = $2`, me.Tenant, name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return server.NotFound("plugin")
		}
		if s.Forget != nil {
			if err := s.Forget(ctx, tx, me.Tenant, name); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) allowPermissions(ctx context.Context, me *server.Caller, name string, perms server.Grants) (Detail, error) {
	if e, isBuiltin := s.builtinByName(name); isBuiltin {
		if !maps.Equal(nonNilGrants(perms), nonNilGrants(normalize(e.found.Plugin).Permissions)) {
			return Detail{}, server.Conflict("the permissions have changed since it was opened")
		}
		// Already agreed, like a plugin of the company: nothing is stored.
		return s.detail(ctx, me.Tenant, name)
	}
	p, ok, err := s.dbPlugin(ctx, me.Tenant, name)
	if err != nil {
		return Detail{}, err
	}
	company := false
	if !ok {
		f, allowed := s.companyAllowedByName(me.Tenant, name)
		if !allowed {
			return Detail{}, server.NotFound("plugin")
		}
		p = dbPlugin{Name: f.Plugin.Name, Contents: normalize(f.Plugin)}
		company = true
	}
	if !maps.Equal(nonNilGrants(perms), nonNilGrants(p.Contents.Permissions)) {
		return Detail{}, server.Conflict("the permissions have changed since it was opened")
	}
	if !company {
		raw, err := json.Marshal(nonNilGrants(perms))
		if err != nil {
			return Detail{}, err
		}
		if _, err := s.DB.Exec(ctx, `UPDATE plugins.plugins SET allowed = $3, updated_at = now() WHERE tenant = $1 AND name = $2`,
			me.Tenant, name, string(raw)); err != nil {
			return Detail{}, err
		}
	}
	return s.detail(ctx, me.Tenant, name)
}

func (s *Service) uniqueName(ctx context.Context, tenant, base string) (string, error) {
	for i := 1; ; i++ {
		candidate := base
		if len(candidate) > 64 {
			candidate = strings.TrimRight(candidate[:64], "-")
		}
		if i > 1 {
			suffix := "-" + strconv.Itoa(i)
			prefix := base
			if len(prefix) > 64-len(suffix) {
				prefix = strings.TrimRight(prefix[:64-len(suffix)], "-")
			}
			candidate = prefix + suffix
		}
		if _, ok := s.companyByName(candidate); ok {
			continue
		}
		if _, ok := s.builtinByName(candidate); ok {
			continue
		}
		var exists bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugins.plugins WHERE tenant = $1 AND name = $2)`,
			tenant, candidate).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
}
