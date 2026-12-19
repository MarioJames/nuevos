// Package api serves the HTTP contract described in openapi.yaml.
package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/llm"
	"github.com/MarioJames/nuevos/server"
)

const (
	maxBody         = 32 << 20
	defaultMaxTurns = 50
	maxMaxTurns     = 1000
)

type service struct {
	store  *store.Store
	engine *run.Engine
	offers *module.Offers
	who    func(*http.Request) (*server.Rights, error)
	rights func(context.Context, server.Identity) (*server.Rights, error)
	// work bounds how many request bodies are decoded and stored at once. Each
	// one briefly needs several times its size, so a burst would pile up.
	work chan struct{}
}

var _ module.RunActions = (*service)(nil)

// New also offers the module.Runner, module.Files and module.Models of this engine.
func New(st *store.Store, engine *run.Engine, srv *server.Server, offers *module.Offers) http.Handler {
	if engine.Offers == nil {
		engine.Options.Offers = offers
	}
	s := &service{st, engine, offers, srv.Who, srv.Rights, make(chan struct{}, 2*runtime.GOMAXPROCS(0))}
	offers.Add(s)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("POST /v1/runs", s.may("write", s.createRun))
	mux.HandleFunc("GET /v1/runs/options", s.may("read", s.options))
	mux.HandleFunc("POST /v1/runs/files", s.may("write", s.postFile))
	mux.HandleFunc("GET /v1/runs/{id}", s.may("read", s.getRun))
	mux.HandleFunc("DELETE /v1/runs/{id}", s.may("write", s.deleteRun))
	// One pattern, because "/v1/runs/files/{file}" would overlap with it.
	events, file := s.may("read", s.getEvents), s.may("read", s.getFile)
	mux.HandleFunc("GET /v1/runs/{id}/{part}", func(w http.ResponseWriter, r *http.Request) {
		switch id, part := r.PathValue("id"), r.PathValue("part"); {
		case id == "files":
			r.SetPathValue("id", "")
			r.SetPathValue("file", part)
			file(w, r)
		case part == "events":
			events(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("POST /v1/runs/{id}/input", s.may("write", s.postInput))
	mux.HandleFunc("POST /v1/runs/{id}/cancel", s.may("write", s.cancelRun))
	s.relayRoutes(mux)
	return mux
}

// may finds out who calls and checks the permission. A run belongs to the person
// who started it. Others do not see it, whatever their role is.
func (s *service) may(verb string, next func(w http.ResponseWriter, r *http.Request, who *server.Rights)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, err := s.who(r)
		if err == nil {
			if _, ok := who.Allow("runs:"+verb, true); !ok {
				err = server.Fail(http.StatusForbidden, "forbidden", "missing permission runs:"+verb)
			}
		}
		if id := r.PathValue("id"); err == nil && id != "" && who.Subject != "" {
			var row store.Run
			if row, err = s.store.Run(r.Context(), who.Tenant, id); err == nil && row.Subject != who.Subject {
				err = store.ErrNotFound
			}
		}
		if err != nil {
			writeFailure(w, r, err)
			return
		}
		if verb == "write" {
			server.Log(who, r.Method, r.URL.Path)
		}
		next(w, r, who)
	}
}

func (s *service) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "the database is not reachable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type modelOption struct {
	Name     string `json:"name"`
	Images   bool   `json:"images"`
	Effort   string `json:"effort"`
	Protocol string `json:"protocol"`
}

// options names what a run can be started with. The first model is the default.
func (s *service) options(w http.ResponseWriter, _ *http.Request, who *server.Rights) {
	models := []modelOption{}
	for _, name := range slices.Sorted(maps.Keys(s.engine.Models)) {
		m := modelOption{name, s.engine.Models[name].Images, s.engine.Models[name].Effort, s.engine.Models[name].Protocol.Wire()}
		if name == s.engine.Default {
			models = slices.Insert(models, 0, m)
		} else {
			models = append(models, m)
		}
	}
	programs := []module.ExternalProgram{}
	if offer, ok := s.externalOffer(); ok {
		if list := offer.Programs(); len(list) > 0 {
			programs = list
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models":   models,
		"toolsets": slices.Sorted(maps.Keys(s.engine.Toolsets)),
		"programs": programs,
	})
}

type createRequest struct {
	Agent        string                     `json:"agent"`
	Model        string                     `json:"model"`
	Effort       string                     `json:"effort"`
	System       string                     `json:"system"`
	Messages     []message                  `json:"messages"`
	From         *run.From                  `json:"from"`
	Tools        []llm.Tool                 `json:"tools"`
	Approve      string                     `json:"approve"`
	ApproveTools []string                   `json:"approve_tools"`
	Toolsets     map[string]json.RawMessage `json:"toolsets"` // name to grant
	MaxTurns     int                        `json:"max_turns"`
	Stream       bool                       `json:"stream"`
	External     *run.External              `json:"external"`
	Goal         string                     `json:"goal"`
	GoalCheck    string                     `json:"goal_check"`
}

type message struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Files   []string `json:"files"`
}

// read decodes a request and puts it on top of the agent that it names.
func (s *service) read(ctx context.Context, by server.Identity, body []byte) (*createRequest, error) {
	var q createRequest
	if err := strict(body, &q); err != nil {
		return nil, err
	}
	// What the body itself sets, before an agent adds its own: an external run
	// may not be given these, but an agent's own are dropped instead.
	bodyTools := len(q.Tools) > 0 || len(q.Toolsets) > 0 || q.System != "" || q.Effort != "" || len(q.ApproveTools) > 0
	if q.Agent != "" {
		agents, ok := module.Find[module.Agents](s.offers)
		if !ok {
			return nil, server.Invalid("agent: this server has no agents")
		}
		kept, err := agents.Agent(ctx, by, q.Agent)
		if err != nil {
			return nil, err
		}
		var base createRequest
		if err := json.Unmarshal(kept, &base); err != nil {
			return nil, fmt.Errorf("agent %s: %w", q.Agent, err)
		}
		if base.Toolsets == nil { // it may use everything
			base.Toolsets = map[string]json.RawMessage{}
			for name := range s.engine.Toolsets {
				base.Toolsets[name] = json.RawMessage(`{}`)
			}
		}
		// What was removed from the server since must not break the agent.
		maps.DeleteFunc(base.Toolsets, func(name string, _ json.RawMessage) bool { return s.engine.Toolsets[name] == nil })
		q = base
		q.External = nil // decode the body's external fresh, or keep the agent's below
		var probe struct {
			External json.RawMessage `json:"external"`
		}
		_ = json.Unmarshal(body, &probe)         // the strict decode below reports a bad body
		if err := strict(body, &q); err != nil { // fields win, toolsets are merged
			return nil, err
		}
		if q.External == nil && probe.External == nil {
			q.External = base.External
		}
		q.Model = cmp.Or(q.Model, base.Model)
		if q.External == nil && !hasExplicitDate(q.System) {
			// Models do not know the date. A run may go on for days, its prompt stays the same.
			q.System = strings.TrimSpace(q.System + "\n\nThis conversation began on " + time.Now().Format("Monday, 2 January 2006") + ".")
		}
	}
	if q.External != nil {
		if bodyTools {
			return nil, server.Invalid("external: an external agent takes no tools, toolsets, system or effort")
		}
		if err := s.validateExternal(q.External); err != nil {
			return nil, server.Invalid(err.Error())
		}
		// The agent's own model, system and tools do not apply to a program.
		q.System, q.Effort = "", ""
		q.Tools, q.ApproveTools, q.Toolsets = nil, nil, nil
		if q.External.Auth == module.AuthAPI {
			q.Model = q.External.Model
		} else {
			q.Model = q.External.Program
		}
	} else {
		q.Model = cmp.Or(q.Model, s.engine.Default)
	}
	if err := q.validate(s.engine); err != nil {
		return nil, server.Invalid(err.Error())
	}
	return &q, nil
}

func (s *service) externalOffer() (module.External, bool) {
	if s.offers == nil {
		return s.engine.ExternalOffer()
	}
	return module.Find[module.External](s.offers)
}

func joinOr(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	default:
		return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
	}
}

