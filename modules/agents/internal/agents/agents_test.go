package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/agents/internal/store"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type fakeRunner struct {
	mu   sync.Mutex
	last json.RawMessage
}

func (r *fakeRunner) Start(context.Context, server.Identity, string, json.RawMessage) error {
	return nil
}
func (r *fakeRunner) Delete(context.Context, server.Identity, string) error { return nil }
func (r *fakeRunner) Check(_ context.Context, _ server.Identity, request json.RawMessage) error {
	r.mu.Lock()
	r.last = append(json.RawMessage(nil), request...)
	r.mu.Unlock()
	var q struct {
		Model    string         `json:"model"`
		Toolsets map[string]any `json:"toolsets"`
	}
	_ = json.Unmarshal(request, &q)
	if q.Model == "bad-model" {
		return server.Invalid(`model "bad-model" is not configured`)
	}
	if _, ok := q.Toolsets["nope"]; ok {
		return server.Invalid(`toolset "nope" is not available on this server`)
	}
	return nil
}
func (r *fakeRunner) checked() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.last)
}

type fakeAccess struct{}

func (fakeAccess) Grants(_ context.Context, _, subject string) (server.Grants, error) {
	if subject == "boss" {
		return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
	}
	return server.Grants{"*:read": server.All, "*:write": server.Own}, nil
}
func (fakeAccess) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type fakePlugins struct {
	agents []module.PluginAgent
	err    error
}

func (f fakePlugins) PluginFiles(context.Context, string, json.RawMessage) (map[string][]byte, error) {
	return map[string][]byte{}, f.err
}

func (f fakePlugins) PluginAgents(context.Context, string) ([]module.PluginAgent, error) {
	return f.agents, f.err
}

func serve(t *testing.T, databaseURL string, plugins ...module.Plugins) (string, *Service, *fakeRunner) {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, databaseURL, server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	runner := &fakeRunner{}
	h.Offers.Add(runner)
	h.Offers.Add(fakeAccess{})
	for _, p := range plugins {
		h.Offers.Add(p)
	}
	var svc *Service
	if err := h.Open(ctx, module.Definition{Name: "agents", Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
		svc = &Service{DB: d.DB, Offers: d.Offers}
		svc.Routes(d.API)
		d.Offers.Add(svc)
		return module.Parts{}, d.Migrate(ctx, store.Migrations)
	}}, nil); err != nil {
		t.Fatal(err)
	}
	handler, err := h.Start(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL, svc, runner
}

func startService(t *testing.T, plugins ...module.Plugins) (string, *Service, *fakeRunner) {
	t.Helper()
	return serve(t, testdb.New(t), plugins...)
}

