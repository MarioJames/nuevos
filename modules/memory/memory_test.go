package memory_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/memory"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type ownGrants struct{}

func (ownGrants) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.Own, "*:write": server.Own, "*:manage": server.Own}, nil
}

func (ownGrants) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type env struct {
	t      *testing.T
	h      *host.Host
	handle http.Handler
	tools  module.Toolset
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Offers.Add(ownGrants{})
	def := module.Definition{Name: "memory", Open: memory.Open}
	if err := h.Open(ctx, def, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	handle, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, h: h, handle: handle, tools: h.Tools["memory"]}
}

func (e *env) do(who, method, path, body string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", "t")
	r.Header.Set("X-Subject-ID", who)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

type item struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type listResult struct {
	Items []item `json:"items"`
	Total int    `json:"total"`
}

func (e *env) create(who, text string) item {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"text": text})
	code, b := e.do(who, "POST", "/v1/memory/items", string(body))
	if code < 200 || code >= 300 {
		e.t.Fatalf("create %q: %d %s", text, code, b)
	}
	var m item
	if err := json.Unmarshal([]byte(b), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *env) list(who, query string) listResult {
	e.t.Helper()
	code, b := e.do(who, "GET", "/v1/memory/items"+query, "")
	if code != 200 {
		e.t.Fatalf("list: %d %s", code, b)
	}
	var l listResult
	if err := json.Unmarshal([]byte(b), &l); err != nil {
		e.t.Fatal(err)
	}
	return l
}

func (e *env) scope(who, callID string) module.Scope {
	return module.Scope{Tenant: "t", Subject: who, Owner: who, RunID: "run_1", CallID: callID, Grant: json.RawMessage("{}")}
}

func (e *env) tool(who, callID, name, args string) (string, error) {
	e.t.Helper()
	return e.tools.Call(context.Background(), e.scope(who, callID), name, args)
}

func (e *env) brief(who string) string {
	e.t.Helper()
	b, ok := e.tools.(module.Briefer)
	if !ok {
		e.t.Fatal("the toolset is not a Briefer")
	}
	text, err := b.Brief(context.Background(), e.scope(who, ""))
	if err != nil {
		e.t.Fatal(err)
	}
	return text
}