// validateExternal checks an external agent of a request against what this
// server offers and which model protocols its program can use.
func (s *service) validateExternal(ext *run.External) error {
	offer, ok := s.externalOffer()
	if !ok {
		return errors.New("external agents are not available on this server")
	}
	programs := offer.Programs()
	idx := slices.IndexFunc(programs, func(p module.ExternalProgram) bool { return p.Name == ext.Program })
	if idx < 0 {
		names := make([]string, len(programs))
		for i, p := range programs {
			names[i] = p.Name
		}
		return fmt.Errorf("external.program %q is not one of %s", ext.Program, strings.Join(names, ", "))
	}
	prog := programs[idx]
	if strings.TrimSpace(ext.Device) == "" {
		return errors.New("external.device is required")
	}
	if strings.TrimSpace(ext.Dir) == "" {
		return errors.New("external.dir is required")
	}
	switch ext.Auth {
	case module.AuthSubscription, module.AuthAPI:
	default:
		return fmt.Errorf("external.auth %q is not one of subscription, api", ext.Auth)
	}
	if !slices.Contains(prog.Auth, ext.Auth) {
		return fmt.Errorf("external.auth: %s only supports %s", prog.Title, joinOr(prog.Auth))
	}
	if ext.Auth == module.AuthAPI {
		if ext.Model == "" {
			return errors.New("external.model is required with auth api")
		}
		model, ok := s.engine.Models[ext.Model]
		if !ok {
			return fmt.Errorf("external.model %q is not configured", ext.Model)
		}
		proto := model.Protocol.Wire()
		if !slices.Contains(prog.Protocols, proto) {
			return fmt.Errorf("external.model %q uses %s, but %s needs %s", ext.Model, proto, prog.Name, joinOr(prog.Protocols))
		}
	} else if ext.Model != "" {
		return errors.New("external.model is only for auth api, not for subscription")
	}
	return nil
}

