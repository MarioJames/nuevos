package run

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
)

const (
	maxImage = 5 << 20 // what the providers take
	maxText  = maxToolOutput
)

// ImageTypes are the pictures that models understand.
var ImageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

func isImage(f module.File) bool { return slices.Contains(ImageTypes, f.Type) && f.Size <= maxImage }

// fetch loads the files of user events that the model gets to see, for apply.
func (e *Engine) fetch(ctx context.Context, s *session, events []store.Event) error {
	var ids []string
	for _, ev := range events {
		if ev.Type != userEvent {
			continue
		}
		var d userData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return err
		}
		for _, f := range d.Files {
			if isImage(f) && s.images || !isImage(f) && f.Size <= maxText {
				ids = append(ids, f.ID)
			}
		}
	}
	s.files = nil
	if len(ids) == 0 {
		return nil
	}
	var err error
	s.files, err = e.store.Contents(ctx, ids)
	return err
}

// userEntry shows pictures and short texts to the model. Of other files it learns
// the name, so that it can use a tool that reads them.
func (s *session) userEntry(d userData) entry {
	m := llm.Message{Role: userEvent, Content: d.Content}
	h := entry{role: userEvent}
	for _, f := range d.Files {
		data, ok := s.files[f.ID]
		note := fmt.Sprintf("[File %q, %s, %d bytes", f.Name, f.Type, f.Size)
		switch {
		case ok && isImage(f):
			m.Images = append(m.Images, llm.Image{Type: f.Type, Data: data})
			h.pixels += (len(data) + 2) / 3 * 4
			note += "]"
		case ok && utf8.Valid(data) && strings.HasPrefix(http.DetectContentType(data), "text/"):
			note += "]\n" + string(data) + "\n[End of file]"
		default:
			note += ". Its content is not shown here.]"
		}
		m.Content = strings.TrimPrefix(m.Content+"\n\n"+note, "\n\n")
	}
	h.images, h.enc = len(m.Images), s.proto.Encode(m)
	// The kept copy is for a summary by another model. It goes without the
	// pictures, which would double what a run holds in memory.
	h.msg = m
	if len(m.Images) > 0 {
		h.msg.Images = nil
		h.msg.Content = strings.TrimPrefix(fmt.Sprintf("%s\n\n[%d pictures, not shown here]", m.Content, len(m.Images)), "\n\n")
	}
	return h
}
