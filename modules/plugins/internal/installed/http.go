package installed

import (
	"context"
	"errors"
	"io"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
	"github.com/MarioJames/nuevos/server"
)

const maxUpload = 20 << 20

type one struct {
	Name string `path:"name"`
}

type change struct {
	Name string `path:"name"`
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

type allowPermissions struct {
	Name string `path:"name"`
	Body struct {
		Permissions server.Grants `json:"permissions" doc:"exactly what the plugin asks for, as the person saw it"`
	}
}

type fromFile struct {
	RawBody huma.MultipartFormFiles[struct {
		File  huma.FormFile `form:"file" required:"true"`
		Names string        `form:"names" required:"false" doc:"the wanted plugins, with commas between them"`
	}]
}

type fromAddress struct {
	Body struct {
		URL   string   `json:"url" minLength:"1" maxLength:"2000"`
		Names []string `json:"names,omitempty" doc:"the wanted plugins, when there are several"`
	}
}

type service struct {
	Body struct {
		Title string `json:"title" minLength:"1" maxLength:"60"`
		URL   string `json:"url" minLength:"1" maxLength:"2000"`
	}
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /items", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (server.List[Plugin], error) {
		return s.listItems(ctx, me.Tenant)
	})
	server.Handle(api, "GET /items/{name}", "read", func(ctx context.Context, me *server.Caller, in *one) (Detail, error) {
		return s.detail(ctx, me.Tenant, in.Name)
	})
	server.Handle(api, "PATCH /items/{name}", "manage", func(ctx context.Context, me *server.Caller, in *change) (Plugin, error) {
		return s.setEnabled(ctx, me.Tenant, in.Name, in.Body.Enabled)
	})
	server.Handle(api, "DELETE /items/{name}", "manage", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.remove(ctx, me, in.Name)
	}, server.Status(204))
	server.Handle(api, "PUT /items/{name}/permissions", "manage", func(ctx context.Context, me *server.Caller, in *allowPermissions) (Detail, error) {
		return s.allowPermissions(ctx, me, in.Name, in.Body.Permissions)
	})
	server.Handle(api, "POST /items/{name}/block-action", "write", func(ctx context.Context, me *server.Caller, in *blockActionInput) (blockActionOutput, error) {
		return s.blockAction(ctx, me, in)
	}, server.Owned)
	server.Handle(api, "POST /imports/file", "manage", func(ctx context.Context, me *server.Caller, in *fromFile) (Imported, error) {
		return s.importFile(ctx, me, in)
	}, server.MaxBody(maxUpload+1<<20))
	server.Handle(api, "POST /imports/address", "manage", func(ctx context.Context, me *server.Caller, in *fromAddress) (Imported, error) {
		return s.importAddress(ctx, me, in)
	})
	server.Handle(api, "POST /imports/service", "manage", func(ctx context.Context, me *server.Caller, in *service) (Plugin, error) {
		return s.importService(ctx, me, in)
	})
	server.Handle(api, "GET /apps", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (server.List[App], error) {
		return s.apps(ctx, me.Tenant)
	})
}

func (s *Service) importFile(ctx context.Context, me *server.Caller, in *fromFile) (Imported, error) {
	form := in.RawBody.Data()
	if form == nil || form.File.File == nil {
		return Imported{}, server.Invalid("the request has no file field")
	}
	defer form.File.Close()
	filename := path.Base(strings.ReplaceAll(form.File.Filename, "\\", "/"))
	if filename == "" || filename == "." || filename == "/" || !utf8.ValidString(filename) || strings.ContainsRune(filename, 0) {
		return Imported{}, server.Invalid("the file field must be a file with a name")
	}
	data, err := io.ReadAll(io.LimitReader(form.File, maxUpload+1))
	if err != nil {
		return Imported{}, server.Invalid("could not read the uploaded file: " + err.Error())
	}
	if len(data) > maxUpload {
		return Imported{}, server.Fail(413, "too_large", "the file is larger than 20 MB")
	}
	if filename != "SKILL.md" && !strings.HasSuffix(strings.ToLower(filename), ".zip") {
		return Imported{}, server.Fail(400, "bad_plugin", "the file must be a .zip archive or a SKILL.md file")
	}
	files, err := pack.Unzip(filename, data)
	if err != nil {
		return Imported{}, err
	}
	name := strings.TrimSuffix(filename, path.Ext(filename))
	if name == "" {
		name = "plugin"
	}
	found, err := pack.Find(name, files)
	if err != nil {
		return Imported{}, err
	}
	names := splitNames(form.Names)
	if form.Names == "" && in.RawBody.Form != nil {
		if values := in.RawBody.Form.Value["names"]; len(values) > 0 {
			names = splitNames(values[0])
		}
	}
	return s.finishImport(ctx, me, "", found, names)
}

