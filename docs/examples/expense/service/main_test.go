package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	pmcp "github.com/MarioJames/nuevos/platform/mcp"
)

// fakeNuevos is the smallest nuevos these tests need: the keys endpoint and
// the knowledge files endpoint, with a key pair of their own.
type fakeNuevos struct {
	url string
	key *ecdsa.PrivateKey
	kid string

	keysFetched atomic.Int32

	mu              sync.Mutex
	knowledgeStatus int
	lastAuth        string
	receipt         string // the request that saved the receipt of expense 2
}

func (f *fakeNuevos) serve() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/plugins/keys":
			f.keysFetched.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
				Key: &f.key.PublicKey, KeyID: f.kid, Algorithm: "ES256", Use: "sig",
			}}})
		case "/v1/knowledge/files/expense-ann-2":
			f.mu.Lock()
			f.receipt = r.Method + " " + r.URL.Query().Get("collection") + " " + r.Header.Get("Authorization")
			f.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		case "/v1/knowledge/files":
			f.mu.Lock()
			status, auth := f.knowledgeStatus, r.Header.Get("Authorization")
			f.lastAuth = auth
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if status != 0 && status != http.StatusOK {
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "refused"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]string{{"id": "a"}, {"id": "b"}},
				"total": 2,
			})
		default:
			http.NotFound(w, r)
		}
	})
}

func (f *fakeNuevos) setKnowledgeStatus(status int) {
	f.mu.Lock()
	f.knowledgeStatus = status
	f.mu.Unlock()
}

func (f *fakeNuevos) sawAuth() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastAuth
}

type env struct {
	t    *testing.T
	fake *fakeNuevos
	othr *ecdsa.PrivateKey // a second key, to sign tokens that must be refused
	self string            // the address of the expense service
	svc  *service
}

func setup(t *testing.T) *env {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeNuevos{key: key, kid: "test-key"}
	fs := httptest.NewServer(fake.serve())
	t.Cleanup(fs.Close)
	fake.url = fs.URL

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	self := "http://" + ln.Addr().String()
	svc := newService(self, fake.url)
	srv := &http.Server{Handler: svc.handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	return &env{t: t, fake: fake, othr: other, self: self, svc: svc}
}

// claimsOf is a good token for the fake nuevos and this service.
func (e *env) claimsOf() claims {
	now := time.Now()
	return claims{
		Issuer:      e.fake.url,
		Audience:    audience{e.self},
		Subject:     "ann",
		Name:        "安娜",
		Email:       "ann@example.com",
		Workspace:   "ws1",
		Plugin:      "expense",
		Permissions: map[string]string{"knowledge:read": "all"},
		Expires:     now.Add(5 * time.Minute).Unix(),
	}
}

func (e *env) sign(key *ecdsa.PrivateKey, kid, typ string, c claims) string {
	e.t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.ES256,
		Key:       jose.JSONWebKey{Key: key, KeyID: kid, Algorithm: "ES256", Use: "sig"},
	}, (&jose.SignerOptions{}).WithHeader(jose.HeaderType, typ))
	if err != nil {
		e.t.Fatal(err)
	}
	payload, err := json.Marshal(c)
	if err != nil {
		e.t.Fatal(err)
	}
	signed, err := signer.Sign(payload)
	if err != nil {
		e.t.Fatal(err)
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		e.t.Fatal(err)
	}
	return token
}

func (e *env) mint(c claims) string {
	return e.sign(e.fake.key, e.fake.kid, tokenType, c)
}

// me asks /api/me with a token and returns the status and the body.
func (e *env) me(token string) (int, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.self+"/api/me", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		e.t.Fatalf("GET /api/me: %q is not JSON", body)
	}
	return resp.StatusCode, out
}

