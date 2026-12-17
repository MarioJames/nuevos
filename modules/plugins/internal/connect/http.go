package connect

import (
	"context"
	"maps"
	"slices"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	Plugin string `path:"plugin"`
	Server string `path:"server"`
}

type values struct {
	Plugin string `path:"plugin"`
	Body   struct {
		// A key that is left out keeps what was saved.
		Values map[string]server.Secret `json:"values"`
	}
}

type key struct {
	Plugin string `path:"plugin"`
	Server string `path:"server"`
	Body   struct {
		Key server.Secret `json:"key" doc:"sent as a bearer token"`
	}
}

type login struct {
	Plugin string `path:"plugin"`
	Server string `path:"server"`
	Body   struct {
		ReturnTo string `json:"return_to" doc:"the page of the interface that receives code and state"`
	}
}

type finish struct {
	Body struct {
		State string `json:"state" maxLength:"2000"`
		Code  string `json:"code" maxLength:"4000"`
		Iss   string `json:"iss,omitempty" maxLength:"2000"`
	}
}

// Saved says which values somebody has filled in. The values themselves are
// never shown again.
type Saved struct {
	Keys []string `json:"keys" nullable:"false"`
}

type Login struct {
	URL string `json:"url" doc:"where the person signs in"`
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /connections", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (server.List[Connection], error) {
		return s.list(ctx, me.Tenant, me.Subject)
	}, server.Owned)
	server.Handle(api, "POST /connections/{plugin}/{server}/check", "write", func(ctx context.Context, me *server.Caller, in *one) (Connection, error) {
		t, err := s.find(ctx, me.Tenant, me.Subject, in.Plugin, in.Server)
		if err != nil {
			return Connection{}, err
		}
		s.drop(t.who)
		return s.check(ctx, t)
	}, server.Owned)
	server.Handle(api, "DELETE /connections/{plugin}/{server}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		t, err := s.find(ctx, me.Tenant, me.Subject, in.Plugin, in.Server)
		if err != nil {
			return server.None{}, err
		}
		return server.None{}, s.leave(ctx, t)
	}, server.Owned, server.Status(204))
	server.Handle(api, "PUT /connections/{plugin}/{server}/key", "write", func(ctx context.Context, me *server.Caller, in *key) (Connection, error) {
		t, err := s.find(ctx, me.Tenant, me.Subject, in.Plugin, in.Server)
		if err != nil {
			return Connection{}, err
		}
		return s.putKey(ctx, t, in.Body.Key)
	}, server.Owned)
	server.Handle(api, "POST /connections/{plugin}/{server}/login", "write", func(ctx context.Context, me *server.Caller, in *login) (Login, error) {
		t, err := s.find(ctx, me.Tenant, me.Subject, in.Plugin, in.Server)
		if err != nil {
			return Login{}, err
		}
		return s.begin(ctx, t, in.Body.ReturnTo)
	}, server.Owned)
	server.Handle(api, "POST /logins", "write", func(ctx context.Context, me *server.Caller, in *finish) (Connection, error) {
		return s.finish(ctx, me.Tenant, me.Subject, in.Body.State, in.Body.Code, in.Body.Iss)
	}, server.Owned)
	server.Handle(api, "GET /values/{plugin}", "read", func(ctx context.Context, me *server.Caller, in *struct {
		Plugin string `path:"plugin"`
	}) (Saved, error) {
		have, err := s.values(ctx, me.Tenant, in.Plugin, me.Subject)
		return Saved{Keys: slices.AppendSeq([]string{}, maps.Keys(have))}, err
	}, server.Owned)
	server.Handle(api, "PUT /values/{plugin}", "write", func(ctx context.Context, me *server.Caller, in *values) (Saved, error) {
		return s.putValues(ctx, me.Tenant, in.Plugin, me.Subject, in.Body.Values)
	}, server.Owned)
}