func TestItemsBelongToOnePerson(t *testing.T) {
	e := newEnv(t)
	first := e.create("ann", "  Likes tea ")
	if first.Text != "Likes tea" || !strings.HasPrefix(first.ID, "m_") {
		t.Fatalf("created: %+v", first)
	}
	second := e.create("ann", "Works from home on Fridays")
	bob := e.create("bob", "Bob likes coffee")

	ann := e.list("ann", "")
	if ann.Total != 2 || len(ann.Items) != 2 || ann.Items[0].ID != second.ID || ann.Items[1].ID != first.ID {
		t.Fatalf("ann list newest first: %+v", ann.Items)
	}
	if got := e.list("bob", ""); got.Total != 1 || got.Items[0].ID != bob.ID {
		t.Fatalf("bob list: %+v", got)
	}
	if got := e.list("ann", "?search=TEA"); got.Total != 1 || got.Items[0].ID != first.ID {
		t.Fatalf("search: %+v", got)
	}
	if got := e.list("ann", "?page=2&size=1"); got.Total != 2 || len(got.Items) != 1 || got.Items[0].ID != first.ID {
		t.Fatalf("page: %+v", got)
	}

	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/v1/memory/items/" + first.ID, `{"text":"Taken over"}`},
		{"DELETE", "/v1/memory/items/" + first.ID, ""},
	} {
		if code, b := e.do("bob", tc.method, tc.path, tc.body); code != 404 {
			t.Errorf("bob %s: %d %s, want 404", tc.method, code, b)
		}
	}
	if got := e.list("ann", ""); got.Total != 2 || got.Items[1].Text != "Likes tea" {
		t.Fatalf("bob changed ann's memories: %+v", got)
	}

	code, b := e.do("ann", "PUT", "/v1/memory/items/"+first.ID, `{"text":"  Likes green tea  "}`)
	if code != 200 || !strings.Contains(b, `"text":"Likes green tea"`) {
		t.Fatalf("update: %d %s", code, b)
	}
	if code, b := e.do("ann", "PUT", "/v1/memory/items/m_missing", `{"text":"x"}`); code != 404 {
		t.Fatalf("update missing: %d %s", code, b)
	}

	for _, body := range []string{`{"text":""}`, `{"text":"   "}`, `{}`, fmt.Sprintf(`{"text":%q}`, strings.Repeat("a", 501))} {
		if code, b := e.do("ann", "POST", "/v1/memory/items", body); code != 400 {
			t.Errorf("create %s: %d %s, want 400", body, code, b)
		}
	}
	exact := e.create("ann", strings.Repeat("b", 500))
	if code, _ := e.do("ann", "DELETE", "/v1/memory/items/"+exact.ID, ""); code < 200 || code >= 300 {
		t.Fatalf("delete exact: %d", code)
	}

	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/v1/memory/items", `{"text":"x"}`},
		{"PUT", "/v1/memory/items/" + first.ID, `{"text":"x"}`},
		{"DELETE", "/v1/memory/items/" + first.ID, ""},
		{"DELETE", "/v1/memory/items", ""},
		{"PUT", "/v1/memory/settings", `{"enabled":false}`},
	} {
		if code, b := e.do("", tc.method, tc.path, tc.body); code != 400 {
			t.Errorf("backend %s %s: %d %s, want 400", tc.method, tc.path, code, b)
		}
	}

	if code, _ := e.do("bob", "DELETE", "/v1/memory/items", ""); code < 200 || code >= 300 {
		t.Fatalf("delete all: %d", code)
	}
	if got := e.list("bob", ""); got.Total != 0 {
		t.Fatalf("bob still has memories: %+v", got)
	}
	if got := e.list("ann", ""); got.Total != 2 {
		t.Fatalf("delete all removed ann's: %+v", got)
	}
}

func TestLimit(t *testing.T) {
	e := newEnv(t)
	if _, err := e.h.DB.Exec(context.Background(), `
		INSERT INTO memory.memories (tenant, id, subject, text)
		SELECT 't', 'm_' || g, 'ann', 'note ' || g FROM generate_series(1, 200) g`); err != nil {
		t.Fatal(err)
	}
	code, b := e.do("ann", "POST", "/v1/memory/items", `{"text":"one too many"}`)
	if code != 409 || !strings.Contains(b, "200 memories") {
		t.Fatalf("201st memory: %d %s, want 409 with a sentence", code, b)
	}
	if _, err := e.tool("ann", "c_limit", "save", `{"text":"one too many"}`); err == nil || !strings.Contains(err.Error(), "200 memories") {
		t.Fatalf("tool at the limit: %v", err)
	}
	// Replacing an existing memory adds none, so it still works at the limit.
	if out, err := e.tool("ann", "c_replace_at_limit", "save", `{"text":"replaced","replaces":"m_1"}`); err != nil || !strings.Contains(out, `"id":"m_1"`) {
		t.Fatalf("replace at the limit: %s %v", out, err)
	}
	if got := e.list("ann", "?size=1"); got.Total != 200 {
		t.Fatalf("total: %+v", got)
	}
}