func do(t *testing.T, base, method, path, subject, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer key")
	req.Header.Set("X-Tenant-ID", "t")
	if subject != "" {
		req.Header.Set("X-Subject-ID", subject)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func bodyOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func validBody(name string) map[string]any {
	return map[string]any{
		"name": name, "color": "#2b63e0", "description": "Helps daily", "instructions": "Be brief.",
		"model": "m1", "toolsets": []string{"knowledge", "runs"}, "plugins": []string{"github"},
		"questions": []string{"What is new?"},
	}
}

func decodeAgent(t *testing.T, raw string) Agent {
	t.Helper()
	var a Agent
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatalf("decode agent %q: %v", raw, err)
	}
	return a
}

func list(t *testing.T, base, subject, path string) (server.List[Agent], string) {
	t.Helper()
	code, raw := do(t, base, "GET", path, subject, "")
	if code != 200 {
		t.Fatalf("GET %s: %d %s", path, code, raw)
	}
	var l server.List[Agent]
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	return l, raw
}

func TestAgents(t *testing.T) {
	base, svc, runner := startService(t)
	ctx := context.Background()

	// The default agent is always first and cannot be changed or deleted.
	l, raw := list(t, base, "ann", "/v1/agents/items")
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].ID != "default" || l.Items[0].Name != "" || !strings.Contains(raw, `"toolsets":[]`) {
		t.Fatalf("default list: %+v %s", l, raw)
	}
	if code, raw := do(t, base, "GET", "/v1/agents/items/default", "ann", ""); code != 200 || decodeAgent(t, raw).ID != "default" {
		t.Fatalf("get default: %d %s", code, raw)
	}
	for _, c := range []struct{ method, body string }{
		{"PUT", bodyOf(t, validBody("Nope"))},
		{"DELETE", ""},
	} {
		if code, raw := do(t, base, c.method, "/v1/agents/items/default", "ann", c.body); code != 409 {
			t.Errorf("%s default: %d %s, want 409", c.method, code, raw)
		}
	}
	if code, raw := do(t, base, "GET", "/v1/agents/items/a_missing", "ann", ""); code != 404 {
		t.Fatalf("get missing: %d %s", code, raw)
	}

	// Create, with the check request built from the agent.
	code, raw := do(t, base, "PUT", "/v1/agents/items/a_first", "ann", bodyOf(t, validBody("First")))
	if code != 200 {
		t.Fatalf("create: %d %s", code, raw)
	}
	a := decodeAgent(t, raw)
	if a.ID != "a_first" || a.Name != "First" || a.Model != "m1" || len(a.Toolsets) != 2 || len(a.Plugins) != 1 || a.Plugins[0] != "github" || len(a.Questions) != 1 || a.CreatedAt.IsZero() || a.Plugin != "" || a.CreatedBy != "ann" {
		t.Fatalf("created: %+v", a)
	}
	checked := runner.checked()
	for _, want := range []string{`"model":"m1"`, `"system":"Be brief."`, `"knowledge":{}`, `"runs":{}`, `"role":"user"`, `"content":"check"`} {
		if !strings.Contains(checked, want) {
			t.Errorf("check request %s lacks %s", checked, want)
		}
	}
	if strings.Contains(checked, "mcp_servers") || strings.Contains(checked, "plugins") {
		t.Errorf("check request includes plugin data without the plugins toolset: %s", checked)
	}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_second", "ann", bodyOf(t, validBody("Second"))); code != 200 {
		t.Fatalf("create second: %d %s", code, raw)
	}

	// List order: default first, then by creation, also across pages.
	l, _ = list(t, base, "ann", "/v1/agents/items")
	if l.Total != 3 || len(l.Items) != 3 || l.Items[0].ID != "default" || l.Items[1].ID != "a_first" || l.Items[2].ID != "a_second" {
		t.Fatalf("list: %+v", l)
	}
	l, _ = list(t, base, "ann", "/v1/agents/items?page=1&size=2")
	if l.Total != 3 || len(l.Items) != 2 || l.Items[1].ID != "a_first" {
		t.Fatalf("page 1: %+v", l)
	}
	l, _ = list(t, base, "ann", "/v1/agents/items?page=2&size=2")
	if l.Total != 3 || len(l.Items) != 1 || l.Items[0].ID != "a_second" {
		t.Fatalf("page 2: %+v", l)
	}
	l, _ = list(t, base, "ann", "/v1/agents/items?search=First")
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].ID != "a_first" {
		t.Fatalf("search: %+v", l)
	}

	// Change: empty model and instructions are skipped in the check request.
	changed := validBody("Renamed")
	changed["model"] = ""
	changed["instructions"] = ""
	changed["toolsets"] = []string{}
	changed["plugins"] = nil
	changed["questions"] = []string{"  ", " And now? "}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_first", "ann", bodyOf(t, changed)); code != 200 {
		t.Fatalf("change: %d %s", code, raw)
	} else if a = decodeAgent(t, raw); a.Name != "Renamed" || a.Model != "" || a.Plugins != nil || len(a.Questions) != 1 || a.Questions[0] != "And now?" {
		t.Fatalf("changed: %+v", a)
	}
	if checked = runner.checked(); strings.Contains(checked, `"model"`) || strings.Contains(checked, `"system"`) || strings.Contains(checked, `"toolsets"`) || strings.Contains(checked, `"mcp_servers"`) {
		t.Errorf("empty fields were not skipped: %s", checked)
	}

	// Another person reads every agent, but changes only their own.
	if code, raw := do(t, base, "GET", "/v1/agents/items/a_first", "bob", ""); code != 200 || decodeAgent(t, raw).Name != "Renamed" || decodeAgent(t, raw).CreatedBy != "ann" {
		t.Errorf("bob get: %d %s", code, raw)
	}
	l, _ = list(t, base, "bob", "/v1/agents/items")
	if l.Total != 3 || l.Items[0].ID != "default" || l.Items[1].ID != "a_first" || l.Items[2].ID != "a_second" {
		t.Errorf("bob list: %+v", l)
	}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_first", "bob", bodyOf(t, validBody("Stolen"))); code != 404 {
		t.Errorf("bob put: %d %s, want 404", code, raw)
	}
	if code, raw := do(t, base, "DELETE", "/v1/agents/items/a_first", "bob", ""); code != 404 {
		t.Errorf("bob delete: %d %s, want 404", code, raw)
	}
	if code, raw := do(t, base, "GET", "/v1/agents/items/a_first", "ann", ""); code != 200 || decodeAgent(t, raw).Name != "Renamed" {
		t.Errorf("ann after bob: %d %s", code, raw)
	}
	if offer, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "bob"}, "a_first"); err != nil || !strings.Contains(string(offer), `"system":""`) {
		t.Errorf("bob offer: %s %v", offer, err)
	}

	// An owner changes and deletes any agent; the creator stays who they were.
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_second", "boss", bodyOf(t, validBody("ByOwner"))); code != 200 {
		t.Fatalf("boss put: %d %s", code, raw)
	} else if a = decodeAgent(t, raw); a.Name != "ByOwner" || a.CreatedBy != "ann" {
		t.Fatalf("boss put agent: %+v", a)
	}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_third", "ann", bodyOf(t, validBody("Third"))); code != 200 {
		t.Fatalf("create third: %d %s", code, raw)
	}
	if code, raw := do(t, base, "DELETE", "/v1/agents/items/a_third", "boss", ""); code != 204 {
		t.Fatalf("boss delete: %d %s", code, raw)
	}
	if code, _ := do(t, base, "GET", "/v1/agents/items/a_third", "ann", ""); code != 404 {
		t.Errorf("ann get after boss delete: %d, want 404", code)
	}

	// A backend sees every agent of the tenant.
	l, _ = list(t, base, "", "/v1/agents/items")
	if l.Total != 3 {
		t.Errorf("backend list total: %d, want 3", l.Total)
	}

	// Limits and the colour are refused.
	for _, c := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"blank name", func(b map[string]any) { b["name"] = "   " }},
		{"long name", func(b map[string]any) { b["name"] = strings.Repeat("x", 61) }},
		{"long description", func(b map[string]any) { b["description"] = strings.Repeat("x", 201) }},
		{"long instructions", func(b map[string]any) { b["instructions"] = strings.Repeat("x", 20001) }},
		{"unknown colour", func(b map[string]any) { b["color"] = "#000000" }},
		{"five questions", func(b map[string]any) { b["questions"] = []string{"1", "2", "3", "4", "5"} }},
		{"long question", func(b map[string]any) { b["questions"] = []string{strings.Repeat("x", 101)} }},
		{"blank plugin name", func(b map[string]any) { b["plugins"] = []string{" "} }},
		{"long plugin name", func(b map[string]any) { b["plugins"] = []string{strings.Repeat("x", 65)} }},
		{"too many plugin names", func(b map[string]any) {
			names := make([]string, 101)
			for i := range names {
				names[i] = fmt.Sprintf("p%d", i)
			}
			b["plugins"] = names
		}},
	} {
		b := validBody("Bad")
		c.mutate(b)
		if code, raw := do(t, base, "PUT", "/v1/agents/items/a_bad", "ann", bodyOf(t, b)); code != 400 {
			t.Errorf("%s: %d %s, want 400", c.name, code, raw)
		}
	}
	if code, _ := do(t, base, "GET", "/v1/agents/items/a_bad", "ann", ""); code != 404 {
		t.Errorf("refused agent was stored: %d", code)
	}

	// A refused model (or toolset) is reported with its message and not stored.
	bad := validBody("Bad model")
	bad["model"] = "bad-model"
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_badmodel", "ann", bodyOf(t, bad)); code != 400 || !strings.Contains(raw, "bad-model") || !strings.Contains(raw, "is not configured") {
		t.Errorf("bad model: %d %s", code, raw)
	}
	bad = validBody("Bad toolset")
	bad["toolsets"] = []string{"nope"}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_badtoolset", "ann", bodyOf(t, bad)); code != 400 || !strings.Contains(raw, "nope") || !strings.Contains(raw, "is not available") {
		t.Errorf("bad toolset: %d %s", code, raw)
	}

	// The Agents offer.
	offer := validBody("Offer")
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_offer", "ann", bodyOf(t, offer)); code != 200 {
		t.Fatalf("offer agent: %d %s", code, raw)
	}
	rawOffer, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_offer")
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		Model    string         `json:"model"`
		System   string         `json:"system"`
		Toolsets map[string]any `json:"toolsets"`
	}
	if err := json.Unmarshal(rawOffer, &o); err != nil {
		t.Fatal(err)
	}
	if o.Model != "m1" || o.System != "Be brief." || len(o.Toolsets) != 2 {
		t.Fatalf("offer: %s", rawOffer)
	}
	if strings.Contains(string(rawOffer), "mcp_servers") {
		t.Fatalf("offer still has mcp_servers: %s", rawOffer)
	}
	rawDefault, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "default")
	if err != nil || string(rawDefault) != `{"toolsets":null}` {
		t.Fatalf("default offer: %s %v", rawDefault, err)
	}
	if _, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_missing"); err == nil {
		t.Error("missing offer: no error")
	} else if e, ok := err.(*server.Error); !ok || e.Status != 404 || e.Detail.Message != "agent not found" {
		t.Errorf("missing offer: %v", err)
	}
	// An empty model is omitted from the offer.
	offer["model"] = ""
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_offer", "ann", bodyOf(t, offer)); code != 200 {
		t.Fatalf("offer without model: %d %s", code, raw)
	}
	rawOffer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_offer")
	if err != nil || strings.Contains(string(rawOffer), `"model"`) {
		t.Fatalf("offer without model: %s %v", rawOffer, err)
	}
	// Empty fields other than the model are still there.
	rawOffer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_first")
	if err != nil || !strings.Contains(string(rawOffer), `"system":""`) || !strings.Contains(string(rawOffer), `"toolsets":{}`) || strings.Contains(string(rawOffer), `"mcp_servers"`) {
		t.Fatalf("empty offer: %s %v", rawOffer, err)
	}

	// Delete.
	if code, raw := do(t, base, "DELETE", "/v1/agents/items/a_second", "ann", ""); code != 204 {
		t.Fatalf("delete: %d %s", code, raw)
	}
	if code, _ := do(t, base, "GET", "/v1/agents/items/a_second", "ann", ""); code != 404 {
		t.Fatalf("get after delete: %d", code)
	}
}

