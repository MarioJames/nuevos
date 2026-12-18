package files

import (
	"bytes"
	"context"
	"mime"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/MarioJames/nuevos/server"
)

type one struct {
	ID string `path:"id" minLength:"1" maxLength:"200"`
}

type upload struct {
	ID          string `path:"id" minLength:"1" maxLength:"200"`
	Collection  string `query:"collection" required:"true" minLength:"1" maxLength:"200"`
	Title       string `query:"title" required:"true" minLength:"1"`
	ContentType string `header:"Content-Type"`
	RawBody     []byte `contentType:"text/plain"`
	media       string
}

// Resolve checks what the tags cannot express.
func (u *upload) Resolve(huma.Context) []error {
	// Browsers report what the machine's office suite registered (WPS says
	// application/wps-office.docx), so a type that is not one of ours, or none,
	// counts as octet-stream and the file name decides. A name we cannot read
	// either is stored and fails with unsupported_type, which the page explains.
	media, params, err := mime.ParseMediaType(u.ContentType)
	if err != nil || !uploadMediaAllowed(media) {
		media, params = mediaOctet, nil
	}
	media = resolveMediaType(media, u.Title)
	if isTextMedia(media) {
		if charset := strings.ToLower(params["charset"]); charset != "" && charset != "utf-8" && charset != "utf8" {
			return []error{server.Fail(415, "unsupported_type", "text files must be UTF-8")}
		}
	}
	u.media = media
	for _, b := range [][]byte{[]byte(u.ID), []byte(u.Collection), []byte(u.Title)} {
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return []error{server.Invalid("text must be valid UTF-8 without NUL characters")}
		}
	}
	if isTextMedia(media) && (!utf8.Valid(u.RawBody) || bytes.IndexByte(u.RawBody, 0) >= 0) {
		return []error{server.Invalid("text must be valid UTF-8 without NUL characters")}
	}
	return nil
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /files", "read", func(ctx context.Context, me *server.Caller, in *struct {
		server.Page
		Search     string `query:"search" doc:"part of the title"`
		Collection string `query:"collection" doc:"only files of this knowledge base"`
	}) (server.List[File], error) {
		return s.list(ctx, me.Tenant, in.Search, in.Collection, in.Page)
	})
	server.Handle(api, "GET /files/{id}", "read", func(ctx context.Context, me *server.Caller, in *one) (File, error) {
		return s.get(ctx, me.Tenant, in.ID)
	})
	server.Handle(api, "PUT /files/{id}", "write", func(ctx context.Context, me *server.Caller, in *upload) (File, error) {
		return s.put(ctx, me, in)
	}, server.Owned, server.Status(202), server.MaxBody(32<<20))
	server.Handle(api, "DELETE /files/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.remove(ctx, me, in.ID)
	}, server.Owned)
	s.collectionRoutes(api)
}
