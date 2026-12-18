package agents

import (
	"context"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
}

type putAgent struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body agentBody
}

type agentBody struct {
	Name         string    `json:"name" minLength:"1" maxLength:"60"`
	Color        string    `json:"color" minLength:"1"`
	Description  string    `json:"description" maxLength:"200"`
	Instructions string    `json:"instructions" maxLength:"20000"`
	Model        string    `json:"model"`
	Toolsets     []string  `json:"toolsets"`
	Plugins      []string  `json:"plugins"`
	Collections  []string  `json:"collections" required:"false"`
	Questions    []string  `json:"questions"`
	External     *External `json:"external" required:"false"`
}

type listAgents struct {
	Search string `query:"search" doc:"part of the name or description"`
	server.Page
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /items", "read", func(ctx context.Context, me *server.Caller, in *listAgents) (server.List[Agent], error) {
		return s.list(ctx, me.Tenant, me.Subject, me.Owner, in.Search, in.Page)
	}, server.Owned)
	server.Handle(api, "GET /items/{id}", "read", func(ctx context.Context, me *server.Caller, in *one) (Agent, error) {
		return s.get(ctx, me.Tenant, me.Subject, me.Owner, in.ID)
	}, server.Owned)
	server.Handle(api, "PUT /items/{id}", "write", func(ctx context.Context, me *server.Caller, in *putAgent) (Agent, error) {
		return s.put(ctx, me, in)
	}, server.Owned)
	server.Handle(api, "DELETE /items/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.remove(ctx, me, in.ID)
	}, server.Owned)
}
