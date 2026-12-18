// Package token signs the tokens that nuevos hands to the plugins of a
// workspace, and recognises them again.
//
// A plugin token says who a plugin works for at this moment. The service or the
// page of the plugin gets it from nuevos, checks the signature with the public
// keys at GET /v1/plugins/keys, and so knows the person. The same token is a
// key to nuevos: sent back as "Authorization: Bearer <token>" it lets the
// service call /v1 for that person, with no more than the plugin was allowed
// and no more than the person may do. It lives for five minutes.
//
// See docs/plugins.md for what a plugin has to check.
package token

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

const (
	// Header carries the token in the requests of nuevos to a server of a plugin.
	Header = "X-Nuevos-Token"
	// Life is how long a token counts.
	Life = 5 * time.Minute
	// Type is the "typ" of the JWT header. Nothing else is taken for a plugin token.
	Type = "nuevos-plugin+jwt"
)

const keyName = "token-key"

// ErrOff says that no token can be made: platform.url is not set, or the work
// is done for a backend and not for a person.
var ErrOff = errors.New("plugin tokens are off: platform.url is not set, or there is no person")

// Plugins is what tokens have to know about the plugins of a workspace.
type Plugins interface {
	// Allowed returns what the plugin may do in the workspace now: what it asks
	// for, as far as somebody agreed to it. Empty, and no error, when it asks for
	// nothing or nobody has agreed yet. A *server.Error with status 403 when the
	// plugin is not installed there or is switched off.
	Allowed(ctx context.Context, tenant, plugin string) (server.Grants, error)
	// Page returns the address of the page of the plugin, "" when it has none.
	Page(ctx context.Context, tenant, plugin string) (string, error)
}

// Claims is the payload of a token.
type Claims struct {
	Issuer      string        `json:"iss"` // Service.URL
	Audience    string        `json:"aud"` // the origin that the token was handed to
	Subject     string        `json:"sub"` // the person in nuevos
	Name        string        `json:"name,omitempty"`
	Email       string        `json:"email,omitempty"`
	IDP         *IDP          `json:"idp,omitempty"` // the person at the sign-in service of the company
	Workspace   string        `json:"workspace"`
	Plugin      string        `json:"plugin"`
	Permissions server.Grants `json:"permissions"` // what the token may do in nuevos, never nil
	IssuedAt    int64         `json:"iat"`
	Expires     int64         `json:"exp"`
	ID          string        `json:"jti"`
}

type IDP struct {
	Issuer  string `json:"iss"`
	Subject string `json:"sub"`
}

type Service struct {
	DB      *pgxpool.Pool
	Secrets module.Secrets
	Offers  *module.Offers // for module.People
	URL     string         // module.Deps.URL, the issuer
	Plugins Plugins

	mu  sync.Mutex
	key *signingKey
	now func() time.Time
}

