// Package connect connects people to the remote servers of their plugins and
// offers the tools there to agents. Everybody signs in for themselves.
package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/platform/mcp"
	"github.com/MarioJames/nuevos/server"
)

const (
	isNew     = "new"
	needValue = "values"
	needLogin = "login"
	needKey   = "key"
	connected = "connected"
	failed    = "failed"
)

// Connection is one person's connection to one server of a plugin.
type Connection struct {
	Plugin string `json:"plugin"`
	Server string `json:"server"`
	// new: nobody has tried yet. values: something has to be filled in first.
	// login: the person has to sign in there. key: it wants an access key.
	Status    string    `json:"status" enum:"new,values,login,key,connected,failed"`
	Error     string    `json:"error" doc:"why it failed, in the words of the server"`
	Tools     []Tool    `json:"tools" nullable:"false"`
	CheckedAt time.Time `json:"checked_at"`
}

type Tool struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Changes     bool   `json:"changes" doc:"it may change something there"`
}

type Service struct {
	DB      *pgxpool.Pool
	Secrets module.Secrets
	Allow   []netip.Prefix // see package public
	// Plugins returns what a workspace can use right now.
	Plugins func(ctx context.Context, tenant string) ([]pack.Installed, error)
	// Tokens makes the plugin token for a server that asks for it. See package token.
	Tokens Minter

	mu   sync.Mutex
	open map[who]*live
}

// Minter is token.Service.Mint.
type Minter interface {
	Mint(ctx context.Context, tenant, subject, plugin, audience string, write bool) (token string, expires time.Time, err error)
}

// who is one person at one server.
type who struct{ tenant, plugin, server, subject string }

func (w who) args() []any { return []any{w.tenant, w.plugin, w.server, w.subject} }

// Names of secrets. The parts are escaped, so that none can look like another.
func (w who) secret(kind string) string {
	return kind + "/" + url.PathEscape(w.plugin) + "/" + url.PathEscape(w.server) + "/" + url.PathEscape(w.subject)
}
func valuesOf(plugin, subject string) string {
	return "values/" + url.PathEscape(plugin) + "/" + url.PathEscape(subject)
}

// target is a server that a person wants to use.
type target struct {
	who
	plugin pack.Installed
	server pack.Server
}

func (s *Service) find(ctx context.Context, tenant, subject, plugin, name string) (target, error) {
	all, err := s.Plugins(ctx, tenant)
	if err != nil {
		return target{}, err
	}
	for _, p := range all {
		for _, v := range p.Servers {
			if p.Name == plugin && v.Name == name {
				return target{who{tenant, plugin, name, subject}, p, v}, nil
			}
		}
	}
	return target{}, server.NotFound("service")
}

// row is what the table keeps of a connection. The tools stay when the person
// has to sign in again, so that an agent can be told what is missing.
type row struct {
	Plugin, Server, Status, Error string
	Tools                         []mcp.Tool
	CheckedAt                     time.Time
}

func (s *Service) rows(ctx context.Context, tenant, subject string) (map[who]row, error) {
	q, _ := s.DB.Query(ctx, `SELECT plugin, server, status, error, tools, checked_at FROM plugins.connections WHERE tenant = $1 AND subject = $2`, tenant, subject)
	all, err := pgx.CollectRows(q, pgx.RowToStructByPos[row])
	out := map[who]row{}
	for _, r := range all {
		out[who{tenant, r.Plugin, r.Server, subject}] = r
	}
	return out, err
}

type execer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// save stores the outcome. tools is nil when they are not known: then the old
// ones stay.
func (s *Service) save(ctx context.Context, db execer, w who, status, problem string, tools []mcp.Tool) (Connection, error) {
	var list any
	if tools != nil {
		list = tools
	}
	r := row{Plugin: w.plugin, Server: w.server, Status: status, Error: problem}
	err := db.QueryRow(ctx, `
		INSERT INTO plugins.connections AS c (tenant, plugin, server, subject, status, error, tools)
		VALUES ($1, $2, $3, $4, $5, $6, coalesce($7::jsonb, '[]'))
		ON CONFLICT (tenant, plugin, server, subject) DO UPDATE SET status = EXCLUDED.status, error = EXCLUDED.error,
			tools = coalesce($7::jsonb, c.tools), checked_at = now()
		RETURNING tools, checked_at`, append(w.args(), status, problem, list)...).Scan(&r.Tools, &r.CheckedAt)
	return r.connection(), err
}

func (r row) connection() Connection {
	c := Connection{Plugin: r.Plugin, Server: r.Server, Status: r.Status, Error: r.Error, Tools: []Tool{}, CheckedAt: r.CheckedAt}
	for _, t := range r.Tools {
		c.Tools = append(c.Tools, Tool{t.Name, t.Title, t.Description, !t.ReadOnly})
	}
	return c
}