func TestPluginAgents(t *testing.T) {
	plugins := fakePlugins{agents: []module.PluginAgent{
		{ID: "demo:helper", Plugin: "演示插件", Name: "Helper", Description: "Does helper things", System: "Help briefly."},
		{ID: "demo:writer", Plugin: "演示插件", Name: "Writer", Description: "Writes notes", System: "Write clearly."},
		{ID: "other:helper", Plugin: "Another plugin", Name: "Other helper", Description: "Does other things", System: "Other."},
	}}
	base, svc, _ := startService(t, plugins)
	ctx := context.Background()

	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_mine", "ann", bodyOf(t, validBody("Mine"))); code != 200 {
		t.Fatalf("create own: %d %s", code, raw)
	}

	l, raw := list(t, base, "ann", "/v1/agents/items")
	if l.Total != 5 || len(l.Items) != 5 {
		t.Fatalf("list: total=%d items=%d raw=%s", l.Total, len(l.Items), raw)
	}
	wantIDs := []string{"default", "a_mine", "demo:helper", "demo:writer", "other:helper"}
	for i, a := range l.Items {
		if a.ID != wantIDs[i] {
			t.Fatalf("item %d id = %q, want %q (%+v)", i, a.ID, wantIDs[i], l.Items)
		}
	}
	if l.Items[0].Plugin != "" || l.Items[1].Plugin != "" {
		t.Fatalf("own agents have a plugin: %+v %+v", l.Items[0], l.Items[1])
	}
	helper := l.Items[2]
	if helper.Plugin != "演示插件" || helper.Name != "Helper" || helper.Description != "Does helper things" ||
		helper.Instructions != "Help briefly." || helper.Model != "" || len(helper.Toolsets) != 0 || helper.Toolsets == nil ||
		helper.Color == "" || len(helper.Questions) != 0 {
		t.Fatalf("plugin agent: %+v", helper)
	}
	if !strings.Contains(raw, `"model":""`) || !strings.Contains(raw, `"toolsets":[]`) || !strings.Contains(raw, `"plugin":"演示插件"`) {
		t.Fatalf("plugin agent JSON: %s", raw)
	}

	// Search includes the agents of plugins.
	l, _ = list(t, base, "ann", "/v1/agents/items?search=helper")
	if l.Total != 2 || len(l.Items) != 2 || l.Items[0].ID != "demo:helper" || l.Items[1].ID != "other:helper" {
		t.Fatalf("search helper: %+v", l)
	}
	l, _ = list(t, base, "ann", "/v1/agents/items?search=writes")
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].ID != "demo:writer" {
		t.Fatalf("search description: %+v", l)
	}
	l, _ = list(t, base, "ann", "/v1/agents/items?search=nothing")
	if l.Total != 0 || len(l.Items) != 0 {
		t.Fatalf("search nothing: %+v", l)
	}

	// Paging crosses from own agents into plugin agents.
	for _, c := range []struct {
		path string
		ids  []string
	}{
		{"/v1/agents/items?page=1&size=2", []string{"default", "a_mine"}},
		{"/v1/agents/items?page=2&size=2", []string{"demo:helper", "demo:writer"}},
		{"/v1/agents/items?page=3&size=2", []string{"other:helper"}},
		{"/v1/agents/items?page=3&size=1", []string{"demo:helper"}},
	} {
		l, _ := list(t, base, "ann", c.path)
		got := make([]string, len(l.Items))
		for i, a := range l.Items {
			got[i] = a.ID
		}
		if l.Total != 5 || strings.Join(got, ",") != strings.Join(c.ids, ",") {
			t.Fatalf("%s: total=%d ids=%v, want %v", c.path, l.Total, got, c.ids)
		}
	}

	// Get and Agent() find an agent of a plugin.
	code, raw := do(t, base, "GET", "/v1/agents/items/demo:helper", "ann", "")
	if code != 200 || decodeAgent(t, raw).Plugin != "演示插件" || decodeAgent(t, raw).Instructions != "Help briefly." {
		t.Fatalf("get plugin agent: %d %s", code, raw)
	}
	if code, raw := do(t, base, "GET", "/v1/agents/items/demo:missing", "ann", ""); code != 404 {
		t.Fatalf("get missing plugin agent: %d %s", code, raw)
	}
	offer, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "demo:helper")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(offer), `"system":"Help briefly."`) || !strings.Contains(string(offer), `"toolsets":null`) || strings.Contains(string(offer), `"model"`) {
		t.Fatalf("plugin agent offer: %s", offer)
	}
	if _, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "demo:missing"); err == nil {
		t.Fatal("missing plugin agent offer: no error")
	} else if e, ok := err.(*server.Error); !ok || e.Status != 404 {
		t.Fatalf("missing plugin agent offer: %v", err)
	}

	// Plugin agents cannot be changed, and no personal id may contain a colon.
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/v1/agents/items/demo:helper", bodyOf(t, validBody("Changed"))},
		{"DELETE", "/v1/agents/items/demo:helper", ""},
		{"PUT", "/v1/agents/items/a:new", bodyOf(t, validBody("New"))},
		{"DELETE", "/v1/agents/items/a:new", ""},
	} {
		if code, raw := do(t, base, c.method, c.path, "ann", c.body); code != 409 {
			t.Errorf("%s %s: %d %s, want 409", c.method, c.path, code, raw)
		}
	}
	if code, _ := do(t, base, "GET", "/v1/agents/items/a:new", "ann", ""); code != 404 {
		t.Fatalf("colon id was stored: %d", code)
	}

	// Another person and a backend see every agent too.
	l, _ = list(t, base, "bob", "/v1/agents/items")
	if l.Total != 5 || len(l.Items) != 5 || l.Items[0].ID != "default" || l.Items[1].ID != "a_mine" || l.Items[2].ID != "demo:helper" {
		t.Fatalf("bob list: %+v", l)
	}
	l, _ = list(t, base, "", "/v1/agents/items")
	if l.Total != 5 {
		t.Fatalf("backend list: %+v", l)
	}

	// Without the plugins module nothing changes.
	plain, _, _ := startService(t)
	l, _ = list(t, plain, "ann", "/v1/agents/items")
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].ID != "default" {
		t.Fatalf("plain list: %+v", l)
	}
	if code, raw := do(t, plain, "GET", "/v1/agents/items/demo:helper", "ann", ""); code != 404 {
		t.Fatalf("plain get plugin id: %d %s", code, raw)
	}
}

