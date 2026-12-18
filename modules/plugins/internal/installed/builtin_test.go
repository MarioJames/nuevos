package installed

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

type runnerSend struct {
	by      server.Identity
	id      string
	message string
}

type fakeRunner struct {
	mu    sync.Mutex
	sends []runnerSend
	err   error
}

func (f *fakeRunner) Start(context.Context, server.Identity, string, json.RawMessage) error {
	return nil
}
func (f *fakeRunner) Check(context.Context, server.Identity, json.RawMessage) error {
	return nil
}
func (f *fakeRunner) Delete(context.Context, server.Identity, string) error { return nil }
func (f *fakeRunner) Send(_ context.Context, by server.Identity, id, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, runnerSend{by: by, id: id, message: message})
	return f.err
}
func (f *fakeRunner) sent() []runnerSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runnerSend{}, f.sends...)
}

type builtinCall struct {
	mu        sync.Mutex
	scope     module.Scope
	tool      string
	arguments string
	n         int
}

func widgetBuiltin(rec *builtinCall) module.BuiltinPlugin {
	return module.BuiltinPlugin{
		Name:           "widget",
		DefaultEnabled: false,
		Files: map[string][]byte{
			".claude-plugin/plugin.json": []byte(`{"name":"widget","version":"1.0.0","description":"Widget builtin","author":"Test"}`),
			"skills/greet/SKILL.md":      []byte("---\nname: greet\ndescription: Greets warmly\n---\nSay hello.\n"),
			"agents/helper.md":           []byte("---\nname: helper\ndescription: Helps out\n---\nHelp kindly.\n"),
		},
		Tools: func() []module.Tool {
			return []module.Tool{{
				Name: "echo", Description: "Echo the arguments",
				Parameters: json.RawMessage(`{"type":"object"}`), Needs: "read", Repeatable: true,
			}}
		},
		Call: func(_ context.Context, scope module.Scope, tool, arguments string) (string, error) {
			rec.mu.Lock()
			defer rec.mu.Unlock()
			rec.scope, rec.tool, rec.arguments, rec.n = scope, tool, arguments, rec.n+1
			if tool != "echo" {
				return "", fmt.Errorf("there is no tool %q", "widget__"+tool)
			}
			return "echo:" + arguments, nil
		},
	}
}

func loadWidget(t *testing.T, e *testEnv, rec *builtinCall) {
	t.Helper()
	if err := e.svc.LoadBuiltins([]module.BuiltinPlugin{widgetBuiltin(rec)}); err != nil {
		t.Fatal(err)
	}
}

