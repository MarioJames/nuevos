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
	"time"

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

const (
	maxBlockPayload    = 32768
	maxActionToolCalls = 4
)

type blockActionInput struct {
	Name string `path:"name"`
	Body struct {
		RunID   string          `json:"run_id" minLength:"1" maxLength:"128"`
		CallID  string          `json:"call_id" minLength:"1" maxLength:"128"`
		Action  string          `json:"action" minLength:"1" maxLength:"128"`
		Message string          `json:"message,omitempty" maxLength:"16384"`
		Payload json.RawMessage `json:"payload,omitempty"`
	}
}

type blockActionOutput struct {
	Success  bool            `json:"success"`
	Prompted bool            `json:"prompted"`
	Notice   string          `json:"notice,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func (s *Service) blockAction(ctx context.Context, me *server.Caller, in *blockActionInput) (blockActionOutput, error) {
	e, ok := s.builtinByName(in.Name)
	if !ok {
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
	start := time.Now()
	var calledTools []string
	prompted := false
	audit := func(success, prompted bool) {
		slog.Info("plugin.block_action", "tenant", me.Tenant, "subject", me.Subject,
			"plugin", in.Name, "run", in.Body.RunID, "call_id", in.Body.CallID,
			"action", in.Body.Action, "success", success, "prompted", prompted,
			"tools", calledTools, "payload_bytes", len(in.Body.Payload),
			"duration_ms", time.Since(start).Milliseconds())
	}
	if s.Offers == nil {
		return blockActionOutput{}, server.Fail(503, "unavailable", "runs are not available")
	}
	expectedPrefix := "plugins__" + in.Name + "__"
	if e.def.OnAction != nil {
		actions, ok := module.Find[module.RunActions](s.Offers)
		if !ok {
			return blockActionOutput{}, server.Fail(503, "unavailable", "runs are not available")
		}
		originTool, stored, err := actions.ToolResult(ctx, me.Identity, in.Body.RunID, in.Body.CallID)
		if err != nil {
			return blockActionOutput{}, err
		}
		if !strings.HasPrefix(originTool, expectedPrefix) {
			return blockActionOutput{}, server.Fail(403, "forbidden", "call does not belong to this plugin")
		}
		callTool := func(ctx context.Context, toolName, arguments string) (string, error) {
			if toolName == originTool {
				return "", errors.New("recursive call to originating tool is not allowed")
			}
			if len(calledTools) >= maxActionToolCalls {
				return "", fmt.Errorf("too many tool calls for one action (limit %d)", maxActionToolCalls)
			}
			calledTools = append(calledTools, toolName)
			return actions.CallTool(ctx, me.Identity, in.Body.RunID, toolName, arguments)
		}
		res := e.def.OnAction(ctx, module.BlockActionRequest{
			By:       me.Identity,
			RunID:    in.Body.RunID,
			CallID:   in.Body.CallID,
			Action:   in.Body.Action,
			Message:  in.Body.Message,
			Payload:  in.Body.Payload,
			Stored:   stored,
			CallTool: callTool,
		})
		if len(res.Data) > 0 && !json.Valid(res.Data) {
			res.Success = false
			res.Prompt = ""
			res.Receipt = nil
			res.Data = nil
			if res.Error == "" {
				res.Error = "action returned invalid JSON data"
			}
		}
		if res.Success && strings.TrimSpace(res.Prompt) != "" {
			sender, ok := module.Find[module.RunSender](s.Offers)
			if !ok {
				return blockActionOutput{}, server.Fail(503, "unavailable", "runs are not available")
			}
			msg := res.Prompt
			if res.Receipt != nil && !strings.Contains(msg, "<action_receipt>") {
				receiptJSON, err := json.Marshal(res.Receipt)
				if err != nil {
					audit(false, false)
					return blockActionOutput{}, err
				}
				msg += "\n<action_receipt>" + string(receiptJSON) + "</action_receipt>"
			}
			if err := sender.Send(ctx, me.Identity, in.Body.RunID, msg); err != nil {
				audit(false, false)
				return blockActionOutput{}, err
			}
			prompted = true
		}
		audit(res.Success, prompted)
		return blockActionOutput{
			Success: res.Success, Prompted: prompted, Notice: res.Notice,
			Data: res.Data, Error: res.Error,
		}, nil
	}

	// Legacy default: forward the message as a prompt after checking ownership
	// when the run action source is available.
	if strings.TrimSpace(in.Body.Message) == "" {
		return blockActionOutput{}, server.Invalid("message is required")
	}
	if actions, ok := module.Find[module.RunActions](s.Offers); ok {
		originTool, _, err := actions.ToolResult(ctx, me.Identity, in.Body.RunID, in.Body.CallID)
		if err != nil {
			return blockActionOutput{}, err
		}
		if !strings.HasPrefix(originTool, expectedPrefix) {
			return blockActionOutput{}, server.Fail(403, "forbidden", "call does not belong to this plugin")
		}
	}
	runner, ok := module.Find[module.RunSender](s.Offers)
	if !ok {
		return blockActionOutput{}, server.Fail(503, "unavailable", "runs are not available")
	}
	if err := runner.Send(ctx, me.Identity, in.Body.RunID, in.Body.Message); err != nil {
		audit(false, false)
		return blockActionOutput{}, err
	}
	prompted = true
	audit(true, prompted)
	return blockActionOutput{Success: true, Prompted: true}, nil
}
