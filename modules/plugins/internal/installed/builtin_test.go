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
	if code != 200 || !strings.Contains(raw, `"ok":true`) {
		t.Fatalf("block-action: %d %s", code, raw)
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
