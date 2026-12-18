package installed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/server"
)

// builtinEntry is one first-party plugin compiled into the binary: its
// registration (with any local tools) and its parsed package files.
type builtinEntry struct {
	def   module.BuiltinPlugin
	found pack.Found
}

// LoadBuiltins parses the package files of every first-party builtin plugin
// and keeps them sorted by name. Each registration must hold exactly one
// plugin package, named like the registration.
func (s *Service) LoadBuiltins(list []module.BuiltinPlugin) error {
	out := make([]builtinEntry, 0, len(list))
	seen := map[string]bool{}
	for _, b := range list {
		if strings.TrimSpace(b.Name) == "" {
			return errors.New("plugins: a builtin plugin has no name")
		}
		if seen[b.Name] {
			return fmt.Errorf("plugins: builtin plugin %q is listed twice", b.Name)
		}
		seen[b.Name] = true
		found, err := pack.Find(b.Name, pack.Files(b.Files))
		if err != nil {
			return fmt.Errorf("builtin plugin %q: %w", b.Name, err)
		}
		if len(found) != 1 {
			return fmt.Errorf("builtin plugin %q: expected exactly one plugin, found %d", b.Name, len(found))
		}
		if found[0].Plugin.Name != b.Name {
			return fmt.Errorf("builtin plugin %q: the package holds plugin %q", b.Name, found[0].Plugin.Name)
		}
		files := pack.Files{}
		for path, data := range found[0].Files {
			files[path] = slices.Clone(data)
		}
		found[0].Files = files
		out = append(out, builtinEntry{def: b, found: found[0]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].def.Name < out[j].def.Name })
	s.builtins = out
	return nil
}

func (s *Service) builtinByName(name string) (builtinEntry, bool) {
	for _, e := range s.builtins {
		if e.def.Name == name {
			return e, true
		}
	}
	return builtinEntry{}, false
}

// builtinStates returns the per-tenant toggle overrides of the builtin
// plugins, by name. A plugin without a row uses its default state.
func (s *Service) builtinStates(ctx context.Context, tenant string) (map[string]bool, error) {
	states := map[string]bool{}
	if len(s.builtins) == 0 || s.DB == nil {
		return states, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT name, enabled FROM plugins.builtin_states WHERE tenant = $1`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var enabled bool
		if err := rows.Scan(&name, &enabled); err != nil {
			return nil, err
		}
		states[name] = enabled
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return states, nil
}

// builtinEnabled tells whether name is a builtin plugin and, if so, whether
// it is enabled for the tenant: the saved override when there is one, and
// the registered default otherwise.
func (s *Service) builtinEnabled(ctx context.Context, tenant, name string) (bool, bool, error) {
	e, ok := s.builtinByName(name)
	if !ok {
		return false, false, nil
	}
	if s.DB == nil {
		return e.def.DefaultEnabled, true, nil
	}
	var enabled bool
	err := s.DB.QueryRow(ctx, `SELECT enabled FROM plugins.builtin_states WHERE tenant = $1 AND name = $2`,
		tenant, name).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return e.def.DefaultEnabled, true, nil
	}
	if err != nil {
		return false, true, err
	}
	return enabled, true, nil
}

func builtinOn(e builtinEntry, states map[string]bool) bool {
	if enabled, ok := states[e.def.Name]; ok {
		return enabled
	}
	return e.def.DefaultEnabled
}

// enabledBuiltins returns the builtin plugins that are enabled for the
// tenant, in name order.
func (s *Service) enabledBuiltins(ctx context.Context, tenant string) ([]builtinEntry, error) {
	if len(s.builtins) == 0 {
		return nil, nil
	}
	states, err := s.builtinStates(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := []builtinEntry{}
	for _, e := range s.builtins {
		if builtinOn(e, states) {
			out = append(out, e)
		}
	}
	return out, nil
}

func builtinPluginItem(e builtinEntry, enabled bool) Plugin {
	p := normalize(e.found.Plugin)
	return Plugin{
		Name: p.Name, Title: titleOf(p, p.Name), Description: p.Description,
		Version: p.Version, Author: p.Author, Builtin: true, Enabled: enabled,
		Skills: len(p.Skills), Servers: len(p.Servers), Agents: len(p.Agents), App: p.App != nil,
	}
}

// builtinItems lists every builtin plugin with its state for the tenant,
// whether it is enabled or not.
func (s *Service) builtinItems(ctx context.Context, tenant string) ([]Plugin, error) {
	if len(s.builtins) == 0 {
		return nil, nil
	}
	states, err := s.builtinStates(ctx, tenant)
	if err != nil {
		return nil, err
	}
	items := make([]Plugin, 0, len(s.builtins))
	for _, e := range s.builtins {
		items = append(items, builtinPluginItem(e, builtinOn(e, states)))
	}
	return items, nil
}

// builtinDetail builds the detail of one builtin plugin. Builtin plugins are
// always agreed: the operator ships them with nuevos.
func (s *Service) builtinDetail(ctx context.Context, tenant string, e builtinEntry) (Detail, error) {
	enabled, _, err := s.builtinEnabled(ctx, tenant, e.def.Name)
	if err != nil {
		return Detail{}, err
	}
	paths := make([]string, 0, len(e.found.Files))
	for path := range e.found.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return Detail{
		Plugin: builtinPluginItem(e, enabled), Contents: normalize(e.found.Plugin),
		Agreed: true, Files: paths,
	}, nil
}

// setBuiltinEnabled saves the toggle of a builtin plugin for the tenant and
// signals the open pages in the same transaction, so they read it again once
// it commits.
func (s *Service) setBuiltinEnabled(ctx context.Context, tenant string, e builtinEntry, enabled bool) (Plugin, error) {
	if s.DB == nil {
		return Plugin{}, errors.New("plugins: the database is not configured")
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO plugins.builtin_states (tenant, name, enabled, updated_at)
			VALUES ($1, $2, $3, now()) ON CONFLICT (tenant, name)
			DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now()`,
			tenant, e.def.Name, enabled); err != nil {
			return err
		}
		if s.Signal != nil {
			return s.Signal(ctx, tx, tenant, "")
		}
		return nil
	})
	if err != nil {
		return Plugin{}, err
	}
	on, _, err := s.builtinEnabled(ctx, tenant, e.def.Name)
	if err != nil {
		return Plugin{}, err
	}
	return builtinPluginItem(e, on), nil
}