func TestRejectsBadTokens(t *testing.T) {
	e := setup(t)
	good := e.claimsOf()

	cases := []struct {
		name  string
		token string
	}{
		{"no token", ""},
		{"wrong audience", e.mint(mutate(good, func(c *claims) { c.Audience = audience{"http://127.0.0.1:1"} }))},
		{"wrong issuer", e.mint(mutate(good, func(c *claims) { c.Issuer = "http://127.0.0.1:1" }))},
		{"expired", e.mint(mutate(good, func(c *claims) { c.Expires = time.Now().Add(-time.Minute).Unix() }))},
		{"wrong typ", e.sign(e.fake.key, e.fake.kid, "jwt", good)},
		{"signed with another key", e.sign(e.othr, e.fake.kid, tokenType, good)},
		{"unknown kid", e.sign(e.othr, "other-key", tokenType, good)},
		{"not a token", "hello.world"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code, _ := e.me(tc.token); code != http.StatusUnauthorized {
				t.Fatalf("GET /api/me: status %d, want 401", code)
			}
		})
	}

	t.Run("good token", func(t *testing.T) {
		code, me := e.me(e.mint(good))
		if code != http.StatusOK {
			t.Fatalf("GET /api/me: status %d (%v), want 200", code, me)
		}
		if me["sub"] != "ann" || me["name"] != "安娜" || me["email"] != "ann@example.com" ||
			me["workspace"] != "ws1" || me["plugin"] != "expense" {
			t.Errorf("/api/me = %v", me)
		}
		if p, _ := me["permissions"].(map[string]any); p["knowledge:read"] != "all" {
			t.Errorf("permissions = %v, want knowledge:read all", me["permissions"])
		}
	})

	// The page endpoints are cross-origin: a preflight must pass without a token.
	t.Run("cors preflight", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodOptions, e.self+"/api/expenses", nil)
		req.Header.Set("Origin", "null")
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "authorization")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("OPTIONS /api/expenses: status %d, want 204", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("allow-origin = %q, want *", got)
		}
		if got := resp.Header.Get("Access-Control-Allow-Headers"); !strings.Contains(got, "Authorization") {
			t.Errorf("allow-headers = %q, want it to allow Authorization", got)
		}
	})

	t.Run("page", func(t *testing.T) {
		resp, err := http.Get(e.self + "/page") //nolint:gosec // test address
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		for _, want := range []string{
			fmt.Sprintf(`src="%s/nuevos-app.js"`, e.fake.url),
			"app.token()", "已登录：", "/api/me", "/api/expenses", "/v1/knowledge/files",
			"prefers-color-scheme",
		} {
			if !strings.Contains(string(body), want) {
				t.Errorf("the page lacks %q", want)
			}
		}
	})
}

func mutate(c claims, f func(*claims)) claims {
	// Deep enough for these tests: permissions are only ever replaced whole.
	cp := c
	perms := make(map[string]string, len(c.Permissions))
	for k, v := range c.Permissions {
		perms[k] = v
	}
	cp.Permissions = perms
	f(&cp)
	return cp
}

// tokenTransport adds the plugin token header to every request of a client.
type tokenTransport struct{ token *atomic.Pointer[string] }

func (tr tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set(tokenHeader, *tr.token.Load())
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) client(token string) *pmcp.Session {
	e.t.Helper()
	sess, _ := e.changing(token)
	return sess
}

// changing is one session whose token can change between requests, as it
// does when nuevos calls: every request carries a new token.
func (e *env) changing(token string) (*pmcp.Session, func(string)) {
	e.t.Helper()
	now := &atomic.Pointer[string]{}
	now.Store(&token)
	sess := pmcp.New(pmcp.Endpoint{
		URL:  e.self + "/mcp",
		HTTP: &http.Client{Transport: tokenTransport{now}},
	})
	e.t.Cleanup(sess.Close)
	return sess, func(next string) { now.Store(&next) }
}

