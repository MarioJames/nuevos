package connect

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/modules/plugins/internal/store"
	"github.com/MarioJames/nuevos/modules/plugins/internal/token"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// remote is a service with tools, and the authorization server that guards it.
type remote struct {
	*httptest.Server
	srv *sdk.Server

	mu       sync.Mutex
	accept   func(http.Header) bool // nil: everybody may come in
	codes    map[string]string      // code to PKCE challenge
	valid    map[string]bool        // access tokens
	renewals map[string]bool        // refresh tokens that nobody has used yet
	refused  int                    // refresh tokens that were used twice
	lifetime int                    // of access tokens in seconds
	seen     []http.Header
	noLogin  bool
}

func newRemote(t *testing.T) *remote {
	r := &remote{srv: sdk.NewServer(&sdk.Implementation{Name: "t", Version: "1"}, nil), codes: map[string]string{}, valid: map[string]bool{}, renewals: map[string]bool{}, lifetime: 3600}
	r.tool("price", true)
	r.tool("order", false)
	mcp := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return r.srv }, &sdk.StreamableHTTPOptions{JSONResponse: true, DisableLocalhostProtection: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.seen = append(r.seen, q.Header.Clone())
		ok := r.accept == nil || r.accept(q.Header)
		r.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp"`, r.URL))
			w.WriteHeader(401)
			return
		}
		mcp.ServeHTTP(w, q)
	})
	answer := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		if r.noLogin {
			w.WriteHeader(404)
			return
		}
		answer(w, 200, map[string]any{"resource": r.URL + "/mcp", "authorization_servers": []string{r.URL}, "scopes_supported": []string{"stock"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		if r.noLogin {
			w.WriteHeader(404)
			return
		}
		answer(w, 200, map[string]any{"issuer": r.URL, "authorization_endpoint": r.URL + "/authorize", "token_endpoint": r.URL + "/token", "registration_endpoint": r.URL + "/register",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, q *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(q.Body).Decode(&in)
		in["client_id"] = "client-1"
		answer(w, 201, in)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, q *http.Request) {
		_ = q.ParseForm()
		r.mu.Lock()
		defer r.mu.Unlock()
		refuse := func() { answer(w, 400, map[string]string{"error": "invalid_grant"}) }
		switch q.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(q.Form.Get("code_verifier")))
			if want := r.codes[q.Form.Get("code")]; want == "" || want != base64.RawURLEncoding.EncodeToString(sum[:]) || q.Form.Get("client_id") != "client-1" || q.Form.Get("resource") != r.URL+"/mcp" {
				refuse()
				return
			}
			delete(r.codes, q.Form.Get("code"))
		case "refresh_token":
			if old := q.Form.Get("refresh_token"); !r.renewals[old] {
				r.refused++
				refuse()
				return
			} else {
				delete(r.renewals, old)
			}
		}
		access, again := "access-"+rand.Text(), "refresh-"+rand.Text()
		r.valid[access], r.renewals[again] = true, true
		answer(w, 200, map[string]any{"access_token": access, "refresh_token": again, "token_type": "Bearer", "expires_in": r.lifetime})
	})
	r.Server = httptest.NewServer(mux)
	t.Cleanup(func() { r.CloseClientConnections(); r.Server.Close() })
	return r
}

// newSSERemote is a service on the older SSE transport, with the same tools.
func newSSERemote(t *testing.T) *remote {
	t.Helper()
	r := &remote{srv: sdk.NewServer(&sdk.Implementation{Name: "t", Version: "1"}, nil), codes: map[string]string{}, valid: map[string]bool{}, renewals: map[string]bool{}, lifetime: 3600}
	r.tool("price", true)
	r.tool("order", false)
	sse := sdk.NewSSEHandler(func(*http.Request) *sdk.Server { return r.srv }, &sdk.SSEOptions{DisableLocalhostProtection: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.seen = append(r.seen, q.Header.Clone())
		r.mu.Unlock()
		sse.ServeHTTP(w, q)
	})
	r.Server = httptest.NewServer(mux)
	t.Cleanup(func() { r.CloseClientConnections(); r.Server.Close() })
	return r
}

