package token

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

const (
	testIssuer  = "https://nuevos.example"
	testAudence = "https://notes.example"
)

type fakePlugins struct {
	mu         sync.Mutex
	grants     server.Grants
	allowedErr error
	page       string
	pageErr    error
}

func (f *fakePlugins) setGrants(g server.Grants) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants = g
}

func (f *fakePlugins) setError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allowedErr = err
}

func (f *fakePlugins) setPage(page string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.page = page
}

func (f *fakePlugins) Allowed(context.Context, string, string) (server.Grants, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.allowedErr != nil {
		return nil, f.allowedErr
	}
	out := server.Grants{}
	for p, r := range f.grants {
		out[p] = r
	}
	return out, nil
}

func (f *fakePlugins) Page(context.Context, string, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pageErr != nil {
		return "", f.pageErr
	}
	return f.page, nil
}

type fakePeople struct {
	mu     sync.Mutex
	person module.Person
	err    error
}

func (p *fakePeople) set(person module.Person, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.person, p.err = person, err
}

func (p *fakePeople) Person(context.Context, string) (module.Person, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.person, p.err
}

type fakeAccess struct{}

func (fakeAccess) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
}

func (fakeAccess) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type testEnv struct {
	t       *testing.T
	h       *host.Host
	svc     *Service
	plugins *fakePlugins
	handler http.Handler
}

