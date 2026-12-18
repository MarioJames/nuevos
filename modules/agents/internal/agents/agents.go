// Package agents keeps the agents that people set up for their conversations.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// Agent is an agent as callers see it. The built-in agent "default" is not
// stored: its name is empty and the interface translates it.
type Agent struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Color        string    `json:"color"`
	Description  string    `json:"description"`
	Instructions string    `json:"instructions"`
	Model        string    `json:"model"`
	Toolsets     []string  `json:"toolsets" nullable:"false"`
	Plugins      []string  `json:"plugins"`
	Collections  []string  `json:"collections"`
	Questions    []string  `json:"questions" nullable:"false"`
	Plugin       string    `json:"plugin" nullable:"false"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

const (
	defaultID          = "default"
	maxAgents          = 100
	maxPluginNames     = 100
	maxCollectionNames = 100
	maxCollectionIDLen = 200
)

// colors are the MARK_COLORS of the interface (ui/src/frame.tsx).
var colors = []string{"#2b63e0", "#12a36b", "#c2650a", "#7a4ff0", "#c93a9a", "#0b87a8", "#d0392b", "#5f6b85"}

func defaultAgent() Agent {
	return Agent{ID: defaultID, Color: colors[0], Toolsets: []string{}, Questions: []string{}}
}

func (a Agent) normalized() Agent {
	if a.Toolsets == nil {
		a.Toolsets = []string{}
	}
	if a.Questions == nil {
		a.Questions = []string{}
	}
	return a
}

func colorFor(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return colors[int(h.Sum32())%len(colors)]
}

func fromPluginAgent(a module.PluginAgent) Agent {
	return Agent{
		ID:           a.ID,
		Name:         a.Name,
		Color:        colorFor(a.Name),
		Description:  a.Description,
		Instructions: a.System,
		Toolsets:     []string{},
		Questions:    []string{},
		Plugin:       a.Plugin,
	}
}

type Service struct {
	DB     *pgxpool.Pool
	Offers *module.Offers
}

var _ module.Agents = (*Service)(nil)

func (s *Service) runner() (module.Runner, bool) {
	return module.Find[module.Runner](s.Offers)
}

func (s *Service) pluginAgents(ctx context.Context, tenant string) ([]module.PluginAgent, error) {
	if s.Offers == nil {
		return nil, nil
	}
	p, ok := module.Find[module.Plugins](s.Offers)
	if !ok {
		return nil, nil
	}
	return p.PluginAgents(ctx, tenant)
}

func (s *Service) findPluginAgent(ctx context.Context, tenant, id string) (module.PluginAgent, bool, error) {
	list, err := s.pluginAgents(ctx, tenant)
	if err != nil {
		return module.PluginAgent{}, false, err
	}
	for _, a := range list {
		if a.ID == id {
			return a, true, nil
		}
	}
	return module.PluginAgent{}, false, nil
}

const agentSelect = `SELECT id, name, color, description, instructions, model, toolsets, plugins, collections, questions, '' AS plugin, created_by, created_at FROM agents.agents`

// An empty owner sees every agent of the tenant; otherwise only that person's.
func (s *Service) get(ctx context.Context, tenant, subject, id string) (Agent, error) {
	if id == defaultID {
		return defaultAgent(), nil
	}
	if strings.Contains(id, ":") {
		a, ok, err := s.findPluginAgent(ctx, tenant, id)
		if err != nil {
			return Agent{}, err
		}
		if !ok {
			return Agent{}, server.NotFound("agent")
		}
		return fromPluginAgent(a), nil
	}
	rows, _ := s.DB.Query(ctx, agentSelect+` WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)`, tenant, id, subject)
	a, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Agent])
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, server.NotFound("agent")
	}
	if err != nil {
		return Agent{}, err
	}
	return a.normalized(), nil
}

func matchesSearch(a Agent, search string) bool {
	if search == "" {
		return true
	}
	search = strings.ToLower(search)
	return strings.Contains(strings.ToLower(a.Name), search) || strings.Contains(strings.ToLower(a.Description), search)
}

func (s *Service) list(ctx context.Context, tenant, subject, search string, p server.Page) (server.List[Agent], error) {
	var l server.List[Agent]
	search = strings.TrimSpace(search)
	where := ` WHERE tenant = $1 AND ($2 = '' OR created_by = $2) AND (strpos(lower(name), lower($3)) > 0 OR strpos(lower(description), lower($3)) > 0)`
	var stored int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM agents.agents`+where, tenant, subject, search).Scan(&stored); err != nil {
		return l, err
	}
	brought, err := s.pluginAgents(ctx, tenant)
	if err != nil {
		return l, err
	}
	plugins := make([]Agent, 0, len(brought))
	for _, a := range brought {
		if v := fromPluginAgent(a); matchesSearch(v, search) {
			plugins = append(plugins, v)
		}
	}
	includeDefault := search == ""
	l.Total = stored + len(plugins)
	if includeDefault {
		l.Total++
	}
	l.Items = []Agent{}
	offset, limit := p.Offset(), p.Size
	if includeDefault {
		if offset == 0 {
			l.Items = append(l.Items, defaultAgent())
			limit--
		} else {
			offset--
		}
	}
	if limit > 0 && offset < stored {
		rows, _ := s.DB.Query(ctx, agentSelect+where+` ORDER BY created_at ASC, id ASC LIMIT $4 OFFSET $5`, tenant, subject, search, limit, offset)
		qr, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Agent])
		if err != nil {
			return l, err
		}
		for _, a := range qr {
			l.Items = append(l.Items, a.normalized())
		}
		limit -= len(qr)
		offset = 0
	} else if limit > 0 {
		offset -= stored
	}
	if limit > 0 && offset < len(plugins) {
		l.Items = append(l.Items, plugins[offset:min(offset+limit, len(plugins))]...)
	}
	return l, nil
}

