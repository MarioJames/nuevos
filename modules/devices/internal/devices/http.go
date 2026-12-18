package devices

import (
	"context"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
}

type renameBody struct {
	Name string `json:"name" doc:"the new name of the device, 1 to 64 characters"`
}

type renameInput struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body renameBody
}

type itemsOut struct {
	Items []Device `json:"items" nullable:"false"`
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /items", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (itemsOut, error) {
		return s.itemsList(ctx, me)
	}, server.Owned)
	server.Handle(api, "PATCH /items/{id}", "write", func(ctx context.Context, me *server.Caller, in *renameInput) (Device, error) {
		return s.rename(ctx, me, in.ID, in.Body.Name)
	}, server.Owned)
	server.Handle(api, "DELETE /items/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.removeDevice(ctx, me, in.ID)
	}, server.Owned, server.Status(204))
	server.Handle(api, "POST /pairings", "write", func(ctx context.Context, me *server.Caller, _ *struct{}) (Pairing, error) {
		return s.pairings(ctx, me)
	}, server.Owned, server.Status(201))
}