func newEnv(t *testing.T, plugins *fakePlugins, people module.People, setup ...func(*host.Host)) *testEnv {
	t.Helper()
	t.Setenv("NUEVOS_SECRET_KEYS", "k1:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), 32)))
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.URL = testIssuer
	h.Offers.Add(fakeAccess{})
	if people != nil {
		h.Offers.Add(people)
	}
	env := &testEnv{t: t, h: h, plugins: plugins}
	err = h.Open(ctx, module.Definition{Name: "plugins", Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
		env.svc = &Service{DB: d.DB, Secrets: d.Secrets, Offers: d.Offers, URL: d.URL, Plugins: plugins}
		env.svc.Routes(d.API)
		d.Offers.Add(env.svc)
		return module.Parts{}, nil
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range setup {
		f(h)
	}
	handler, err := h.Start(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	h.Server.Tokens = env.svc
	env.handler = handler
	return env
}

func (e *testEnv) req(method, path, tenant, subject, body string) (int, string) {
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
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func getKeys(t *testing.T, handler http.Handler) []jose.JSONWebKey {
	t.Helper()
	r := httptest.NewRequest("GET", "/v1/plugins/keys", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("GET /keys: %d %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("keys Content-Type = %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Fatalf("keys Cache-Control = %q", got)
	}
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(w.Body.Bytes(), &set); err != nil {
		t.Fatalf("keys JSON: %v: %s", err, w.Body.String())
	}
	if len(set.Keys) != 1 {
		t.Fatalf("keys count = %d", len(set.Keys))
	}
	k := set.Keys[0]
	if k.KeyID == "" || k.Algorithm != "ES256" || k.Use != "sig" {
		t.Fatalf("public key = %+v", k)
	}
	if _, ok := k.Key.(*ecdsa.PublicKey); !ok {
		t.Fatalf("public key type = %T", k.Key)
	}
	return set.Keys
}

func verifyToken(t *testing.T, token string, keys []jose.JSONWebKey) Claims {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var header map[string]string
	if err := json.Unmarshal(raw, &header); err != nil {
		t.Fatal(err)
	}
	if header["alg"] != "ES256" || header["typ"] != Type || header["kid"] != keys[0].KeyID {
		t.Fatalf("token header = %v, key kid = %q", header, keys[0].KeyID)
	}
	jws, err := jose.ParseSignedCompact(token, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := jws.Verify(keys[0].Key)
	if err != nil {
		t.Fatalf("token did not verify with the public key: %v", err)
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func bearer(token string) *http.Request {
	r := httptest.NewRequest("GET", "/v1/knowledge/items", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func wantUnauthorized(t *testing.T, err error, message string) {
	t.Helper()
	se, ok := errors.AsType[*server.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a server error", err)
	}
	if se.Status != 401 || se.Detail.Code != "unauthorized" || se.Detail.Message != message {
		t.Fatalf("error = %d %s %q, want 401 unauthorized %q", se.Status, se.Detail.Code, se.Detail.Message, message)
	}
}

func TestMintClaimsAndKeys(t *testing.T) {
	plugins := &fakePlugins{grants: server.Grants{"knowledge:read": server.All, "knowledge:write": server.Own}}
	people := &fakePeople{}
	people.set(module.Person{Name: "Ann Lee", Email: "ann@example.com", Issuer: "https://idp.example", ExternalID: "ext-9"}, nil)
	e := newEnv(t, plugins, people)
	ctx := context.Background()
	fixed := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	e.svc.now = func() time.Time { return fixed }

	keys := getKeys(t, e.handler)
	token, expires, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	if err != nil {
		t.Fatal(err)
	}
	if !expires.Equal(fixed.Add(Life)) {
		t.Fatalf("expires = %v", expires)
	}
	claims := verifyToken(t, token, keys)
	if claims.Issuer != testIssuer || claims.Audience != testAudence || claims.Subject != "ann" ||
		claims.Workspace != "t" || claims.Plugin != "notes" ||
		claims.Name != "Ann Lee" || claims.Email != "ann@example.com" ||
		claims.IDP == nil || claims.IDP.Issuer != "https://idp.example" || claims.IDP.Subject != "ext-9" ||
		claims.IssuedAt != fixed.Unix() || claims.Expires != fixed.Add(Life).Unix() {
		t.Fatalf("claims = %+v", claims)
	}
	if !strings.HasPrefix(claims.ID, "t_") || claims.ID != strings.ToLower(claims.ID) || len(claims.ID) < 6 {
		t.Fatalf("jti = %q", claims.ID)
	}
	if want := (server.Grants{"knowledge:read": server.All}); !reflect.DeepEqual(claims.Permissions, want) {
		t.Fatalf("read permissions = %v", claims.Permissions)
	}

	writeToken, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, true)
	if err != nil {
		t.Fatal(err)
	}
	writeClaims := verifyToken(t, writeToken, keys)
	wantBoth := server.Grants{"knowledge:read": server.All, "knowledge:write": server.Own}
	if !reflect.DeepEqual(writeClaims.Permissions, wantBoth) {
		t.Fatalf("write permissions = %v", writeClaims.Permissions)
	}
	if writeClaims.ID == claims.ID {
		t.Fatal("two tokens have the same jti")
	}

	// An empty person leaves name, email and idp out of the token.
	people.set(module.Person{}, nil)
	empty, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	if err != nil {
		t.Fatal(err)
	}
	emptyClaims := verifyToken(t, empty, keys)
	if emptyClaims.Name != "" || emptyClaims.Email != "" || emptyClaims.IDP != nil {
		t.Fatalf("zero person claims = %+v", emptyClaims)
	}
	// idp needs both issuer and external ID.
	people.set(module.Person{Name: "Ann Lee", Issuer: "https://idp.example"}, nil)
	partial, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	if err != nil {
		t.Fatal(err)
	}
	partialClaims := verifyToken(t, partial, keys)
	if partialClaims.Name != "Ann Lee" || partialClaims.IDP != nil {
		t.Fatalf("partial person claims = %+v", partialClaims)
	}

	// permissions is an object, never null.
	plugins.setGrants(server.Grants{})
	none, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	if err != nil {
		t.Fatal(err)
	}
	noneClaims := verifyToken(t, none, keys)
	if noneClaims.Permissions == nil || len(noneClaims.Permissions) != 0 {
		t.Fatalf("empty permissions = %#v", noneClaims.Permissions)
	}
	if raw := strings.Split(none, ".")[1]; !strings.Contains(mustDecode(t, raw), `"permissions":{}`) {
		t.Fatalf("empty permissions payload = %s", mustDecode(t, raw))
	}
}

func mustDecode(t *testing.T, raw string) string {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSecondServiceSharesKey(t *testing.T) {
	plugins := &fakePlugins{grants: server.Grants{"knowledge:read": server.All}}
	e := newEnv(t, plugins, nil)
	ctx := context.Background()
	token, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	if err != nil {
		t.Fatal(err)
	}
	keys := getKeys(t, e.handler)

	second := &Service{DB: e.h.DB, Secrets: e.h.Secrets("plugins"), Offers: e.h.Offers, URL: e.h.URL, Plugins: plugins}
	srv := server.New("nuevos")
	second.Routes(srv.Group("plugins"))
	secondKeys := getKeys(t, srv.Handler())
	if secondKeys[0].KeyID != keys[0].KeyID {
		t.Fatalf("second service kid = %q, first = %q", secondKeys[0].KeyID, keys[0].KeyID)
	}
	verifyToken(t, token, secondKeys)

	id, err := second.PluginToken(bearer(token))
	if err != nil {
		t.Fatal(err)
	}
	if id == nil || id.Tenant != "t" || id.Subject != "ann" ||
		!reflect.DeepEqual(id.Limit, server.Grants{"knowledge:read": server.All}) {
		t.Fatalf("identity = %+v", id)
	}
}

func TestPluginToken(t *testing.T) {
	plugins := &fakePlugins{grants: server.Grants{"knowledge:read": server.All, "knowledge:write": server.Own}}
	e := newEnv(t, plugins, nil)
	ctx := context.Background()
	fixed := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clock := fixed
	e.svc.now = func() time.Time { return clock }

	token, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, true)
	if err != nil {
		t.Fatal(err)
	}

	id, err := e.svc.PluginToken(bearer(token))
	if err != nil {
		t.Fatal(err)
	}
	if id == nil || id.Tenant != "t" || id.Subject != "ann" ||
		!reflect.DeepEqual(id.Limit, server.Grants{"knowledge:read": server.All, "knowledge:write": server.Own}) {
		t.Fatalf("identity = %+v", id)
	}

	if id, err := e.svc.PluginToken(bearer("")); id != nil || err != nil {
		t.Fatalf("no header: %+v %v", id, err)
	}
	if id, err := e.svc.PluginToken(bearer("some-service-key")); id != nil || err != nil {
		t.Fatalf("service key: %+v %v", id, err)
	}

	// One changed character makes the signature wrong.
	parts := strings.Split(token, ".")
	sig := []byte(parts[2])
	if sig[0] == 'A' {
		sig[0] = 'B'
	} else {
		sig[0] = 'A'
	}
	changed := strings.Join([]string{parts[0], parts[1], string(sig)}, ".")
	id, err = e.svc.PluginToken(bearer(changed))
	if id != nil {
		t.Fatalf("changed token gave identity %+v", id)
	}
	wantUnauthorized(t, err, "the plugin token is not valid")

	// Another issuer.
	issuer := e.svc.URL
	e.svc.URL = "https://elsewhere.example"
	otherIssuer, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	e.svc.URL = issuer
	if err != nil {
		t.Fatal(err)
	}
	id, err = e.svc.PluginToken(bearer(otherIssuer))
	if id != nil {
		t.Fatalf("foreign issuer token gave identity %+v", id)
	}
	wantUnauthorized(t, err, "the plugin token is not valid")

	// Another signing key.
	forged := signWithOtherKey(t, Claims{
		Issuer: testIssuer, Audience: testAudence, Subject: "ann", Workspace: "t", Plugin: "notes",
		Permissions: server.Grants{"knowledge:read": server.All},
		IssuedAt:    fixed.Unix(), Expires: fixed.Add(Life).Unix(), ID: "t_other",
	})
	id, err = e.svc.PluginToken(bearer(forged))
	if id != nil {
		t.Fatalf("forged token gave identity %+v", id)
	}
	wantUnauthorized(t, err, "the plugin token is not valid")

	// Expired.
	clock = fixed.Add(Life + time.Second)
	id, err = e.svc.PluginToken(bearer(token))
	if id != nil {
		t.Fatalf("expired token gave identity %+v", id)
	}
	wantUnauthorized(t, err, "the plugin token has expired")
	clock = fixed

	// Switched off: the error of Plugins.Allowed comes back unchanged.
	off := server.Fail(403, "forbidden", "this app is not installed")
	plugins.setError(off)
	id, err = e.svc.PluginToken(bearer(token))
	if id != nil || err != off {
		t.Fatalf("switched off: %+v %v", id, err)
	}
	plugins.setError(nil)

	// The plugin is allowed less than when the token was made.
	plugins.setGrants(server.Grants{"knowledge:read": server.Own})
	id, err = e.svc.PluginToken(bearer(token))
	if err != nil {
		t.Fatal(err)
	}
	if id == nil || !reflect.DeepEqual(id.Limit, server.Grants{"knowledge:read": server.Own}) {
		t.Fatalf("smaller limit = %+v", id)
	}
}

func signWithOtherKey(t *testing.T, claims Claims) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	thumb, err := (&jose.JSONWebKey{Key: &priv.PublicKey}).Thumbprint(crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	kid := base64.RawURLEncoding.EncodeToString(thumb)
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: priv},
		(&jose.SignerOptions{}).WithType(jose.ContentType(Type)).WithHeader(jose.HeaderKey("kid"), kid),
	)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	token, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

type testOutput struct {
	OK bool `json:"ok"`
}

func TestPluginTokenThroughServer(t *testing.T) {
	plugins := &fakePlugins{grants: server.Grants{"knowledge:read": server.All, "knowledge:write": server.All}}
	hit := false
	e := newEnv(t, plugins, nil, func(h *host.Host) {
		server.Handle(h.Server.Group("knowledge"), "POST /items", "write", func(context.Context, *server.Caller, *struct{}) (testOutput, error) {
			hit = true
			return testOutput{OK: true}, nil
		})
	})
	ctx := context.Background()
	readToken, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false)
	if err != nil {
		t.Fatal(err)
	}
	writeToken, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, true)
	if err != nil {
		t.Fatal(err)
	}
	call := func(token string) (int, string) {
		r := httptest.NewRequest("POST", "/v1/knowledge/items", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, raw := call(readToken); code != 403 || hit {
		t.Fatalf("read token: %d %s", code, raw)
	}
	if code, raw := call(writeToken); code != 200 || !strings.Contains(raw, `"ok":true`) || !hit {
		t.Fatalf("write token: %d %s", code, raw)
	}
}

func TestTokensRouteAndErrOff(t *testing.T) {
	plugins := &fakePlugins{grants: server.Grants{"knowledge:read": server.All}, page: "https://notes.example/app"}
	e := newEnv(t, plugins, nil)
	ctx := context.Background()

	issuer := e.svc.URL
	e.svc.URL = ""
	if _, _, err := e.svc.Mint(ctx, "t", "ann", "notes", testAudence, false); !errors.Is(err, ErrOff) {
		t.Fatalf("Mint without URL: %v", err)
	}
	code, raw := e.req("POST", "/v1/plugins/tokens", "t", "ann", `{"plugin":"notes"}`)
	if code != 409 || !strings.Contains(raw, `"code":"tokens_off"`) {
		t.Fatalf("POST /tokens without URL: %d %s", code, raw)
	}
	e.svc.URL = issuer
	if _, _, err := e.svc.Mint(ctx, "t", "", "notes", testAudence, false); !errors.Is(err, ErrOff) {
		t.Fatalf("Mint without subject: %v", err)
	}

	plugins.setPage("")
	code, raw = e.req("POST", "/v1/plugins/tokens", "t", "ann", `{"plugin":"notes"}`)
	if code != 404 || !strings.Contains(raw, `"code":"not_found"`) {
		t.Fatalf("POST /tokens without page: %d %s", code, raw)
	}

	plugins.setPage("https://notes.example/app")
	code, raw = e.req("POST", "/v1/plugins/tokens", "t", "ann", `{"plugin":"notes"}`)
	if code != 200 {
		t.Fatalf("POST /tokens: %d %s", code, raw)
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out.Token == "" || out.ExpiresAt.IsZero() {
		t.Fatalf("POST /tokens body: %s (%v)", raw, err)
	}
	keys := getKeys(t, e.handler)
	claims := verifyToken(t, out.Token, keys)
	if claims.Audience != "https://notes.example" || claims.Subject != "ann" || claims.Workspace != "t" ||
		claims.Plugin != "notes" || claims.Expires != out.ExpiresAt.Unix() ||
		!reflect.DeepEqual(claims.Permissions, server.Grants{"knowledge:read": server.All}) {
		t.Fatalf("page token claims = %+v, expires_at = %v", claims, out.ExpiresAt)
	}
}
