package conversations

import (
	"context"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
}

type conversationBody struct {
	Agent   string   `json:"agent" minLength:"1" maxLength:"200"`
	Message string   `json:"message"`
	Files   []string `json:"files,omitempty"`
	Model   string   `json:"model,omitempty" maxLength:"200"`
	Approve string   `json:"approve,omitempty"`
	Effort  string   `json:"effort,omitempty"`
}

type createInput struct {
	Body conversationBody
}

type versionBody struct {
	After   int64    `json:"after" minimum:"0"`
	Message string   `json:"message,omitempty"`
	Files   []string `json:"files,omitempty"`
	Model   string   `json:"model,omitempty" maxLength:"200"`
	Approve string   `json:"approve,omitempty"`
	Effort  string   `json:"effort,omitempty"`
}

type createVersionInput struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body versionBody
}

type switchBody struct {
	RunID string `json:"run_id" minLength:"1" maxLength:"200"`
}

type switchInput struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body switchBody
}

type patchBody struct {
	Title  *string `json:"title,omitempty" minLength:"1" maxLength:"200"`
	Pinned *bool   `json:"pinned,omitempty"`
}

type patchInput struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body patchBody
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /conversations", "read", func(ctx context.Context, me *server.Caller, in *struct {
		server.Page
		Search string `query:"search"`
		Agent  string `query:"agent"`
	}) (server.List[Conversation], error) {
		return s.list(ctx, me.Tenant, me.Subject, in.Search, in.Agent, in.Page)
	}, server.Owned)
	server.Handle(api, "POST /conversations", "write", func(ctx context.Context, me *server.Caller, in *createInput) (Conversation, error) {
		return s.create(ctx, me, in)
	}, server.Owned, server.Status(201))
	server.Handle(api, "GET /conversations/{id}", "read", func(ctx context.Context, me *server.Caller, in *one) (Conversation, error) {
		return s.get(ctx, me, in.ID)
	}, server.Owned)
	server.Handle(api, "PATCH /conversations/{id}", "write", func(ctx context.Context, me *server.Caller, in *patchInput) (Conversation, error) {
		return s.patch(ctx, me, in)
	}, server.Owned)
	server.Handle(api, "DELETE /conversations/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.remove(ctx, me, in.ID)
	}, server.Owned, server.Status(204))
	server.Handle(api, "POST /conversations/{id}/versions", "write", func(ctx context.Context, me *server.Caller, in *createVersionInput) (Conversation, error) {
		return s.createVersion(ctx, me, in)
	}, server.Owned)
	server.Handle(api, "PUT /conversations/{id}/version", "write", func(ctx context.Context, me *server.Caller, in *switchInput) (Conversation, error) {
		return s.show(ctx, me, in.ID, in.Body.RunID, false)
	}, server.Owned)
}
