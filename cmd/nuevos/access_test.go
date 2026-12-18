package main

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
	"time"

	"github.com/jackc/pgx/v5"
)

const all = `{"runs":{"models":{"m":{"base_url":%q,"api_key_secret":"k"}}},"access":{"owners":["ann@example.com"]},"knowledge":{"embedding":{"base_url":%q,"api_key_secret":"k","model":"e"}}}`

// people starts the program. Ann is an owner of the company workspace "t"
// and Bob is a member of it; "w-bob" is a workspace from before the company.
func people(t *testing.T, model string) (do func(who, method, path, body string, head ...string) (int, string), url string) {
	t.Helper()
	return peopleWith(t, fmt.Appendf(nil, all, model, model))
}

// peopleWith starts the program with a configuration of the test.
func peopleWith(t *testing.T, config []byte) (do func(who, method, path, body string, head ...string) (int, string), url string) {
	t.Helper()
	url = withSecrets(t)
	h, closeAll, err := build(context.Background(), url, "key", config, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAll)
	sql(t, url, `INSERT INTO access.users (id, issuer, external_id, name, email) VALUES ('ann', 'test', 'ann', 'Ann', 'ann@example.com'), ('bob', 'test', 'bob', 'Bob', 'bob@example.com')`,
		`INSERT INTO access.workspaces VALUES ('t', 'Company'), ('w-bob', 'Bob')`,
		`INSERT INTO access.members VALUES ('t', 'ann', 'member'), ('t', 'bob', 'member')`)
	do = func(who, method, path, body string, head ...string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer key")
		r.Header.Set("X-Tenant-ID", "t")
		r.Header.Set("X-Subject-ID", who)
		r.Header.Set("Content-Type", "text/plain")
		if strings.HasPrefix(body, "{") {
			r.Header.Set("Content-Type", "application/json")
		}
		for i := 0; i < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	return do, url
}

func sql(t *testing.T, url string, statements ...string) {
	t.Helper()
	db, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	for _, s := range statements {
		if _, err := db.Exec(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
}

// One company workspace for everybody: an owner may do everything, a member
// reads everything and changes only their own things, and another workspace
// is refused.
func TestCompanyWorkspaceSharing(t *testing.T) {
	do, _ := people(t, "http://127.0.0.1:1")
	if code, b := do("ann", "PUT", "/v1/knowledge/collections/c", `{"name":"C","description":""}`); code != 200 {
		t.Fatal(code, b)
	}
	if code, b := do("bob", "PUT", "/v1/knowledge/collections/d", `{"name":"D","description":""}`); code != 200 {
		t.Fatal(code, b)
	}
	const file = "/v1/knowledge/files/a?collection=c&title=x"
	for _, c := range []struct {
		name, who, method, path string
		code                    int
		want                    string
		head                    []string
	}{
		{"owner creates", "ann", "PUT", file, 202, `"created_by":"ann"`, nil},
		{"member sees the owner's file", "bob", "GET", "/v1/knowledge/files", 200, `"created_by":"ann"`, nil},
		{"member's permissions", "bob", "GET", "/v1/system/me", 200, `"permissions":{"access:read":"all","knowledge:read":"all","knowledge:write":"own","runs:read":"all","runs:write":"own"}`, nil},
		{"member cannot delete the owner's file", "bob", "DELETE", "/v1/knowledge/files/a", 403, "not_yours", nil},
		{"member creates in their own knowledge base", "bob", "PUT", "/v1/knowledge/files/b?collection=d&title=x", 202, `"created_by":"bob"`, nil},
		{"owner sees everything", "ann", "GET", "/v1/system/me", 200, `"permissions":{"access:read":"all","knowledge:read":"all","knowledge:write":"all","runs:read":"all","runs:write":"all"}`, nil},
		{"a read-only key", "ann", "DELETE", "/v1/knowledge/files/a", 403, "missing permission", []string{"X-Limit", `{"*:read":"all"}`}},
		{"in another workspace", "bob", "GET", "/v1/knowledge/files", 403, "not_a_member", []string{"X-Tenant-ID", "w-bob"}},
		{"owner in another workspace", "ann", "GET", "/v1/knowledge/files", 403, "not_a_member", []string{"X-Tenant-ID", "w-bob"}},
		{"an app without the apps module", "ann", "GET", "/v1/knowledge/files", 403, "apps are off", []string{"X-Nuevos-App", "crm"}},
		{"nobody", "", "GET", "/v1/knowledge/files", 401, "not signed in", []string{"Authorization", ""}},
		{"member deletes their own file", "bob", "DELETE", "/v1/knowledge/files/b", 204, "", nil},
		{"owner deletes", "ann", "DELETE", "/v1/knowledge/files/a", 204, "", nil},
	} {
		if code, b := do(c.who, c.method, c.path, "text", c.head...); code != c.code || !strings.Contains(b, c.want) {
			t.Errorf("%s: %d %s", c.name, code, b)
		}
	}
}

// The range "own" has no role yet. A key can have it, and the rule must hold.
func TestOnlyOwnFiles(t *testing.T) {
	do, _ := people(t, "http://127.0.0.1:1")
	own := []string{"X-Limit", `{"knowledge:read":"all","knowledge:write":"own"}`}
	const file = "/v1/knowledge/files/%s?collection=c&title=x"
	if code, b := do("ann", "PUT", "/v1/knowledge/collections/c", `{"name":"C","description":""}`); code != 200 {
		t.Fatal(code, b)
	}
	do("", "PUT", fmt.Sprintf(file, "backend"), "text")
	for _, c := range []struct {
		method, id string
		code       int
	}{{"PUT", "mine", 202}, {"PUT", "mine", 202}, {"PUT", "backend", 403}, {"DELETE", "backend", 403}, {"DELETE", "mine", 204}} {
		if code, b := do("ann", c.method, fmt.Sprintf(file, c.id), "text", own...); code != c.code {
			t.Errorf("%s %s: %d %s", c.method, c.id, code, b)
		}
	}
}

// An agent has the rights of the person it works for, at the moment of the call.
func TestAgentActsForPerson(t *testing.T) {
	var do func(who, method, path, body string, head ...string) (int, string)
	var mu sync.Mutex
	var asked []string
	var url string
	revoke := false
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			http.Error(w, "not part of this test", http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, string(b))
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(b), `"role":"tool"`) || !strings.Contains(string(b), "knowledge__search") {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		if revoke { // the person leaves while the model is thinking
			sql(t, url, `DELETE FROM access.members WHERE tenant = 't' AND subject = 'ann'`)
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"knowledge__search","arguments":"{\"query\":\"price\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	do, url = people(t, model.URL)
	start := func(who string, head ...string) (id string) {
		code, b := do(who, "POST", "/v1/runs", `{"model":"m","toolsets":{"knowledge":{"collections":["c"]}},"messages":[{"role":"user","content":"price?"}]}`, head...)
		var run struct{ ID string }
		if json.Unmarshal([]byte(b), &run); code != 201 {
			t.Fatal(who, code, b)
		}
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, b := do("", "GET", "/v1/runs/"+run.ID, ""); strings.Contains(b, `"completed"`) {
				return run.ID
			} else if time.Now().After(end) {
				t.Fatal(b)
			}
		}
	}
	if code, b := do("ann", "POST", "/v1/runs", `{"model":"m","messages":[{"role":"user","content":"hi"}]}`, "X-Limit", `{"*:read":"all"}`); code != 403 {
		t.Fatal(code, b)
	}
	id := start("ann")
	if len(asked) != 2 || !strings.Contains(asked[0], "knowledge__search") {
		t.Fatal(asked)
	}
	for _, c := range [][2]string{{"GET", ""}, {"GET", "/events"}, {"POST", "/cancel"}, {"POST", "/input"}} { // a conversation is private
		if code, b := do("bob", c[0], "/v1/runs/"+id+c[1], `{"message":"x"}`); code != 404 {
			t.Error(c, code, b)
		}
	}
	asked = nil
	start("ann", "X-Limit", `{"runs:write":"own"}`)
	if len(asked) != 1 || strings.Contains(asked[0], "knowledge__search") {
		t.Fatal("a tool that the key does not allow was offered", asked)
	}
	asked, revoke = nil, true
	start("ann")
	if len(asked) != 2 || !strings.Contains(asked[1], "not a member of this workspace") {
		t.Fatal(asked)
	}
}