func TestPluginGrants(t *testing.T) {
	base, svc, runner := startService(t)
	ctx := context.Background()

	body := validBody("With plugins")
	body["toolsets"] = []string{"knowledge", "plugins"}
	body["plugins"] = []string{" alpha ", "beta", "alpha"}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_plugins", "ann", bodyOf(t, body)); code != 200 {
		t.Fatalf("create: %d %s", code, raw)
	} else if a := decodeAgent(t, raw); len(a.Plugins) != 2 || a.Plugins[0] != "alpha" || a.Plugins[1] != "beta" {
		t.Fatalf("cleaned plugins: %+v", a)
	}
	checkToolsets := func(raw []byte) map[string]json.RawMessage {
		t.Helper()
		var q struct {
			Toolsets map[string]json.RawMessage `json:"toolsets"`
		}
		if err := json.Unmarshal(raw, &q); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return q.Toolsets
	}
	if got := checkToolsets([]byte(runner.checked())); string(got["knowledge"]) != `{}` || string(got["plugins"]) != `{"plugins":["alpha","beta"]}` {
		t.Fatalf("check request toolsets: %s", runner.checked())
	}
	offer, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_plugins")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkToolsets(offer); string(got["knowledge"]) != `{}` || string(got["plugins"]) != `{"plugins":["alpha","beta"]}` {
		t.Fatalf("offer: %s", offer)
	}

	// Null means every plugin and is kept as null.
	body["plugins"] = nil
	code, raw := do(t, base, "PUT", "/v1/agents/items/a_plugins", "ann", bodyOf(t, body))
	if code != 200 || !strings.Contains(raw, `"plugins":null`) {
		t.Fatalf("null plugins: %d %s", code, raw)
	}
	if got := checkToolsets([]byte(runner.checked())); string(got["plugins"]) != `{}` {
		t.Fatalf("null check grant: %s", runner.checked())
	}
	offer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_plugins")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkToolsets(offer); string(got["plugins"]) != `{}` {
		t.Fatalf("null offer grant: %s", offer)
	}

	// An empty list is no plugin at all and stays distinct from null.
	body["plugins"] = []string{}
	code, raw = do(t, base, "PUT", "/v1/agents/items/a_plugins", "ann", bodyOf(t, body))
	if code != 200 || !strings.Contains(raw, `"plugins":[]`) {
		t.Fatalf("empty plugins: %d %s", code, raw)
	}
	if got := checkToolsets([]byte(runner.checked())); string(got["plugins"]) != `{"plugins":[]}` {
		t.Fatalf("empty check grant: %s", runner.checked())
	}
	offer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_plugins")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkToolsets(offer); string(got["plugins"]) != `{"plugins":[]}` {
		t.Fatalf("empty offer grant: %s", offer)
	}

	// Without the plugins toolset the plugin list does not count.
	body["toolsets"] = []string{"knowledge"}
	body["plugins"] = []string{"alpha"}
	code, raw = do(t, base, "PUT", "/v1/agents/items/a_plugins", "ann", bodyOf(t, body))
	if code != 200 {
		t.Fatalf("without plugins toolset: %d %s", code, raw)
	}
	if got := checkToolsets([]byte(runner.checked())); len(got) != 1 || string(got["knowledge"]) != `{}` {
		t.Fatalf("check request without plugins toolset: %s", runner.checked())
	}
	offer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_plugins")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkToolsets(offer); len(got) != 1 || string(got["knowledge"]) != `{}` {
		t.Fatalf("offer without plugins toolset: %s", offer)
	}

	// A hundred plugin names are accepted.
	names := make([]string, 100)
	for i := range names {
		names[i] = fmt.Sprintf("p%d", i)
	}
	body["toolsets"] = []string{"plugins"}
	body["plugins"] = names
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_plugins", "ann", bodyOf(t, body)); code != 200 {
		t.Fatalf("100 plugins: %d %s", code, raw)
	} else if a := decodeAgent(t, raw); len(a.Plugins) != 100 {
		t.Fatalf("100 plugins stored %d", len(a.Plugins))
	}
}

