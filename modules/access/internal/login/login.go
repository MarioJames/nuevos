// Package login signs people in through an OpenID Connect provider and keeps
// their browser sessions.
package login

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/access/internal/people"
	"github.com/MarioJames/nuevos/server"
)

const sessionLife = 30 * 24 * time.Hour

// client talks to the sign-in service. One that hangs must not hold requests.
var client = &http.Client{Timeout: 10 * time.Second}

type Service struct {
	DB       *pgxpool.Pool
	People   *people.Service
	Issuer   string
	ClientID string
	Secret   string
	URL      string // the public address of nuevos, without a trailing slash

	mu       sync.Mutex
	provider *oidc.Provider
}

func (s *Service) secure() bool { return strings.HasPrefix(s.URL, "https://") }

func (s *Service) sessionName() string {
	if s.secure() {
		return "__Host-nuevos"
	}
	return "nuevos"
}

func (s *Service) loginName() string {
	if s.secure() {
		return "__Host-nuevos-login"
	}
	return "nuevos-login"
}

// discover finds the sign-in service on first use and keeps it. A failed
// try is not kept, so the next sign-in tries again. The context outlives the
// request: the provider keeps it for refreshing its keys.
func (s *Service) discover() (*oidc.Provider, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.provider != nil {
		return s.provider, nil
	}
	p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), client), s.Issuer)
	if err != nil {
		return nil, err
	}
	s.provider = p
	return p, nil
}

func (s *Service) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     s.ClientID,
		ClientSecret: s.Secret,
		RedirectURL:  s.URL + "/v1/access/callback",
		Endpoint:     p.Endpoint(),
		Scopes:       []string{oidc.ScopeOpenID, oidc.ScopeProfile, oidc.ScopeEmail},
	}
}

// Routes adds the browser sign-in below /v1/access.
func (s *Service) Routes(api *server.Group) {
	api.Public("GET /login", s.login)
	api.Public("GET /callback", s.callback)
	api.Public("POST /logout", s.logout)
}

type flow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	To       string `json:"to"`
}

func (s *Service) cookie(name, value string, life time.Duration) *http.Cookie {
	return &http.Cookie{
		Name: name, Value: value, Path: "/",
		MaxAge: int(life.Seconds()), Expires: time.Now().Add(life),
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteLaxMode,
	}
}

func (s *Service) clear(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/",
		MaxAge: -1, Expires: time.Unix(0, 0),
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteLaxMode,
	})
}

// fail answers in plain text. The caller passes what happened; details go to
// the log only, and never a code, a token or a cookie.
func fail(w http.ResponseWriter, r *http.Request, status int, message string, err error) {
	slog.ErrorContext(r.Context(), "sign-in failed", "status", status, "error", err)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, "%s Please open /v1/access/login again.\n", message)
}

// returnTo accepts only a path on this site.
func returnTo(to string) string {
	if to == "" || to[0] != '/' {
		return "/"
	}
	if len(to) > 1 && (to[1] == '/' || to[1] == '\\') {
		return "/"
	}
	for _, c := range to {
		if unicode.IsControl(c) {
			return "/"
		}
	}
	return to
}

