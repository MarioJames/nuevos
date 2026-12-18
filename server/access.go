package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Range is how far a permission reaches.
type Range int

const (
	Nothing Range = iota
	Own           // only what the person created
	All
)

func (r Range) String() string { return [...]string{"none", "own", "all"}[r] }

func (r Range) MarshalText() ([]byte, error) { return []byte(r.String()), nil }

func (r *Range) UnmarshalText(b []byte) error {
	for _, v := range []Range{Nothing, Own, All} {
		if v.String() == string(b) {
			*r = v
			return nil
		}
	}
	return fmt.Errorf("%q is not none, own or all", b)
}

// Grants maps a permission such as "knowledge:write" to its range. "*:write"
// stands for every module, so a new module fits into the existing roles.
type Grants map[string]Range

// Can gives the range of one permission. A grant for the permission itself
// wins over the wildcard grant for its verb, so one module can be narrower
// than the rest: a member reads everything, but only their own usage.
func (g Grants) Can(permission string) Range {
	if r, ok := g[permission]; ok {
		return r
	}
	_, verb, _ := strings.Cut(permission, ":")
	return g["*:"+verb]
}

// verbs are all there is. read: see it. write: create and change content.
// manage: settings, keys and members.
var verbs = []string{"read", "write", "manage"}

var everything = Grants{"*:read": All, "*:write": All, "*:manage": All}

// Identity is for whom something is done. It can be stored with work that goes
// on after the request, so that the rights are looked up again when it runs.
type Identity struct {
	Tenant  string `json:"tenant"`
	Subject string `json:"subject,omitempty"` // a person; empty for a trusted backend
	Limit   Grants `json:"limit,omitempty"`   // a key may do less than its owner, never more
}

// Intersect keeps what both allow.
func Intersect(a, b Grants) Grants {
	out := Grants{}
	for _, g := range []Grants{a, b} {
		for p := range g {
			if r := min(a.Can(p), b.Can(p)); r > Nothing {
				out[p] = r
			}
		}
	}
	return out
}

// SignIn recognises people by something other than the service key, such as the
// cookie of a browser. It returns nil when the request carries nothing of it.
type SignIn interface {
	Identify(*http.Request) (*Identity, error)
}

// Tokens recognises the tokens that nuevos hands to the plugins of a workspace,
// so that their services can call back for the person they work for. The
// module plugins implements it. PluginToken returns nil when the request
// carries no such token, and an error when it carries one that does not count.
type Tokens interface {
	PluginToken(*http.Request) (*Identity, error)
}

// AppHeader names the app that a page sends a request for. The page sets it, not
// the app: an app runs in a sandbox and cannot send requests of its own.
const AppHeader = "X-Nuevos-App"

// Apps knows what an app was allowed when it was installed. A request for an app
// can do no more than that, and no more than the person in front of it.
type Apps interface {
	AppGrants(ctx context.Context, tenant, app string) (Grants, error)
}

// Access knows what a person may do in a tenant. The access module implements
// it. Another module can, for companies that keep roles elsewhere.
type Access interface {
	Grants(ctx context.Context, tenant, subject string) (Grants, error)
	// Name is how the person is called.
	Name(ctx context.Context, subject string) (string, error)
}

// Rights are the current rights of an identity.
type Rights struct {
	Identity
	grants Grants
}

func (r *Rights) Can(permission string) Range {
	have := r.grants.Can(permission)
	if r.Limit != nil {
		have = min(have, r.Limit.Can(permission))
	}
	return have
}

// Allow decides about one operation. owner is empty when everything may be
// touched, and otherwise the only person whose things may be. An operation that
// cannot tell them apart (owned is false) is refused in that case.
func (r *Rights) Allow(permission string, owned bool) (owner string, ok bool) {
	switch r.Can(permission) {
	case All:
		return "", true
	case Own:
		return r.Subject, owned && r.Subject != ""
	}
	return "", false
}

// Rights looks up what an identity may do now.
func (s *Server) Rights(ctx context.Context, id Identity) (*Rights, error) {
	if id.Subject == "" {
		return &Rights{id, everything}, nil
	}
	if s.Access == nil {
		return nil, Fail(403, "forbidden", "people cannot sign in: the access module is off")
	}
	g, err := s.Access.Grants(ctx, id.Tenant, id.Subject)
	return &Rights{id, g}, err
}

// Backend accepts the service key. It belongs to a trusted backend, which names
// the tenant and may name the person it acts for.
func Backend(key string) Authenticator {
	want := sha256.Sum256([]byte(key))
	return func(r *http.Request) (*Identity, error) {
		if r.Header.Get("Authorization") == "" {
			return nil, nil
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if sum := sha256.Sum256([]byte(token)); !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			return nil, Fail(401, "unauthorized", "missing or wrong API key")
		}
		id := &Identity{Tenant: r.Header.Get("X-Tenant-ID"), Subject: r.Header.Get("X-Subject-ID")}
		if id.Tenant == "" || len(id.Tenant) > 200 || len(id.Subject) > 200 {
			return nil, Invalid("X-Tenant-ID is required, and X-Tenant-ID and X-Subject-ID may have at most 200 characters")
		}
		if limit := r.Header.Get("X-Limit"); limit != "" {
			if err := json.Unmarshal([]byte(limit), &id.Limit); err != nil {
				return nil, Invalid("X-Limit: " + err.Error())
			}
		}
		return id, nil
	}
}