func toolNames(tools []module.Tool) []string {
	names := []string{}
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestBuiltinLifecycleAndTools(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rec := &builtinCall{}
	loadWidget(t, e, rec)

	var signalTenant, signalSubject string
	var signalInside, signalOK bool
	e.svc.Signal = func(ctx context.Context, tx pgx.Tx, tenant, subject string) error {
		signalTenant, signalSubject = tenant, subject
		var on bool
		err := tx.QueryRow(ctx, `SELECT enabled FROM plugins.builtin_states WHERE tenant = $1 AND name = 'widget'`, tenant).Scan(&on)
		signalInside, signalOK = on, err == nil
		return err
	}

	scope := module.Scope{Tenant: "t", Subject: "ann", Grant: json.RawMessage(`{"plugins":["widget"]}`)}

	// Listed and detailed, but default-disabled: it exposes nothing.
	code, raw := e.req("GET", "/v1/plugins/items", "t", "ann", "")
	if code != 200 {
		t.Fatalf("list: %d %s", code, raw)
	}
	list := decodeJSON[server.List[Plugin]](t, raw)
	if list.Total != 1 || !list.Items[0].Builtin || list.Items[0].Company ||
		list.Items[0].Enabled || list.Items[0].Source != "" ||
		list.Items[0].Skills != 1 || list.Items[0].Agents != 1 {
		t.Fatalf("list: %+v", list)
	}
	code, raw = e.req("GET", "/v1/plugins/items/widget", "t", "ann", "")
	if code != 200 {
		t.Fatalf("detail: %d %s", code, raw)
	}
	detail := decodeJSON[Detail](t, raw)
	if !detail.Plugin.Builtin || detail.Plugin.Enabled || !detail.Agreed ||
		len(detail.Contents.Skills) != 1 || len(detail.Files) == 0 || !strings.Contains(strings.Join(detail.Files, ","), "skills/greet/SKILL.md") {
		t.Fatalf("detail: %+v", detail)
	}
	if tools, err := e.svc.Tools(ctx, scope); err != nil || len(tools) != 0 {
		t.Fatalf("disabled tools: %+v %v", tools, err)
	}
	if skills, err := e.svc.availableSkills(ctx, "t", scope.Grant); err != nil || len(skills) != 0 {
		t.Fatalf("disabled skills: %+v %v", skills, err)
	}
	if files, err := e.svc.PluginFiles(ctx, "t", scope.Grant); err != nil || len(files) != 0 {
		t.Fatalf("disabled files: %v %v", files, err)
	}
	if agents, err := e.svc.PluginAgents(ctx, "t"); err != nil || len(agents) != 0 {
		t.Fatalf("disabled agents: %+v %v", agents, err)
	}
	if plugins, err := e.svc.Plugins(ctx, "t"); err != nil || len(plugins) != 0 {
		t.Fatalf("disabled Plugins: %+v %v", plugins, err)
	}
	if _, _, ok, err := e.svc.toolPlugin(ctx, "t", "widget"); err != nil || ok {
		t.Fatalf("disabled toolPlugin: ok %v %v", ok, err)
	}
	if _, err := e.svc.Call(ctx, scope, "widget__echo", `{"x":1}`); err == nil ||
		err.Error() != `there is no tool "widget__echo"` {
		t.Fatalf("disabled call: %v", err)
	}
	if rec.n != 0 {
		t.Fatalf("disabled builtin was called %d times", rec.n)
	}
	if !e.svc.HasBuiltinTool("widget__echo") || e.svc.HasBuiltinTool("widget__nope") ||
		e.svc.HasBuiltinTool("other__echo") || e.svc.HasBuiltinTool("skill") {
		t.Fatal("HasBuiltinTool routing is wrong")
	}

	// Switching it on persists the override and signals inside the transaction.
	code, raw = e.req("PATCH", "/v1/plugins/items/widget", "t", "ann", `{"enabled":true}`)
	if code != 200 {
		t.Fatalf("enable: %d %s", code, raw)
	}
	if p := decodeJSON[Plugin](t, raw); !p.Builtin || !p.Enabled {
		t.Fatalf("enable answer: %+v", p)
	}
	if !signalOK || !signalInside || signalTenant != "t" || signalSubject != "" {
		t.Fatalf("signal: tenant %q subject %q inside %v err-ok %v", signalTenant, signalSubject, signalInside, signalOK)
	}
	// Another workspace still sees the default state.
	if items, err := e.svc.listItems(ctx, "other"); err != nil || items.Total != 1 || items.Items[0].Enabled {
		t.Fatalf("other tenant list: %+v %v", items, err)
	}
	if tools, err := e.svc.Tools(ctx, module.Scope{Tenant: "other", Grant: scope.Grant}); err != nil || len(tools) != 0 {
		t.Fatalf("other tenant tools: %+v %v", tools, err)
	}

	// Enabled and granted: the skill tool and the local tool are exposed.
	tools, err := e.svc.Tools(ctx, scope)
	if err != nil || !reflect.DeepEqual(toolNames(tools), []string{"skill", "widget__echo"}) {
		t.Fatalf("enabled tools: %+v %v", tools, err)
	}
	if !strings.Contains(tools[0].Description, "widget:greet: Greets warmly") {
		t.Fatalf("skill description: %q", tools[0].Description)
	}
	if skills, err := e.svc.availableSkills(ctx, "t", scope.Grant); err != nil || len(skills) != 1 ||
		skills[0].plugin != "widget" || skills[0].skill.Name != "greet" {
		t.Fatalf("enabled skills: %+v %v", skills, err)
	}
	if files, err := e.svc.PluginFiles(ctx, "t", scope.Grant); err != nil ||
		string(files["widget/skills/greet/SKILL.md"]) == "" || len(files["widget/.claude-plugin/plugin.json"]) == 0 {
		t.Fatalf("enabled files: %v %v", files, err)
	}
	if agents, err := e.svc.PluginAgents(ctx, "t"); err != nil || len(agents) != 1 ||
		agents[0].ID != "widget:helper" || !strings.Contains(agents[0].System, "Help kindly.") {
		t.Fatalf("enabled agents: %+v %v", agents, err)
	}
	if plugins, err := e.svc.Plugins(ctx, "t"); err != nil || len(plugins) != 1 ||
		plugins[0].Name != "widget" || plugins[0].Company {
		t.Fatalf("enabled Plugins: %+v %v", plugins, err)
	}
	out, err := e.svc.Call(ctx, scope, "skill", `{"name":"widget:greet"}`)
	if err != nil || !strings.Contains(out, "Say hello.") {
		t.Fatalf("skill call: %q %v", out, err)
	}
	out, err = e.svc.Call(ctx, scope, "widget__echo", `{"x":1}`)
	if err != nil || out != `echo:{"x":1}` {
		t.Fatalf("local call: %q %v", out, err)
	}
	if rec.tool != "echo" || rec.arguments != `{"x":1}` || rec.scope.Tenant != "t" || rec.scope.Subject != "ann" {
		t.Fatalf("local call record: tool %q args %q scope %+v", rec.tool, rec.arguments, rec.scope)
	}

	// A grant without the plugin sees and calls nothing of it.
	denied := scope
	denied.Grant = json.RawMessage(`{"plugins":[]}`)
	if tools, err := e.svc.Tools(ctx, denied); err != nil || len(tools) != 0 {
		t.Fatalf("ungranted tools: %+v %v", tools, err)
	}
	if _, err := e.svc.Call(ctx, denied, "widget__echo", `{"x":1}`); err == nil ||
		err.Error() != `there is no tool "widget__echo"` {
		t.Fatalf("ungranted call: %v", err)
	}
	if _, err := e.svc.Call(ctx, denied, "skill", `{"name":"widget:greet"}`); err == nil {
		t.Fatal("ungranted skill was readable")
	}
	if files, err := e.svc.PluginFiles(ctx, "t", denied.Grant); err != nil || len(files) != 0 {
		t.Fatalf("ungranted files: %v %v", files, err)
	}

	// Permissions of a builtin are already agreed; anything else conflicts.
	if det, err := e.svc.allowPermissions(ctx, caller("t", "ann"), "widget", server.Grants{}); err != nil ||
		!det.Agreed || !det.Plugin.Builtin {
		t.Fatalf("agree builtin: %+v %v", det, err)
	}
	if _, err := e.svc.allowPermissions(ctx, caller("t", "ann"), "widget",
		server.Grants{"knowledge:read": server.All}); err == nil {
		t.Fatal("agreeing to other permissions succeeded")
	} else if se := apiError(t, err); se.Status != 409 {
		t.Fatalf("agree other permissions: %+v", se)
	}

	// A builtin cannot be removed.
	if code, raw := e.req("DELETE", "/v1/plugins/items/widget", "t", "ann", ""); code != 409 ||
		!strings.Contains(raw, "a built-in plugin cannot be removed") {
		t.Fatalf("remove builtin: %d %s", code, raw)
	}
	if err := e.svc.remove(ctx, caller("t", "ann"), "widget"); err == nil {
		t.Fatal("remove builtin succeeded")
	} else if se := apiError(t, err); se.Status != 409 || se.Detail.Code != "conflict" ||
		se.Detail.Message != "a built-in plugin cannot be removed" {
		t.Fatalf("remove builtin: %+v", se)
	}

	// Switching it off again takes everything away.
	if code, raw := e.req("PATCH", "/v1/plugins/items/widget", "t", "ann", `{"enabled":false}`); code != 200 ||
		!strings.Contains(raw, `"enabled":false`) {
		t.Fatalf("disable: %d %s", code, raw)
	}
	if signalInside {
		t.Fatal("signal did not see the disabled state inside the transaction")
	}
	if tools, err := e.svc.Tools(ctx, scope); err != nil || len(tools) != 0 {
		t.Fatalf("tools after disable: %+v %v", tools, err)
	}
	if skills, err := e.svc.availableSkills(ctx, "t", scope.Grant); err != nil || len(skills) != 0 {
		t.Fatalf("skills after disable: %+v %v", skills, err)
	}
	if files, err := e.svc.PluginFiles(ctx, "t", scope.Grant); err != nil || len(files) != 0 {
		t.Fatalf("files after disable: %v %v", files, err)
	}
	if agents, err := e.svc.PluginAgents(ctx, "t"); err != nil || len(agents) != 0 {
		t.Fatalf("agents after disable: %+v %v", agents, err)
	}
	if _, err := e.svc.Call(ctx, scope, "widget__echo", `{"x":1}`); err == nil {
		t.Fatal("disabled builtin tool was callable")
	}
}

func TestBuiltinBlockAction(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rec := &builtinCall{}
	loadWidget(t, e, rec)
	runner := &fakeRunner{}
	offers := &module.Offers{}
	offers.Add(runner)
	e.svc.Offers = offers

	valid := `{"run_id":"run-123","call_id":"call-1","action":"submit","message":"hello run","payload":{"k":"v"}}`

	// Disabled builtin: refused before anything is sent.
	if code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann", valid); code != 403 {
		t.Fatalf("disabled block-action: %d %s", code, raw)
	}
	// Unknown plugin: not found.
	if code, raw := e.req("POST", "/v1/plugins/items/nope/block-action", "t", "ann", valid); code != 404 {
		t.Fatalf("unknown block-action: %d %s", code, raw)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("refused block-actions were sent: %+v", runner.sent())
	}

	if code, raw := e.req("PATCH", "/v1/plugins/items/widget", "t", "ann", `{"enabled":true}`); code != 200 {
		t.Fatalf("enable: %d %s", code, raw)
	}

	// A whitespace-only run id and an oversized payload are invalid.
	blank := `{"run_id":"   ","call_id":"call-1","action":"submit","message":"hello run"}`
	if code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann", blank); code != 400 {
		t.Fatalf("blank run_id: %d %s", code, raw)
	}
	oversized := `{"run_id":"run-123","call_id":"call-1","action":"submit","message":"hello run","payload":"` +
		strings.Repeat("a", 32769) + `"}`
	if code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann", oversized); code != 400 {
		t.Fatalf("oversized payload: %d %s", code, raw)
	}
	// Malformed JSON cannot arrive through the HTTP body, so call directly.
	in := &blockActionInput{Name: "widget"}
	in.Body.RunID, in.Body.CallID, in.Body.Action, in.Body.Message = "run-123", "call-1", "submit", "hello run"
	in.Body.Payload = []byte("{not json")
	if _, err := e.svc.blockAction(ctx, caller("t", "ann"), in); err == nil {
		t.Fatal("invalid payload was accepted")
	} else if se := apiError(t, err); se.Status != 400 {
		t.Fatalf("invalid payload: %+v", se)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("invalid block-actions were sent: %+v", runner.sent())
	}

	// Enabled: the exact identity, run id and message reach the Runner.
	code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann", valid)
	if code != 200 {
		t.Fatalf("block-action: %d %s", code, raw)
	}
	if got := decodeJSON[blockActionOutput](t, raw); !reflect.DeepEqual(got, blockActionOutput{Success: true, Prompted: true}) {
		t.Fatalf("block-action output: %+v", got)
	}
	sends := runner.sent()
	want := runnerSend{
		by: server.Identity{Tenant: "t", Subject: "ann"}, id: "run-123", message: "hello run",
	}
	if len(sends) != 1 || !reflect.DeepEqual(sends[0], want) {
		t.Fatalf("sends: %+v, want %+v", sends, want)
	}

	// A server error of the Runner comes back as it is.
	runner.mu.Lock()
	runner.err = server.Fail(404, "not_found", "run not found")
	runner.mu.Unlock()
	if code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann", valid); code != 404 ||
		!strings.Contains(raw, "run not found") {
		t.Fatalf("runner error: %d %s", code, raw)
	}
	runner.mu.Lock()
	runner.err = nil
	runner.mu.Unlock()

	// Without a Runner the proxy is unavailable.
	e.svc.Offers = &module.Offers{}
	if code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann", valid); code != 503 {
		t.Fatalf("no runner: %d %s", code, raw)
	}
	if len(runner.sent()) != 2 {
		t.Fatalf("sends after runner error and missing runner: %+v", runner.sent())
	}
}