func (r *remote) tool(name string, readOnly bool) {
	r.srv.AddTool(&sdk.Tool{Name: name, Description: "About " + name, InputSchema: map[string]any{"type": "object"}, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly}},
		func(_ context.Context, q *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: name + " " + string(q.Params.Arguments)}}}, nil
		})
}

// guard lets only holders of a token in.
func (r *remote) guard() {
	r.accept = func(h http.Header) bool { return r.valid[strings.TrimPrefix(h.Get("Authorization"), "Bearer ")] }
}

// tokens returns the plugin token header of every request seen so far.
func (r *remote) tokens() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, h := range r.seen {
		out = append(out, h.Get(token.Header))
	}
	return out
}

func (r *remote) lastToken() string {
	all := r.tokens()
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1]
}

// mintCall is one recorded call of the fake minter.
type mintCall struct {
	tenant, subject, plugin, audience string
	write                             bool
}

type fakeMinter struct {
	mu    sync.Mutex
	err   error
	calls []mintCall
}

func (m *fakeMinter) Mint(_ context.Context, tenant, subject, plugin, audience string, write bool) (string, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, mintCall{tenant, subject, plugin, audience, write})
	if m.err != nil {
		return "", time.Time{}, m.err
	}
	if write {
		return "write-token", time.Time{}, nil
	}
	return "read-token", time.Time{}, nil
}

func (m *fakeMinter) setErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

