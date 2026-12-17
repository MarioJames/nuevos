package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/platform/testdb"
)

// fakeOIDC is a small OpenID provider: discovery, authorize, token and JWKS.
type fakeOIDC struct {
	issuer string
	signer jose.Signer
	kid    string
	key    *rsa.PrivateKey

	mu            sync.Mutex
	pending       map[string]pendingOIDC
	seq           int
	wrongNonce    bool
	wrongAudience bool
}

type pendingOIDC struct{ nonce, challenge string }

func newFakeOIDC(t *testing.T) *fakeOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{
		Key: key, KeyID: "test-key", Algorithm: "RS256", Use: "sig",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeOIDC{signer: signer, kid: "test-key", key: key, pending: map[string]pendingOIDC{}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(p.serve))
	p.issuer = "http://" + srv.Listener.Addr().String() + "/" // as some providers have it
	srv.Start()
	t.Cleanup(srv.Close)
	return p
}

func (p *fakeOIDC) set(wrongNonce, wrongAudience bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wrongNonce, p.wrongAudience = wrongNonce, wrongAudience
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (p *fakeOIDC) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		writeJSON(w, map[string]any{
			"issuer":                                p.issuer,
			"authorization_endpoint":                p.issuer + "authorize",
			"token_endpoint":                        p.issuer + "token",
			"jwks_uri":                              p.issuer + "jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                      []string{"openid", "profile", "email"},
			"claims_supported":                      []string{"sub", "iss", "aud", "exp", "iat", "nonce", "name", "preferred_username", "email"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	case "/authorize":
		p.authorize(w, r)
	case "/token":
		p.token(w, r)
	case "/jwks":
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key: &p.key.PublicKey, KeyID: p.kid, Algorithm: "RS256", Use: "sig",
		}}})
	default:
		http.NotFound(w, r)
	}
}