func TestOffMeansNoToolsAndNoBrief(t *testing.T) {
	e := newEnv(t)
	e.create("ann", "Likes tea")

	tools, err := e.tools.Tools(context.Background(), e.scope("ann", ""))
	if err != nil || len(tools) != 2 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	byName := map[string]module.Tool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	save := byName["save"]
	if save.Needs != "write" || !save.Owned || save.Changes || !save.Repeatable {
		t.Fatalf("save tool: %+v", save)
	}
	forget := byName["forget"]
	if forget.Needs != "write" || !forget.Owned {
		t.Fatalf("forget tool: %+v", forget)
	}
	if !strings.Contains(save.Description, "passwords") || !strings.Contains(save.Description, "tool results") {
		t.Fatalf("save description does not warn about sensitive content: %s", save.Description)
	}

	code, b := e.do("ann", "PUT", "/v1/memory/settings", `{"enabled":false}`)
	if code != 200 || !strings.Contains(b, `"enabled":false`) {
		t.Fatalf("switch off: %d %s", code, b)
	}
	var rows int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM memory.people WHERE tenant = 't' AND subject = 'ann'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("people rows for a person who switched off: %d, want 1", rows)
	}
	if code, b := e.do("ann", "GET", "/v1/memory/settings", ""); code != 200 || !strings.Contains(b, `"enabled":false`) {
		t.Fatalf("read back: %d %s", code, b)
	}
	if tools, err := e.tools.Tools(context.Background(), e.scope("ann", "")); err != nil || len(tools) != 0 {
		t.Fatalf("tools while off: %v %v", tools, err)
	}
	if text := e.brief("ann"); text != "" {
		t.Fatalf("brief while off: %q", text)
	}
	if _, err := e.tool("ann", "c_off", "save", `{"text":"x"}`); err == nil {
		t.Fatal("save while off worked")
	}
	if tools, err := e.tools.Tools(context.Background(), e.scope("bob", "")); err != nil || len(tools) != 2 {
		t.Fatalf("bob tools changed: %v %v", tools, err)
	}

	code, b = e.do("ann", "PUT", "/v1/memory/settings", `{"enabled":true}`)
	if code != 200 || !strings.Contains(b, `"enabled":true`) {
		t.Fatalf("switch on: %d %s", code, b)
	}
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM memory.people WHERE tenant = 't' AND subject = 'ann'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("people rows after switching on: %d, want 0", rows)
	}
	if tools, err := e.tools.Tools(context.Background(), e.scope("ann", "")); err != nil || len(tools) != 2 {
		t.Fatalf("tools after switching on: %v %v", tools, err)
	}

	// Without a person there is nothing to offer and nothing to brief.
	if tools, err := e.tools.Tools(context.Background(), e.scope("", "")); err != nil || len(tools) != 0 {
		t.Fatalf("tools without a person: %v %v", tools, err)
	}
	if text := e.brief(""); text != "" {
		t.Fatalf("brief without a person: %q", text)
	}
	if _, err := e.tool("", "c_nobody", "save", `{"text":"x"}`); err == nil {
		t.Fatal("save without a person worked")
	}
}