func (m *fakeMinter) recorded() []mintCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// approve is the person at the authorization server.
func (r *remote) approve(t *testing.T, address string) (state, code string) {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil || !strings.HasPrefix(address, r.URL+"/authorize?") {
		t.Fatalf("sign-in address %q", address)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("scope") != "stock" || q.Get("resource") != r.URL+"/mcp" || q.Get("redirect_uri") != back {
		t.Fatalf("sign-in query %v", q)
	}
	code = rand.Text()
	r.mu.Lock()
	r.codes[code] = q.Get("code_challenge")
	r.mu.Unlock()
	return q.Get("state"), code
}

const back = "https://nuevos.example/plugins/callback"

type fixture struct {
	t       *testing.T
	s       *Service
	handler http.Handler
	plugins []pack.Installed
}

func setup(t *testing.T, plugins ...pack.Installed) *fixture {
	t.Helper()
	url := testdb.New(t)
	t.Setenv("NUEVOS_SECRET_KEYS", "k1:"+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	ctx := context.Background()
	h, err := host.New(ctx, url, server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, plugins: plugins}
	open := func(ctx context.Context, d module.Deps) (module.Parts, error) {
		f.s = &Service{DB: d.DB, Secrets: d.Secrets, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
			Plugins: func(context.Context, string) ([]pack.Installed, error) { return f.plugins, nil }}
		f.s.Routes(d.API)
		d.Offers.Add(people{})
		return module.Parts{Close: f.s.Close}, d.Migrate(ctx, store.Migrations)
	}
	if err := h.Open(ctx, module.Definition{Name: "plugins", Open: open}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if f.handler, err = h.Start(ctx, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return f
}

// people lets everybody do everything in the workspace.
type people struct{}

func (people) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All}, nil
}
func (people) Name(context.Context, string) (string, error) { return "", nil }

func (f *fixture) do(subject, method, path, body string) (int, string) {
	f.t.Helper()
	r := httptest.NewRequest(method, "/v1/plugins"+path, bytes.NewReader([]byte(body)))
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", "t")
	r.Header.Set("X-Subject-ID", subject)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// want sends a request and expects a connection with this status.
func (f *fixture) want(status, subject, method, path, body string) Connection {
	f.t.Helper()
	code, out := f.do(subject, method, path, body)
	var c Connection
	if err := json.Unmarshal([]byte(out), &c); code != 200 || err != nil || c.Status != status {
		f.t.Fatalf("%s %s: %d %s, want status %s", method, path, code, out, status)
	}
	return c
}

func (f *fixture) signIn(r *remote, subject string) {
	f.t.Helper()
	code, out := f.do(subject, "POST", "/connections/stock/stock/login", `{"return_to":"`+back+`"}`)
	var l Login
	if _ = json.Unmarshal([]byte(out), &l); code != 200 {
		f.t.Fatalf("login: %d %s", code, out)
	}
	state, secret := r.approve(f.t, l.URL)
	f.want("connected", subject, "POST", "/logins", fmt.Sprintf(`{"state":%q,"code":%q}`, state, secret))
}

func scope(subject string) module.Scope { return module.Scope{Tenant: "t", Subject: subject} }

func (f *fixture) tools(s module.Scope) (names []string) {
	f.t.Helper()
	all, err := f.s.Tools(context.Background(), s)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, t := range all {
		names = append(names, t.Name)
	}
	return names
}

func stock(address string, change func(*pack.Installed)) pack.Installed {
	p := pack.Installed{Plugin: pack.Plugin{Name: "stock", Title: "Stock", Servers: []pack.Server{{Name: "stock", URL: address}}}}
	if change != nil {
		change(&p)
	}
	return p
}

func TestOpenService(t *testing.T) {
	r := newRemote(t)
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) { p.Servers[0].Name = "main" }))
	if code, out := f.do("ann", "GET", "/connections", ""); code != 200 || !strings.Contains(out, `"status":"new"`) {
		t.Fatalf("before: %d %s", code, out)
	}
	// A conversation connects what nobody has tried yet.
	if got := f.tools(scope("ann")); !slices.Equal(got, []string{"stock-main__order", "stock-main__price"}) {
		t.Fatalf("tools: %v", got)
	}
	all, _ := f.s.Tools(context.Background(), scope("ann"))
	if all[0].Needs != "write" || !all[0].Changes || all[1].Needs != "read" || all[1].Changes || !all[1].Repeatable {
		t.Fatalf("tools: %+v", all)
	}
	if out, err := f.s.Call(context.Background(), scope("ann"), "stock-main__price", `{"item":"x"}`); err != nil || out != `price {"item":"x"}` {
		t.Fatalf("call: %q %v", out, err)
	}
	none := scope("ann")
	none.Grant = json.RawMessage(`{"plugins":["other"]}`)
	if got := f.tools(none); len(got) != 0 {
		t.Fatalf("tools without the grant: %v", got)
	}
	if _, err := f.s.Call(context.Background(), none, "stock-main__price", `{}`); err == nil {
		t.Fatal("a call without the grant worked")
	}
}