var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

var (
	dateAnchor = regexp.MustCompile(`(?i)this conversation began on|current date|today is|today's date|当前日期|今天是`)
	isoDate    = regexp.MustCompile(`\b20\d{2}-\d{2}-\d{2}\b`)
	dateWord   = regexp.MustCompile(`(?i)\b(dates?|today)\b|今天|日期`)
)

// hasExplicitDate reports whether the system prompt already anchors the agent
// to a date, so the engine must not append its own "conversation began" date.
func hasExplicitDate(system string) bool {
	if dateAnchor.MatchString(system) {
		return true
	}
	return isoDate.MatchString(system) && dateWord.MatchString(system)
}

func (q *createRequest) validate(engine *run.Engine) error {
	if q.External == nil && !engine.HasModel(q.Model) {
		return fmt.Errorf("model %q is not configured", q.Model)
	}
	switch q.Effort {
	case "", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("effort %q is not one of minimal, low, medium, high, xhigh, max", q.Effort)
	}
	if q.Approve != "" && q.Approve != "changes" {
		return errors.New(`approve must be "changes" or left out`)
	}
	switch q.GoalCheck {
	case "", "auto", "always", "off":
	default:
		return fmt.Errorf("goal_check %q is not one of auto, always, off", q.GoalCheck)
	}
	if n := len(q.Messages); n == 0 && q.From == nil || n > 0 && q.Messages[n-1].Role != "user" {
		return errors.New("messages must end with a user message")
	}
	for i, m := range q.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			return fmt.Errorf("messages[%d].role must be user or assistant", i)
		}
		if len(m.Files) > 0 && m.Role != "user" {
			return fmt.Errorf("messages[%d].files: only a user can send files", i)
		}
		if len(m.Files) > 0 && q.External != nil {
			return fmt.Errorf("messages[%d].files: this agent cannot read attached files", i)
		}
		if m.Content == "" && len(m.Files) == 0 {
			return fmt.Errorf("messages[%d].content is empty", i)
		}
	}
	seen := map[string]bool{}
	for i, t := range q.Tools {
		if !toolName.MatchString(t.Name) || seen[t.Name] {
			return fmt.Errorf("tools[%d].name must be unique and match %s", i, toolName)
		}
		seen[t.Name] = true
		var schema map[string]any
		if t.Parameters != nil && (json.Unmarshal(t.Parameters, &schema) != nil || schema == nil) {
			return fmt.Errorf("tools[%d].parameters must be a JSON Schema object", i)
		}
	}
	for name := range q.Toolsets {
		if engine.Toolsets[name] == nil {
			return fmt.Errorf("toolset %q is not available on this server", name)
		}
	}
	if q.MaxTurns == 0 {
		q.MaxTurns = defaultMaxTurns
	}
	if q.MaxTurns < 1 || q.MaxTurns > maxMaxTurns {
		return fmt.Errorf("max_turns must be between 1 and %d", maxMaxTurns)
	}
	return nil
}