func (s *Service) list(ctx context.Context, tenant, subject string) (server.List[Connection], error) {
	out := server.List[Connection]{Items: []Connection{}}
	plugins, err := s.Plugins(ctx, tenant)
	if err != nil {
		return out, err
	}
	have, err := s.rows(ctx, tenant, subject)
	if err != nil {
		return out, err
	}
	for _, p := range plugins {
		for _, v := range p.Servers {
			r, ok := have[who{tenant, p.Name, v.Name, subject}]
			if !ok {
				r = row{Plugin: p.Name, Server: v.Name, Status: isNew}
			}
			out.Items = append(out.Items, r.connection())
		}
	}
	out.Total = len(out.Items)
	return out, nil
}

// values returns what a person has filled in for a plugin.
func (s *Service) values(ctx context.Context, tenant, plugin, subject string) (map[string]string, error) {
	out := map[string]string{}
	return out, s.read(ctx, tenant, valuesOf(plugin, subject), &out)
}

// read fills v from a secret. It stays empty when there is none.
func (s *Service) read(ctx context.Context, tenant, name string, v any) error {
	secret, err := s.Secrets.Get(ctx, tenant, name)
	if errors.Is(err, module.ErrNoSecret) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(secret.Reveal()), v)
}

func (s *Service) write(ctx context.Context, tx pgx.Tx, tenant, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Secrets.Put(ctx, tx, tenant, name, server.NewSecret(string(b)))
}

func (s *Service) putValues(ctx context.Context, tenant, plugin, subject string, in map[string]server.Secret) (Saved, error) {
	saved := Saved{Keys: []string{}}
	all, err := s.Plugins(ctx, tenant)
	if err != nil {
		return saved, err
	}
	i := slices.IndexFunc(all, func(p pack.Installed) bool { return p.Name == plugin })
	if i < 0 {
		return saved, server.NotFound("plugin")
	}
	for k := range in {
		if !slices.ContainsFunc(all[i].Values, func(v pack.Value) bool { return v.Key == k }) {
			return saved, server.Invalid(fmt.Sprintf("the plugin asks for no value %q", k))
		}
	}
	have, err := s.values(ctx, tenant, plugin, subject)
	if err != nil {
		return saved, err
	}
	for k, v := range in {
		have[k] = v.Reveal()
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// The rows also tell Forget whose secrets there are.
		for _, v := range all[i].Servers {
			if _, err := s.save(ctx, tx, who{tenant, plugin, v.Name, subject}, isNew, "", nil); err != nil {
				return err
			}
		}
		return s.write(ctx, tx, tenant, valuesOf(plugin, subject), have)
	})
	for _, v := range all[i].Servers {
		s.drop(who{tenant, plugin, v.Name, subject})
	}
	saved.Keys = slices.Sorted(maps.Keys(have))
	return saved, err
}

// endpoint is where requests go, with everything filled in.
type endpoint struct {
	url     string
	headers map[string]string
	hidden  []string // must not appear in an error
}

var placeholder = regexp.MustCompile(`\$\{([^}]+)\}`)

// fill returns the endpoint, or the required values that are missing.
func (s *Service) fill(ctx context.Context, t target) (endpoint, []string, error) {
	mine, err := s.values(ctx, t.tenant, t.plugin.Name, t.subject)
	if err != nil {
		return endpoint{}, nil, err
	}
	e, missing := endpoint{headers: map[string]string{}}, []string{}
	var failed error
	value := func(key string) string {
		i := slices.IndexFunc(t.plugin.Values, func(v pack.Value) bool { return v.Key == key })
		var v pack.Value
		if i >= 0 {
			v = t.plugin.Values[i]
		}
		got := ""
		if t.plugin.Company { // saved with "nuevos secret set plugins <plugin>/<key>"
			v, err := s.Secrets.Get(ctx, "", t.plugin.Name+"/"+key)
			if err != nil && !errors.Is(err, module.ErrNoSecret) {
				failed = err
			}
			got = v.Reveal()
		}
		if got == "" {
			got = mine[key]
		}
		if got != "" && (v.Secret || t.plugin.Company) {
			e.hidden = append(e.hidden, got, escape(got))
		}
		if got == "" {
			got = v.Default
		}
		if got == "" && (v.Required || i < 0) {
			missing = append(missing, key)
		}
		return got
	}
	key := func(match string) string { return match[2 : len(match)-1] }
	e.url = t.server.URL
	// A value in front is the address itself. Everywhere else it is a part.
	if at := placeholder.FindStringIndex(e.url); at != nil && at[0] == 0 {
		e.url = strings.TrimSuffix(value(key(e.url[:at[1]])), "/") + e.url[at[1]:]
	}
	e.url = placeholder.ReplaceAllStringFunc(e.url, func(m string) string { return escape(value(key(m))) })
	for name, v := range t.server.Headers {
		empty := false
		v = placeholder.ReplaceAllStringFunc(v, func(m string) string {
			got := value(key(m))
			empty = empty || got == ""
			return got
		})
		if empty { // an optional value that nobody filled in
			continue
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return e, nil, server.Invalid("a value must be a single line")
		}
		e.headers[name] = v
	}
	return e, missing, failed
}