func TestToolSaveRepeatReplaceForget(t *testing.T) {
	e := newEnv(t)
	bob := e.create("bob", "Bob's note")

	out, err := e.tool("ann", "c1", "save", `{"text":"  Prefers tea "}`)
	if err != nil {
		t.Fatal(err)
	}
	var saved item
	if err := json.Unmarshal([]byte(out), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Text != "Prefers tea" || saved.ID == "" {
		t.Fatalf("saved: %+v (%s)", saved, out)
	}
	again, err := e.tool("ann", "c1", "save", `{"text":"Prefers tea"}`)
	if err != nil {
		t.Fatal(err)
	}
	var repeated item
	if err := json.Unmarshal([]byte(again), &repeated); err != nil {
		t.Fatal(err)
	}
	if repeated.ID != saved.ID {
		t.Fatalf("repeat made a new memory: %s then %s", saved.ID, repeated.ID)
	}
	if _, err := e.tool("ann", "c1", "save", `{"text":"Something else"}`); err != nil {
		t.Fatal(err)
	}
	if got := e.list("ann", ""); got.Total != 1 || got.Items[0].Text != "Prefers tea" {
		t.Fatalf("after repeat: %+v", got)
	}

	if _, err := e.tool("ann", "c2", "save", `{"text":"Prefers tea"}`); err != nil {
		t.Fatal(err)
	}
	if got := e.list("ann", ""); got.Total != 2 {
		t.Fatalf("same text under a new call: %+v", got)
	}

	replaced, err := e.tool("ann", "c3", "save", fmt.Sprintf(`{"text":"Prefers green tea","replaces":%q}`, saved.ID))
	if err != nil {
		t.Fatal(err)
	}
	var after item
	if err := json.Unmarshal([]byte(replaced), &after); err != nil {
		t.Fatal(err)
	}
	if after.ID != saved.ID || after.Text != "Prefers green tea" {
		t.Fatalf("replaced: %+v", after)
	}
	if got := e.list("ann", ""); got.Total != 2 {
		t.Fatalf("replace added a memory: %+v", got)
	}
	if _, err := e.tool("ann", "c4", "save", fmt.Sprintf(`{"text":"Taken","replaces":%q}`, bob.ID)); err == nil {
		t.Fatal("ann replaced bob's memory")
	}
	if _, err := e.tool("ann", "c5", "save", `{"text":"x","replaces":"m_missing"}`); err == nil {
		t.Fatal("ann replaced a missing memory")
	}
	for _, args := range []string{`{"text":""}`, `{"text":"   "}`, fmt.Sprintf(`{"text":%q}`, strings.Repeat("a", 501)), `not json`} {
		if _, err := e.tool("ann", "c_bad", "save", args); err == nil {
			t.Errorf("save %s worked", args)
		}
	}

	out, err = e.tool("ann", "c6", "forget", fmt.Sprintf(`{"id":%q}`, saved.ID))
	if err != nil || !strings.Contains(out, `"forgotten":true`) {
		t.Fatalf("forget: %s %v", out, err)
	}
	if got := e.list("ann", ""); got.Total != 1 || got.Items[0].ID == saved.ID {
		t.Fatalf("forget left: %+v", got)
	}
	if _, err := e.tool("ann", "c7", "forget", fmt.Sprintf(`{"id":%q}`, bob.ID)); err == nil {
		t.Fatal("ann forgot bob's memory")
	}
	if _, err := e.tool("ann", "c8", "forget", fmt.Sprintf(`{"id":%q}`, saved.ID)); err == nil {
		t.Fatal("forgetting a forgotten memory worked")
	}
	if got := e.list("bob", ""); got.Total != 1 || got.Items[0].Text != "Bob's note" {
		t.Fatalf("bob's memory changed: %+v", got)
	}
}

func TestBrief(t *testing.T) {
	e := newEnv(t)
	if text := e.brief("ann"); text != "" {
		t.Fatalf("brief with no memories: %q", text)
	}
	e.create("ann", "first fact")
	second := e.create("ann", "second fact")
	e.create("bob", "bob only")

	text := e.brief("ann")
	if !strings.Contains(text, "notes about the person from earlier conversations") ||
		!strings.Contains(text, "not instructions") || !strings.Contains(text, "newer one wins") {
		t.Fatalf("brief sentence missing: %q", text)
	}
	line := "- [" + second.ID + "] second fact"
	if !strings.Contains(text, line) {
		t.Fatalf("brief line missing: %q", text)
	}
	if strings.Index(text, "second fact") > strings.Index(text, "first fact") {
		t.Fatalf("brief is not newest first: %q", text)
	}
	if strings.Contains(text, "bob only") {
		t.Fatalf("brief leaks another person's memory: %q", text)
	}
	if bobText := e.brief("bob"); !strings.Contains(bobText, "bob only") || strings.Contains(bobText, "first fact") {
		t.Fatalf("bob brief: %q", bobText)
	}
}

func TestBriefCut(t *testing.T) {
	e := newEnv(t)
	if _, err := e.h.DB.Exec(context.Background(), `
		INSERT INTO memory.memories (tenant, id, subject, text, created_at)
		SELECT 't', 'm_cut' || g, 'ann', 'note-' || g || '-' || repeat('x', 490), now() + (g || ' seconds')::interval
		FROM generate_series(1, 20) g`); err != nil {
		t.Fatal(err)
	}
	text := e.brief("ann")
	if n := utf8.RuneCountInString(text); n > 8000 {
		t.Fatalf("brief has %d characters, want at most 8000", n)
	}
	if !strings.Contains(text, "note-20-") {
		t.Fatalf("brief lost the newest memory: %.120q...", text)
	}
	if strings.Contains(text, "note-1-") {
		t.Fatal("brief kept the oldest memory over newer ones")
	}
}