func (s *service) createRun(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	started, sub, ok := s.startRun(w, r, who)
	if !ok {
		return
	}
	w.Header().Set("Location", "/v1/runs/"+started.ID)
	if sub == nil {
		writeJSON(w, http.StatusCreated, started)
		return
	}
	defer sub.Close()
	out := newEventWriter(w, http.StatusCreated)
	b, _ := json.Marshal(started)
	if out.write(store.Event{Type: "run", Data: b}) == nil {
		s.follow(r.Context(), out, sub, started.ID, started.LastSeq)
	}
}

// startRun is separate from createRun so that a long stream does not keep the
// decoded request in memory. The subscription is nil unless streaming was asked for.
func (s *service) startRun(w http.ResponseWriter, r *http.Request, who *server.Rights) (ref runRef, sub *run.Subscription, ok bool) {
	body, ok := readBody(w, r)
	if !ok {
		return ref, nil, false
	}
	s.work <- struct{}{}
	defer func() { <-s.work }() // the slot covers the request until it is stored
	q, err := s.read(r.Context(), who.Identity, body)
	if err != nil {
		writeFailure(w, r, err)
		return ref, nil, false
	}
	id := run.NewID()
	if q.Stream { // subscribe first so that no early text is missed
		sub = s.engine.Subscribe(id)
	}
	seq, err := s.create(r.Context(), who, id, q)
	if err == nil {
		return runRef{id, run.Running, seq}, sub, true
	}
	if sub != nil {
		sub.Close()
	}
	writeFailure(w, r, err)
	return ref, nil, false
}

// create holds a work slot, except while it asks tool servers.
func (s *service) create(ctx context.Context, who *server.Rights, id string, q *createRequest) (int64, error) {
	messages := make([]run.Message, len(q.Messages))
	for i, m := range q.Messages {
		files, err := s.filesFor(ctx, who.Identity, q.Model, m.Files)
		if err != nil {
			return 0, err
		}
		messages[i] = run.Message{Role: m.Role, Content: m.Content, Files: files}
	}
	var serverTools []run.ServerTool
	system := q.System
	if q.External == nil && len(q.Toolsets) > 0 {
		<-s.work // a slow tool server must not hold a slot
		tools, brief, err := s.engine.ServerTools(ctx, who, q.Toolsets)
		s.work <- struct{}{}
		if err != nil {
			slog.Warn("could not list server tools", "error", err)
			return 0, &toolsUnavailable{err}
		}
		system = strings.TrimSpace(system + "\n\n" + brief)
		for _, t := range tools {
			if slices.ContainsFunc(q.Tools, func(o llm.Tool) bool { return o.Name == t.Name }) {
				return 0, server.Invalid(fmt.Sprintf("tool name %q is taken by a server tool", t.Name))
			}
		}
		serverTools = tools
	}
	for i, t := range serverTools {
		serverTools[i].Approve = q.Approve == "changes" && t.Changes
	}
	for _, name := range q.ApproveTools {
		i := slices.IndexFunc(serverTools, func(t run.ServerTool) bool { return t.Name == name })
		if i < 0 { // a typo here would run the tool without asking
			return 0, server.Invalid(fmt.Sprintf("approve_tools: the run has no server tool named %q", name))
		}
		serverTools[i].Approve = true
	}
	cfg := run.Config{
		By:    who.Identity,
		Agent: q.Agent,
		Model: q.Model, Effort: q.Effort, System: system, Tools: q.Tools, ServerTools: serverTools,
		Grants: q.Toolsets, MaxTurns: q.MaxTurns, Approve: q.Approve, Goal: q.Goal, GoalCheck: q.GoalCheck,
	}
	if q.External != nil {
		cfg.External = q.External
		cfg.System, cfg.Effort, cfg.Tools, cfg.Grants = "", "", nil, nil
		cfg.Goal, cfg.GoalCheck = "", "" // the program checks its own work
	}
	return s.engine.Create(ctx, id, cfg, q.From, messages)
}