func TestKnowledgeGrants(t *testing.T) {
	base, svc, runner := startService(t)
	ctx := context.Background()

	body := validBody("With knowledge bases")
	body["plugins"] = nil
	body["collections"] = []string{" kb-one ", "kb-two", "kb-one"}
	if code, raw := do(t, base, "PUT", "/v1/agents/items/a_knowledge", "ann", bodyOf(t, body)); code != 200 {
		t.Fatalf("create: %d %s", code, raw)
	} else if a := decodeAgent(t, raw); len(a.Collections) != 2 || a.Collections[0] != "kb-one" || a.Collections[1] != "kb-two" {
		t.Fatalf("cleaned collections: %+v", a)
	}
	grantOf := func(raw []byte) map[string]json.RawMessage {
		t.Helper()
		var q struct {
			Toolsets map[string]json.RawMessage `json:"toolsets"`
		}
		if err := json.Unmarshal(raw, &q); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return q.Toolsets
	}
	if got := grantOf([]byte(runner.checked())); string(got["knowledge"]) != `{"collections":["kb-one","kb-two"]}` {
		t.Fatalf("check request knowledge grant: %s", runner.checked())
	}
	offer, err := svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if got := grantOf(offer); string(got["knowledge"]) != `{"collections":["kb-one","kb-two"]}` {
		t.Fatalf("offer knowledge grant: %s", offer)
	}

	// Null means every knowledge base and is kept as null.
	body["collections"] = nil
	code, raw := do(t, base, "PUT", "/v1/agents/items/a_knowledge", "ann", bodyOf(t, body))
	if code != 200 || !strings.Contains(raw, `"collections":null`) {
		t.Fatalf("null collections: %d %s", code, raw)
	}
	if got := grantOf([]byte(runner.checked())); string(got["knowledge"]) != `{}` {
		t.Fatalf("null check grant: %s", runner.checked())
	}
	offer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if got := grantOf(offer); string(got["knowledge"]) != `{}` {
		t.Fatalf("null offer grant: %s", offer)
	}

	// An empty list is no knowledge base at all and stays distinct from null.
	body["collections"] = []string{}
	code, raw = do(t, base, "PUT", "/v1/agents/items/a_knowledge", "ann", bodyOf(t, body))
	if code != 200 || !strings.Contains(raw, `"collections":[]`) {
		t.Fatalf("empty collections: %d %s", code, raw)
	}
	if got := grantOf([]byte(runner.checked())); string(got["knowledge"]) != `{"collections":[]}` {
		t.Fatalf("empty check grant: %s", runner.checked())
	}
	offer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if got := grantOf(offer); string(got["knowledge"]) != `{"collections":[]}` {
		t.Fatalf("empty offer grant: %s", offer)
	}

	// Without the knowledge toolset the collection list does not count.
	body["toolsets"] = []string{"runs"}
	body["collections"] = []string{"kb-one"}
	code, raw = do(t, base, "PUT", "/v1/agents/items/a_knowledge", "ann", bodyOf(t, body))
	if code != 200 {
		t.Fatalf("without knowledge toolset: %d %s", code, raw)
	}
	if got := grantOf([]byte(runner.checked())); len(got) != 1 {
		if _, ok := got["knowledge"]; ok {
			t.Fatalf("check request without knowledge toolset: %s", runner.checked())
		}
	}
	offer, err = svc.Agent(ctx, server.Identity{Tenant: "t", Subject: "ann"}, "a_knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if got := grantOf(offer); len(got) != 1 {
		if _, ok := got["knowledge"]; ok {
			t.Fatalf("offer without knowledge toolset: %s", offer)
		}
	}

	// Blank, long and too many ids are refused.
	for _, c := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"blank id", func(b map[string]any) { b["collections"] = []string{" "} }},
		{"long id", func(b map[string]any) { b["collections"] = []string{strings.Repeat("x", 201)} }},
		{"too many ids", func(b map[string]any) {
			ids := make([]string, 101)
			for i := range ids {
				ids[i] = fmt.Sprintf("kb%d", i)
			}
			b["collections"] = ids
		}},
	} {
		b := validBody("Bad")
		c.mutate(b)
		if code, raw := do(t, base, "PUT", "/v1/agents/items/a_badkb", "ann", bodyOf(t, b)); code != 400 {
			t.Errorf("%s: %d %s, want 400", c.name, code, raw)
		}
	}
}