func characters(s string) int { return utf8.RuneCountInString(s) }

func cleanNames(names []string) []string {
	out := []string{}
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

type cleaned struct {
	name, description, instructions, model string
	toolsets, plugins, collections         []string
	questions                              []string
}

func validate(b agentBody) (cleaned, error) {
	var c cleaned
	c.name = strings.TrimSpace(b.Name)
	if characters(c.name) < 1 || characters(c.name) > 60 {
		return c, server.Invalid("name must have 1 to 60 characters")
	}
	c.description = strings.TrimSpace(b.Description)
	if characters(c.description) > 200 {
		return c, server.Invalid("description must have at most 200 characters")
	}
	if characters(b.Instructions) > 20000 {
		return c, server.Invalid("instructions must have at most 20000 characters")
	}
	if !slices.Contains(colors, b.Color) {
		return c, server.Invalid("unknown color")
	}
	c.instructions = b.Instructions
	c.model = strings.TrimSpace(b.Model)
	c.toolsets = cleanNames(b.Toolsets)
	if b.Plugins != nil {
		if len(b.Plugins) > maxPluginNames {
			return c, server.Invalid("there can be at most 100 plugins")
		}
		c.plugins = make([]string, 0, len(b.Plugins))
		for _, name := range b.Plugins {
			name = strings.TrimSpace(name)
			if characters(name) < 1 || characters(name) > 64 {
				return c, server.Invalid("a plugin name must have 1 to 64 characters")
			}
			if !slices.Contains(c.plugins, name) {
				c.plugins = append(c.plugins, name)
			}
		}
	}
	if b.Collections != nil {
		if len(b.Collections) > maxCollectionNames {
			return c, server.Invalid("there can be at most 100 knowledge bases")
		}
		c.collections = make([]string, 0, len(b.Collections))
		for _, id := range b.Collections {
			id = strings.TrimSpace(id)
			if characters(id) < 1 || characters(id) > maxCollectionIDLen {
				return c, server.Invalid("a knowledge base id must have 1 to 200 characters")
			}
			if !slices.Contains(c.collections, id) {
				c.collections = append(c.collections, id)
			}
		}
	}
	for _, q := range b.Questions {
		if q = strings.TrimSpace(q); q == "" {
			continue
		}
		if characters(q) > 100 {
			return c, server.Invalid("a question must have at most 100 characters")
		}
		c.questions = append(c.questions, q)
	}
	if len(c.questions) > 4 {
		return c, server.Invalid("there can be at most 4 questions")
	}
	if c.questions == nil {
		c.questions = []string{}
	}
	return c, nil
}

type runCheck struct {
	Model    string         `json:"model,omitempty"`
	System   string         `json:"system,omitempty"`
	Toolsets map[string]any `json:"toolsets,omitempty"`
	Messages []checkMessage `json:"messages"`
}

type checkMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func pluginGrant(plugins []string) map[string]any {
	if plugins == nil {
		return map[string]any{}
	}
	return map[string]any{"plugins": plugins}
}

func knowledgeGrant(collections []string) map[string]any {
	if collections == nil {
		return map[string]any{}
	}
	return map[string]any{"collections": collections}
}

func toolsetsOf(names, plugins, collections []string) map[string]any {
	out := make(map[string]any, len(names))
	for _, name := range names {
		out[name] = map[string]any{}
	}
	if slices.Contains(names, "plugins") {
		out["plugins"] = pluginGrant(plugins)
	}
	if slices.Contains(names, "knowledge") {
		out["knowledge"] = knowledgeGrant(collections)
	}
	return out
}

func checkRequest(c cleaned) json.RawMessage {
	r := runCheck{Messages: []checkMessage{{Role: "user", Content: "check"}}}
	if c.model != "" {
		r.Model = c.model
	}
	if c.instructions != "" {
		r.System = c.instructions
	}
	if len(c.toolsets) > 0 {
		r.Toolsets = toolsetsOf(c.toolsets, c.plugins, c.collections)
	}
	b, _ := json.Marshal(r)
	return b
}

func (s *Service) put(ctx context.Context, me *server.Caller, in *putAgent) (Agent, error) {
	if in.ID == defaultID {
		return Agent{}, server.Conflict("the default agent cannot be changed")
	}
	if strings.Contains(in.ID, ":") {
		return Agent{}, server.Conflict("agent ids cannot contain ':'")
	}
	c, err := validate(in.Body)
	if err != nil {
		return Agent{}, err
	}
	by, creator := me.Identity, me.Subject
	var owner string
	err = s.DB.QueryRow(ctx, `SELECT created_by FROM agents.agents WHERE tenant = $1 AND id = $2`, me.Tenant, in.ID).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var n int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM agents.agents WHERE tenant = $1 AND created_by = $2`, me.Tenant, creator).Scan(&n); err != nil {
			return Agent{}, err
		}
		if n >= maxAgents {
			return Agent{}, server.Conflict(fmt.Sprintf("there can be at most %d agents per person", maxAgents))
		}
	case err != nil:
		return Agent{}, err
	case me.Owner != "" && owner != me.Owner:
		return Agent{}, server.NotFound("agent")
	default: // an existing agent keeps its creator, also when an owner changes it
		creator = owner
	}
	runner, ok := s.runner()
	if !ok {
		return Agent{}, errors.New("runs are not available")
	}
	if err := runner.Check(ctx, by, checkRequest(c)); err != nil {
		return Agent{}, err
	}
	tag, err := s.DB.Exec(ctx, `
		INSERT INTO agents.agents AS a (tenant, id, created_by, name, color, description, instructions, model, toolsets, plugins, questions, collections)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (tenant, id) DO UPDATE SET name = EXCLUDED.name, color = EXCLUDED.color, description = EXCLUDED.description,
			instructions = EXCLUDED.instructions, model = EXCLUDED.model, toolsets = EXCLUDED.toolsets,
			plugins = EXCLUDED.plugins, questions = EXCLUDED.questions, collections = EXCLUDED.collections, updated_at = now()
		WHERE a.created_by = EXCLUDED.created_by`,
		me.Tenant, in.ID, creator, c.name, in.Body.Color, c.description, c.instructions, c.model, c.toolsets, c.plugins, c.questions, c.collections)
	if err != nil {
		return Agent{}, err
	}
	if tag.RowsAffected() == 0 {
		return Agent{}, server.Conflict("this id is taken")
	}
	return s.get(ctx, me.Tenant, me.Owner, in.ID)
}

func (s *Service) remove(ctx context.Context, me *server.Caller, id string) error {
	if id == defaultID {
		return server.Conflict("the default agent cannot be changed")
	}
	if strings.Contains(id, ":") {
		return server.Conflict("plugin agents cannot be changed")
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM agents.agents WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)`,
		me.Tenant, id, me.Owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return server.NotFound("agent")
	}
	return nil
}

// Agent implements module.Agents. For "default" the engine fills in every
// toolset, so only {"toolsets": null} is returned.
func (s *Service) Agent(ctx context.Context, by server.Identity, id string) (json.RawMessage, error) {
	if id == defaultID {
		return json.RawMessage(`{"toolsets":null}`), nil
	}
	if strings.Contains(id, ":") {
		a, ok, err := s.findPluginAgent(ctx, by.Tenant, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, server.NotFound("agent")
		}
		out := struct {
			System   string `json:"system"`
			Toolsets any    `json:"toolsets"`
		}{a.System, nil}
		return json.Marshal(out)
	}
	a, err := s.get(ctx, by.Tenant, "", id)
	if err != nil {
		return nil, err
	}
	out := struct {
		Model    string         `json:"model,omitempty"`
		System   string         `json:"system"`
		Toolsets map[string]any `json:"toolsets"`
	}{Model: a.Model, System: a.Instructions, Toolsets: toolsetsOf(a.Toolsets, a.Plugins, a.Collections)}
	return json.Marshal(out)
}