// escape makes a value safe in a path and in a query.
func escape(v string) string { return strings.ReplaceAll(url.QueryEscape(v), "+", "%20") }

// words turns an error into a short text without anything secret.
func (e endpoint) words(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "the service did not answer in time"
	}
	text := err.Error()
	if u, bad := url.Parse(e.url); bad == nil {
		text = strings.ReplaceAll(text, e.url, u.Host)
	}
	for _, h := range e.hidden {
		if len(h) > 3 {
			text = strings.ReplaceAll(text, h, "…")
		}
	}
	if r := []rune(text); len(r) > 300 {
		text = string(r[:299]) + "…"
	}
	return text
}

// check connects now and stores the outcome.
func (s *Service) check(ctx context.Context, t target) (Connection, error) {
	e, missing, err := s.fill(ctx, t)
	if err != nil {
		return Connection{}, err
	}
	if len(missing) > 0 {
		return s.save(ctx, s.DB, t.who, needValue, "", nil)
	}
	l, err := s.session(t, e)
	if err != nil {
		return s.save(ctx, s.DB, t.who, failed, e.words(err), nil)
	}
	tools, err := l.sess.Tools(ctx)
	s.release(l)
	store := context.WithoutCancel(ctx) // a slow server must not be asked again and again
	if err == nil {
		if tools == nil {
			tools = []mcp.Tool{}
		}
		return s.save(store, s.DB, t.who, connected, "", tools)
	}
	s.drop(t.who)
	if l.http.refused() == nil || ctx.Err() != nil {
		return s.save(store, s.DB, t.who, failed, e.words(err), nil)
	}
	status, problem, err := s.ask(ctx, t, e, l.http.refused())
	if err != nil {
		return Connection{}, err
	}
	return s.save(store, s.DB, t.who, status, problem, nil)
}

// ask decides what a person has to do after the server refused them.
func (s *Service) ask(ctx context.Context, t target, e endpoint, refused []string) (status, problem string, err error) {
	if authorization(e.headers) {
		return needValue, "the service refused what was filled in", nil
	}
	var a access
	if err := s.read(ctx, t.tenant, t.secret("access"), &a); err != nil {
		return "", "", err
	}
	if a.Key != "" {
		return needKey, "the service refused this key", nil
	}
	if _, err := s.discover(ctx, e, refused); err == nil {
		return needLogin, "", nil
	}
	return needKey, "", nil
}

func (s *Service) putKey(ctx context.Context, t target, key server.Secret) (Connection, error) {
	if k := strings.TrimSpace(key.Reveal()); k == "" || strings.ContainsFunc(k, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return Connection{}, server.Invalid("the key must be one word without spaces")
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := s.save(ctx, tx, t.who, isNew, "", nil); err != nil {
			return err
		}
		return s.write(ctx, tx, t.tenant, t.secret("access"), access{Key: strings.TrimSpace(key.Reveal())})
	})
	if err != nil {
		return Connection{}, err
	}
	s.drop(t.who)
	return s.check(ctx, t)
}

// leave forgets how a person signed in. What they filled in stays.
func (s *Service) leave(ctx context.Context, t target) error {
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := s.save(ctx, tx, t.who, isNew, "", []mcp.Tool{}); err != nil {
			return err
		}
		return errors.Join(s.Secrets.Delete(ctx, tx, t.tenant, t.secret("access")), s.Secrets.Delete(ctx, tx, t.tenant, t.secret("login")))
	})
	s.drop(t.who)
	return err
}

// Forget removes the connections and secrets of everybody for a plugin.
func (s *Service) Forget(ctx context.Context, tx pgx.Tx, tenant, plugin string) error {
	q, _ := tx.Query(ctx, `DELETE FROM plugins.connections WHERE tenant = $1 AND plugin = $2 RETURNING server, subject`, tenant, plugin)
	gone, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (who, error) {
		w := who{tenant: tenant, plugin: plugin}
		return w, r.Scan(&w.server, &w.subject)
	})
	if err != nil {
		return err
	}
	for _, w := range gone {
		for _, name := range []string{w.secret("access"), w.secret("login"), valuesOf(plugin, w.subject)} {
			if err := s.Secrets.Delete(ctx, tx, tenant, name); err != nil {
				return err
			}
		}
		s.drop(w)
	}
	return nil
}
