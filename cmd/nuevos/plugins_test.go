package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// upload packs files into a zip and returns the body and the type of a form.
func upload(t *testing.T, files map[string]string) (body, contentType string) {
	t.Helper()
	var archive, form bytes.Buffer
	z := zip.NewWriter(&archive)
	for name, text := range files {
		w, err := z.Create(name)
		must(t, err)
		_, err = io.WriteString(w, text)
		must(t, err)
	}
	must(t, z.Close())
	f := multipart.NewWriter(&form)
	w, err := f.CreateFormFile("file", "plugin.zip")
	must(t, err)
	_, err = w.Write(archive.Bytes())
	must(t, err)
	must(t, f.Close())
	return form.String(), f.FormDataContentType()
}

const manifestHead = `{"$schema":"https://agent-plugins.org/schemas/1.1.0/plugin.schema.json",`

// The app of a plugin may do only what both the person and the app may do, and
// never anything with plugins itself.
func TestAppOfPlugin(t *testing.T) {
	const model = "http://127.0.0.1:1"
	do, _ := peopleWith(t, fmt.Appendf(nil, `{"runs":{"models":{"m":{"base_url":%q,"api_key_secret":"k"}}},"access":{"owners":["ann@example.com"]},
		"knowledge":{"embedding":{"base_url":%q,"api_key_secret":"k","model":"e"}},"plugins":{}}`, model, model))
	install := func(ext string, head ...string) (int, string) {
		body, kind := upload(t, map[string]string{"plugin.json": manifestHead + `"name":"crm","extensions":{"io.github.mariojames.nuevos":` + ext + `}}`})
		return do("ann", "POST", "/v1/plugins/imports/file", body, append([]string{"Content-Type", kind}, head...)...)
	}
	const goodApp = `{"url":"https://example.com/crm","icon":"AppWindow"}`
	const good = `{"permissions":{"knowledge:read":"all"},"app":` + goodApp + `}`
	const yes = `{"permissions":{"knowledge:read":"all"}}`
	app := []string{"X-Nuevos-App", "crm"}

	if code, b := install(good, "X-Limit", `{"*:read":"all"}`); code != 403 {
		t.Fatalf("install with a read-only key: %d %s", code, b)
	}
	if code, b := install(good); code != 200 || !strings.Contains(b, `"name":"crm"`) {
		t.Fatalf("install: %d %s", code, b)
	}
	if code, b := do("ann", "GET", "/v1/knowledge/files", "", app...); code != 403 {
		t.Fatalf("the app before anybody agreed: %d %s", code, b)
	}
	if code, b := do("ann", "PUT", "/v1/plugins/items/crm/permissions", `{"permissions":{"knowledge:write":"all"}}`); code < 400 {
		t.Fatalf("agree to something the app does not ask for: %d %s", code, b)
	}
	if code, b := do("ann", "PUT", "/v1/plugins/items/crm/permissions", yes); code != 200 || !strings.Contains(b, `"agreed":true`) || !strings.Contains(b, `"permissions":{"knowledge:read":"all"}`) {
		t.Fatalf("agree: %d %s", code, b)
	}
	if code, b := do("ann", "GET", "/v1/knowledge/files", "", app...); code != 200 || !strings.Contains(b, `"total":0`) {
		t.Fatalf("list files as the app: %d %s", code, b)
	}
	for _, c := range []struct{ name, method, path, body string }{
		{"upload a file", "PUT", "/v1/knowledge/files/a?collection=c&title=x", "text"},
		{"start a run", "POST", "/v1/runs", `{"model":"m","messages":[{"role":"user","content":"hi"}]}`},
		{"list plugins", "GET", "/v1/plugins/items", ""},
		{"agree to more", "PUT", "/v1/plugins/items/crm/permissions", yes},
		{"remove a plugin", "DELETE", "/v1/plugins/items/crm", ""},
	} {
		if code, b := do("ann", c.method, c.path, c.body, app...); code != 403 {
			t.Errorf("%s as the app: %d %s", c.name, code, b)
		}
	}
	permissions := func(head ...string) map[string]string {
		code, b := do("ann", "GET", "/v1/system/me", "", head...)
		var me struct{ Permissions map[string]string }
		if err := json.Unmarshal([]byte(b), &me); code != 200 || err != nil {
			t.Fatalf("me %v: %d %s", head, code, b)
		}
		return me.Permissions
	}
	if can := permissions(app...); len(can) != 1 || can["knowledge:read"] != "all" {
		t.Errorf("me as the app: %v", can)
	}
	if can := permissions("X-Nuevos-App", "crm", "X-Limit", `{"knowledge:write":"all"}`); len(can) != 0 {
		t.Errorf("me as the app with a narrowing key: %v", can)
	}
	if code, b := do("bob", "GET", "/v1/knowledge/files", "", "X-Tenant-ID", "w-bob", "X-Nuevos-App", "crm"); code != 403 {
		t.Errorf("the app in another workspace: %d %s", code, b)
	}

	// An update that asks for more stops the app until somebody agrees again.
	if code, b := install(`{"permissions":{"knowledge:read":"all","knowledge:write":"all"},"app":` + goodApp + `}`); code != 200 {
		t.Fatalf("update: %d %s", code, b)
	}
	if code, b := do("ann", "PUT", "/v1/knowledge/files/a?collection=c&title=x", "text", app...); code != 403 {
		t.Errorf("the app uses what nobody agreed to: %d %s", code, b)
	}
	if code, b := install(good); code != 200 {
		t.Fatalf("update: %d %s", code, b)
	}
	if code, b := do("ann", "PUT", "/v1/plugins/items/crm/permissions", yes); code != 200 {
		t.Fatalf("agree: %d %s", code, b)
	}
	for _, c := range []struct {
		name, method, body string
		want               int
	}{{"switch off", "PATCH", `{"enabled":false}`, 403}, {"switch on", "PATCH", `{"enabled":true}`, 200}, {"remove", "DELETE", "", 403}} {
		if code, b := do("ann", c.method, "/v1/plugins/items/crm", c.body); code >= 300 {
			t.Fatalf("%s: %d %s", c.name, code, b)
		}
		if code, b := do("ann", "GET", "/v1/knowledge/files", "", app...); code != c.want {
			t.Errorf("the app after %q: %d %s, want %d", c.name, code, b, c.want)
		}
	}
}