// parseBuiltinTool splits a local tool name "<plugin>__<tool>" into its
// plugin and tool. It only matches registered builtin plugins.
func (s *Service) parseBuiltinTool(name string) (builtinEntry, string, bool) {
	plugin, tool, ok := strings.Cut(name, "__")
	if !ok || plugin == "" || tool == "" {
		return builtinEntry{}, "", false
	}
	e, found := s.builtinByName(plugin)
	if !found {
		return builtinEntry{}, "", false
	}
	return e, tool, true
}

// HasBuiltinTool tells whether name is a local tool of a registered builtin
// plugin, for routing the call to this service instead of a remote server.
func (s *Service) HasBuiltinTool(name string) bool {
	e, tool, ok := s.parseBuiltinTool(name)
	if !ok || e.def.Tools == nil || e.def.Call == nil {
		return false
	}
	for _, t := range e.def.Tools() {
		if t.Name == tool {
			return true
		}
	}
	return false
}

// --- The block-action proxy -------------------------------------------------
//
// A builtin plugin's page cannot start a run itself. It asks this endpoint
// to hand one message to a run of the person who called, which the endpoint
// audits and forwards to the engine's Runner.

const maxBlockPayload = 32768

type blockActionInput struct {
	Name string `path:"name"`
	Body struct {
		RunID   string          `json:"run_id" minLength:"1" maxLength:"128"`
		CallID  string          `json:"call_id" minLength:"1" maxLength:"128"`
		Action  string          `json:"action" minLength:"1" maxLength:"128"`
		Message string          `json:"message" minLength:"1" maxLength:"16384"`
		Payload json.RawMessage `json:"payload,omitempty"`
	}
}

type blockActionOutput struct {
	OK bool `json:"ok"`
}

func (s *Service) blockAction(ctx context.Context, me *server.Caller, in *blockActionInput) (blockActionOutput, error) {
	if _, ok := s.builtinByName(in.Name); !ok {
		return blockActionOutput{}, server.NotFound("plugin")
	}
	enabled, _, err := s.builtinEnabled(ctx, me.Tenant, in.Name)
	if err != nil {
		return blockActionOutput{}, err
	}
	if !enabled {
		return blockActionOutput{}, server.Fail(403, "forbidden", "this plugin is not enabled")
	}
	for _, field := range []struct{ name, value string }{
		{"run_id", in.Body.RunID},
		{"call_id", in.Body.CallID},
		{"action", in.Body.Action},
		{"message", in.Body.Message},
	} {
		if strings.TrimSpace(field.value) == "" {
			return blockActionOutput{}, server.Invalid(field.name + " is required")
		}
	}
	if len(in.Body.Payload) > 0 {
		if len(in.Body.Payload) > maxBlockPayload {
			return blockActionOutput{}, server.Invalid("payload is too large")
		}
		if !json.Valid(in.Body.Payload) {
			return blockActionOutput{}, server.Invalid("payload is not valid JSON")
		}
	}
	slog.Info("plugin.block_action", "tenant", me.Tenant, "subject", me.Subject,
		"plugin", in.Name, "run", in.Body.RunID, "call_id", in.Body.CallID,
		"action", in.Body.Action, "payload_bytes", len(in.Body.Payload))
	if s.Offers == nil {
		return blockActionOutput{}, server.Fail(503, "unavailable", "runs are not available")
	}
	runner, ok := module.Find[module.RunSender](s.Offers)
	if !ok {
		return blockActionOutput{}, server.Fail(503, "unavailable", "runs are not available")
	}
	if err := runner.Send(ctx, me.Identity, in.Body.RunID, in.Body.Message); err != nil {
		return blockActionOutput{}, err
	}
	return blockActionOutput{OK: true}, nil
}