// toolsUnavailable can pass: a tool server did not answer.
type toolsUnavailable struct{ error }

// Check implements module.Runner.
func (s *service) Check(ctx context.Context, by server.Identity, request json.RawMessage) error {
	_, _, err := s.kept(ctx, by, request)
	return err
}

// kept reads a request that a module kept, for the person it was kept for.
func (s *service) kept(ctx context.Context, by server.Identity, request json.RawMessage) (*server.Rights, *createRequest, error) {
	who, err := s.rights(ctx, by)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := who.Allow("runs:write", true); !ok {
		return nil, nil, server.Fail(http.StatusForbidden, "forbidden", "missing permission runs:write")
	}
	q, err := s.read(ctx, by, request)
	if err != nil {
		return nil, nil, err
	}
	if q.Stream {
		return nil, nil, server.Invalid("stream is for callers that wait for the answer")
	}
	return who, q, nil
}

// Start implements module.Runner.
func (s *service) Start(ctx context.Context, by server.Identity, id string, request json.RawMessage) error {
	if _, err := s.store.Run(ctx, by.Tenant, id); !errors.Is(err, store.ErrNotFound) {
		return err // it runs already, or the database does not answer
	}
	who, q, err := s.kept(ctx, by, request)
	if err != nil {
		return err
	}
	s.work <- struct{}{}
	defer func() { <-s.work }()
	_, err = s.create(ctx, who, id, q)
	if errors.Is(err, store.ErrExists) {
		return nil
	}
	return err
}

