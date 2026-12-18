package connect

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/MarioJames/nuevos/platform/public"
	"github.com/MarioJames/nuevos/server"
)

// Where the interface receives a sign-in. See plugins/ui/ui.json.
const callback = "/plugins/callback"

const loginTime = 10 * time.Minute

// access is how a person gets in: a key, or a sign-in. It is kept as a secret.
type access struct {
	Key    string        `json:"key,omitempty"`
	Token  *oauth2.Token `json:"token,omitempty"`
	Client client        `json:"client"`
}

// client is how we are known to an authorization server.
type client struct {
	ID       string           `json:"id"`
	Secret   string           `json:"secret,omitempty"`
	Style    oauth2.AuthStyle `json:"style"`
	TokenURL string           `json:"token_url"`
}

// pending is a sign-in that has begun.
type pending struct {
	State    string    `json:"state"`
	Verifier string    `json:"verifier"`
	ReturnTo string    `json:"return_to"`
	Resource string    `json:"resource"`
	Issuer   string    `json:"issuer"`
	Until    time.Time `json:"until"`
	Client   client    `json:"client"`
}

// flow is what a server says about signing in.
type flow struct {
	*oauthex.AuthServerMeta
	resource string
	scopes   []string
}

var errNoLogin = errors.New("the service offers no sign-in that works here")

func (s *Service) client() *http.Client {
	return &http.Client{Transport: public.Transport(s.Allow), Timeout: 15 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != via[0].URL.Scheme {
			return errors.New("too many redirects")
		}
		return nil
	}}
}

// discover follows the MCP specification: the server names its authorization
// server, and that one says where people sign in.
func (s *Service) discover(ctx context.Context, e endpoint, refused []string) (*flow, error) {
	c := s.client()
	defer c.CloseIdleConnections()
	challenges, _ := oauthex.ParseWWWAuthenticate(refused)
	f := &flow{resource: e.url}
	at := ""
	for _, ch := range challenges {
		if ch.Scheme == "bearer" {
			at, f.scopes = ch.Params["resource_metadata"], strings.Fields(ch.Params["scope"])
		}
	}
	u, err := url.Parse(e.url)
	if err != nil {
		return nil, err
	}
	root := u.Scheme + "://" + u.Host
	issuer := root // the way of the first version of the specification
	for _, try := range [][2]string{{at, e.url}, {root + "/.well-known/oauth-protected-resource" + u.Path, e.url}, {root + "/.well-known/oauth-protected-resource", root}} {
		if try[0] == "" {
			continue
		}
		m, err := oauthex.GetProtectedResourceMetadata(ctx, try[0], try[1], c)
		if err != nil || m == nil || len(m.AuthorizationServers) == 0 {
			continue
		}
		issuer, f.resource = m.AuthorizationServers[0], m.Resource
		if len(f.scopes) == 0 {
			f.scopes = m.ScopesSupported
		}
		break
	}
	if f.AuthServerMeta, err = auth.GetAuthServerMetadata(ctx, issuer, c); err != nil {
		return nil, err
	}
	if m := f.AuthServerMeta; m == nil || m.AuthorizationEndpoint == "" || m.TokenEndpoint == "" || m.RegistrationEndpoint == "" || !slices.Contains(m.CodeChallengeMethodsSupported, "S256") {
		return nil, errNoLogin
	}
	if slices.Contains(f.ScopesSupported, "offline_access") && !slices.Contains(f.scopes, "offline_access") {
		f.scopes = append(slices.Clone(f.scopes), "offline_access")
	}
	return f, nil
}

