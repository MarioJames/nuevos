package api_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type members map[string]server.Grants

func (members) Name(context.Context, string) (string, error) { return "", nil }

func (m members) Grants(_ context.Context, _, subject string) (server.Grants, error) {
	if g, ok := m[subject]; ok {
		return g, nil
	}
	return nil, server.Fail(403, "not_a_member", "not a member")
}

// Other modules start runs through this. Work that is tried again must not start
// a second run, and the person must still be allowed to.
func TestRunnerStartsOnce(t *testing.T) {
	ctx := context.Background()
	m := newFakeModel(t, textReply("done"), textReply("twice"))
	st, err := store.Open(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := server.New("test", server.Backend(key))
	srv.Access = members{"ann": {"*:write": server.All}, "eve": {"*:read": server.All}}
	engine := run.NewEngine(st, run.Options{Rights: srv.Rights, Models: map[string]llm.Model{"m": {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "m"}}})
	offers := &module.Offers{}
	handler := api.New(st, engine, srv, offers, key)
	runner, _ := module.Find[module.Runner](offers)
	defer engine.Close(ctx)
	ann, body := server.Identity{Tenant: "tenant-a", Subject: "ann"}, []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	for range 3 {
		if err := runner.Start(ctx, ann, "run_x", body); err != nil {
			t.Fatal(err)
		}
	}
	web := httptest.NewServer(handler)
	defer web.Close()
	client{t, web.URL, "tenant-a", engine, st}.waitFor("run_x", run.Completed)
	if err := runner.Check(ctx, ann, body); err != nil {
		t.Fatal(err)
	}
	if m.calls() != 1 {
		t.Fatal("the model was asked", m.calls(), "times")
	}
	for who, request := range map[string]string{"eve": string(body), "gone": string(body), "ann": `{"model":"nope"}`} {
		by := server.Identity{Tenant: "tenant-a", Subject: who}
		for _, err := range []error{runner.Check(ctx, by, []byte(request)), runner.Start(ctx, by, "run_"+who, []byte(request))} {
			if e, ok := errors.AsType[*server.Error](err); !ok || e.Status >= http.StatusInternalServerError {
				t.Errorf("%s: %v", who, err)
			}
		}
	}
}
