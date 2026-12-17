package server

import (
	"errors"
	"log/slog"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
)

// Secret is a key or password. Printing, logging or answering with it shows
// only "[secret]". Reveal is the one way to the value, so a review searches for
// that word.
//
// It is a pointer because fmt prints unexported fields without asking String.
type Secret struct{ value *string }

func NewSecret(v string) Secret { return Secret{&v} }

func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}
func (Secret) String() string       { return "[secret]" }
func (Secret) GoString() string     { return "[secret]" }
func (Secret) LogValue() slog.Value { return slog.StringValue("[secret]") }
func (Secret) MarshalText() ([]byte, error) {
	return nil, errors.New("a secret must not leave the server")
}
func (s *Secret) UnmarshalText(b []byte) error { *s = NewSecret(string(b)); return nil }

func (Secret) Schema(huma.Registry) *huma.Schema {
	one, most := 1, 20_000
	return &huma.Schema{Type: "string", Format: "password", WriteOnly: true, MinLength: &one, MaxLength: &most}
}

func holdsSecret(t reflect.Type, seen map[reflect.Type]bool) bool {
	if t == reflect.TypeFor[Secret]() {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return holdsSecret(t.Elem(), seen)
	case reflect.Struct:
		for f := range t.Fields() {
			if holdsSecret(f.Type, seen) {
				return true
			}
		}
	}
	return false
}