// Delete implements module.Runner.
func (s *service) Delete(ctx context.Context, by server.Identity, id string) error {
	row, err := s.store.Run(ctx, by.Tenant, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && by.Subject != "" && row.Subject != by.Subject {
		return nil
	}
	if err != nil {
		return err
	}
	// A step that is under way when the row disappears cannot be stored, and
	// then the loop stops.
	if _, _, err := s.engine.Cancel(ctx, by.Tenant, id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.store.Delete(ctx, id)
}

// Send implements module.Runner. It checks runs:write and run ownership before
// delivering a follow-up message to the run.
func (s *service) Send(ctx context.Context, by server.Identity, id, message string) error {
	if strings.TrimSpace(message) == "" {
		return server.Invalid("message is required")
	}
	who, err := s.rights(ctx, by)
	if err != nil {
		return err
	}
	if _, ok := who.Allow("runs:write", true); !ok {
		return server.Fail(http.StatusForbidden, "forbidden", "missing permission runs:write")
	}
	row, err := s.store.Run(ctx, by.Tenant, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return server.Fail(http.StatusNotFound, "not_found", "there is no such run")
		}
		return err
	}
	if by.Subject != "" && row.Subject != by.Subject {
		return server.Fail(http.StatusNotFound, "not_found", "there is no such run")
	}
	_, _, err = s.engine.Input(ctx, by.Tenant, id, run.Input{Message: message})
	if err != nil {
		if se, ok := errors.AsType[*run.StateError](err); ok {
			return server.Fail(http.StatusConflict, "conflict", se.Error())
		}
		return err
	}
	return nil
}

// ToolResult implements module.RunActions. It returns the tool name and the
// stored result of a call, for the person the run belongs to.
func (s *service) ToolResult(ctx context.Context, by server.Identity, runID, callID string) (toolName, result string, err error) {
	if runID == "" {
		return "", "", server.Invalid("run_id is required")
	}
	if callID == "" {
		return "", "", server.Invalid("call_id is required")
	}
	who, err := s.rights(ctx, by)
	if err != nil {
		return "", "", err
	}
	if _, ok := who.Allow("runs:read", true); !ok {
		return "", "", server.Fail(http.StatusForbidden, "forbidden", "missing permission runs:read")
	}
	row, err := s.store.Run(ctx, by.Tenant, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", "", server.Fail(http.StatusNotFound, "not_found", "there is no such run")
		}
		return "", "", err
	}
	if by.Subject != "" && row.Subject != by.Subject {
		return "", "", server.Fail(http.StatusNotFound, "not_found", "there is no such run")
	}
	events, err := s.store.Events(ctx, runID, 0)
	if err != nil {
		return "", "", err
	}
	foundCall, foundResult := false, false
	for _, e := range events {
		switch e.Type {
		case "assistant":
			var d struct {
				ToolCalls []llm.ToolCall `json:"tool_calls"`
			}
			if json.Unmarshal(e.Data, &d) != nil {
				continue
			}
			for _, c := range d.ToolCalls {
				if c.ID == callID {
					toolName, foundCall = c.Name, true
				}
			}
		case "tool":
			var d struct {
				Content    string `json:"content"`
				ToolCallID string `json:"tool_call_id"`
			}
			if json.Unmarshal(e.Data, &d) == nil && d.ToolCallID == callID {
				result, foundResult = d.Content, true
			}
		case "notice":
			var d struct {
				CallID  string `json:"call_id"`
				Outcome string `json:"outcome"`
				Content string `json:"content"`
			}
			if json.Unmarshal(e.Data, &d) == nil && d.CallID == callID && d.Outcome == "approved" {
				result, foundResult = d.Content, true
			}
		}
	}
	if !foundCall || !foundResult {
		return "", "", server.Fail(http.StatusNotFound, "not_found", "there is no such tool call")
	}
	return toolName, result, nil
}

// CallTool implements module.RunActions. It runs one server tool that the run
// was granted, with the caller's rights checked again now.
func (s *service) CallTool(ctx context.Context, by server.Identity, runID, toolName, arguments string) (string, error) {
	if runID == "" {
		return "", server.Invalid("run_id is required")
	}
	if toolName == "" {
		return "", server.Invalid("tool_name is required")
	}
	if arguments == "" {
		arguments = "{}"
	}
	who, err := s.rights(ctx, by)
	if err != nil {
		return "", err
	}
	if _, ok := who.Allow("runs:write", true); !ok {
		return "", server.Fail(http.StatusForbidden, "forbidden", "missing permission runs:write")
	}
	row, err := s.store.Run(ctx, by.Tenant, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", server.Fail(http.StatusNotFound, "not_found", "there is no such run")
		}
		return "", err
	}
	if by.Subject != "" && row.Subject != by.Subject {
		return "", server.Fail(http.StatusNotFound, "not_found", "there is no such run")
	}
	var cfg run.Config
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return "", err
	}
	return s.engine.CallServerTool(ctx, by, runID, cfg, toolName, arguments)
}

// Complete implements module.Models. It is not a run: no run is stored, but
// its tokens count in usage.
func (s *service) Complete(ctx context.Context, by server.Identity, system, user string) (string, error) {
	return s.engine.Complete(ctx, by, system, user)
}