func call(t *testing.T, sess *pmcp.Session, tool, args string) map[string]any {
	t.Helper()
	text, err := sess.Call(context.Background(), tool, args)
	if err != nil {
		t.Fatalf("call %s: %v", tool, err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("call %s: %q is not JSON", tool, text)
	}
	return out
}

func TestToolsAndCallback(t *testing.T) {
	e := setup(t)

	read := e.claimsOf()
	readToken := e.mint(read)

	write := mutate(read, func(c *claims) {
		c.Permissions = map[string]string{"knowledge:read": "all", "knowledge:write": "own"}
	})
	writeToken := e.mint(write)

	bob := mutate(read, func(c *claims) {
		c.Subject, c.Name, c.Email = "bob", "鲍勃", "bob@example.com"
	})
	bobToken := e.mint(bob)

	t.Run("mcp without a token is 401", func(t *testing.T) {
		resp, err := http.Post(e.self+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("POST /mcp without a token: status %d, want 401", resp.StatusCode)
		}
	})

	sess, use := e.changing(readToken)
	tools, err := sess.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools(): %v", err)
	}
	byName := map[string]pmcp.Tool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	list, ok := byName["list_expenses"]
	if !ok || !list.ReadOnly {
		t.Errorf("list_expenses = %+v, want present and read-only", list)
	}
	submit, ok := byName["submit_expense"]
	if !ok || submit.ReadOnly {
		t.Errorf("submit_expense = %+v, want present and not read-only", submit)
	}

	// A read token submits, and the expense records that no write permission was held.
	out := call(t, sess, "submit_expense", `{"amount":12.5,"reason":"打车"}`)
	if out["write_token"] != false {
		t.Errorf("the read-token submit = %v, want write_token false", out)
	}
	first := out["number"]

	// The same session, now with the token of a call that changes something:
	// the tool goes by the token of the call, not by the one that opened the session.
	use(writeToken)
	out = call(t, sess, "submit_expense", `{"amount":30,"reason":"午餐"}`)
	if out["write_token"] != true {
		t.Errorf("the write-token submit = %v, want write_token true", out)
	}
	second := out["number"]
	e.fake.mu.Lock()
	receipt := e.fake.receipt
	e.fake.mu.Unlock()
	if out["receipt_status"] != float64(http.StatusAccepted) || receipt != "PUT expenses Bearer "+writeToken {
		t.Errorf("the receipt: answer %v, request %q, want 202 and a PUT with the token of the call", out["receipt_status"], receipt)
	}
	if first == nil || second == nil || first == second {
		t.Errorf("numbers %v and %v, want two different numbers", first, second)
	}

	// Listing shows only this person's expenses, and calls back to nuevos
	// with the very token of the call.
	use(readToken)
	out = call(t, sess, "list_expenses", `{}`)
	expenses, _ := out["expenses"].([]any)
	if len(expenses) != 2 {
		t.Fatalf("list_expenses for ann = %v, want 2 expenses", out["expenses"])
	}
	if out["knowledge_files"] != float64(2) || out["knowledge_status"] != float64(200) {
		t.Errorf("the callback result = %v, want 2 files seen at status 200", out)
	}
	if got, want := e.fake.sawAuth(), "Bearer "+readToken; got != want {
		t.Errorf("nuevos saw %q, want the call token as %q", got, want)
	}

	bobSess := e.client(bobToken)
	out = call(t, bobSess, "list_expenses", `{}`)
	if expenses, _ := out["expenses"].([]any); len(expenses) != 0 {
		t.Errorf("list_expenses for bob = %v, want none of ann's", out["expenses"])
	}

	// When nuevos refuses the callback, the status is reported instead of a count.
	e.fake.setKnowledgeStatus(http.StatusForbidden)
	out = call(t, sess, "list_expenses", `{}`)
	if out["knowledge_status"] != float64(403) {
		t.Errorf("the refused callback = %v, want knowledge_status 403", out)
	}
	if _, present := out["knowledge_files"]; present {
		t.Errorf("the refused callback = %v, want no knowledge_files", out)
	}
	e.fake.setKnowledgeStatus(0)

	// The page API sees the same expenses.
	req, _ := http.NewRequest(http.MethodGet, e.self+"/api/expenses", nil)
	req.Header.Set("Authorization", "Bearer "+readToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Expenses []expense `json:"expenses"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Expenses) != 2 || body.Expenses[0].WriteToken != false || body.Expenses[1].WriteToken != true {
		t.Errorf("/api/expenses = %+v, want ann's two, first without and second with a write token", body.Expenses)
	}
}