func (s *Service) login(w http.ResponseWriter, r *http.Request) {
	p, err := s.discover()
	if err != nil {
		fail(w, r, http.StatusBadGateway, "The sign-in service could not be reached.", err)
		return
	}
	f := flow{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), To: returnTo(r.URL.Query().Get("to"))}
	b, _ := json.Marshal(f)
	http.SetCookie(w, s.cookie(s.loginName(), base64.RawURLEncoding.EncodeToString(b), 10*time.Minute))
	url := s.oauth(p).AuthCodeURL(f.State, oauth2.S256ChallengeOption(f.Verifier), oidc.Nonce(f.Nonce))
	http.Redirect(w, r, url, http.StatusFound)
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	// The sign-in attempt is over, whatever happens next.
	s.clear(w, s.loginName())
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail(w, r, http.StatusBadRequest, "The sign-in service reported an error.", fmt.Errorf("provider error %q", e))
		return
	}
	c, err := r.Cookie(s.loginName())
	if err != nil {
		fail(w, r, http.StatusBadRequest, "The sign-in state was missing.", err)
		return
	}
	b, err := base64.RawURLEncoding.DecodeString(c.Value)
	var f flow
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		fail(w, r, http.StatusBadRequest, "The sign-in state was not understood.", err)
		return
	}
	if f.State == "" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.State)) != 1 {
		fail(w, r, http.StatusBadRequest, "The sign-in state was missing or wrong.", errors.New("state does not match"))
		return
	}
	code := q.Get("code")
	if code == "" {
		fail(w, r, http.StatusBadRequest, "The sign-in code was missing.", errors.New("no code"))
		return
	}
	p, err := s.discover()
	if err != nil {
		fail(w, r, http.StatusBadGateway, "The sign-in service could not be reached.", err)
		return
	}
	token, err := s.oauth(p).Exchange(oidc.ClientContext(r.Context(), client), code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		status, message := http.StatusBadRequest, "The sign-in code was not accepted by the sign-in service."
		var re *oauth2.RetrieveError
		var ue *url.Error
		switch {
		case errors.As(err, &re) && re.Response != nil && re.Response.StatusCode >= 500:
			status, message = http.StatusBadGateway, "The sign-in service is unavailable."
		case errors.As(err, &ue):
			status, message = http.StatusBadGateway, "The sign-in service could not be reached."
		}
		fail(w, r, status, message, err)
		return
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		fail(w, r, http.StatusBadRequest, "The sign-in service sent no identity token.", errors.New("no id_token"))
		return
	}
	id, err := p.Verifier(&oidc.Config{ClientID: s.ClientID}).Verify(r.Context(), raw)
	if err != nil {
		status, message := http.StatusBadRequest, "The sign-in service sent a token that is not valid."
		if strings.Contains(err.Error(), "fetching keys") {
			status, message = http.StatusBadGateway, "The sign-in service is unavailable."
		}
		fail(w, r, status, message, err)
		return
	}
	if id.Subject == "" || f.Nonce == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(f.Nonce)) != 1 {
		fail(w, r, http.StatusBadRequest, "The sign-in token did not belong to this browser.", errors.New("nonce does not match"))
		return
	}
	var claims struct {
		Name     string `json:"name"`
		Username string `json:"preferred_username"`
		Email    string `json:"email"`
	}
	if err := id.Claims(&claims); err != nil {
		fail(w, r, http.StatusBadRequest, "The sign-in service sent a token that is not valid.", err)
		return
	}
	name := claims.Name
	if name == "" {
		name = claims.Username
	}
	if name == "" {
		name = claims.Email
	}
	if name == "" {
		name = id.Subject
	}
	who, err := s.People.SignIn(r.Context(), people.Person{Issuer: id.Issuer, ExternalID: id.Subject, Name: name, Email: claims.Email})
	if err != nil {
		fail(w, r, http.StatusInternalServerError, "Signing in did not work.", err)
		return
	}
	value := rand.Text()
	hash := sha256.Sum256([]byte(value))
	if _, err := s.DB.Exec(r.Context(), `INSERT INTO access.sessions (hash, tenant, subject, expires_at) VALUES ($1, $2, $3, $4)`,
		hash[:], who.Tenant, who.Subject, time.Now().Add(sessionLife)); err != nil {
		fail(w, r, http.StatusInternalServerError, "Signing in did not work.", err)
		return
	}
	http.SetCookie(w, s.cookie(s.sessionName(), value, sessionLife))
	http.Redirect(w, r, returnTo(f.To), http.StatusSeeOther)
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	s.clear(w, s.sessionName())
	if c, err := r.Cookie(s.sessionName()); err == nil && c.Value != "" {
		hash := sha256.Sum256([]byte(c.Value))
		if _, err := s.DB.Exec(r.Context(), `DELETE FROM access.sessions WHERE hash = $1`, hash[:]); err != nil {
			fail(w, r, http.StatusInternalServerError, "Signing out did not work.", err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// Identify implements server.SignIn. The tenant comes from the session; a
// browser cannot choose one.
func (s *Service) Identify(r *http.Request) (*server.Identity, error) {
	c, err := r.Cookie(s.sessionName())
	if err != nil || c.Value == "" {
		return nil, nil
	}
	hash := sha256.Sum256([]byte(c.Value))
	var id server.Identity
	err = s.DB.QueryRow(r.Context(), `SELECT tenant, subject FROM access.sessions WHERE hash = $1 AND expires_at > now()`, hash[:]).Scan(&id.Tenant, &id.Subject)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// Cleanup deletes expired sessions.
func (s *Service) Cleanup(ctx context.Context, _ module.Task) (module.Save, error) {
	_, err := s.DB.Exec(ctx, `DELETE FROM access.sessions WHERE expires_at <= now()`)
	return nil, err
}