func (p *fakeOIDC) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "nuevos" ||
		q.Get("redirect_uri") == "" || q.Get("state") == "" || q.Get("nonce") == "" ||
		q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" ||
		!strings.Contains(q.Get("scope"), "openid") {
		http.Error(w, "bad authorize request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.seq++
	code := fmt.Sprintf("code-%d", p.seq)
	p.pending[code] = pendingOIDC{nonce: q.Get("nonce"), challenge: q.Get("code_challenge")}
	p.mu.Unlock()
	u, _ := url.Parse(q.Get("redirect_uri"))
	v := u.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	u.RawQuery = v.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (p *fakeOIDC) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, map[string]string{"error": "invalid_request"})
		return
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		user, pass = r.Form.Get("client_id"), r.Form.Get("client_secret")
	}
	if r.Form.Get("grant_type") != "authorization_code" || user != "nuevos" || pass != "oidc-secret" {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	p.mu.Lock()
	pending, found := p.pending[r.Form.Get("code")]
	delete(p.pending, r.Form.Get("code"))
	wrongNonce, wrongAudience := p.wrongNonce, p.wrongAudience
	p.mu.Unlock()
	challenge := ""
	if found {
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	if !found || subtle.ConstantTimeCompare([]byte(challenge), []byte(pending.challenge)) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	nonce := pending.nonce
	if wrongNonce {
		nonce = "wrong-nonce"
	}
	audience := "nuevos"
	if wrongAudience {
		audience = "someone-else"
	}
	payload, err := json.Marshal(map[string]any{
		"iss": p.issuer, "sub": "person-1", "aud": audience,
		"exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix(),
		"nonce": nonce, "name": "Ann Example", "preferred_username": "ann", "email": "ann@example.com",
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	obj, err := p.signer.Sign(payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"access_token": "not-a-real-access-token", "token_type": "Bearer",
		"expires_in": 3600, "id_token": raw,
	})
}

// startLogin builds the whole program. An empty issuer turns browser sign-in off.
func startLogin(t *testing.T, issuer string) (database string, do func(method, path string, cookies []*http.Cookie, head map[string]string) (int, http.Header, string)) {
	t.Helper()
	t.Setenv("K", "k")
	t.Setenv("OIDC_CLIENT_SECRET", "oidc-secret")
	database = testdb.New(t)
	access := `{}`
	if issuer != "" {
		access = fmt.Sprintf(`{"login":{"issuer":%q,"client_id":"nuevos","client_secret_env":"OIDC_CLIENT_SECRET","url":"http://nuevos.test"}}`, issuer)
	}
	config := fmt.Appendf(nil, `{"runs":{"models":{"m":{"base_url":"http://127.0.0.1:1","api_key_env":"K"}}},"access":%s,"knowledge":{"embedding":{"base_url":"http://127.0.0.1:1","api_key_env":"K","model":"e"}}}`, access)
	h, closeAll, err := build(context.Background(), database, "key", config, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAll)
	do = func(method, path string, cookies []*http.Cookie, head map[string]string) (int, http.Header, string) {
		r := httptest.NewRequest(method, path, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		for k, v := range head {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		res := w.Result()
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res.StatusCode, res.Header, string(body)
	}
	return database, do
}

func TestBrowserLogin(t *testing.T) {
	provider := newFakeOIDC(t)
	database, do := startLogin(t, provider.issuer)

	cookiesOf := func(head http.Header) []*http.Cookie { return (&http.Response{Header: head}).Cookies() }
	find := func(head http.Header, name string) *http.Cookie {
		for _, c := range cookiesOf(head) {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("no %s cookie in %v", name, head.Values("Set-Cookie"))
		return nil
	}
	start := func(to string) (*http.Cookie, *url.URL) {
		path := "/v1/access/login"
		if to != "" {
			path += "?to=" + url.QueryEscape(to)
		}
		code, head, body := do("GET", path, nil, nil)
		if code != http.StatusFound || head.Get("Location") == "" {
			t.Fatalf("login to %q: %d %s", to, code, body)
		}
		u, err := url.Parse(head.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		return find(head, "nuevos-login"), u
	}
	finish := func(authorize *url.URL, loginCookie *http.Cookie, change func(url.Values)) (int, http.Header, string) {
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Get(authorize.String())
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("authorize: %d", resp.StatusCode)
		}
		callback, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		if change != nil {
			q := callback.Query()
			change(q)
			callback.RawQuery = q.Encode()
		}
		return do("GET", callback.RequestURI(), []*http.Cookie{loginCookie}, nil)
	}
	login := func(to string) *http.Cookie {
		c, auth := start(to)
		code, head, body := finish(auth, c, nil)
		if code != http.StatusSeeOther {
			t.Fatalf("callback to %q: %d %s", to, code, body)
		}
		return find(head, "nuevos")
	}
	type profile struct {
		Name      string `json:"name"`
		Email     string `json:"email"`
		Workspace string `json:"workspace"`
	}
	type systemMe struct {
		Subject string `json:"subject"`
		Tenant  string `json:"tenant"`
	}
	accessMe := func(c *http.Cookie) (int, profile, string) {
		code, _, body := do("GET", "/v1/access/me", []*http.Cookie{c}, nil)
		var p profile
		_ = json.Unmarshal([]byte(body), &p)
		return code, p, body
	}
	systemMeOf := func(c *http.Cookie, head map[string]string) (int, systemMe, string) {
		code, _, body := do("GET", "/v1/system/me", []*http.Cookie{c}, head)
		var m systemMe
		_ = json.Unmarshal([]byte(body), &m)
		return code, m, body
	}

	// A full sign-in. The person gets a workspace of their own.
	first := login("/welcome")
	if first.Name != "nuevos" || !first.HttpOnly || first.Secure || first.SameSite != http.SameSiteLaxMode || first.Path != "/" {
		t.Fatalf("session cookie: %+v", first)
	}
	code, me, body := accessMe(first)
	if code != 200 || me.Name != "Ann Example" || me.Email != "ann@example.com" || me.Workspace == "" {
		t.Fatalf("access/me: %d %s", code, body)
	}
	code, sys, body := systemMeOf(first, nil)
	if code != 200 || sys.Subject == "" || sys.Tenant == "" {
		t.Fatalf("system/me: %d %s", code, body)
	}
	// Only the hash of the cookie is in the database, never its value.
	db, err := pgx.Connect(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	rows, err := db.Query(context.Background(), `SELECT hash FROM access.sessions`)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte(first.Value))
	found := false
	for _, h := range stored {
		if string(h) == first.Value || strings.Contains(string(h), first.Value) {
			t.Fatal("database contains the cookie value")
		}
		if len(h) == len(want) && subtle.ConstantTimeCompare(h, want[:]) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("database does not contain the hash of the cookie")
	}
	// The browser cannot choose a tenant.
	if code, other, body := systemMeOf(first, map[string]string{"X-Tenant-ID": "w-other"}); code != 200 || other.Tenant != sys.Tenant {
		t.Fatalf("X-Tenant-ID changed the tenant: %d %s", code, body)
	}
	// A second sign-in returns to the same workspace.
	second := login("/")
	if code, again, body := accessMe(second); code != 200 || again.Workspace != me.Workspace {
		t.Fatalf("second sign-in: %d %s", code, body)
	}
	if _, again, _ := systemMeOf(second, nil); again.Tenant != sys.Tenant || again.Subject != sys.Subject {
		t.Fatalf("second sign-in tenant: %+v", again)
	}
	// A return path off this site becomes "/".
	for _, to := range []string{"//evil.example", `/\evil.example`} {
		c, auth := start(to)
		code, head, body := finish(auth, c, nil)
		if code != http.StatusSeeOther || head.Get("Location") != "/" {
			t.Fatalf("to=%q: %d %q %s", to, code, head.Get("Location"), body)
		}
	}
	// A wrong or missing state is refused, and the sign-in cookie is deleted.
	for _, c := range []struct {
		name   string
		change func(url.Values)
	}{
		{"wrong state", func(q url.Values) { q.Set("state", "wrong-state") }},
		{"missing state", func(q url.Values) { q.Del("state") }},
	} {
		lc, auth := start("/")
		code, head, body := finish(auth, lc, c.change)
		if code != http.StatusBadRequest || !strings.Contains(body, "/v1/access/login") {
			t.Fatalf("%s: %d %s", c.name, code, body)
		}
		if gone := find(head, "nuevos-login"); gone.Value != "" || gone.MaxAge >= 0 {
			t.Fatalf("%s: sign-in cookie not deleted: %+v", c.name, gone)
		}
	}
	// The provider reporting an error is refused with a 400 page.
	{
		lc, auth := start("/")
		code, _, body := finish(auth, lc, func(q url.Values) { q.Set("error", "access_denied") })
		if code != http.StatusBadRequest || !strings.Contains(body, "/v1/access/login") {
			t.Fatalf("provider error: %d %s", code, body)
		}
	}
	// A token with a wrong nonce, and one for another audience, are refused.
	for _, c := range []struct {
		name                 string
		wrongNonce, wrongAud bool
	}{
		{"wrong nonce", true, false},
		{"wrong audience", false, true},
	} {
		provider.set(c.wrongNonce, c.wrongAud)
		lc, auth := start("/")
		code, _, body := finish(auth, lc, nil)
		provider.set(false, false)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", c.name, code, body)
		}
	}
	// A cross-site POST cannot use the cookie to sign out.
	for _, head := range []map[string]string{
		{"Origin": "https://evil.example"},
		{"Sec-Fetch-Site": "cross-site"},
	} {
		if code, _, body := do("POST", "/v1/access/logout", []*http.Cookie{first}, head); code != http.StatusForbidden {
			t.Fatalf("cross-site POST %v: %d %s", head, code, body)
		}
	}
	if code, _, body := accessMe(first); code != 200 {
		t.Fatalf("still signed in after refused POSTs: %d %s", code, body)
	}
	// Signing out makes the cookie useless, and is fine without one too.
	if code, _, body := do("POST", "/v1/access/logout", []*http.Cookie{first}, nil); code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", code, body)
	}
	if code, _, body := systemMeOf(first, nil); code != http.StatusUnauthorized {
		t.Fatalf("after logout: %d %s", code, body)
	}
	if code, _, body := do("POST", "/v1/access/logout", nil, nil); code != http.StatusNoContent {
		t.Fatalf("logout without a cookie: %d %s", code, body)
	}
	// An expired session is refused.
	expired := login("/")
	if _, err := db.Exec(context.Background(), `UPDATE access.sessions SET expires_at = now() - interval '1 minute' WHERE subject = $1`, sys.Subject); err != nil {
		t.Fatal(err)
	}
	if code, _, body := systemMeOf(expired, nil); code != http.StatusUnauthorized {
		t.Fatalf("expired session: %d %s", code, body)
	}
	// A removed member is signed out.
	removed := login("/")
	if code, _, body := accessMe(removed); code != 200 {
		t.Fatalf("before removal: %d %s", code, body)
	}
	if _, err := db.Exec(context.Background(), `DELETE FROM access.members WHERE subject = $1`, sys.Subject); err != nil {
		t.Fatal(err)
	}
	if code, _, body := accessMe(removed); code != http.StatusUnauthorized {
		t.Fatalf("removed member: %d %s", code, body)
	}
}

// Discovery happens at the first sign-in, so a provider that is not there
// fails that sign-in with a 502 page instead of stopping the program.
func TestLoginProviderDown(t *testing.T) {
	_, do := startLogin(t, "http://127.0.0.1:1")
	if code, _, body := do("GET", "/v1/access/login", nil, nil); code != http.StatusBadGateway || !strings.Contains(body, "/v1/access/login") {
		t.Fatalf("login with provider down: %d %s", code, body)
	}
}

func TestLoginOff(t *testing.T) {
	_, do := startLogin(t, "")
	for _, c := range []struct{ method, path string }{
		{"GET", "/v1/access/login"},
		{"GET", "/v1/access/callback"},
		{"POST", "/v1/access/logout"},
	} {
		if code, _, body := do(c.method, c.path, nil, nil); code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	// /me is there, but a caller with no person gets a 404.
	head := map[string]string{"Authorization": "Bearer key", "X-Tenant-ID": "t"}
	if code, _, body := do("GET", "/v1/access/me", nil, head); code != http.StatusNotFound || !strings.Contains(body, "person not found") {
		t.Fatalf("access/me without a person: %d %s", code, body)
	}
}
