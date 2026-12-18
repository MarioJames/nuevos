package installed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/modules/plugins/internal/store"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type testEnv struct {
	t       *testing.T
	h       *host.Host
	svc     *Service
	handler http.Handler
}

type fakeAccess struct{}

func (fakeAccess) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
}
func (fakeAccess) Name(_ context.Context, subject string) (string, error) { return subject, nil }

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Offers.Add(fakeAccess{})
	var svc *Service
	err = h.Open(ctx, module.Definition{Name: "plugins", Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
		svc = &Service{DB: d.DB}
		svc.Routes(d.API)
		d.Offers.Add(svc)
		if err := d.Migrate(ctx, store.Migrations); err != nil {
			return module.Parts{}, err
		}
		return module.Parts{Tools: svc}, nil
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := h.Start(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{t: t, h: h, svc: svc, handler: handler}
}

func caller(tenant, subject string) *server.Caller {
	return &server.Caller{Rights: &server.Rights{Identity: server.Identity{Tenant: tenant, Subject: subject}}}
}

func (e *testEnv) req(method, path, tenant, subject, body string, headers ...string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", tenant)
	if subject != "" {
		r.Header.Set("X-Subject-ID", subject)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (e *testEnv) upload(tenant, subject, filename string, data []byte, names string, headers ...string) (int, string) {
	e.t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		e.t.Fatal(err)
	}
	if names != "" {
		if err := w.WriteField("names", names); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		e.t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/v1/plugins/imports/file", &buf)
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", tenant)
	if subject != "" {
		r.Header.Set("X-Subject-ID", subject)
	}
	r.Header.Set("Content-Type", w.FormDataContentType())
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func decodeJSON[T any](t *testing.T, raw string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return v
}

func apiError(t *testing.T, err error) *server.Error {
	t.Helper()
	e, ok := errors.AsType[*server.Error](err)
	if !ok {
		t.Fatalf("error %v is not a server error", err)
	}
	return e
}

func pluginFound(name, title string, app *pack.App, files pack.Files) pack.Found {
	return pack.Found{
		Plugin: pack.Plugin{
			Name: name, Title: title, Description: title + " description", Version: "1.0.0", Author: "Test",
			Format: "agent-plugins", Skills: []pack.Skill{}, Servers: []pack.Server{}, Agents: []pack.Agent{},
			Values: []pack.Value{}, Skipped: []pack.Skipped{}, App: app,
		},
		Files: files,
	}
}

const manifest = `{"$schema":"https://agent-plugins.org/schemas/1.1.0/plugin.schema.json",`

type fakeForget struct {
	mu      sync.Mutex
	calls   []string
	inside  []int
	failFor string
}

func (f *fakeForget) forget(ctx context.Context, tx pgx.Tx, tenant, plugin string) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugins.plugins WHERE tenant = $1 AND name = $2`, tenant, plugin).Scan(&n); err != nil {
		return err
	}
	f.mu.Lock()
	f.calls = append(f.calls, tenant+"/"+plugin)
	f.inside = append(f.inside, n)
	fail := f.failFor == plugin
	f.mu.Unlock()
	if fail {
		return errors.New("forget failed")
	}
	return nil
}

func TestAPIItemsAppsPermissionsAndRemoval(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	forget := &fakeForget{}
	e.svc.Forget = forget.forget

	alpha := pluginFound("alpha", "Beta", &pack.App{
		URL: "https://example.com/alpha", Icon: "AppWindow", Area: "app",
	}, pack.Files{
		"skills/one/SKILL.md": []byte("---\nname: one\ndescription: Do one\n---\nUse one.\n"),
		"agents/helper.md":    []byte("---\nname: helper\n---\nHelp.\n"),
		"notes.txt":           []byte("notes\n"),
	})
	alpha.Skills = []pack.Skill{{Name: "one", Description: "Do one", Path: "skills/one/SKILL.md"}}
	alpha.Agents = []pack.Agent{{Name: "helper", Description: "Helps", Path: "agents/helper.md"}}
	alpha.Permissions = server.Grants{"knowledge:read": server.All}
	gamma := pluginFound("gamma", "Alpha", nil, pack.Files{})
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{alpha, gamma}); err != nil {
		t.Fatal(err)
	}

	companyApp := &pack.App{
		URL: "https://company.example/app", Icon: "Blocks", Area: "app",
	}
	company := pluginFound("comp", "Zeta", companyApp, pack.Files{"comp.txt": []byte("company\n")})
	company.Permissions = server.Grants{"plugins:read": server.All}
	e.svc.company = []pack.Found{company}
	e.svc.allow = map[string][]string{"comp": {"t"}}

	// Company plugins come first, then plugins sorted by title.
	code, raw := e.req("GET", "/v1/plugins/items", "t", "ann", "")
	if code != 200 {
		t.Fatalf("list: %d %s", code, raw)
	}
	list := decodeJSON[server.List[Plugin]](t, raw)
	if list.Total != 3 || len(list.Items) != 3 ||
		list.Items[0].Name != "comp" || !list.Items[0].Company || !list.Items[0].Enabled ||
		list.Items[1].Name != "gamma" || list.Items[1].Title != "Alpha" ||
		list.Items[2].Name != "alpha" || list.Items[2].Skills != 1 || list.Items[2].Servers != 0 ||
		list.Items[2].Agents != 1 || !list.Items[2].App || !list.Items[2].Enabled {
		t.Fatalf("list: %+v", list)
	}

	code, raw = e.req("GET", "/v1/plugins/items/alpha", "t", "ann", "")
	if code != 200 {
		t.Fatalf("detail: %d %s", code, raw)
	}
	detail := decodeJSON[Detail](t, raw)
	if detail.Plugin.Name != "alpha" || detail.Plugin.Title != "Beta" || detail.Agreed ||
		len(detail.Files) != 3 || detail.Files[0] != "agents/helper.md" || detail.Files[1] != "notes.txt" ||
		detail.Files[2] != "skills/one/SKILL.md" || len(detail.Contents.Skills) != 1 {
		t.Fatalf("detail: %+v", detail)
	}

	// Another workspace sees nothing at all.
	code, raw = e.req("GET", "/v1/plugins/items", "other", "bob", "")
	if code != 200 || !strings.Contains(raw, `"total":0`) || !strings.Contains(raw, `"items":[]`) {
		t.Fatalf("other list: %d %s", code, raw)
	}
	if code, _ := e.req("GET", "/v1/plugins/items/alpha", "other", "bob", ""); code != 404 {
		t.Fatalf("other detail: %d", code)
	}
	if code, _ := e.req("GET", "/v1/plugins/items/comp", "other", "bob", ""); code != 404 {
		t.Fatalf("other company detail: %d", code)
	}
	if tools, err := e.svc.Tools(ctx, module.Scope{Tenant: "other"}); err != nil || len(tools) != 0 {
		t.Fatalf("other tools: %+v %v", tools, err)
	}
	if files, err := e.svc.PluginFiles(ctx, "other", nil); err != nil || len(files) != 0 {
		t.Fatalf("other files: %v %v", files, err)
	}
	if agents, err := e.svc.PluginAgents(ctx, "other"); err != nil || len(agents) != 0 {
		t.Fatalf("other agents: %+v %v", agents, err)
	}
	code, raw = e.req("GET", "/v1/plugins/apps", "other", "bob", "")
	if code != 200 || !strings.Contains(raw, `"total":0`) {
		t.Fatalf("other apps: %d %s", code, raw)
	}

	// A read-only key cannot install, switch or remove.
	readOnly := []string{"X-Limit", `{"plugins:read":"all"}`}
	if code, raw := e.req("GET", "/v1/plugins/items", "t", "ann", "", readOnly...); code != 200 {
		t.Fatalf("read list: %d %s", code, raw)
	}
	for _, c := range []struct {
		name, method, path, body string
	}{
		{"switch", "PATCH", "/v1/plugins/items/alpha", `{"enabled":false}`},
		{"remove", "DELETE", "/v1/plugins/items/alpha", ""},
		{"allow permissions", "PUT", "/v1/plugins/items/alpha/permissions", `{"permissions":{"knowledge:read":"all"}}`},
		{"service", "POST", "/v1/plugins/imports/service", `{"title":"X","url":"https://example.com"}`},
		{"address", "POST", "/v1/plugins/imports/address", `{"url":"https://example.com/x.zip"}`},
	} {
		if code, raw := e.req(c.method, c.path, "t", "ann", c.body, readOnly...); code != 403 {
			t.Errorf("%s with read permission: %d %s", c.name, code, raw)
		}
	}
	if code, raw := e.upload("t", "ann", "x.zip", []byte("PK\x03\x04"), "", readOnly...); code != 403 {
		t.Errorf("upload with read permission: %d %s", code, raw)
	}
	// Wrong file type through the real multipart endpoint.
	if code, raw := e.upload("t", "ann", "notes.txt", []byte("hello"), ""); code != 400 || !strings.Contains(raw, "bad_plugin") {
		t.Fatalf("wrong upload type: %d %s", code, raw)
	}

	// The agreement must equal what the plugin asks for and is stored only then.
	code, raw = e.req("GET", "/v1/plugins/apps", "t", "ann", "")
	if code != 200 {
		t.Fatalf("apps before agree: %d %s", code, raw)
	}
	if apps := decodeJSON[server.List[App]](t, raw); apps.Total != 1 || apps.Items[0].Plugin != "comp" || len(apps.Items[0].Permissions) != 1 {
		t.Fatalf("apps before agree: %+v", apps)
	}
	if code, raw = e.req("PUT", "/v1/plugins/items/alpha/permissions", "t", "ann", `{"permissions":{"knowledge:write":"own"}}`); code != 409 {
		t.Fatalf("wrong agreement: %d %s", code, raw)
	}
	code, raw = e.req("PUT", "/v1/plugins/items/alpha/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all"}}`)
	if code != 200 {
		t.Fatalf("agree: %d %s", code, raw)
	}
	agreed := decodeJSON[Detail](t, raw)
	if agreed.Plugin.Name != "alpha" || agreed.Plugin.Title != "Beta" || !agreed.Agreed ||
		agreed.Contents.App == nil || agreed.Contents.App.URL != "https://example.com/alpha" ||
		agreed.Contents.Permissions["knowledge:read"] != server.All {
		t.Fatalf("agree answer: %+v", agreed)
	}
	code, raw = e.req("GET", "/v1/plugins/apps", "t", "ann", "")
	if code != 200 {
		t.Fatalf("apps after agree: %d %s", code, raw)
	}
	if apps := decodeJSON[server.List[App]](t, raw); apps.Total != 2 {
		t.Fatalf("apps after agree: %+v", apps)
	}
	if g, err := e.svc.AppGrants(ctx, "t", "alpha"); err != nil || g["knowledge:read"] != server.All {
		t.Fatalf("AppGrants alpha: %v %v", g, err)
	}
	if _, err := e.svc.AppGrants(ctx, "other", "alpha"); err == nil {
		t.Fatal("AppGrants other workspace succeeded")
	} else if se := apiError(t, err); se.Status != 403 || se.Detail.Code != "forbidden" {
		t.Fatalf("AppGrants other workspace: %+v", se)
	}
	if g, err := e.svc.AppGrants(ctx, "t", "comp"); err != nil || g["plugins:read"] != server.All {
		t.Fatalf("AppGrants company: %v %v", g, err)
	}

	// Requests that name an app get only what the app and the person may do.
	if code, raw := e.req("GET", "/v1/plugins/items", "t", "ann", "", "X-Nuevos-App", "comp"); code != 200 {
		t.Fatalf("company app request: %d %s", code, raw)
	}
	if code, raw := e.req("GET", "/v1/plugins/items", "other", "bob", "", "X-Nuevos-App", "comp"); code != 403 || !strings.Contains(raw, "this app is not installed") {
		t.Fatalf("foreign app request: %d %s", code, raw)
	}

	// Company plugins cannot be switched or removed, but their detail is visible.
	if code, _ := e.req("PATCH", "/v1/plugins/items/comp", "t", "ann", `{"enabled":false}`); code != 409 {
		t.Fatalf("switch company: %d", code)
	}
	if code, _ := e.req("DELETE", "/v1/plugins/items/comp", "t", "ann", ""); code != 409 {
		t.Fatalf("remove company: %d", code)
	}

	// Tools, files and agents before switching alpha off.
	tools, err := e.h.Tools["plugins"].Tools(ctx, module.Scope{Tenant: "t", Subject: "ann"})
	if err != nil || len(tools) != 1 || !strings.Contains(tools[0].Description, "alpha:one: Do one") {
		t.Fatalf("tools before disable: %+v %v", tools, err)
	}
	files, err := e.svc.PluginFiles(ctx, "t", nil)
	if err != nil || string(files["alpha/notes.txt"]) != "notes\n" || string(files["comp/comp.txt"]) != "company\n" {
		t.Fatalf("files before disable: %v %v", files, err)
	}
	// A run that may use only one plugin gets only its files.
	files, err = e.svc.PluginFiles(ctx, "t", json.RawMessage(`{"plugins":["comp"]}`))
	if _, other := files["alpha/notes.txt"]; err != nil || other || string(files["comp/comp.txt"]) != "company\n" {
		t.Fatalf("files of a run limited to comp: %v %v", files, err)
	}
	agents, err := e.svc.PluginAgents(ctx, "t")
	wantSystem := pack.Instructions("alpha", []byte("---\nname: helper\n---\nHelp.\n"))
	if err != nil || len(agents) != 1 || agents[0].ID != "alpha:helper" || agents[0].Plugin != "Beta" || agents[0].System != wantSystem {
		t.Fatalf("agents before disable: %+v %v", agents, err)
	}

	// Switching alpha off removes it from tools, files, agents and apps.
	code, raw = e.req("PATCH", "/v1/plugins/items/alpha", "t", "ann", `{"enabled":false}`)
	if code != 200 || !strings.Contains(raw, `"enabled":false`) {
		t.Fatalf("disable: %d %s", code, raw)
	}
	if tools, err := e.h.Tools["plugins"].Tools(ctx, module.Scope{Tenant: "t"}); err != nil || len(tools) != 0 {
		t.Fatalf("tools after disable: %+v %v", tools, err)
	}
	if _, err := e.h.Tools["plugins"].Call(ctx, module.Scope{Tenant: "t"}, "skill", `{"name":"alpha:one"}`); err == nil {
		t.Fatal("disabled plugin skill was readable")
	}
	files, _ = e.svc.PluginFiles(ctx, "t", nil)
	if _, ok := files["alpha/notes.txt"]; ok {
		t.Fatalf("disabled plugin files were offered: %v", files)
	}
	if agents, _ := e.svc.PluginAgents(ctx, "t"); len(agents) != 0 {
		t.Fatalf("disabled plugin agents were offered: %+v", agents)
	}
	code, raw = e.req("GET", "/v1/plugins/apps", "t", "ann", "")
	if code != 200 || !strings.Contains(raw, `"total":1`) || strings.Contains(raw, `"plugin":"alpha"`) {
		t.Fatalf("apps after disable: %d %s", code, raw)
	}

	// Switching it on again keeps the agreement.
	if code, raw := e.req("PATCH", "/v1/plugins/items/alpha", "t", "ann", `{"enabled":true}`); code != 200 {
		t.Fatalf("enable: %d %s", code, raw)
	}
	code, raw = e.req("GET", "/v1/plugins/items/alpha", "t", "ann", "")
	if code != 200 || !decodeJSON[Detail](t, raw).Agreed {
		t.Fatalf("detail after enable: %d %s", code, raw)
	}

	// Delete calls Forget inside the same transaction.
	forget.mu.Lock()
	forget.calls, forget.inside = nil, nil
	forget.mu.Unlock()
	if code, raw := e.req("DELETE", "/v1/plugins/items/alpha", "t", "ann", ""); code != 204 {
		t.Fatalf("delete: %d %s", code, raw)
	}
	forget.mu.Lock()
	if len(forget.calls) != 1 || forget.calls[0] != "t/alpha" || len(forget.inside) != 1 || forget.inside[0] != 0 {
		t.Fatalf("forget: calls %v inside %v", forget.calls, forget.inside)
	}
	forget.mu.Unlock()
	if code, _ := e.req("GET", "/v1/plugins/items/alpha", "t", "ann", ""); code != 404 {
		t.Fatalf("deleted detail: %d", code)
	}

	// A failure of Forget rolls the deletion back.
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{pluginFound("boom", "Boom", nil, pack.Files{})}); err != nil {
		t.Fatal(err)
	}
	forget.mu.Lock()
	forget.failFor = "boom"
	forget.mu.Unlock()
	if code, raw := e.req("DELETE", "/v1/plugins/items/boom", "t", "ann", ""); code != 500 {
		t.Fatalf("delete with forget failure: %d %s", code, raw)
	}
	if code, _ := e.req("GET", "/v1/plugins/items/boom", "t", "ann", ""); code != 200 {
		t.Fatalf("plugin was deleted despite Forget failure: %d", code)
	}
}

// Allowed is what a plugin (its page and its servers alike) may do now:
// agreed permissions for a plugin of the workspace, the asked permissions
// for a plugin of the company, 403 for anything else. No page is needed.
func TestAllowedAndAgreeWithoutPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	forbidden := func(err error, msg string) {
		t.Helper()
		se := apiError(t, err)
		if se.Status != 403 || se.Detail.Code != "forbidden" || se.Detail.Message != msg {
			t.Fatalf("error %+v, want 403 forbidden %q", se, msg)
		}
	}

	// A plugin with only a server, no page.
	srv := pluginFound("srvonly", "Srv Only", nil, pack.Files{})
	srv.Servers = []pack.Server{{Name: "api", URL: "https://example.com/mcp", Token: true}}
	srv.Permissions = server.Grants{"knowledge:read": server.All, "knowledge:write": server.Own}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{srv}); err != nil {
		t.Fatal(err)
	}
	// Before anybody agreed: nothing, and no error. The page grants stay 403.
	if g, err := e.svc.Allowed(ctx, "t", "srvonly"); err != nil || len(g) != 0 {
		t.Fatalf("Allowed before agree: %v %v", g, err)
	}
	if _, err := e.svc.AppGrants(ctx, "t", "srvonly"); err == nil {
		t.Fatal("AppGrants of a plugin without a page succeeded")
	} else {
		forbidden(err, "this app is not installed")
	}
	if code, raw := e.req("PUT", "/v1/plugins/items/srvonly/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all"}}`); code != 409 {
		t.Fatalf("agree to less than asked: %d %s", code, raw)
	}
	code, raw := e.req("PUT", "/v1/plugins/items/srvonly/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all","knowledge:write":"own"}}`)
	if code != 200 {
		t.Fatalf("agree without a page: %d %s", code, raw)
	}
	detail := decodeJSON[Detail](t, raw)
	if detail.Plugin.Name != "srvonly" || !detail.Agreed || detail.Contents.App != nil ||
		detail.Contents.Permissions["knowledge:write"] != server.Own ||
		len(detail.Contents.Servers) != 1 || !detail.Contents.Servers[0].Token {
		t.Fatalf("agree answer: %+v", detail)
	}
	if g, err := e.svc.Allowed(ctx, "t", "srvonly"); err != nil || g["knowledge:read"] != server.All || g["knowledge:write"] != server.Own {
		t.Fatalf("Allowed after agree: %v %v", g, err)
	}
	// Still no page: page requests stay refused, with the same grants otherwise.
	if _, err := e.svc.AppGrants(ctx, "t", "srvonly"); err == nil {
		t.Fatal("AppGrants of a plugin without a page succeeded after agree")
	} else {
		forbidden(err, "this app is not installed")
	}

	// Switching it off takes the permissions away again.
	if code, raw := e.req("PATCH", "/v1/plugins/items/srvonly", "t", "ann", `{"enabled":false}`); code != 200 {
		t.Fatalf("disable: %d %s", code, raw)
	}
	if _, err := e.svc.Allowed(ctx, "t", "srvonly"); err == nil {
		t.Fatal("Allowed of a switched-off plugin succeeded")
	} else {
		forbidden(err, "this plugin is not installed")
	}
	if code, raw := e.req("PATCH", "/v1/plugins/items/srvonly", "t", "ann", `{"enabled":true}`); code != 200 {
		t.Fatalf("enable: %d %s", code, raw)
	}

	// A plugin of the company: the asked permissions, page or not.
	comp := pluginFound("compsrv", "Comp Srv", nil, pack.Files{})
	comp.Permissions = server.Grants{"knowledge:read": server.Own}
	e.svc.company = []pack.Found{comp}
	e.svc.allow = map[string][]string{"compsrv": {"t"}}
	if g, err := e.svc.Allowed(ctx, "t", "compsrv"); err != nil || g["knowledge:read"] != server.Own {
		t.Fatalf("Allowed company: %v %v", g, err)
	}
	if _, err := e.svc.Allowed(ctx, "other", "compsrv"); err == nil {
		t.Fatal("Allowed of a company plugin in an unlisted workspace succeeded")
	} else {
		forbidden(err, "this plugin is not installed")
	}
	if _, err := e.svc.Allowed(ctx, "t", "nope"); err == nil {
		t.Fatal("Allowed of an unknown plugin succeeded")
	} else {
		forbidden(err, "this plugin is not installed")
	}

	// A change of the asked permissions resets the agreement, also with no page.
	changed := pluginFound("srvonly", "Srv Only", nil, pack.Files{})
	changed.Servers = srv.Servers
	changed.Permissions = server.Grants{"knowledge:read": server.All}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{changed}); err != nil {
		t.Fatal(err)
	}
	if g, err := e.svc.Allowed(ctx, "t", "srvonly"); err != nil || len(g) != 0 {
		t.Fatalf("Allowed after a permission change: %v %v", g, err)
	}

	// A row saved before permissions belonged to the plugin: they are read
	// from contents.app.permissions.
	old := pluginFound("old", "Old", &pack.App{URL: "https://example.com/old", Icon: "AppWindow", Area: "app"}, pack.Files{})
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{old}); err != nil {
		t.Fatal(err)
	}
	legacy := `{"name":"old","title":"Old","format":"agent-plugins","skills":[],"servers":[],"agents":[],"app":{"url":"https://example.com/old","icon":"AppWindow","area":"app","permissions":{"knowledge:read":"all"}},"values":[],"skipped":[]}`
	if _, err := e.svc.DB.Exec(ctx, `UPDATE plugins.plugins SET contents = $3, allowed = NULL WHERE tenant = $1 AND name = $2`, "t", "old", legacy); err != nil {
		t.Fatal(err)
	}
	code, raw = e.req("GET", "/v1/plugins/items/old", "t", "ann", "")
	if code != 200 {
		t.Fatalf("legacy detail: %d %s", code, raw)
	}
	legacyDetail := decodeJSON[Detail](t, raw)
	if legacyDetail.Contents.Permissions["knowledge:read"] != server.All || legacyDetail.Agreed {
		t.Fatalf("legacy detail: %+v", legacyDetail)
	}
	if g, err := e.svc.Allowed(ctx, "t", "old"); err != nil || len(g) != 0 {
		t.Fatalf("Allowed legacy before agree: %v %v", g, err)
	}
	if code, raw := e.req("PUT", "/v1/plugins/items/old/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all"}}`); code != 200 {
		t.Fatalf("agree legacy: %d %s", code, raw)
	}
	if g, err := e.svc.Allowed(ctx, "t", "old"); err != nil || g["knowledge:read"] != server.All {
		t.Fatalf("Allowed legacy after agree: %v %v", g, err)
	}
	if g, err := e.svc.AppGrants(ctx, "t", "old"); err != nil || g["knowledge:read"] != server.All {
		t.Fatalf("AppGrants legacy after agree: %v %v", g, err)
	}
	// Page requests of a plugin that nobody agreed to stay limited.
	if _, err := e.svc.AppGrants(ctx, "t", "srvonly"); err == nil {
		t.Fatal("AppGrants without a page succeeded")
	}
}

func TestImportSelectionAndReplace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	one := pluginFound("one", "One", nil, pack.Files{"a.txt": []byte("one")})
	two := pluginFound("two", "Two", nil, pack.Files{"b.txt": []byte("two")})
	imp, err := e.svc.finishImport(ctx, caller("t", "ann"), "https://example.com/plugins.zip", []pack.Found{one, two}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(imp.Installed) != 0 || len(imp.Found) != 2 || imp.Found[0].Name != "one" || imp.Found[1].Name != "two" || imp.Found[1].Title != "Two" {
		t.Fatalf("several without names: %+v", imp)
	}
	if code, raw := e.req("GET", "/v1/plugins/items", "t", "ann", ""); code != 200 || !strings.Contains(raw, `"total":0`) {
		t.Fatalf("nothing must be installed: %d %s", code, raw)
	}
	if _, err := e.svc.finishImport(ctx, caller("t", "ann"), "https://example.com/plugins.zip", []pack.Found{one, two}, []string{"missing"}); err == nil {
		t.Fatal("unknown name was accepted")
	} else if se := apiError(t, err); se.Status != 400 {
		t.Fatalf("unknown name: %+v", se)
	}
	imp, err = e.svc.finishImport(ctx, caller("t", "ann"), "https://example.com/plugins.zip", []pack.Found{one, two}, []string{"two"})
	if err != nil {
		t.Fatal(err)
	}
	if len(imp.Installed) != 1 || imp.Installed[0].Name != "two" || len(imp.Found) != 0 || imp.Installed[0].Source != "https://example.com/plugins.zip" {
		t.Fatalf("one selected: %+v", imp)
	}
	single := pluginFound("single", "Single", nil, pack.Files{})
	imp, err = e.svc.finishImport(ctx, caller("t", "ann"), "", []pack.Found{single}, nil)
	if err != nil || len(imp.Installed) != 1 || imp.Installed[0].Name != "single" || len(imp.Found) != 0 {
		t.Fatalf("single file: %+v %v", imp, err)
	}
	if _, err := e.svc.finishImport(ctx, caller("t", "ann"), "", []pack.Found{pluginFound("callback", "Callback", nil, pack.Files{})}, nil); err == nil {
		t.Fatal("callback was accepted")
	} else if se := apiError(t, err); se.Status != 400 {
		t.Fatalf("callback: %+v", se)
	}

	// Shared names in the source and helper formatting.
	if got := pluginSlug("My Service!"); got != "my-service" {
		t.Errorf("pluginSlug title = %q", got)
	}
	if got := pluginSlug("工具"); got != "" {
		t.Errorf("pluginSlug Chinese = %q", got)
	}
	if got := addressName("https://github.com/o/r/tree/main/skills/"); got != "skills" {
		t.Errorf("addressName = %q", got)
	}
	if got := addressName("https://example.com/"); got != "example.com" {
		t.Errorf("addressName host = %q", got)
	}

	// Replace keeps enabled and the agreement only while the app is the same.
	app1 := &pack.App{URL: "https://example.com/app", Icon: "AppWindow", Area: "app"}
	first := pluginFound("rep", "Rep", app1, pack.Files{"old.txt": []byte("old")})
	first.Permissions = server.Grants{"knowledge:read": server.All}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{first}); err != nil {
		t.Fatal(err)
	}
	if code, raw := e.req("PUT", "/v1/plugins/items/rep/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all"}}`); code != 200 {
		t.Fatalf("agree rep: %d %s", code, raw)
	}
	if code, raw := e.req("PATCH", "/v1/plugins/items/rep", "t", "ann", `{"enabled":false}`); code != 200 {
		t.Fatalf("disable rep: %d %s", code, raw)
	}
	second := pluginFound("rep", "Rep New", app1, pack.Files{"new.txt": []byte("new")})
	second.Permissions = server.Grants{"knowledge:read": server.All}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{second}); err != nil {
		t.Fatal(err)
	}
	code, raw := e.req("GET", "/v1/plugins/items/rep", "t", "ann", "")
	if code != 200 {
		t.Fatalf("rep after replace: %d %s", code, raw)
	}
	detail := decodeJSON[Detail](t, raw)
	if detail.Plugin.Enabled || !detail.Agreed || detail.Plugin.Title != "Rep New" ||
		len(detail.Files) != 1 || detail.Files[0] != "new.txt" {
		t.Fatalf("same app replace: %+v", detail)
	}
	files, _ := e.svc.PluginFiles(ctx, "t", nil)
	if _, ok := files["rep/new.txt"]; ok {
		t.Fatalf("disabled replaced plugin files were offered: %v", files)
	}
	if code, raw := e.req("PATCH", "/v1/plugins/items/rep", "t", "ann", `{"enabled":true}`); code != 200 {
		t.Fatalf("enable rep: %d %s", code, raw)
	}
	files, _ = e.svc.PluginFiles(ctx, "t", nil)
	if _, ok := files["rep/old.txt"]; ok || string(files["rep/new.txt"]) != "new" {
		t.Fatalf("files after replace: %v", files)
	}
	code, raw = e.req("GET", "/v1/plugins/apps", "t", "ann", "")
	if code != 200 || !strings.Contains(raw, `"total":1`) {
		t.Fatalf("apps after same app replace: %d %s", code, raw)
	}

	app2 := &pack.App{URL: app1.URL, Icon: app1.Icon, Area: app1.Area}
	third := pluginFound("rep", "Rep Three", app2, pack.Files{"three.txt": []byte("3")})
	third.Permissions = server.Grants{"knowledge:write": server.Own}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{third}); err != nil {
		t.Fatal(err)
	}
	code, raw = e.req("GET", "/v1/plugins/items/rep", "t", "ann", "")
	if code != 200 || decodeJSON[Detail](t, raw).Agreed {
		t.Fatalf("agreement after permission change was kept: %d %s", code, raw)
	}
	code, raw = e.req("GET", "/v1/plugins/apps", "t", "ann", "")
	if code != 200 || !strings.Contains(raw, `"total":0`) {
		t.Fatalf("apps after permission change: %d %s", code, raw)
	}
	if code, _ := e.req("PUT", "/v1/plugins/items/rep/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all"}}`); code != 409 {
		t.Fatalf("old agreement after permission change: %d", code)
	}
	if code, _ := e.req("PUT", "/v1/plugins/items/rep/permissions", "t", "ann", `{"permissions":{"knowledge:write":"own"}}`); code != 200 {
		t.Fatalf("new agreement: %d", code)
	}

	app3 := &pack.App{URL: "https://example.com/other", Icon: app2.Icon, Area: app2.Area}
	fourth := pluginFound("rep", "Rep Four", app3, pack.Files{})
	fourth.Permissions = server.Grants{"knowledge:write": server.Own}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{fourth}); err != nil {
		t.Fatal(err)
	}
	code, raw = e.req("GET", "/v1/plugins/items/rep", "t", "ann", "")
	if code != 200 || decodeJSON[Detail](t, raw).Agreed {
		t.Fatalf("agreement after url change was kept: %d %s", code, raw)
	}

	// An empty object of permissions is a valid agreement, distinct from NULL.
	empty := pluginFound("emptyapp", "Empty App", &pack.App{
		URL: "https://example.com/empty", Icon: "Blocks", Area: "app",
	}, pack.Files{})
	empty.Permissions = server.Grants{}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{empty}); err != nil {
		t.Fatal(err)
	}
	if code, raw := e.req("GET", "/v1/plugins/items/emptyapp", "t", "ann", ""); code != 200 || decodeJSON[Detail](t, raw).Agreed {
		t.Fatalf("empty app before agree: %d %s", code, raw)
	}
	if code, raw := e.req("PUT", "/v1/plugins/items/emptyapp/permissions", "t", "ann", `{"permissions":{"knowledge:read":"all"}}`); code != 409 {
		t.Fatalf("empty app mismatch: %d %s", code, raw)
	}
	if code, raw := e.req("PUT", "/v1/plugins/items/emptyapp/permissions", "t", "ann", `{"permissions":{}}`); code != 200 {
		t.Fatalf("empty app agree: %d %s", code, raw)
	}
	code, raw = e.req("GET", "/v1/plugins/items/emptyapp", "t", "ann", "")
	if code != 200 || !decodeJSON[Detail](t, raw).Agreed {
		t.Fatalf("empty app after agree: %d %s", code, raw)
	}
	code, raw = e.req("GET", "/v1/plugins/apps", "t", "ann", "")
	if code != 200 || !strings.Contains(raw, `"plugin":"emptyapp"`) || !strings.Contains(raw, `"permissions":{}`) {
		t.Fatalf("empty app in apps: %d %s", code, raw)
	}
	if g, err := e.svc.AppGrants(ctx, "t", "emptyapp"); err != nil || g == nil || len(g) != 0 {
		t.Fatalf("empty app grants: %#v %v", g, err)
	}

	// Service names are made from the title and numbered when taken.
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{pluginFound("taken", "Taken", nil, pack.Files{})}); err != nil {
		t.Fatal(err)
	}
	if name, err := e.svc.uniqueName(ctx, "t", "taken"); err != nil || name != "taken-2" {
		t.Fatalf("taken name: %q %v", name, err)
	}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{pluginFound("taken-2", "Taken Two", nil, pack.Files{})}); err != nil {
		t.Fatal(err)
	}
	if name, err := e.svc.uniqueName(ctx, "t", "taken"); err != nil || name != "taken-3" {
		t.Fatalf("taken twice: %q %v", name, err)
	}

	// A company name cannot be installed by a workspace.
	e.svc.company = []pack.Found{pluginFound("company", "Company", nil, nil)}
	e.svc.allow = map[string][]string{"company": {"*"}}
	if _, err := e.svc.finishImport(ctx, caller("t", "ann"), "", []pack.Found{pluginFound("company", "Mine", nil, nil)}, nil); err == nil {
		t.Fatal("company name was installed")
	} else if se := apiError(t, err); se.Status != 409 || se.Detail.Code != "conflict" {
		t.Fatalf("company conflict: %+v", se)
	}
	if name, err := e.svc.uniqueName(ctx, "t", "company"); err != nil || name != "company-2" {
		t.Fatalf("company taken name: %q %v", name, err)
	}
	if name, err := e.svc.uniqueName(ctx, "other", "taken"); err != nil || name != "taken" {
		t.Fatalf("other tenant name: %q %v", name, err)
	}
}

// What people saved goes to the address that they saw, and to no other.
func TestUpdateForgetsMovedServices(t *testing.T) {
	e := newEnv(t)
	forget := &fakeForget{}
	e.svc.Forget = forget.forget
	save := func(url string, want int) {
		t.Helper()
		forget.calls = nil
		f := pluginFound("mail", "Mail", nil, pack.Files{})
		f.Servers = []pack.Server{{Name: "mail", URL: url}}
		if _, err := e.svc.save(context.Background(), caller("t", "ann"), "", []pack.Found{f}); err != nil {
			t.Fatal(err)
		}
		if len(forget.calls) != want {
			t.Errorf("%s: forgot %d times, want %d", url, len(forget.calls), want)
		}
	}
	save("https://a.example/mcp", 1) // nothing of an earlier plugin with this name is left
	save("https://a.example/mcp", 0)
	save("https://b.example/mcp", 1)
}

func TestToolsetSkill(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	demo := pluginFound("demo", "Demo", nil, pack.Files{
		"plugin.json":                  []byte("{}"),
		"skills/alpha/SKILL.md":        []byte("---\nname: alpha\ndescription: Do alpha\n---\nUse alpha.\n"),
		"skills/alpha/scripts/run.sh":  []byte("echo alpha\n"),
		"skills/alpha/assets/logo.bin": []byte{0, 1, 2, 0xff},
		"skills/alpha/big.txt":         []byte(strings.Repeat("a", 100_005)),
		"skills/beta/SKILL.md":         []byte("---\nname: beta\ndescription: Do beta\n---\nBeta rules.\n"),
	})
	demo.Skills = []pack.Skill{
		{Name: "alpha", Description: "Do alpha", Path: "skills/alpha/SKILL.md"},
		{Name: "beta", Description: "Do beta", Path: "skills/beta/SKILL.md"},
	}
	other := pluginFound("other", "Other", nil, pack.Files{
		"skills/gamma/SKILL.md": []byte("---\nname: gamma\ndescription: Do gamma\n---\nGamma.\n"),
	})
	other.Skills = []pack.Skill{{Name: "gamma", Description: "Do gamma", Path: "skills/gamma/SKILL.md"}}
	if _, err := e.svc.save(ctx, caller("t", "ann"), "", []pack.Found{demo, other}); err != nil {
		t.Fatal(err)
	}
	toolset := e.h.Tools["plugins"]
	scope := module.Scope{Tenant: "t", Subject: "ann"}

	tools, err := toolset.Tools(ctx, scope)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools: %+v %v", tools, err)
	}
	tool := tools[0]
	if tool.Name != "skill" || tool.Needs != "read" || !tool.Repeatable {
		t.Fatalf("tool: %+v", tool)
	}
	for _, want := range []string{"demo:alpha: Do alpha", "demo:beta: Do beta", "other:gamma: Do gamma"} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("description %q lacks %q", tool.Description, want)
		}
	}
	var params map[string]any
	if err := json.Unmarshal(tool.Parameters, &params); err != nil || params["type"] != "object" {
		t.Fatalf("parameters: %s %v", tool.Parameters, err)
	}

	out, err := toolset.Call(ctx, scope, "skill", `{"name":"demo:alpha"}`)
	if err != nil {
		t.Fatal(err)
	}
	read := decodeJSON[struct {
		Name         string   `json:"name"`
		Description  string   `json:"description"`
		Instructions string   `json:"instructions"`
		Folder       string   `json:"folder"`
		Files        []string `json:"files"`
	}](t, out)
	if read.Name != "demo:alpha" || read.Description != "Do alpha" || read.Folder != "/plugins/demo/skills/alpha" {
		t.Fatalf("read skill: %+v", read)
	}
	if len(read.Files) != 3 || read.Files[0] != "assets/logo.bin" || read.Files[1] != "big.txt" || read.Files[2] != "scripts/run.sh" {
		t.Fatalf("skill files: %v", read.Files)
	}
	if text, err := toolset.Call(ctx, scope, "skill", `{"name":"demo:alpha","path":"scripts/run.sh"}`); err != nil || text != "echo alpha\n" {
		t.Fatalf("relative read: %q %v", text, err)
	}
	if text, err := toolset.Call(ctx, scope, "skill", `{"name":"demo:alpha","path":"/plugins/demo/skills/alpha/scripts/run.sh"}`); err != nil || text != "echo alpha\n" {
		t.Fatalf("absolute read: %q %v", text, err)
	}
	if text, err := toolset.Call(ctx, scope, "skill", `{"name":"demo:alpha","path":"big.txt"}`); err != nil || len([]rune(text)) != 100_000 {
		t.Fatalf("big read: %d runes, %v", len([]rune(text)), err)
	}
	if _, err := toolset.Call(ctx, scope, "skill", `{"name":"demo:alpha","path":"assets/logo.bin"}`); err == nil || !strings.Contains(strings.ToLower(err.Error()), "binary") {
		t.Fatalf("binary read: %v", err)
	}
	for _, path := range []string{"../beta/SKILL.md", "/plugins/other/skills/gamma/SKILL.md", "/plugins/demo/../other/x", "nope.txt"} {
		if _, err := toolset.Call(ctx, scope, "skill", fmt.Sprintf(`{"name":"demo:alpha","path":%q}`, path)); err == nil {
			t.Errorf("path %q was accepted", path)
		}
	}
	if _, err := toolset.Call(ctx, scope, "skill", `{"name":"demo:nope"}`); err == nil {
		t.Fatal("missing skill was readable")
	}

	// A grant with a list sees only the named plugins.
	listScope := scope
	listScope.Grant = json.RawMessage(`{"plugins":["demo"]}`)
	tools, err = toolset.Tools(ctx, listScope)
	if err != nil || len(tools) != 1 || !strings.Contains(tools[0].Description, "demo:alpha:") || strings.Contains(tools[0].Description, "other:gamma:") {
		t.Fatalf("listed tools: %+v %v", tools, err)
	}
	if _, err := toolset.Call(ctx, listScope, "skill", `{"name":"demo:alpha"}`); err != nil {
		t.Fatalf("listed call: %v", err)
	}
	if _, err := toolset.Call(ctx, listScope, "skill", `{"name":"other:gamma"}`); err == nil {
		t.Fatal("plugin outside the grant was readable")
	}
	listScope.Grant = json.RawMessage(`{"plugins":["other"]}`)
	tools, err = toolset.Tools(ctx, listScope)
	if err != nil || len(tools) != 1 || strings.Contains(tools[0].Description, "demo:alpha:") || !strings.Contains(tools[0].Description, "other:gamma:") {
		t.Fatalf("other listed tools: %+v %v", tools, err)
	}
	listScope.Grant = json.RawMessage(`{"plugins":[]}`)
	if tools, err := toolset.Tools(ctx, listScope); err != nil || len(tools) != 0 {
		t.Fatalf("empty list tools: %+v %v", tools, err)
	}
	if _, err := toolset.Call(ctx, listScope, "skill", `{"name":"demo:alpha"}`); err == nil {
		t.Fatal("skill outside the empty list was readable")
	}
	listScope.Grant = json.RawMessage(`{}`)
	if tools, err := toolset.Tools(ctx, listScope); err != nil || len(tools) != 1 || !strings.Contains(tools[0].Description, "demo:alpha:") {
		t.Fatalf("object grant tools: %+v %v", tools, err)
	}
}

func TestCompanyPluginsAndAllow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dir := t.TempDir()
	alphaDir := filepath.Join(dir, "alpha")
	betaDir := filepath.Join(dir, "beta")
	for _, p := range []string{
		filepath.Join(alphaDir, "skills", "s"),
		filepath.Join(alphaDir, pack.Extension, "agents"),
		filepath.Join(alphaDir, ".git"),
		filepath.Join(alphaDir, "node_modules"),
		filepath.Join(alphaDir, "__MACOSX"),
		betaDir,
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	filesToWrite := map[string]string{
		filepath.Join(alphaDir, "plugin.json"):                    manifest + `"name":"alpha","displayName":"Alpha App","extensions":{"io.github.mariojames.nuevos":{"permissions":{"knowledge:read":"all"},"app":{"url":"https://alpha.example/app","icon":"AppWindow"}}}}`,
		filepath.Join(alphaDir, "skills", "s", "SKILL.md"):        "---\nname: s\ndescription: Skill S\n---\nUse s.\n",
		filepath.Join(alphaDir, pack.Extension, "agents", "a.md"): "---\nname: a\ndescription: Agent A\n---\nAgent A.\n",
		filepath.Join(alphaDir, ".git", "config"):                 "ignored",
		filepath.Join(alphaDir, "node_modules", "x.js"):           "ignored",
		filepath.Join(alphaDir, "__MACOSX", "y"):                  "ignored",
		filepath.Join(alphaDir, ".DS_Store"):                      "ignored",
		filepath.Join(betaDir, "plugin.json"):                     manifest + `"name":"beta"}`,
	}
	for p, text := range filesToWrite {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("plugin.json", filepath.Join(alphaDir, "link")); err != nil {
		t.Fatal(err)
	}

	if err := e.svc.Company(dir, map[string][]string{"alpha": {"t"}, "beta": {"*"}}); err != nil {
		t.Fatal(err)
	}
	if len(e.svc.company) != 2 || e.svc.company[0].Name != "alpha" || e.svc.company[1].Name != "beta" {
		t.Fatalf("company: %+v", e.svc.company)
	}

	list, err := e.svc.listItems(ctx, "t")
	if err != nil || list.Total != 2 || !list.Items[0].Company || list.Items[0].Name != "alpha" || list.Items[1].Name != "beta" {
		t.Fatalf("list company: %+v %v", list, err)
	}
	plugins, err := e.svc.Plugins(ctx, "t")
	if err != nil || len(plugins) != 2 || !plugins[0].Company || !plugins[1].Company || plugins[0].Name != "alpha" {
		t.Fatalf("Plugins t: %+v %v", plugins, err)
	}
	files, err := e.svc.PluginFiles(ctx, "t", nil)
	if err != nil || string(files["alpha/skills/s/SKILL.md"]) == "" || len(files["beta/plugin.json"]) == 0 || len(files) != 4 {
		t.Fatalf("files t: %v %v", files, err)
	}
	agents, err := e.svc.PluginAgents(ctx, "t")
	if err != nil || len(agents) != 1 || agents[0].ID != "alpha:a" || agents[0].Plugin != "Alpha App" {
		t.Fatalf("agents t: %+v %v", agents, err)
	}
	tools, err := e.svc.Tools(ctx, module.Scope{Tenant: "t"})
	if err != nil || len(tools) != 1 || !strings.Contains(tools[0].Description, "alpha:s: Skill S") {
		t.Fatalf("tools t: %+v %v", tools, err)
	}
	apps, err := e.svc.apps(ctx, "t")
	if err != nil || apps.Total != 1 || apps.Items[0].Plugin != "alpha" {
		t.Fatalf("apps t: %+v %v", apps, err)
	}
	if g, err := e.svc.AppGrants(ctx, "t", "alpha"); err != nil || g["knowledge:read"] != server.All {
		t.Fatalf("AppGrants company allowed: %v %v", g, err)
	}

	// A workspace that is not listed does not see the plugin at all.
	list, err = e.svc.listItems(ctx, "other")
	if err != nil || list.Total != 1 || list.Items[0].Name != "beta" {
		t.Fatalf("list other: %+v %v", list, err)
	}
	if _, err := e.svc.detail(ctx, "other", "alpha"); err == nil {
		t.Fatal("unlisted workspace saw company detail")
	} else if se := apiError(t, err); se.Status != 404 {
		t.Fatalf("detail other: %+v", se)
	}
	plugins, err = e.svc.Plugins(ctx, "other")
	if err != nil || len(plugins) != 1 || plugins[0].Name != "beta" || !plugins[0].Company {
		t.Fatalf("Plugins other: %+v %v", plugins, err)
	}
	files, _ = e.svc.PluginFiles(ctx, "other", nil)
	if _, ok := files["alpha/plugin.json"]; ok || len(files["beta/plugin.json"]) == 0 {
		t.Fatalf("files other: %v", files)
	}
	if agents, err := e.svc.PluginAgents(ctx, "other"); err != nil || len(agents) != 0 {
		t.Fatalf("agents other: %+v %v", agents, err)
	}
	if tools, err := e.svc.Tools(ctx, module.Scope{Tenant: "other"}); err != nil || len(tools) != 0 {
		t.Fatalf("tools other: %+v %v", tools, err)
	}
	if apps, err := e.svc.apps(ctx, "other"); err != nil || apps.Total != 0 {
		t.Fatalf("apps other: %+v %v", apps, err)
	}
	if _, err := e.svc.AppGrants(ctx, "other", "alpha"); err == nil {
		t.Fatal("unlisted workspace got company app grants")
	} else if se := apiError(t, err); se.Status != 403 || se.Detail.Code != "forbidden" {
		t.Fatalf("AppGrants other: %+v", se)
	}
	if _, err := e.svc.setEnabled(ctx, "t", "alpha", false); err == nil {
		t.Fatal("company plugin was switched off")
	} else if se := apiError(t, err); se.Status != 409 {
		t.Fatalf("switch company: %+v", se)
	}
	if err := e.svc.remove(ctx, caller("t", "ann"), "alpha"); err == nil {
		t.Fatal("company plugin was removed")
	} else if se := apiError(t, err); se.Status != 409 {
		t.Fatalf("remove company: %+v", se)
	}
	if _, err := e.svc.setEnabled(ctx, "other", "alpha", false); err == nil {
		t.Fatal("unlisted company plugin was switched off")
	} else if se := apiError(t, err); se.Status != 404 {
		t.Fatalf("switch unlisted company: %+v", se)
	}

	// Mistakes in allow name the folder and stop the start.
	bad := &Service{}
	if err := bad.Company(dir, map[string][]string{"alpha": {"t"}}); err == nil ||
		!strings.Contains(err.Error(), filepath.Join(dir, "beta")) {
		t.Fatalf("missing allow: %v", err)
	}
	if err := bad.Company(dir, map[string][]string{"alpha": {"t"}, "beta": {"*"}, "extra": {"t"}}); err == nil ||
		!strings.Contains(err.Error(), "extra") || !strings.Contains(err.Error(), dir) {
		t.Fatalf("extra allow: %v", err)
	}
	if err := bad.Company(dir, map[string][]string{"alpha": {"*", "t"}, "beta": {"*"}}); err == nil ||
		!strings.Contains(err.Error(), filepath.Join(dir, "alpha")) || !strings.Contains(err.Error(), "*") {
		t.Fatalf("star list: %v", err)
	}
	if err := bad.Company("", map[string][]string{"anything": {"t"}}); err != nil {
		t.Fatalf("empty dir: %v", err)
	}

	// One plugin per folder, unique names, pack errors and file limits.
	mk := func(files map[string]string) string {
		d := t.TempDir()
		for name, text := range files {
			p := filepath.Join(d, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	for _, c := range []struct {
		name, want string
		files      map[string]string
	}{
		{"two plugins in a folder", "double", map[string]string{"double/a/plugin.json": manifest + `"name":"a"}`, "double/b/plugin.json": manifest + `"name":"b"}`}},
		{"a manifest that cannot be read", "broken", map[string]string{"broken/plugin.json": manifest + `"name":"NOT GOOD"}`}},
		{"one name twice", "y", map[string]string{"x/plugin.json": manifest + `"name":"same"}`, "y/plugin.json": manifest + `"name":"same"}`}},
	} {
		d := mk(c.files)
		if err := bad.Company(d, map[string][]string{"same": {"*"}}); err == nil || !strings.Contains(err.Error(), filepath.Join(d, c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if err := bad.Company(filepath.Join(dir, "nowhere"), nil); err == nil {
		t.Error("a folder that is not there was accepted")
	}
	manyDir := mk(map[string]string{"many/plugin.json": manifest + `"name":"many"}`})
	for i := 0; i < maxPluginFiles; i++ {
		if err := os.WriteFile(filepath.Join(manyDir, "many", fmt.Sprintf("f%d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := bad.Company(manyDir, map[string][]string{"many": {"*"}}); err == nil ||
		!strings.Contains(err.Error(), filepath.Join(manyDir, "many")) || !strings.Contains(err.Error(), "500") {
		t.Fatalf("too many files: %v", err)
	}
}