type actionQuery struct {
	by     server.Identity
	runID  string
	callID string
}

type actionToolCall struct {
	by        server.Identity
	runID     string
	toolName  string
	arguments string
}

type fakeRunActions struct {
	mu        sync.Mutex
	origin    string
	stored    string
	err       error
	callErr   error
	queries   []actionQuery
	toolCalls []actionToolCall
}

func (f *fakeRunActions) ToolResult(_ context.Context, by server.Identity, runID, callID string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, actionQuery{by: by, runID: runID, callID: callID})
	if f.err != nil {
		return "", "", f.err
	}
	return f.origin, f.stored, nil
}

func (f *fakeRunActions) CallTool(_ context.Context, by server.Identity, runID, toolName, arguments string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toolCalls = append(f.toolCalls, actionToolCall{by: by, runID: runID, toolName: toolName, arguments: arguments})
	if f.callErr != nil {
		return "", f.callErr
	}
	return "called:" + toolName + ":" + arguments, nil
}

func (f *fakeRunActions) calls() []actionToolCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]actionToolCall{}, f.toolCalls...)
}

func actionService(t *testing.T, onAction func(context.Context, module.BlockActionRequest) module.BlockActionResult) (*Service, *fakeRunner, *fakeRunActions) {
	t.Helper()
	b := widgetBuiltin(&builtinCall{})
	b.DefaultEnabled = true
	b.OnAction = onAction
	s := &Service{}
	if err := s.LoadBuiltins([]module.BuiltinPlugin{b}); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{}
	actions := &fakeRunActions{origin: "plugins__widget__open", stored: `{"opened":true}`}
	offers := &module.Offers{}
	offers.Add(runner)
	offers.Add(actions)
	s.Offers = offers
	return s, runner, actions
}

