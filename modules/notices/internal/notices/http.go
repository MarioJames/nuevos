package notices

import (
	"context"

	"github.com/MarioJames/nuevos/server"
)

type readBody struct {
	Keys []string `json:"keys,omitempty"`
}

type readInput struct {
	Body readBody
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /items", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (Items, error) {
		return s.list(ctx, me.Tenant, me.Subject)
	}, server.Owned)
	server.Handle(api, "PUT /read", "write", func(ctx context.Context, me *server.Caller, in *readInput) (server.None, error) {
		return server.None{}, s.read(ctx, me, in.Body.Keys)
	}, server.Owned, server.Status(204))
	server.Handle(api, "DELETE /items", "write", func(ctx context.Context, me *server.Caller, _ *struct{}) (server.None, error) {
		return server.None{}, s.removeRead(ctx, me)
	}, server.Owned, server.Status(204))
}
