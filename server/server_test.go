package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Mistakes that would otherwise show up as a security hole or as empty input.
func TestMistakesStopTheStart(t *testing.T) {
	type hidden struct {
		ID string `path:"id"`
	}
	type in struct{ hidden }
	f := func(context.Context, *Caller, *in) (None, error) { return None{}, nil }
	for want, add := range map[string]func(*Group){
		"a permission":        func(g *Group) { Handle(g, "GET /a", "", f) },
		"no exported field":   func(g *Group) { Handle(g, "GET /a/{id}", "read", f) },
		"read, write, manage": func(g *Group) { Handle(g, "GET /a", "delete", f) },
		"answer with a secret": func(g *Group) {
			Handle(g, "GET /a", "read", func(context.Context, *Caller, *struct{}) (List[struct{ Key *Secret }], error) { panic("") })
		},
		"a method": func(g *Group) { Handle(g, "/a", "read", f) },
	} {
		func() {
			defer func() {
				if p := fmt.Sprint(recover()); !strings.Contains(p, want) {
					t.Errorf("want %q, got %s", want, p)
				}
			}()
			add(New("x").Group("m"))
		}()
	}
}

// An operation that cannot tell whose things it touches refuses people who may
// only touch their own.
func TestOwnNeedsOwned(t *testing.T) {
	for have, want := range map[Range][2]bool{Nothing: {false, false}, Own: {false, true}, All: {true, true}} {
		r := &Rights{Identity{Subject: "a"}, Grants{"m:write": have}}
		for i, owned := range []bool{false, true} {
			if _, ok := r.Allow("m:write", owned); ok != want[i] {
				t.Errorf("%s, owned %v: %v", have, owned, ok)
			}
		}
	}
}

func TestPublicPagesAreNotForApps(t *testing.T) {
	s := New("x")
	s.Group("m").Public("POST /leave", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	for app, want := range map[string]int{"": 204, "crm": 403} {
		r, w := httptest.NewRequest("POST", "/v1/m/leave", nil), httptest.NewRecorder()
		r.Header.Set(AppHeader, app)
		if s.Handler().ServeHTTP(w, r); w.Code != want {
			t.Errorf("app %q: %d", app, w.Code)
		}
	}
}