// begin asks the server what it wants, makes us known there and returns the
// address where the person signs in.
func (s *Service) begin(ctx context.Context, t target, returnTo string) (Login, error) {
	back, err := url.Parse(returnTo)
	if err != nil || back.Scheme != "https" && back.Scheme != "http" || back.Host == "" || back.Path != callback || back.RawQuery != "" || back.Fragment != "" || back.User != nil {
		return Login{}, server.Invalid("return_to must be the page " + callback + " of the interface")
	}
	e, missing, err := s.fill(ctx, t)
	if err != nil {
		return Login{}, err
	}
	if len(missing) > 0 {
		return Login{}, server.Conflict("fill in what the service needs first")
	}
	// Without the old sign-in, so that the server says what it wants.
	probe := &http.Client{Transport: &transport{base: public.Transport(s.Allow), headers: e.headers, origin: origin(e.url), mint: s.mintFor(t, e)}, Timeout: 15 * time.Second, CheckRedirect: stay}
	defer probe.CloseIdleConnections()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		return Login{}, server.Invalid("the address of the service is not valid")
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := probe.Do(r)
	if err != nil {
		return Login{}, server.Fail(502, "service_unavailable", e.words(err))
	}
	_ = resp.Body.Close()
	f, err := s.discover(ctx, e, resp.Header.Values("WWW-Authenticate"))
	if err != nil {
		return Login{}, server.Fail(502, "service_unavailable", e.words(err))
	}
	c := s.client()
	defer c.CloseIdleConnections()
	method := "none"
	if all := f.TokenEndpointAuthMethodsSupported; len(all) > 0 && !slices.Contains(all, method) {
		if method = "client_secret_basic"; slices.Contains(all, "client_secret_post") {
			method = "client_secret_post"
		}
	}
	kind := "web"
	if h := back.Hostname(); h == "localhost" || h == "127.0.0.1" {
		kind = "native" // others may not use http
	}
	known, err := oauthex.RegisterClient(ctx, f.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
		ClientName: "nuevos", RedirectURIs: []string{returnTo}, TokenEndpointAuthMethod: method,
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"}, ApplicationType: kind, Scope: strings.Join(f.scopes, " "),
	}, c)
	if err != nil {
		return Login{}, server.Fail(502, "service_unavailable", e.words(err))
	}
	style := oauth2.AuthStyleInParams // also for "none"
	if m := known.TokenEndpointAuthMethod; known.ClientSecret != "" && (m == "" || m == "client_secret_basic") {
		style = oauth2.AuthStyleInHeader
	}
	state, _ := json.Marshal([]string{t.who.plugin, t.who.server, rand.Text()})
	p := pending{State: base64.RawURLEncoding.EncodeToString(state), Verifier: oauth2.GenerateVerifier(), ReturnTo: returnTo,
		Resource: f.resource, Issuer: f.Issuer, Until: time.Now().Add(loginTime),
		Client: client{ID: known.ClientID, Secret: known.ClientSecret, Style: style, TokenURL: f.TokenEndpoint}}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Forget finds the secret through the row. An old connection stays as it is.
		if _, err := tx.Exec(ctx, `INSERT INTO plugins.connections (tenant, plugin, server, subject, status) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, append(t.args(), needLogin)...); err != nil {
			return err
		}
		return s.write(ctx, tx, t.tenant, t.secret("login"), p)
	})
	if err != nil {
		return Login{}, err
	}
	config := oauth2.Config{ClientID: p.Client.ID, RedirectURL: returnTo, Scopes: f.scopes, Endpoint: oauth2.Endpoint{AuthURL: f.AuthorizationEndpoint}}
	return Login{config.AuthCodeURL(p.State, oauth2.S256ChallengeOption(p.Verifier), oauth2.SetAuthURLParam("resource", f.resource))}, nil
}

func origin(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// finish takes what the person brings back from the sign-in. It must be the same
// person who began it: otherwise somebody could connect their account to mine.
func (s *Service) finish(ctx context.Context, tenant, subject, state, code, issuer string) (Connection, error) {
	bad := server.Fail(400, "bad_state", "this sign-in was not started here, or too long ago")
	var parts []string
	raw, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil || json.Unmarshal(raw, &parts) != nil || len(parts) != 3 {
		return Connection{}, bad
	}
	t, err := s.find(ctx, tenant, subject, parts[0], parts[1])
	if err != nil {
		return Connection{}, err
	}
	var p pending
	if err := s.read(ctx, tenant, t.secret("login"), &p); err != nil {
		return Connection{}, err
	}
	if subtle.ConstantTimeCompare([]byte(p.State), []byte(state)) != 1 || time.Now().After(p.Until) || issuer != "" && issuer != p.Issuer {
		return Connection{}, bad
	}
	c := s.client()
	defer c.CloseIdleConnections()
	token, err := p.Client.config(p.ReturnTo).Exchange(context.WithValue(ctx, oauth2.HTTPClient, c), code,
		oauth2.VerifierOption(p.Verifier), oauth2.SetAuthURLParam("resource", p.Resource))
	if err != nil {
		return Connection{}, server.Fail(502, "service_unavailable", "the service did not accept the sign-in: "+reason(err))
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		return errors.Join(s.write(ctx, tx, tenant, t.secret("access"), access{Token: token, Client: p.Client}), s.Secrets.Delete(ctx, tx, tenant, t.secret("login")))
	})
	if err != nil {
		return Connection{}, err
	}
	s.drop(t.who)
	return s.check(ctx, t)
}

func (c client) config(returnTo string) *oauth2.Config {
	return &oauth2.Config{ClientID: c.ID, ClientSecret: c.Secret, RedirectURL: returnTo, Endpoint: oauth2.Endpoint{TokenURL: c.TokenURL, AuthStyle: c.Style}}
}

// reason leaves out the body of the answer, which may repeat what was sent.
func reason(err error) string {
	if e, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		if e.ErrorCode != "" {
			return e.ErrorCode
		}
		return e.Response.Status
	}
	return "it cannot be reached"
}

// token returns the key or the access token of a person, empty when there is
// none. It is read for every request, so that a change counts at once.
func (s *Service) token(ctx context.Context, w who, old string) (string, error) {
	var a access
	if err := s.read(ctx, w.tenant, w.secret("access"), &a); err != nil {
		return "", err
	}
	if a.Key != "" || a.Token == nil {
		return a.Key, nil
	}
	if a.Token.AccessToken != old && !stale(a.Token) {
		return a.Token.AccessToken, nil
	}
	return s.renew(ctx, w, old)
}

func stale(t *oauth2.Token) bool {
	return !t.Expiry.IsZero() && time.Until(t.Expiry) < time.Minute
}

// renewing bounds how many refreshes run at once. Each holds one connection to
// the database and needs a second one, so many could wait for each other.
var renewing = make(chan struct{}, 2)

// renew gets a new access token. Many servers accept a refresh token only once,
// so all processes take turns, and whoever comes second uses the new token.
func (s *Service) renew(ctx context.Context, w who, old string) (token string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second) // a used refresh token must be replaced
	defer cancel()
	select {
	case renewing <- struct{}{}:
		defer func() { <-renewing }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		name := w.secret("access")
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "plugins/"+w.tenant+"/"+name); err != nil {
			return err
		}
		var a access
		if err := s.read(ctx, w.tenant, name, &a); err != nil {
			return err
		}
		switch {
		case a.Token == nil:
			token = a.Key
			return nil
		case a.Token.AccessToken != old && !stale(a.Token):
			token = a.Token.AccessToken
			return nil
		case a.Token.RefreshToken == "":
			token = a.Token.AccessToken // let the server decide
			return nil
		}
		c := s.client()
		defer c.CloseIdleConnections()
		fresh, err := a.Client.config("").TokenSource(context.WithValue(ctx, oauth2.HTTPClient, c), &oauth2.Token{RefreshToken: a.Token.RefreshToken}).Token()
		if e, ok := errors.AsType[*oauth2.RetrieveError](err); ok && e.Response.StatusCode < 500 {
			slog.Info("sign-in at a service has ended", "tenant", w.tenant, "plugin", w.plugin, "server", w.server, "reason", reason(err))
			token, a.Token = "", nil
			return s.write(ctx, tx, w.tenant, name, a)
		}
		if err != nil {
			return errors.New("the sign-in could not be renewed: " + reason(err))
		}
		token, a.Token = fresh.AccessToken, fresh
		return s.write(ctx, tx, w.tenant, name, a)
	})
	return token, err
}
