package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// filesFor looks up what a message mentions.
func (s *service) filesFor(ctx context.Context, by server.Identity, model string, ids []string) ([]module.File, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	files, err := s.store.FileInfo(ctx, by.Tenant, by.Subject, ids)
	if err != nil {
		return nil, err
	}
	if len(files) != len(ids) {
		return nil, server.Invalid("files: one of the files does not exist")
	}
	if !s.engine.Models[model].Images {
		for _, f := range files {
			if slices.Contains(run.ImageTypes, f.Type) {
				return nil, server.Fail(http.StatusBadRequest, "no_images", fmt.Sprintf("model %q cannot see pictures, so it cannot take %q", model, f.Name))
			}
		}
	}
	return files, nil
}

// clean makes a name that can be used as one in a directory.
func clean(name string) string {
	name = path.Base(strings.ReplaceAll(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, name), "\\", "/"))
	if name == "." || name == ".." || name == "/" {
		return "file"
	}
	if r := []rune(name); len(r) > 120 {
		ext := []rune(path.Ext(name))
		if len(ext) > 10 {
			ext = nil
		}
		name = string(r[:120-len(ext)]) + string(ext)
	}
	return name
}

// Put implements module.Files. Without a run the file waits for a message.
func (s *service) Put(ctx context.Context, by server.Identity, runID, name, mediaType string, data []byte) (module.File, error) {
	if len(data) > module.MaxFile {
		return module.File{}, server.Fail(http.StatusRequestEntityTooLarge, "too_large", "a file may have at most 20 MB")
	}
	if runID != "" {
		row, err := s.store.Run(ctx, by.Tenant, runID)
		if err != nil {
			return module.File{}, err
		}
		if by.Subject != "" && row.Subject != by.Subject {
			return module.File{}, server.Fail(http.StatusNotFound, "not_found", "run not found")
		}
	}
	f := module.File{ID: "file_" + rand.Text(), Name: clean(name), Size: int64(len(data))}
	f.Type, _, _ = mime.ParseMediaType(cmp.Or(mediaType, mime.TypeByExtension(path.Ext(f.Name))))
	// The content decides about pictures: a provider refuses one with a wrong type.
	if is := http.DetectContentType(data); slices.Contains(run.ImageTypes, is) {
		f.Type = is
	} else if f.Type == "" || slices.Contains(run.ImageTypes, f.Type) {
		f.Type = "application/octet-stream"
	}
	return f, s.store.PutFile(ctx, by.Tenant, by.Subject, runID, f, data)
}

// Get implements module.Files.
func (s *service) Get(ctx context.Context, by server.Identity, id string) (module.File, []byte, error) {
	return s.store.File(ctx, by.Tenant, by.Subject, id)
}

// OfRun implements module.Files.
func (s *service) OfRun(ctx context.Context, by server.Identity, runID string) ([]module.File, error) {
	return s.store.FilesOf(ctx, by.Tenant, by.Subject, runID)
}

func (s *service) postFile(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	r.Body = http.MaxBytesReader(w, r.Body, module.MaxFile+64<<10) // with room for the form around it
	in, head, err := r.FormFile("file")
	if err != nil {
		if strings.Contains(err.Error(), "too large") {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "a file may have at most 20 MB")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", `a form with the field "file" is required`)
		return
	}
	defer in.Close()
	data, err := io.ReadAll(in)
	if err == nil {
		var f module.File
		if f, err = s.Put(r.Context(), who.Identity, "", head.Filename, head.Header.Get("Content-Type"), data); err == nil {
			writeJSON(w, http.StatusCreated, f)
			return
		}
	}
	writeFailure(w, r, err)
}

// getFile never lets a browser run what somebody uploaded: only pictures are shown in place.
func (s *service) getFile(w http.ResponseWriter, r *http.Request, who *server.Rights) {
	f, data, err := s.Get(r.Context(), who.Identity, r.PathValue("file"))
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	show := "attachment"
	if slices.Contains(run.ImageTypes, f.Type) {
		show = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", f.Type)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Content-Disposition", mime.FormatMediaType(show, map[string]string{"filename": f.Name}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=86400, immutable")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
	_, _ = w.Write(data)
}
