// Package server is what every HTTP module shares: who calls, what they may do,
// input checks, errors, pages and the API document. It knows no module.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

// Caller is who calls, whichever way they signed in.
type Caller struct {
	*Rights
	// Owner is empty when the operation may touch everything in the tenant.
	// Otherwise it may touch only what this person created. See Owned.
	Owner string
}

// Authenticator returns nil without an error when the request carries no
// credential of its kind.
type Authenticator func(*http.Request) (*Identity, error)

// Error is the body of every failed request.
type Error struct {
	Status int `json:"-"`
	Detail struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Fields  map[string]string `json:"fields,omitempty" doc:"what is wrong with which input"`
	} `json:"error"`
}

func (e *Error) Error() string  { return e.Detail.Message }
func (e *Error) GetStatus() int { return e.Status }

func Fail(status int, code, message string) *Error {
	e := &Error{Status: status}
	e.Detail.Code, e.Detail.Message = code, message
	return e
}

func NotFound(what string) *Error    { return Fail(404, "not_found", what+" not found") }
func Invalid(message string) *Error  { return Fail(400, "invalid_request", message) }
func Conflict(message string) *Error { return Fail(409, "conflict", message) }

// Page asks for one page of a list. Embed it in the input.
type Page struct {
	Page int `query:"page" default:"1" minimum:"1" maximum:"100000"`
	Size int `query:"size" default:"20" minimum:"1" maximum:"200"`
}

func (p Page) Offset() int { return (p.Page - 1) * p.Size }

type List[T any] struct {
	Items []T `json:"items" nullable:"false"`
	Total int `json:"total"`
}

// None is the output of an operation that answers with nothing.
type None struct{}

type Server struct {
	api  huma.API
	mux  *http.ServeMux
	auth []Authenticator
	// Permissions lists what the mounted modules ask for, such as "knowledge:read".
	Permissions []string
	// Access looks up what people may do. Without it only a backend can call.
	Access Access
	SignIn SignIn
	Apps   Apps
	Tokens Tokens
}

type callerKey struct{}

func init() {
	// The one place that decides how a failure looks. Anything that is not an
	// *Error is logged and stays inside.
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		code := map[int]string{401: "unauthorized", 403: "forbidden", 404: "not_found", 413: "too_large", 415: "unsupported_type"}[status]
		if code == "" {
			code = "invalid_request"
		}
		if status == 422 {
			status = 400
		}
		e := Fail(status, code, msg)
		for _, err := range errs {
			if d, ok := errors.AsType[*huma.ErrorDetail](err); ok {
				if e.Detail.Fields == nil {
					e.Detail.Fields = map[string]string{}
				}
				e.Detail.Fields[d.Location] = d.Message
			}
		}
		return e
	}
}

func New(title string, auth ...Authenticator) *Server {
	s := &Server{mux: http.NewServeMux(), auth: auth}
	cfg := huma.DefaultConfig(title, "1")
	cfg.DocsPath, cfg.OpenAPIPath, cfg.SchemasPath, cfg.CreateHooks = "", "", "", nil
	// Modules name their types freely: the package name keeps them apart.
	cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", func(t reflect.Type, hint string) string {
		name := huma.DefaultSchemaNamer(t, hint)
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		if pkg := path.Base(t.PkgPath()); t.PkgPath() != "" && t.Name() != "" && pkg != "server" {
			return strings.ToUpper(pkg[:1]) + pkg[1:] + name
		}
		return name
	})
	s.api = humago.New(s.mux, cfg)
	s.api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		r, _ := humago.Unwrap(ctx)
		rights, err := s.Who(r)
		if err != nil {
			write(s.api, ctx, err)
			return
		}
		who := &Caller{Rights: rights}
		if need, _ := ctx.Operation().Metadata["permission"].(string); need != "" {
			owned, _ := ctx.Operation().Metadata["owned"].(bool)
			var ok bool
			if who.Owner, ok = rights.Allow(need, owned); !ok {
				write(s.api, ctx, Fail(403, "forbidden", "missing permission "+need))
				return
			}
		}
		next(huma.WithValue(ctx, callerKey{}, who))
		if m := ctx.Method(); m != http.MethodGet {
			Log(rights, m, r.URL.Path, "status", ctx.Status())
		}
	})
	return s
}