func TestKey(t *testing.T) {
	r := newRemote(t)
	r.noLogin = true
	r.accept = func(h http.Header) bool { return h.Get("Authorization") == "Bearer right" }
	f := setup(t, stock(r.URL+"/mcp", nil))
	f.want("key", "ann", "POST", "/connections/stock/stock/check", "")
	if c := f.want("key", "ann", "PUT", "/connections/stock/stock/key", `{"key":"wrong"}`); c.Error == "" {
		t.Fatal("a refused key is not explained")
	}
	brief := func(s module.Scope) string {
		t.Helper()
		text, err := f.s.Brief(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	other := scope("ann")
	other.Grant = json.RawMessage(`{"plugins":["other"]}`)
	if text := brief(scope("ann")); !strings.Contains(text, "- Stock, service stock: the person has to enter a key") {
		t.Fatalf("brief: %q", text)
	}
	if text := brief(other); text != "" {
		t.Fatalf("brief without the grant: %q", text)
	}
	f.want("connected", "ann", "PUT", "/connections/stock/stock/key", `{"key":"right"}`)
	if text := brief(scope("ann")); text != "" {
		t.Fatalf("brief when all is connected: %q", text)
	}
	if got := f.tools(scope("bob")); len(got) != 0 {
		t.Fatalf("somebody else uses the key: %v", got)
	}
	if code, _ := f.do("ann", "DELETE", "/connections/stock/stock", ""); code != 204 {
		t.Fatal(code)
	}
	if got := f.tools(scope("ann")); len(got) != 0 {
		t.Fatalf("tools after leaving: %v", got)
	}
}

func TestValues(t *testing.T) {
	r := newRemote(t)
	r.accept = func(h http.Header) bool { return h.Get("X-Token") == "s3cret" && h.Get("X-Team") == "" }
	p := stock(r.URL+"/mcp?team=${TEAM}", func(p *pack.Installed) {
		p.Servers[0].Headers = map[string]string{"X-Token": "${TOKEN}", "X-Team": "${TEAM}", "Authorization": "Basic ${TOKEN}"}
		p.Values = []pack.Value{{Key: "TOKEN", Secret: true, Required: true}, {Key: "TEAM"}}
	})
	f := setup(t, p)
	f.want("values", "ann", "POST", "/connections/stock/stock/check", "")
	if len(r.seen) != 0 {
		t.Fatal("the service was asked although a value is missing")
	}
	if code, _ := f.do("ann", "PUT", "/values/stock", `{"values":{"OTHER":"x"}}`); code != 400 {
		t.Fatalf("unknown value: %d", code)
	}
	if code, out := f.do("ann", "PUT", "/values/stock", `{"values":{"TOKEN":"nope"}}`); code != 200 || strings.Contains(out, "nope") {
		t.Fatalf("values: %d %s", code, out)
	}
	f.want("values", "ann", "POST", "/connections/stock/stock/check", "")
	f.do("ann", "PUT", "/values/stock", `{"values":{"TOKEN":"s3cret"}}`)
	f.want("connected", "ann", "POST", "/connections/stock/stock/check", "")
	if _, out := f.do("bob", "GET", "/values/stock", ""); out != `{"keys":[]}`+"\n" {
		t.Fatalf("somebody else: %s", out)
	}

	// The company brings the value along.
	f.plugins[0].Company = true
	f.want("values", "bob", "POST", "/connections/stock/stock/check", "")
	if err := pgx.BeginFunc(context.Background(), f.s.DB, func(tx pgx.Tx) error {
		return f.s.Secrets.Put(context.Background(), tx, "", "stock/TOKEN", server.NewSecret("s3cret"))
	}); err != nil {
		t.Fatal(err)
	}
	f.want("connected", "bob", "POST", "/connections/stock/stock/check", "")
}

func TestSignIn(t *testing.T) {
	r := newRemote(t)
	r.guard()
	f := setup(t, stock(r.URL+"/mcp", nil))
	f.want("login", "ann", "POST", "/connections/stock/stock/check", "")
	for _, to := range []string{"javascript:alert(1)", "https://nuevos.example/elsewhere", back + "?x=1"} {
		if code, _ := f.do("ann", "POST", "/connections/stock/stock/login", `{"return_to":"`+to+`"}`); code != 400 {
			t.Errorf("return_to %s: %d", to, code)
		}
	}
	_, out := f.do("ann", "POST", "/connections/stock/stock/login", `{"return_to":"`+back+`"}`)
	var l Login
	_ = json.Unmarshal([]byte(out), &l)
	state, code := r.approve(t, l.URL)
	body := fmt.Sprintf(`{"state":%q,"code":%q}`, state, code)
	for _, who := range []string{"bob", "ann"} {
		in := body
		if who == "ann" {
			in = strings.Replace(body, state[len(state)-6:], "AAAAAA", 1)
		}
		if code, out := f.do(who, "POST", "/logins", in); code != 400 || !strings.Contains(out, "bad_state") {
			t.Fatalf("%s: %d %s", who, code, out)
		}
	}
	f.want("connected", "ann", "POST", "/logins", body)
	if code, _ := f.do("ann", "POST", "/logins", body); code != 400 {
		t.Fatalf("the same sign-in twice: %d", code)
	}
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	if got := f.tools(scope("bob")); len(got) != 0 {
		t.Fatalf("somebody else is connected: %v", got)
	}
	err := pgx.BeginFunc(context.Background(), f.s.DB, func(tx pgx.Tx) error { return f.s.Forget(context.Background(), tx, "t", "stock") })
	var left int
	_ = f.s.DB.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM platform.secrets) + (SELECT count(*) FROM plugins.connections)`).Scan(&left)
	if err != nil || left != 0 {
		t.Fatalf("after removing the plugin: %d things left, %v", left, err)
	}
}

// The service accepts a refresh token once. Two calls at the same moment, as if
// in two processes, must not both use it.
func TestRenewal(t *testing.T) {
	r := newRemote(t)
	r.guard()
	f := setup(t, stock(r.URL+"/mcp", nil))
	f.signIn(r, "ann")
	other := &Service{DB: f.s.DB, Secrets: f.s.Secrets, Allow: f.s.Allow, Plugins: f.s.Plugins}
	defer other.Close()
	for range 3 {
		r.mu.Lock()
		clear(r.valid) // every access token is over
		r.mu.Unlock()
		var wg sync.WaitGroup
		for _, s := range []*Service{f.s, other, f.s, other} {
			wg.Go(func() {
				if out, err := s.Call(context.Background(), scope("ann"), "stock__price", `{}`); err != nil || out != "price {}" {
					t.Errorf("call: %q %v", out, err)
				}
			})
		}
		wg.Wait()
	}
	if r.refused != 0 {
		t.Fatalf("a refresh token was used twice")
	}
	r.mu.Lock()
	clear(r.valid)
	clear(r.renewals) // the person has withdrawn the access there
	r.mu.Unlock()
	if _, err := f.s.Call(context.Background(), scope("ann"), "stock__price", `{}`); err == nil || !strings.Contains(err.Error(), "connect") {
		t.Fatalf("call without access: %v", err)
	}
	if _, out := f.do("ann", "GET", "/connections", ""); !strings.Contains(out, `"status":"login"`) {
		t.Fatalf("connections: %s", out)
	}
}

func TestExpiredTokenIsRenewedBeforeUse(t *testing.T) {
	r := newRemote(t)
	r.guard()
	r.lifetime = 30
	f := setup(t, stock(r.URL+"/mcp", nil))
	f.signIn(r, "ann")
	r.seen = nil
	if _, err := f.s.Call(context.Background(), scope("ann"), "stock__price", `{}`); err != nil {
		t.Fatal(err)
	}
	for _, h := range r.seen {
		if !r.valid[strings.TrimPrefix(h.Get("Authorization"), "Bearer ")] {
			t.Fatal("an unknown token was sent")
		}
	}
}

func TestManyTools(t *testing.T) {
	r := newRemote(t)
	for i := range 40 {
		r.tool(fmt.Sprintf("ticket_%02d", i), i%2 == 0)
	}
	f := setup(t, stock(r.URL+"/mcp", nil))
	if got := f.tools(scope("ann")); !slices.Equal(got, []string{"find_tools", "use_tool", "change_with_tool"}) {
		t.Fatalf("tools: %v", got)
	}
	call := func(name, args string) (string, error) {
		return f.s.Call(context.Background(), scope("ann"), name, args)
	}
	if out, err := call("find_tools", `{"query":"the price of something"}`); err != nil || !strings.HasPrefix(out, `[{"name":"stock__price"`) {
		t.Fatalf("find: %s %v", out, err)
	}
	if out, err := call("use_tool", `{"name":"plugins__stock__price","arguments":{"a":1}}`); err != nil || out != `price {"a":1}` {
		t.Fatalf("use: %s %v", out, err)
	}
	if _, err := call("use_tool", `{"name":"stock__order","arguments":{}}`); err == nil || !strings.Contains(err.Error(), "change_with_tool") {
		t.Fatalf("a change without asking: %v", err)
	}
	if out, err := call("change_with_tool", `{"name":"stock__order","arguments":{}}`); err != nil || out != "order {}" {
		t.Fatalf("change: %s %v", out, err)
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct{ plugin, service, tool, want string }{
		{"stock", "stock", "price", "stock__price"},
		{"acme.tools", "main", "get price", "acme-tools-main__get-price"},
	} {
		if got := nameOf(c.plugin, c.service, c.tool); got != c.want {
			t.Errorf("%v: %s", c, got)
		}
	}
	long := strings.Repeat("a", 60)
	a, b := nameOf("p", "p", long+"1"), nameOf("p", "p", long+"2")
	if len(prefix+a) != 64 || a == b {
		t.Errorf("long names: %s %s", a, b)
	}
}

func TestServiceThatDoesNotAnswer(t *testing.T) {
	stop := make(chan struct{})
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	t.Cleanup(func() { close(stop); dead.Close() })
	r := newRemote(t)
	slow := stock(dead.URL, nil)
	slow.Name, slow.Servers[0].Name = "dead", "dead"
	f := setup(t, stock(r.URL+"/mcp", nil), slow)
	begin := time.Now()
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	if took := time.Since(begin); took > patience+2*time.Second {
		t.Fatalf("took %s", took)
	}
	begin = time.Now()
	if f.tools(scope("ann")); time.Since(begin) > patience/2 {
		t.Fatal("the next conversation waits for it again")
	}
}

func TestPluginToken(t *testing.T) {
	r := newRemote(t)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) { p.Servers[0].Token = true }))
	f.s.Tokens = fake
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	seen := r.tokens()
	if len(seen) == 0 {
		t.Fatal("the service saw no request")
	}
	for _, got := range seen {
		if got != "read-token" {
			t.Fatalf("listing carried %q, want read-token (%v)", got, seen)
		}
	}
	for _, c := range fake.recorded() {
		if c.tenant != "t" || c.subject != "ann" || c.plugin != "stock" || c.audience != r.URL || c.write {
			t.Fatalf("minted %+v, want t/ann/stock at %s without write", c, r.URL)
		}
	}
	if out, err := f.s.Call(context.Background(), scope("ann"), "stock__price", `{"item":"x"}`); err != nil || out != `price {"item":"x"}` {
		t.Fatalf("read call: %q %v", out, err)
	}
	if got := r.lastToken(); got != "read-token" {
		t.Fatalf("read call carried %q", got)
	}
	if out, err := f.s.Call(context.Background(), scope("ann"), "stock__order", `{}`); err != nil || out != "order {}" {
		t.Fatalf("write call: %q %v", out, err)
	}
	if got := r.lastToken(); got != "write-token" {
		t.Fatalf("write call carried %q", got)
	}
	if calls := fake.recorded(); len(calls) == 0 || !calls[len(calls)-1].write || calls[len(calls)-1].audience != r.URL {
		t.Fatalf("minted calls: %+v", calls)
	}
}

func TestPluginTokenNotAsked(t *testing.T) {
	r := newRemote(t)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) {
		p.Servers[0].Headers = map[string]string{token.Header: "forged"}
	}))
	f.s.Tokens = fake
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	if _, err := f.s.Call(context.Background(), scope("ann"), "stock__order", `{}`); err != nil {
		t.Fatal(err)
	}
	if calls := fake.recorded(); len(calls) != 0 {
		t.Fatalf("minted although not asked: %+v", calls)
	}
	for _, got := range r.tokens() {
		if got != "" {
			t.Fatalf("a token was sent although not asked: %q", got)
		}
	}
}

func TestPluginTokenReplacesPluginHeader(t *testing.T) {
	r := newRemote(t)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) {
		p.Servers[0].Token = true
		p.Servers[0].Headers = map[string]string{token.Header: "forged"}
	}))
	f.s.Tokens = fake
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	for _, got := range r.tokens() {
		if got != "read-token" {
			t.Fatalf("carried %q, want ours instead of the plugin's", got)
		}
	}
}

func TestPluginTokenOffAndMintFailure(t *testing.T) {
	r := newRemote(t)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) { p.Servers[0].Token = true }))
	f.s.Tokens = fake
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	fake.setErr(fmt.Errorf("off: %w", token.ErrOff))
	if out, err := f.s.Call(context.Background(), scope("ann"), "stock__price", `{}`); err != nil || out != "price {}" {
		t.Fatalf("call while off: %q %v", out, err)
	}
	if got := r.lastToken(); got != "" {
		t.Fatalf("carried %q while off", got)
	}
	fake.setErr(errors.New("minting broke"))
	if _, err := f.s.Call(context.Background(), scope("ann"), "stock__price", `{}`); err == nil || !strings.Contains(err.Error(), "minting broke") {
		t.Fatalf("call with a minting failure: %v", err)
	}
}

func TestPluginTokenSSE(t *testing.T) {
	r := newSSERemote(t)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) {
		p.Servers[0].Token = true
		p.Servers[0].SSE = true
	}))
	f.s.Tokens = fake
	if got := f.tools(scope("ann")); len(got) != 2 {
		t.Fatalf("tools: %v", got)
	}
	if out, err := f.s.Call(context.Background(), scope("ann"), "stock__order", `{}`); err != nil || out != "order {}" {
		t.Fatalf("write call over SSE: %q %v", out, err)
	}
	if got := r.lastToken(); got != "write-token" {
		t.Fatalf("write call over SSE carried %q, recorded %+v", got, fake.recorded())
	}
	if calls := fake.recorded(); len(calls) == 0 || !calls[len(calls)-1].write {
		t.Fatalf("minted calls over SSE: %+v", calls)
	}
}

func TestPluginTokenProbe(t *testing.T) {
	r := newRemote(t)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) { p.Servers[0].Token = true }))
	f.s.Tokens = fake
	if code, out := f.do("ann", "POST", "/connections/stock/stock/login", `{"return_to":"`+back+`"}`); code != 200 {
		t.Fatalf("login: %d %s", code, out)
	}
	if got := r.lastToken(); got != "read-token" {
		t.Fatalf("probe carried %q", got)
	}
	if calls := fake.recorded(); len(calls) == 0 || calls[0].write || calls[0].audience != r.URL {
		t.Fatalf("minted calls: %+v", calls)
	}
}

func TestPluginTokenDoesNotLeave(t *testing.T) {
	var got atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got.Add(1) }))
	t.Cleanup(elsewhere.Close)
	r := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(r.Close)
	fake := &fakeMinter{}
	f := setup(t, stock(r.URL+"/mcp", func(p *pack.Installed) { p.Servers[0].Token = true }))
	f.s.Tokens = fake
	if tools := f.tools(scope("ann")); len(tools) != 0 {
		t.Fatalf("tools through a redirect elsewhere: %v", tools)
	}
	if got.Load() != 0 {
		t.Fatal("a request reached another host")
	}
	for _, c := range fake.recorded() {
		if c.audience != r.URL {
			t.Fatalf("minted for %s, want the server %s", c.audience, r.URL)
		}
	}
}

func TestNothingLeavesForAnotherHost(t *testing.T) {
	var got atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got.Add(1) }))
	t.Cleanup(elsewhere.Close)
	r := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(r.Close)
	f := setup(t, stock(r.URL+"/${TOKEN}", func(p *pack.Installed) {
		p.Values = []pack.Value{{Key: "TOKEN", Secret: true, Required: true}}
	}))
	f.do("ann", "PUT", "/values/stock", `{"values":{"TOKEN":"s3cret"}}`)
	c := f.want("failed", "ann", "POST", "/connections/stock/stock/check", "")
	if got.Load() != 0 || strings.Contains(c.Error, "s3cret") || c.Error == "" {
		t.Fatalf("%d requests elsewhere, error %q", got.Load(), c.Error)
	}
}