type signingKey struct {
	kid    string
	pub    *ecdsa.PublicKey
	public jose.JSONWebKey
	signer jose.Signer
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// loadKey reads the key of the deployment, or makes it on first use. The
// advisory lock makes every instance of the deployment end up with the same.
func (s *Service) loadKey(ctx context.Context) (*signingKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		return s.key, nil
	}
	var secret server.Secret
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(46011)`); err != nil {
			return err
		}
		got, err := s.Secrets.Get(ctx, "", keyName)
		if errors.Is(err, module.ErrNoSecret) {
			priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				return err
			}
			jwk := &jose.JSONWebKey{Key: priv, Algorithm: "ES256", Use: "sig"}
			thumb, err := (&jose.JSONWebKey{Key: &priv.PublicKey}).Thumbprint(crypto.SHA256)
			if err != nil {
				return err
			}
			jwk.KeyID = base64.RawURLEncoding.EncodeToString(thumb)
			b, err := json.Marshal(jwk)
			if err != nil {
				return err
			}
			secret = server.NewSecret(string(b))
			return s.Secrets.Put(ctx, tx, "", keyName, secret)
		}
		if err != nil {
			return err
		}
		secret = got
		return nil
	})
	if err != nil {
		return nil, err
	}
	var jwk jose.JSONWebKey
	if err := json.Unmarshal([]byte(secret.Reveal()), &jwk); err != nil {
		return nil, err
	}
	priv, ok := jwk.Key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("the plugin token key is not an ECDSA private key")
	}
	thumb, err := (&jose.JSONWebKey{Key: &priv.PublicKey}).Thumbprint(crypto.SHA256)
	if err != nil {
		return nil, err
	}
	kid := base64.RawURLEncoding.EncodeToString(thumb)
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: priv},
		(&jose.SignerOptions{}).WithType(jose.ContentType(Type)).WithHeader(jose.HeaderKey("kid"), kid),
	)
	if err != nil {
		return nil, err
	}
	k := &signingKey{
		kid:    kid,
		pub:    &priv.PublicKey,
		public: jose.JSONWebKey{Key: &priv.PublicKey, KeyID: kid, Algorithm: "ES256", Use: "sig"},
		signer: signer,
	}
	s.key = k
	return k, nil
}

// Mint makes a token for the person, to be handed to audience: the origin of a
// server or of the page of the plugin, as Origin returns it. Without write the
// token holds only the read permissions of the plugin. ErrOff when no token can
// be made; the *server.Error of Plugins.Allowed when the plugin is not in use.
func (s *Service) Mint(ctx context.Context, tenant, subject, plugin, audience string, write bool) (token string, expires time.Time, err error) {
	if s.URL == "" || subject == "" {
		return "", time.Time{}, ErrOff
	}
	grants, err := s.Plugins.Allowed(ctx, tenant, plugin)
	if err != nil {
		return "", time.Time{}, err
	}
	permissions := server.Grants{}
	for permission, r := range grants {
		_, verb, _ := strings.Cut(permission, ":")
		if write || verb == "read" {
			permissions[permission] = r
		}
	}
	k, err := s.loadKey(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.clock()
	expires = now.Add(Life)
	claims := Claims{
		Issuer:      s.URL,
		Audience:    audience,
		Subject:     subject,
		Workspace:   tenant,
		Plugin:      plugin,
		Permissions: permissions,
		IssuedAt:    now.Unix(),
		Expires:     expires.Unix(),
		ID:          "t_" + strings.ToLower(rand.Text()),
	}
	if s.Offers != nil {
		if people, ok := module.Find[module.People](s.Offers); ok {
			p, err := people.Person(ctx, subject)
			if err != nil {
				return "", time.Time{}, err
			}
			if p != (module.Person{}) {
				claims.Name = p.Name
				claims.Email = p.Email
				if p.Issuer != "" && p.ExternalID != "" {
					claims.IDP = &IDP{Issuer: p.Issuer, Subject: p.ExternalID}
				}
			}
		}
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	jws, err := k.signer.Sign(payload)
	if err != nil {
		return "", time.Time{}, err
	}
	token, err = jws.CompactSerialize()
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// PluginToken implements server.Tokens.
func (s *Service) PluginToken(r *http.Request) (*server.Identity, error) {
	auth := r.Header.Get("Authorization")
	raw, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		return nil, nil
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, nil
	}
	for _, part := range parts {
		if part == "" {
			return nil, nil
		}
		if _, err := base64.RawURLEncoding.DecodeString(part); err != nil {
			return nil, nil
		}
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, nil
	}
	var header struct {
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil || header.Typ != Type {
		return nil, nil
	}

	invalid := server.Fail(401, "unauthorized", "the plugin token is not valid")
	jws, err := jose.ParseSignedCompact(raw, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		return nil, invalid
	}
	k, err := s.loadKey(r.Context())
	if err != nil {
		return nil, err
	}
	payload, err := jws.Verify(k.pub)
	if err != nil {
		return nil, invalid
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, invalid
	}
	if claims.Expires <= s.clock().Unix() {
		return nil, server.Fail(401, "unauthorized", "the plugin token has expired")
	}
	if s.URL == "" || claims.Issuer != s.URL ||
		claims.Subject == "" || claims.Workspace == "" || claims.Plugin == "" {
		return nil, invalid
	}
	now, err := s.Plugins.Allowed(r.Context(), claims.Workspace, claims.Plugin)
	if err != nil {
		return nil, err
	}
	return &server.Identity{
		Tenant:  claims.Workspace,
		Subject: claims.Subject,
		Limit:   server.Intersect(claims.Permissions, now),
	}, nil
}

// Routes adds GET /keys, the public keys as a JWK set, and POST /tokens, which
// gives a person the token for the page of a plugin.
func (s *Service) Routes(api *server.Group) {
	api.Public("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		k, err := s.loadKey(r.Context())
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{k.public}})
	})
	server.Handle(api, "POST /tokens", "read", func(ctx context.Context, me *server.Caller, in *mintInput) (mintOutput, error) {
		page, err := s.Plugins.Page(ctx, me.Tenant, in.Body.Plugin)
		if err != nil {
			return mintOutput{}, err
		}
		if page == "" {
			return mintOutput{}, server.NotFound("page")
		}
		token, expires, err := s.Mint(ctx, me.Tenant, me.Subject, in.Body.Plugin, Origin(page), false)
		if errors.Is(err, ErrOff) {
			return mintOutput{}, server.Fail(409, "tokens_off", "plugin tokens are off: set platform.url")
		}
		if err != nil {
			return mintOutput{}, err
		}
		return mintOutput{Token: token, ExpiresAt: expires}, nil
	})
}

type mintInput struct {
	Body struct {
		Plugin string `json:"plugin" minLength:"1" maxLength:"200"`
	}
}

type mintOutput struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Origin returns "scheme://host[:port]" of an address, "" when it has none.
func Origin(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