func (s *Service) importAddress(ctx context.Context, me *server.Caller, in *fromAddress) (Imported, error) {
	address := strings.TrimSpace(in.Body.URL)
	if address == "" {
		return Imported{}, server.Invalid("url is required")
	}
	files, err := pack.Fetch(ctx, s.Allow, address)
	if err != nil {
		return Imported{}, err
	}
	found, err := pack.Find(addressName(address), files)
	if err != nil {
		return Imported{}, err
	}
	return s.finishImport(ctx, me, address, found, cleanNames(in.Body.Names))
}

func addressName(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "plugin"
	}
	name := path.Base(strings.TrimRight(u.Path, "/"))
	if name == "." || name == "/" || name == "" {
		name = u.Hostname()
	}
	if name == "" {
		return "plugin"
	}
	return name
}

func (s *Service) importService(ctx context.Context, me *server.Caller, in *service) (Plugin, error) {
	title := strings.TrimSpace(in.Body.Title)
	address := strings.TrimSpace(in.Body.URL)
	if title == "" {
		return Plugin{}, server.Invalid("title is required")
	}
	if address == "" {
		return Plugin{}, server.Invalid("url is required")
	}
	base := pluginSlug(title)
	if base == "" {
		base = pluginSlug(hostOf(address))
	}
	if base == "" {
		base = "plugin"
	}
	name, err := s.uniqueName(ctx, me.Tenant, base)
	if err != nil {
		return Plugin{}, err
	}
	found, err := pack.Service(name, title, address)
	if err != nil {
		return Plugin{}, err
	}
	installed, err := s.save(ctx, me, "", []pack.Found{found})
	if err != nil {
		return Plugin{}, err
	}
	if len(installed) == 0 {
		return Plugin{}, errors.New("the service plugin was not saved")
	}
	return installed[0], nil
}

func pluginSlug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			r = r - 'A' + 'a'
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "-")
	}
	return out
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (s *Service) finishImport(ctx context.Context, me *server.Caller, source string, found []pack.Found, names []string) (Imported, error) {
	if len(found) == 0 {
		return Imported{}, server.Fail(400, "bad_plugin", "no plugin found in the package")
	}
	out := Imported{Installed: []Plugin{}, Found: []Choice{}}
	if len(names) == 0 {
		if len(found) > 1 {
			for _, f := range found {
				out.Found = append(out.Found, Choice{
					Name: f.Plugin.Name, Title: titleOf(f.Plugin, f.Plugin.Name), Description: f.Plugin.Description,
				})
			}
			return out, nil
		}
		installed, err := s.save(ctx, me, source, found)
		if err != nil {
			return Imported{}, err
		}
		out.Installed = installed
		return out, nil
	}
	have := map[string]bool{}
	for _, f := range found {
		have[f.Plugin.Name] = true
	}
	wanted := map[string]bool{}
	missing := []string{}
	for _, name := range names {
		if !have[name] {
			missing = append(missing, name)
		}
		wanted[name] = true
	}
	if len(missing) > 0 {
		return Imported{}, server.Invalid("the package has no plugin named " + strings.Join(missing, ", "))
	}
	selected := []pack.Found{}
	for _, f := range found {
		if wanted[f.Plugin.Name] {
			selected = append(selected, f)
		}
	}
	installed, err := s.save(ctx, me, source, selected)
	if err != nil {
		return Imported{}, err
	}
	out.Installed = installed
	return out, nil
}