func (s *service) deleteRun(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	if err := s.Delete(r.Context(), who.Identity, r.PathValue("id")); err != nil {
		writeFailure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type runRef struct {
	ID      string     `json:"id"`
	Status  run.Status `json:"status"`
	LastSeq int64      `json:"last_seq"`
}

func (s *service) postInput(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	s.work <- struct{}{}
	defer func() { <-s.work }()
	var q struct {
		run.Input
		Files []string `json:"files"`
	}
	if err := strict(body, &q); err != nil {
		writeFailure(w, r, err)
		return
	}
	if q.Message == "" && len(q.Files) == 0 && len(q.ToolResults) == 0 && len(q.Approvals) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "message, files, tool_results or approvals is required")
		return
	}
	id, in := r.PathValue("id"), q.Input
	if len(q.Files) > 0 {
		if external, err := s.engine.IsExternal(r.Context(), who.Tenant, id); err == nil && external {
			writeError(w, http.StatusBadRequest, "invalid_request", "this agent cannot read attached files")
			return
		}
		model, err := s.engine.ModelOf(r.Context(), who.Tenant, id)
		if err == nil {
			in.Files, err = s.filesFor(r.Context(), who.Identity, model, q.Files)
		}
		if err != nil {
			writeFailure(w, r, err)
			return
		}
	}
	status, seq, err := s.engine.Input(r.Context(), who.Tenant, id, in)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, runRef{id, status, seq})
}

func (s *service) cancelRun(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	id := r.PathValue("id")
	status, seq, err := s.engine.Cancel(r.Context(), who.Tenant, id)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, runRef{id, status, seq})
}

func (s *service) getRun(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	v, err := s.engine.View(r.Context(), who.Tenant, r.PathValue("id"))
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *service) getEvents(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	var after int64
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "after must be a sequence number")
			return
		}
		after = n
	}
	id := r.PathValue("id")
	row, err := s.store.Run(r.Context(), who.Tenant, id)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	// Subscribe before reading the log: an event that lands in between shows up
	// in both, and the sequence number removes the copy.
	sub := s.engine.Subscribe(id)
	defer sub.Close()
	events, err := s.store.Events(r.Context(), id, after)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	out := newEventWriter(w, http.StatusOK)
	settled := len(events) == 0 && run.Status(row.Status).Settled()
	for _, e := range events {
		if out.write(e) != nil {
			return
		}
		after, settled = e.Seq, settles(e)
	}
	if settled {
		return
	}
	events = nil
	s.follow(r.Context(), out, sub, id, after)
}

// readBody reads outside the work limit: a slow client must not hold a slot.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	src := http.MaxBytesReader(w, r.Body, maxBody)
	var body []byte
	var err error
	if n := r.ContentLength; n >= 0 && n <= maxBody {
		body = make([]byte, n)
		_, err = io.ReadFull(src, body)
	} else {
		body, err = io.ReadAll(src)
	}
	if err == nil {
		return body, true
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the request body may have at most 32 MB")
	} else {
		writeError(w, http.StatusBadRequest, "invalid_request", "could not read the request body")
	}
	return nil, false
}

func strict(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return server.Invalid("invalid JSON body: " + err.Error())
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, kind, msg string) {
	writeJSON(w, code, map[string]run.Error{"error": {Code: kind, Message: msg}})
}

func writeFailure(w http.ResponseWriter, r *http.Request, err error) {
	_, refused := errors.AsType[*run.StateError](err)
	tools, unavailable := errors.AsType[*toolsUnavailable](err)
	known, ok := errors.AsType[*server.Error](err)
	switch {
	case ok:
		writeError(w, known.Status, known.Detail.Code, known.Detail.Message)
	case unavailable:
		writeError(w, http.StatusBadGateway, "tool_server_unavailable", tools.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "run not found")
	case errors.Is(err, store.ErrNoFile):
		writeError(w, http.StatusNotFound, "not_found", "file not found")
	case refused, errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, run.ErrClosing):
		writeError(w, http.StatusServiceUnavailable, "shutting_down", err.Error())
	default:
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}