// Log records who changed something. Contents and secrets do not belong here.
func Log(who *Rights, method, path string, more ...any) {
	slog.Info("write", append([]any{"tenant", who.Tenant, "subject", who.Subject, "method", method, "path", path}, more...)...)
}

// Who finds out who calls and what they may do at this moment.
func (s *Server) Who(r *http.Request) (*Rights, error) {
	all := s.auth
	if s.Tokens != nil { // first: the service key refuses every other Authorization
		all = append([]Authenticator{s.Tokens.PluginToken}, all...)
	}
	if s.SignIn != nil {
		all = append(slices.Clip(all), s.SignIn.Identify)
	}
	for _, auth := range all {
		id, err := auth(r)
		if err != nil {
			return nil, err
		}
		if id == nil {
			continue
		}
		if app := r.Header.Get(AppHeader); app != "" {
			if s.Apps == nil {
				return nil, Fail(403, "forbidden", "apps are off")
			}
			may, err := s.Apps.AppGrants(r.Context(), id.Tenant, app)
			if err != nil {
				return nil, err
			}
			if id.Limit != nil {
				may = Intersect(id.Limit, may)
			}
			id.Limit = may
		}
		return s.Rights(r.Context(), *id)
	}
	return nil, Fail(401, "unauthorized", "not signed in")
}

func write(api huma.API, ctx huma.Context, err error) {
	e, ok := errors.AsType[*Error](err)
	if !ok {
		e = Fail(500, "internal", "internal error")
	}
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.Status)
	_ = api.Marshal(ctx.BodyWriter(), "application/json", e)
}

// Document is the OpenAPI document of everything mounted.
func (s *Server) Document() ([]byte, error) { return s.api.OpenAPI().MarshalJSON() }

// Mux takes handlers that do not fit Handle, such as event streams.
func (s *Server) Mux() *http.ServeMux { return s.mux }

// Handler refuses writes that other sites send with the cookies of a browser.
func (s *Server) Handler() http.Handler { return http.NewCrossOriginProtection().Handler(s.mux) }

// Me tells the web interface who is signed in and what to show.
func (s *Server) Me(modules []string) {
	type me struct {
		Subject     string            `json:"subject"`
		Name        string            `json:"name" doc:"of the person, empty for a backend"`
		Tenant      string            `json:"tenant"`
		Modules     []string          `json:"modules" nullable:"false"`
		Permissions map[string]string `json:"permissions" nullable:"false" doc:"own or all, for every permission the person has"`
	}
	type output struct{ Body me }
	huma.Register(s.api, huma.Operation{Method: "GET", Path: "/v1/system/me", OperationID: "system-me", Tags: []string{"system"}}, func(ctx context.Context, _ *struct{}) (*output, error) {
		who, _ := ctx.Value(callerKey{}).(*Caller)
		can := map[string]string{}
		for _, p := range s.Permissions {
			if r := who.Can(p); r != Nothing {
				can[p] = r.String()
			}
		}
		var name string
		if who.Subject != "" {
			var err error
			if name, err = s.Access.Name(ctx, who.Subject); err != nil {
				return nil, err
			}
		}
		return &output{me{who.Subject, name, who.Tenant, modules, can}}, nil
	})
}

// Group is the part of the API that belongs to one module: /v1/<name>.
type Group struct {
	s    *Server
	name string
}

func (s *Server) Group(name string) *Group { return &Group{s, name} }