// docs is a service with one tool that reads and one that changes something.
func docs(t *testing.T, calls *atomic.Int32) string {
	t.Helper()
	srv := sdk.NewServer(&sdk.Implementation{Name: "docs", Version: "1"}, nil)
	for name, readOnly := range map[string]bool{"read": true, "write": false} {
		sdk.AddTool(srv, &sdk.Tool{Name: name, Description: name + " a document", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly}},
			func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
				calls.Add(1)
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: name + " ok"}}}, nil, nil
			})
	}
	ts := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, nil))
	t.Cleanup(func() {
		for sess := range srv.Sessions() {
			sess.Close()
		}
		ts.Close()
	})
	return ts.URL
}

// The services and skills of the company's plugins reach the workspaces that the
// configuration names, with the rights of the person who asks.
func TestCompanyPlugin(t *testing.T) {
	var calls atomic.Int32
	address, dir := docs(t, &calls), t.TempDir()
	for name, text := range map[string]string{
		"docs/plugin.json":                 manifestHead + `"name":"docs"}`,
		"docs/mcp.json":                    `{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{"docs":{"type":"streamable-http","url":"` + address + `"}}}`,
		"docs/skills/house-style/SKILL.md": "---\nname: house-style\ndescription: How we write\n---\nAlways say please.",
	} {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
	}

	var (
		mu    sync.Mutex
		asked []string
		url   string
	)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		asked = append(asked, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		tool, arguments := "", "{}"
		switch {
		case strings.Contains(string(b), `"role":"tool"`):
		case strings.Contains(string(b), "USE_TOOL"):
			tool = "plugins__docs__write"
		case strings.Contains(string(b), "USE_SKILL"):
			tool, arguments = "plugins__skill", `{\"name\":\"docs:house-style\"}`
		case strings.Contains(string(b), "REMOVE_ME"):
			sql(t, url, `DELETE FROM access.members WHERE tenant = 't' AND subject = 'ann'`)
			tool = "plugins__docs__read"
		}
		if tool == "" {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":%q,"arguments":"%s"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", tool, arguments)
	}))
	defer model.Close()
	do, database := peopleWith(t, fmt.Appendf(nil, `{"platform":{"allow_networks":["127.0.0.0/8"]},"runs":{"models":{"m":{"base_url":%q,"api_key_secret":"k"}}},"access":{"owners":["ann@example.com"]},
		"plugins":{"dir":%q,"allow":{"docs":["t"]}}}`, model.URL, dir))
	url = database

	// run returns what the model was sent. Ann and Bob are in the one company.
	workspace := func(who string) string { return map[string]string{"ann": "t", "bob": "t"}[who] }
	run := func(who, text string, head ...string) []string {
		t.Helper()
		mu.Lock()
		asked = nil
		mu.Unlock()
		code, b := do(who, "POST", "/v1/runs", fmt.Sprintf(`{"model":"m","toolsets":{"plugins":{}},"messages":[{"role":"user","content":%q}]}`, text), append(head, "X-Tenant-ID", workspace(who))...)
		var made struct{ ID string }
		if code != http.StatusCreated || json.Unmarshal([]byte(b), &made) != nil {
			t.Fatalf("start: %d %s", code, b)
		}
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			_, b := do("", "GET", "/v1/runs/"+made.ID, "", "X-Tenant-ID", workspace(who))
			if strings.Contains(b, `"completed"`) {
				break
			}
			if time.Now().After(end) {
				t.Fatal(b)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		return asked
	}

	if code, b := do("ann", "GET", "/v1/plugins/items", ""); code != 200 || !strings.Contains(b, `"company":true`) {
		t.Fatalf("Ann's plugins: %d %s", code, b)
	}
	if code, b := do("ann", "DELETE", "/v1/plugins/items/docs", ""); code < 400 {
		t.Fatalf("Ann removed a plugin of the company: %d %s", code, b)
	}
	if code, b := do("bob", "GET", "/v1/plugins/items", "", "X-Tenant-ID", "w-bob"); code != 403 || !strings.Contains(b, "not_a_member") {
		t.Fatalf("plugins in another workspace: %d %s", code, b)
	}
	if code, b := do("bob", "GET", "/v1/plugins/items", ""); code != 200 || !strings.Contains(b, `"company":true`) {
		t.Fatalf("Bob's plugins in the company: %d %s", code, b)
	}
	if sent := run("bob", "hi"); !strings.Contains(sent[0], "plugins__docs__read") {
		t.Fatalf("Bob's tools in the company: %v", sent)
	}

	sent := run("ann", "USE_TOOL")
	if len(sent) != 2 || !strings.Contains(sent[0], "plugins__docs__read") || !strings.Contains(sent[1], "write ok") || calls.Load() != 1 {
		t.Fatalf("a tool of the service: %d calls, %v", calls.Load(), sent)
	}
	if sent := run("ann", "USE_SKILL"); len(sent) != 2 || !strings.Contains(sent[0], "How we write") || !strings.Contains(sent[1], "Always say please.") {
		t.Fatalf("a skill: %v", sent)
	}
	sent = run("ann", "hi", "X-Limit", `{"runs:write":"own","runs:read":"own","plugins:read":"all"}`)
	if !strings.Contains(sent[0], "plugins__docs__read") || strings.Contains(sent[0], "plugins__docs__write") {
		t.Fatalf("a key that may only read: %v", sent)
	}
	calls.Store(0)
	if sent := run("ann", "REMOVE_ME"); len(sent) != 2 || !strings.Contains(sent[1], "not a member of this workspace") || calls.Load() != 0 {
		t.Fatalf("a person who left: %d calls, %v", calls.Load(), sent)
	}
}
