package schedules_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/schedules"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type allowAll struct{}

func (allowAll) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
}

func (allowAll) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type fakeRunner struct {
	mu     sync.Mutex
	starts []string
}

func (f *fakeRunner) Start(_ context.Context, _ server.Identity, id string, _ json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, id)
	return nil
}

func (f *fakeRunner) Check(context.Context, server.Identity, json.RawMessage) error { return nil }

func (f *fakeRunner) Delete(context.Context, server.Identity, string) error { return nil }

func (f *fakeRunner) startCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.starts...)
}

type settleCall struct {
	Tenant  string
	Subject string
	Key     string
}

type fakeNotices struct {
	mu       sync.Mutex
	notified []module.Notice
	settled  []settleCall
}

func (f *fakeNotices) Notify(_ context.Context, _ pgx.Tx, _ string, n module.Notice) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notified = append(f.notified, n)
	return nil
}

func (f *fakeNotices) Settle(_ context.Context, _ pgx.Tx, tenant, subject, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settled = append(f.settled, settleCall{Tenant: tenant, Subject: subject, Key: key})
	return nil
}

func (f *fakeNotices) snapshot() ([]module.Notice, []settleCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]module.Notice(nil), f.notified...), append([]settleCall(nil), f.settled...)
}

type env struct {
	t       *testing.T
	h       *host.Host
	handle  http.Handler
	runner  *fakeRunner
	notices *fakeNotices
	deps    module.Deps
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	runner := &fakeRunner{}
	h.Offers.Add(runner)
	notices := &fakeNotices{}
	h.Offers.Add(notices)
	h.Offers.Add(allowAll{})
	var deps module.Deps
	def := module.Definition{
		Name:     "schedules",
		Manifest: module.Manifest{Receives: []string{"runs.status"}},
		Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
			deps = d
			return schedules.Open(ctx, d)
		},
	}
	if err := h.Open(ctx, def, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	handle, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, h: h, handle: handle, runner: runner, notices: notices, deps: deps}
}

func (e *env) do(who, method, path, body string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", "t")
	r.Header.Set("X-Subject-ID", who)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (e *env) createTask(who, id, name string) {
	e.t.Helper()
	body := fmt.Sprintf(`{"name":%q,"cron":"0 9 * * *","timezone":"UTC","request":{"model":"m","messages":[{"role":"user","content":"hi"}]}}`, name)
	if code, b := e.do(who, "PUT", "/v1/schedules/tasks/"+id, body); code != 200 {
		e.t.Fatalf("create task %s: %d %s", id, code, b)
	}
}

// startRun asks for a run of the task and returns its run id.
func (e *env) startRun(who, id string, calls int) string {
	e.t.Helper()
	before := len(e.runner.startCalls())
	if code, b := e.do(who, "POST", "/v1/schedules/tasks/"+id+"/start", ""); code != 202 {
		e.t.Fatalf("start task %s: %d %s", id, code, b)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if starts := e.runner.startCalls(); len(starts) > before && len(starts) >= calls {
			run := starts[len(starts)-1]
			var list struct {
				Items []struct {
					RunID string `json:"run_id"`
				} `json:"items"`
			}
			if code, b := e.do(who, "GET", "/v1/schedules/tasks/"+id+"/starts", ""); code == 200 && json.Unmarshal([]byte(b), &list) == nil {
				for _, s := range list.Items {
					if s.RunID == run {
						return run
					}
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("task %s did not start a run", id)
	return ""
}

func (e *env) fact(f module.RunStatus) {
	e.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.h.DB, func(tx pgx.Tx) error {
		return e.deps.Enqueue(ctx, tx, "runs.status", "t", f)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) drainFacts() {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM platform.river_job
			WHERE queue = 'schedules' AND args ->> 'name' = 'runs.status'
				AND state IN ('available', 'running', 'retryable', 'scheduled')`).Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatal("schedules facts were not processed")
}

func (e *env) waitNotices(notified, settled int) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		n, s := e.notices.snapshot()
		if len(n) >= notified && len(s) >= settled {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	n, s := e.notices.snapshot()
	e.t.Fatalf("notices: %d notified, %d settled; want at least %d and %d", len(n), len(s), notified, settled)
}

func TestStatusNotices(t *testing.T) {
	e := newEnv(t)
	e.createTask("ann", "daily", "Daily report")
	run := e.startRun("ann", "daily", 1)
	key := "schedules/daily"

	// Even when the fact names someone else, the notice belongs to the
	// person who owns the task the run was started for.
	e.fact(module.RunStatus{RunID: run, Subject: "bob", Status: "waiting", Seq: 2})
	e.waitNotices(1, 0)
	n, s := e.notices.snapshot()
	if want := (module.Notice{Subject: "ann", Key: key, Kind: "waiting", Title: "Daily report", Href: "/schedules"}); n[0] != want || len(s) != 0 {
		t.Fatalf("waiting notice: %+v settled=%v, want %+v", n[0], s, want)
	}

	e.fact(module.RunStatus{RunID: run, Subject: "ann", Status: "running", Seq: 3})
	e.waitNotices(1, 1)
	_, s = e.notices.snapshot()
	if s[0] != (settleCall{Tenant: "t", Subject: "ann", Key: key}) {
		t.Fatalf("settled: %+v", s[0])
	}

	e.fact(module.RunStatus{RunID: run, Subject: "ann", Status: "completed", Seq: 5})
	e.waitNotices(2, 1)
	n, _ = e.notices.snapshot()
	if n[1].Kind != "done" || n[1].Key != key || n[1].Subject != "ann" {
		t.Fatalf("done notice: %+v", n[1])
	}

	// An older fact and a repeated one do not overwrite the newer one.
	e.fact(module.RunStatus{RunID: run, Subject: "ann", Status: "failed", Seq: 4})
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 2 || len(s) != 1 {
		t.Fatalf("older fact changed notices: %d notified, %d settled", len(n), len(s))
	}
	e.fact(module.RunStatus{RunID: run, Subject: "ann", Status: "failed", Seq: 6})
	e.waitNotices(3, 1)
	n, _ = e.notices.snapshot()
	if n[2].Kind != "failed" {
		t.Fatalf("failed notice: %+v", n[2])
	}
	e.fact(module.RunStatus{RunID: run, Subject: "ann", Status: "completed", Seq: 6})
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 3 || len(s) != 1 {
		t.Fatalf("repeated fact changed notices: %d notified, %d settled", len(n), len(s))
	}

	// A run that no schedule started is ignored.
	e.fact(module.RunStatus{RunID: "run_unknown", Subject: "ann", Status: "completed", Seq: 1})
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 3 || len(s) != 1 {
		t.Fatalf("unknown run changed notices: %d notified, %d settled", len(n), len(s))
	}

	// Another person's task gets its own notice, for that person.
	e.createTask("bob", "weekly", "Weekly report")
	bobRun := e.startRun("bob", "weekly", 2)
	e.fact(module.RunStatus{RunID: bobRun, Subject: "bob", Status: "failed", Seq: 1})
	e.waitNotices(4, 1)
	n, _ = e.notices.snapshot()
	if want := (module.Notice{Subject: "bob", Key: "schedules/weekly", Kind: "failed", Title: "Weekly report", Href: "/schedules"}); n[3] != want {
		t.Fatalf("bob's notice: %+v, want %+v", n[3], want)
	}
}