// Public adds a page below /v1/<module> that anybody may open, such as the way
// to the sign-in. It is not part of the API document. No permission guards it,
// so an app may not use it: signing out is not for apps to do.
func (g *Group) Public(pattern string, f http.HandlerFunc) {
	method, p, _ := strings.Cut(pattern, " ")
	g.s.mux.HandleFunc(method+" /v1/"+g.name+p, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(AppHeader) != "" {
			http.Error(w, "not for apps", http.StatusForbidden)
			return
		}
		f(w, r)
	})
}

type Option func(*huma.Operation)

func Status(code int) Option { return func(o *huma.Operation) { o.DefaultStatus = code } }

// Owned says that the operation respects Caller.Owner. Without it, people who
// may only touch their own things are refused.
func Owned(o *huma.Operation) { o.Metadata["owned"] = true; o.Extensions["x-owned"] = true }

func MaxBody(bytes int64) Option { return func(o *huma.Operation) { o.MaxBodyBytes = bytes } }

var inPath = regexp.MustCompile(`\{([a-z_]+)\}`)

var notWord = regexp.MustCompile(`[^a-z0-9]+`)

// Handle adds one operation. pattern is "GET /files/{id}", below /v1/<module>.
// permission is "read", "write" or "manage" and becomes "<module>:read";
// anything else panics at startup, so nobody forgets it.
func Handle[I, O any](g *Group, pattern, permission string, f func(context.Context, *Caller, *I) (O, error), opts ...Option) {
	method, p, ok := strings.Cut(pattern, " ")
	if !ok || !slices.Contains(verbs, permission) {
		panic(fmt.Sprintf("module %s: %q needs a method, a path and a permission: %s", g.name, pattern, strings.Join(verbs, ", ")))
	}
	if holdsSecret(reflect.TypeFor[O](), map[reflect.Type]bool{}) {
		panic(fmt.Sprintf("module %s: %q would answer with a secret", g.name, pattern))
	}
	permission = g.name + ":" + permission
	if !slices.Contains(g.s.Permissions, permission) {
		g.s.Permissions = append(g.s.Permissions, permission)
	}
	op := huma.Operation{Method: method, Path: "/v1/" + g.name + p, Tags: []string{g.name},
		OperationID: strings.Trim(notWord.ReplaceAllString(strings.ToLower(g.name+"-"+method+"-"+p), "-"), "-"),
		Metadata:    map[string]any{"permission": permission},
		Extensions:  map[string]any{"x-permission": permission}}
	for _, o := range opts {
		o(&op)
	}
	// An input the framework cannot fill would arrive empty without any error.
	defer func() {
		path := g.s.api.OpenAPI().Paths[op.Path]
		for _, o := range []*huma.Operation{path.Get, path.Post, path.Put, path.Patch, path.Delete} {
			for _, m := range inPath.FindAllStringSubmatch(op.Path, -1) {
				if o != nil && o.OperationID == op.OperationID && !slices.ContainsFunc(o.Parameters, func(p *huma.Param) bool { return p.In == "path" && p.Name == m[1] }) {
					panic(fmt.Sprintf("module %s: the input of %q has no exported field for {%s}", g.name, pattern, m[1]))
				}
			}
		}
	}()
	call := func(ctx context.Context, in *I) (O, error) {
		who, _ := ctx.Value(callerKey{}).(*Caller)
		out, err := f(ctx, who, in)
		if _, known := errors.AsType[*Error](err); err != nil && !known {
			slog.ErrorContext(ctx, "request failed", "module", g.name, "operation", op.OperationID, "tenant", who.Tenant, "error", err)
			err = Fail(500, "internal", "internal error")
		}
		return out, err
	}
	if reflect.TypeFor[O]() == reflect.TypeFor[None]() {
		huma.Register(g.s.api, op, func(ctx context.Context, in *I) (*struct{}, error) {
			_, err := call(ctx, in)
			return nil, err
		})
		return
	}
	type output struct{ Body O }
	huma.Register(g.s.api, op, func(ctx context.Context, in *I) (*output, error) {
		out, err := call(ctx, in)
		if err != nil {
			return nil, err
		}
		return &output{out}, nil
	})
}