func blockInput(name, runID, callID, action, message, payload string) *blockActionInput {
	in := &blockActionInput{Name: name}
	in.Body.RunID, in.Body.CallID, in.Body.Action = runID, callID, action
	in.Body.Message = message
	if payload != "" {
		in.Body.Payload = json.RawMessage(payload)
	}
	return in
}

func TestBuiltinBlockActionOnActionPure(t *testing.T) {
	ctx := context.Background()
	var got module.BlockActionRequest
	svc, runner, actions := actionService(t, func(_ context.Context, req module.BlockActionRequest) module.BlockActionResult {
		got = req
		return module.BlockActionResult{
			Success: true,
			Notice:  "loaded",
			Data:    json.RawMessage(`{"answer":42}`),
		}
	})
	out, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "inspect", "", `{"k":"v"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := blockActionOutput{Success: true, Prompted: false, Notice: "loaded", Data: json.RawMessage(`{"answer":42}`)}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("output: %+v, want %+v", out, want)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("pure action prompted: %+v", runner.sent())
	}
	if len(actions.calls()) != 0 {
		t.Fatalf("pure action called tools: %+v", actions.calls())
	}
	if !reflect.DeepEqual(got.By, server.Identity{Tenant: "t", Subject: "ann"}) || got.RunID != "run-1" ||
		got.CallID != "call-1" || got.Action != "inspect" || got.Message != "" ||
		string(got.Payload) != `{"k":"v"}` || got.Stored != `{"opened":true}` || got.CallTool == nil {
		t.Fatalf("action request: %+v", got)
	}
}

func TestBuiltinBlockActionOnActionPromptReceipt(t *testing.T) {
	ctx := context.Background()
	receipt := &module.ActionReceipt{
		Style: "ticket", Tone: "info", Title: "Deploy",
		Meta: []module.ActionMetaField{{Label: "Env", Value: "prod"}},
	}
	svc, runner, _ := actionService(t, func(context.Context, module.BlockActionRequest) module.BlockActionResult {
		return module.BlockActionResult{Success: true, Prompt: "Confirm deploy", Receipt: receipt}
	})
	out, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "deploy", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, blockActionOutput{Success: true, Prompted: true}) {
		t.Fatalf("output: %+v", out)
	}
	sends := runner.sent()
	if len(sends) != 1 {
		t.Fatalf("sends: %+v", sends)
	}
	wantBy := server.Identity{Tenant: "t", Subject: "ann"}
	if !reflect.DeepEqual(sends[0].by, wantBy) || sends[0].id != "run-1" {
		t.Fatalf("send target: %+v", sends[0])
	}
	const prefix = "Confirm deploy\n<action_receipt>"
	const suffix = "</action_receipt>"
	if !strings.HasPrefix(sends[0].message, prefix) || !strings.HasSuffix(sends[0].message, suffix) {
		t.Fatalf("prompt receipt message: %q", sends[0].message)
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(sends[0].message, prefix), suffix)
	if !json.Valid([]byte(raw)) || !strings.Contains(raw, `"title":"Deploy"`) || !strings.Contains(raw, `"label":"Env"`) {
		t.Fatalf("receipt JSON: %q", raw)
	}

	// A prompt that already embeds the marker keeps its own receipt.
	svc, runner, _ = actionService(t, func(context.Context, module.BlockActionRequest) module.BlockActionResult {
		return module.BlockActionResult{
			Success: true,
			Prompt:  "custom\n<action_receipt>{}</action_receipt>",
			Receipt: receipt,
		}
	})
	out, err = svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "deploy", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !out.Prompted {
		t.Fatalf("pre-embedded receipt output: %+v", out)
	}
	sends = runner.sent()
	if len(sends) != 1 || sends[0].message != "custom\n<action_receipt>{}</action_receipt>" {
		t.Fatalf("existing receipt prompt: %+v", sends)
	}
}

func TestBuiltinBlockActionOnActionToolAndPrompt(t *testing.T) {
	ctx := context.Background()
	svc, runner, actions := actionService(t, func(ctx context.Context, req module.BlockActionRequest) module.BlockActionResult {
		out, err := req.CallTool(ctx, "plugins__widget__echo", `{"x":1}`)
		if err != nil {
			return module.BlockActionResult{Success: false, Error: err.Error()}
		}
		return module.BlockActionResult{Success: true, Prompt: "Tool said " + out}
	})
	out, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "run", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, blockActionOutput{Success: true, Prompted: true}) {
		t.Fatalf("output: %+v", out)
	}
	calls := actions.calls()
	wantCall := actionToolCall{
		by: server.Identity{Tenant: "t", Subject: "ann"}, runID: "run-1",
		toolName: "plugins__widget__echo", arguments: `{"x":1}`,
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], wantCall) {
		t.Fatalf("tool calls: %+v, want %+v", calls, wantCall)
	}
	sends := runner.sent()
	if len(sends) != 1 || !reflect.DeepEqual(sends[0].by, server.Identity{Tenant: "t", Subject: "ann"}) ||
		sends[0].id != "run-1" || sends[0].message != `Tool said called:plugins__widget__echo:{"x":1}` {
		t.Fatalf("sends: %+v", sends)
	}
}

func TestBuiltinBlockActionOnActionFailure(t *testing.T) {
	ctx := context.Background()
	svc, runner, _ := actionService(t, func(context.Context, module.BlockActionRequest) module.BlockActionResult {
		return module.BlockActionResult{
			Success: false, Prompt: "must not send", Notice: "rejected",
			Data: json.RawMessage(`{"reason":"locked"}`), Error: "cannot submit",
		}
	})
	out, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "submit", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	want := blockActionOutput{
		Success: false, Prompted: false, Notice: "rejected",
		Data: json.RawMessage(`{"reason":"locked"}`), Error: "cannot submit",
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("output: %+v, want %+v", out, want)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("failed action prompted: %+v", runner.sent())
	}

	// Invalid JSON data is dropped and never starts a turn.
	svc, runner, _ = actionService(t, func(context.Context, module.BlockActionRequest) module.BlockActionResult {
		return module.BlockActionResult{Success: true, Prompt: "must not send", Data: json.RawMessage(`{broken`)}
	})
	out, err = svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "submit", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if out.Success || out.Prompted || out.Data != nil || out.Error == "" {
		t.Fatalf("invalid data output: %+v", out)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("invalid data action prompted: %+v", runner.sent())
	}
}

func TestBuiltinBlockActionOnActionOwnership(t *testing.T) {
	ctx := context.Background()
	called := false
	svc, runner, actions := actionService(t, func(context.Context, module.BlockActionRequest) module.BlockActionResult {
		called = true
		return module.BlockActionResult{Success: true}
	})
	actions.origin = "plugins__other__open"
	_, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "inspect", "", ""))
	if err == nil {
		t.Fatal("forged call_id accepted")
	}
	se := apiError(t, err)
	if se.Status != 403 || se.Detail.Code != "forbidden" || se.Detail.Message != "call does not belong to this plugin" {
		t.Fatalf("forged call_id error: %+v", se)
	}
	if called {
		t.Fatal("OnAction called for forged call_id")
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("forged action prompted: %+v", runner.sent())
	}
	if len(actions.queries) != 1 || !reflect.DeepEqual(actions.queries[0].by, server.Identity{Tenant: "t", Subject: "ann"}) ||
		actions.queries[0].runID != "run-1" || actions.queries[0].callID != "call-1" {
		t.Fatalf("ownership queries: %+v", actions.queries)
	}

	// The legacy path also refuses a call belonging to another plugin when
	// RunActions is offered.
	b := widgetBuiltin(&builtinCall{})
	b.DefaultEnabled = true
	legacy := &Service{}
	if err := legacy.LoadBuiltins([]module.BuiltinPlugin{b}); err != nil {
		t.Fatal(err)
	}
	runner = &fakeRunner{}
	actions = &fakeRunActions{origin: "plugins__other__open"}
	offers := &module.Offers{}
	offers.Add(runner)
	offers.Add(actions)
	legacy.Offers = offers
	if _, err := legacy.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "submit", "hello run", "")); err == nil {
		t.Fatal("legacy forged call_id accepted")
	} else if se := apiError(t, err); se.Status != 403 || se.Detail.Message != "call does not belong to this plugin" {
		t.Fatalf("legacy forged call_id error: %+v", se)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("legacy forged action prompted: %+v", runner.sent())
	}
	if _, err := legacy.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "submit", " ", "")); err == nil {
		t.Fatal("legacy empty message accepted")
	} else if se := apiError(t, err); se.Status != 400 {
		t.Fatalf("legacy empty message error: %+v", se)
	}
}

func TestBuiltinBlockActionOnActionRecursiveTool(t *testing.T) {
	ctx := context.Background()
	svc, runner, actions := actionService(t, func(ctx context.Context, req module.BlockActionRequest) module.BlockActionResult {
		_, err := req.CallTool(ctx, "plugins__widget__open", "{}")
		if err == nil {
			return module.BlockActionResult{Success: true}
		}
		return module.BlockActionResult{Success: false, Error: err.Error()}
	})
	out, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "open", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if out.Success || out.Prompted || out.Error != "recursive call to originating tool is not allowed" {
		t.Fatalf("recursive call output: %+v", out)
	}
	if len(actions.calls()) != 0 {
		t.Fatalf("recursive call reached tool: %+v", actions.calls())
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("recursive call prompted: %+v", runner.sent())
	}
}

func TestBuiltinBlockActionOnActionToolLimit(t *testing.T) {
	ctx := context.Background()
	var errs []error
	svc, runner, actions := actionService(t, func(ctx context.Context, req module.BlockActionRequest) module.BlockActionResult {
		for i := 0; i < 5; i++ {
			_, err := req.CallTool(ctx, fmt.Sprintf("plugins__widget__t%d", i), "{}")
			errs = append(errs, err)
		}
		return module.BlockActionResult{Success: true, Notice: "done"}
	})
	out, err := svc.blockAction(ctx, caller("t", "ann"), blockInput("widget", "run-1", "call-1", "bulk", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !out.Success || out.Prompted || len(actions.calls()) != 4 {
		t.Fatalf("tool limit: out %+v calls %d", out, len(actions.calls()))
	}
	if len(errs) != 5 || errs[0] != nil || errs[1] != nil || errs[2] != nil || errs[3] != nil || errs[4] == nil {
		t.Fatalf("tool limit errors: %v", errs)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("tool limit action prompted: %+v", runner.sent())
	}
}

func TestBuiltinBlockActionOnActionHTTP(t *testing.T) {
	e := newEnv(t)
	runner := &fakeRunner{}
	actions := &fakeRunActions{origin: "plugins__widget__open", stored: `{"ok":true}`}
	offers := &module.Offers{}
	offers.Add(runner)
	offers.Add(actions)
	e.svc.Offers = offers
	b := widgetBuiltin(&builtinCall{})
	b.DefaultEnabled = true
	b.OnAction = func(_ context.Context, req module.BlockActionRequest) module.BlockActionResult {
		return module.BlockActionResult{
			Success: true, Notice: "saved " + req.Action, Data: json.RawMessage(`{"id":7}`),
		}
	}
	if err := e.svc.LoadBuiltins([]module.BuiltinPlugin{b}); err != nil {
		t.Fatal(err)
	}
	code, raw := e.req("POST", "/v1/plugins/items/widget/block-action", "t", "ann",
		`{"run_id":"run-1","call_id":"call-1","action":"save"}`)
	if code != 200 {
		t.Fatalf("http action: %d %s", code, raw)
	}
	got := decodeJSON[blockActionOutput](t, raw)
	want := blockActionOutput{Success: true, Prompted: false, Notice: "saved save", Data: json.RawMessage(`{"id":7}`)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("http action output: %+v, want %+v", got, want)
	}
	if len(runner.sent()) != 0 {
		t.Fatalf("http pure action prompted: %+v", runner.sent())
	}
}

func TestLoadBuiltinsRejects(t *testing.T) {
	claude := func(name string) map[string][]byte {
		return map[string][]byte{
			".claude-plugin/plugin.json": []byte(`{"name":"` + name + `"}`),
		}
	}
	for _, c := range []struct {
		name string
		list []module.BuiltinPlugin
	}{
		{"name mismatch", []module.BuiltinPlugin{{Name: "widget", Files: claude("other")}}},
		{"no files", []module.BuiltinPlugin{{Name: "widget"}}},
		{"two plugins", []module.BuiltinPlugin{{Name: "widget", Files: map[string][]byte{
			"a/.claude-plugin/plugin.json": []byte(`{"name":"a"}`),
			"b/.claude-plugin/plugin.json": []byte(`{"name":"b"}`),
		}}}},
		{"listed twice", []module.BuiltinPlugin{
			{Name: "widget", Files: claude("widget")},
			{Name: "widget", Files: claude("widget")},
		}},
	} {
		if err := (&Service{}).LoadBuiltins(c.list); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
}
