package tasks

import (
	"context"
	"encoding/json"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
}

type putTask struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body taskBody
}

type taskBody struct {
	Name     string          `json:"name" minLength:"1" maxLength:"200"`
	Cron     string          `json:"cron" minLength:"1"`
	Timezone string          `json:"timezone" minLength:"1"`
	Request  json.RawMessage `json:"request"`
	Active   *bool           `json:"active,omitempty" default:"true"`
}

// active reports the requested state: omitted means active. A plain bool
// cannot tell omitted from an explicit false once defaults are applied.
func (b taskBody) active() bool { return b.Active == nil || *b.Active }

type startsPage struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
	server.Page
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /tasks", "read", func(ctx context.Context, me *server.Caller, in *struct {
		server.Page
	}) (server.List[Task], error) {
		return s.list(ctx, me.Tenant, me.Subject, in.Page)
	}, server.Owned)
	server.Handle(api, "GET /tasks/{id}", "read", func(ctx context.Context, me *server.Caller, in *one) (Task, error) {
		return s.get(ctx, me.Tenant, me.Subject, in.ID)
	}, server.Owned)
	server.Handle(api, "PUT /tasks/{id}", "write", func(ctx context.Context, me *server.Caller, in *putTask) (Task, error) {
		return s.put(ctx, me, in)
	}, server.Owned)
	server.Handle(api, "DELETE /tasks/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.remove(ctx, me, in.ID)
	}, server.Owned)
	server.Handle(api, "POST /tasks/{id}/start", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.startNow(ctx, me, in.ID)
	}, server.Owned, server.Status(202))
	server.Handle(api, "GET /tasks/{id}/starts", "read", func(ctx context.Context, me *server.Caller, in *startsPage) (server.List[Start], error) {
		return s.starts(ctx, me.Tenant, me.Subject, in.ID, in.Page)
	}, server.Owned)
}
