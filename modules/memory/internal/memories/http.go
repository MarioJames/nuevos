package memories

import (
	"context"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
}

type textBody struct {
	Text string `json:"text" doc:"one fact or preference, 1 to 500 characters after trimming"`
}

type changeItem struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body textBody
}

type listQuery struct {
	server.Page
	Search string `query:"search" doc:"part of the text"`
}

type settingsBody struct {
	Enabled *bool `json:"enabled" doc:"whether the assistant may remember and use memories"`
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /items", "read", func(ctx context.Context, me *server.Caller, in *listQuery) (server.List[Memory], error) {
		return s.list(ctx, me.Tenant, me.Subject, in.Search, in.Page)
	}, server.Owned)
	server.Handle(api, "POST /items", "write", func(ctx context.Context, me *server.Caller, in *struct{ Body textBody }) (Memory, error) {
		return s.create(ctx, me, in.Body.Text)
	}, server.Owned)
	server.Handle(api, "PUT /items/{id}", "write", func(ctx context.Context, me *server.Caller, in *changeItem) (Memory, error) {
		return s.change(ctx, me, in.ID, in.Body.Text)
	}, server.Owned)
	server.Handle(api, "DELETE /items/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.remove(ctx, me, in.ID)
	}, server.Owned)
	server.Handle(api, "DELETE /items", "write", func(ctx context.Context, me *server.Caller, _ *struct{}) (server.None, error) {
		return server.None{}, s.removeAll(ctx, me)
	}, server.Owned)
	server.Handle(api, "GET /settings", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (Settings, error) {
		return s.settings(ctx, me.Tenant, me.Subject)
	}, server.Owned)
	server.Handle(api, "PUT /settings", "write", func(ctx context.Context, me *server.Caller, in *struct{ Body settingsBody }) (Settings, error) {
		return s.setSettings(ctx, me, in.Body.Enabled)
	}, server.Owned)
}
