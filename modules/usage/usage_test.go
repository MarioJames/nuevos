package usage_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	usagepkg "github.com/MarioJames/nuevos/modules/usage"
	internalusage "github.com/MarioJames/nuevos/modules/usage/internal/usage"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type roleAccess struct{}

func (roleAccess) Grants(_ context.Context, _, subject string) (server.Grants, error) {
	switch subject {
	case "ann", "bob":
		return server.Grants{"usage:read": server.Own}, nil
	case "member": // the grants the access module gives a member
		return server.Grants{"*:read": server.All, "*:write": server.Own, "usage:read": server.Own}, nil
	case "boss":
		return server.Grants{"usage:read": server.All}, nil
	}
	return server.Grants{}, nil
}

func (roleAccess) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type env struct {
	t      *testing.T
	h      *host.Host
	handle http.Handler
	deps   module.Deps
}

func newEnv(t *testing.T, access ...server.Access) *env {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	if len(access) > 0 {
		h.Offers.Add(access[0])
	}
	var deps module.Deps
	def := module.Definition{
		Name:     "usage",
		Manifest: module.Manifest{Receives: []string{"runs.status", "runs.usage"}},
		Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
			deps = d
			return usagepkg.Open(ctx, d)
		},
	}
	if err := h.Open(ctx, def, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	handle, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, h: h, handle: handle, deps: deps}
}

func (e *env) get(tenant, who, path string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", tenant)
	if who != "" {
		r.Header.Set("X-Subject-ID", who)
	}
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (e *env) fact(tenant string, f module.RunStatus) {
	e.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.h.DB, func(tx pgx.Tx) error {
		return e.deps.Enqueue(ctx, tx, "runs.status", tenant, f)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) usageFact(tenant string, f module.ModelUsage) {
	e.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.h.DB, func(tx pgx.Tx) error {
		return e.deps.Enqueue(ctx, tx, "runs.usage", tenant, f)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) drain() {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM platform.river_job
			WHERE queue = 'usage' AND args ->> 'name' IN ('runs.status', 'runs.usage')
				AND state IN ('available', 'running', 'retryable', 'scheduled')`).Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatal("usage facts were not processed")
}

func (e *env) save(tenant string, at time.Time, f module.RunStatus) module.Save {
	e.t.Helper()
	svc := &internalusage.Service{DB: e.h.DB, Now: func() time.Time { return at }}
	data, err := json.Marshal(f)
	if err != nil {
		e.t.Fatal(err)
	}
	save, err := svc.Status(context.Background(), module.Task{Tenant: tenant, Data: data})
	if err != nil {
		e.t.Fatal(err)
	}
	if save == nil {
		e.t.Fatal("status returned no save")
	}
	return save
}

func (e *env) apply(tenant string, at time.Time, f module.RunStatus) {
	e.t.Helper()
	save := e.save(tenant, at, f)
	if err := pgx.BeginFunc(context.Background(), e.h.DB, func(tx pgx.Tx) error {
		return save(context.Background(), tx)
	}); err != nil {
		e.t.Fatal(err)
	}
}

type sumTotal struct {
	Runs         int64 `json:"runs"`
	InputTokens  int64 `json:"input_tokens"`
	CachedTokens int64 `json:"cached_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

type sumDay struct {
	Day          string `json:"day"`
	Runs         int64  `json:"runs"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type sumModel struct {
	Model        string `json:"model"`
	Runs         int64  `json:"runs"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type sumAgent struct {
	Agent        string `json:"agent"`
	Runs         int64  `json:"runs"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type sumSummary struct {
	Scope  string     `json:"scope"`
	Total  sumTotal   `json:"total"`
	Days   []sumDay   `json:"days"`
	Models []sumModel `json:"models"`
	Agents []sumAgent `json:"agents"`
}

func (e *env) summary(tenant, who, query string) sumSummary {
	e.t.Helper()
	code, b := e.get(tenant, who, "/v1/usage/summary"+query)
	if code != 200 {
		e.t.Fatalf("summary %s: %d %s", query, code, b)
	}
	var out sumSummary
	if err := json.Unmarshal([]byte(b), &out); err != nil {
		e.t.Fatalf("decode summary %q: %v", b, err)
	}
	return out
}

func dayOf(t *testing.T, s sumSummary, day string) sumDay {
	t.Helper()
	for _, d := range s.Days {
		if d.Day == day {
			return d
		}
	}
	t.Fatalf("day %s is missing: %+v", day, s.Days)
	return sumDay{}
}

func TestFactsTwiceOutOfOrderAndUnknownRun(t *testing.T) {
	e := newEnv(t)
	base := module.RunStatus{RunID: "r1", Subject: "ann", Model: "m1", Agent: "default", Seq: 1, InputTokens: 100, CachedTokens: 20, OutputTokens: 10}
	// Two copies of the first fact may be handled at the same time.
	e.fact("t", base)
	e.fact("t", base)
	e.drain()

	now := e.summary("t", "", "")
	if now.Scope != "all" {
		t.Fatalf("backend scope: %q", now.Scope)
	}
	if now.Total != (sumTotal{Runs: 1, InputTokens: 100, CachedTokens: 20, OutputTokens: 10}) {
		t.Fatalf("duplicate fact: %+v", now.Total)
	}
	if len(now.Models) != 1 || now.Models[0].Model != "m1" || now.Models[0].InputTokens != 100 {
		t.Fatalf("model totals: %+v", now.Models)
	}
	if len(now.Agents) != 1 || now.Agents[0].Agent != "default" || now.Agents[0].Runs != 1 {
		t.Fatalf("agent totals: %+v", now.Agents)
	}
	if last := now.Days[len(now.Days)-1]; last.Day != time.Now().UTC().Format("2006-01-02") || last.Runs != 1 {
		t.Fatalf("last day: %+v", last)
	}

	// A newer fact followed by an older one: only the newer counts.
	newer := base
	newer.Seq, newer.InputTokens, newer.CachedTokens, newer.OutputTokens = 3, 180, 40, 30
	older := base
	older.Seq, older.InputTokens, older.CachedTokens, older.OutputTokens = 2, 140, 30, 20
	e.fact("t", newer)
	e.fact("t", older)
	e.drain()
	if got := e.summary("t", "", "").Total; got != (sumTotal{Runs: 1, InputTokens: 180, CachedTokens: 40, OutputTokens: 30}) {
		t.Fatalf("out of order facts: %+v", got)
	}

	// A run seen for the first time with a higher seq counts its whole total and one run.
	unknown := module.RunStatus{RunID: "r_unknown", Subject: "ann", Model: "m2", Agent: "a_2", Seq: 5, InputTokens: 50, CachedTokens: 5, OutputTokens: 7}
	e.fact("t", unknown)
	e.drain()
	got := e.summary("t", "", "")
	if got.Total != (sumTotal{Runs: 2, InputTokens: 230, CachedTokens: 45, OutputTokens: 37}) {
		t.Fatalf("unknown run: %+v", got.Total)
	}
	if len(got.Models) != 2 || got.Models[0].Model != "m1" || got.Models[1].Model != "m2" {
		t.Fatalf("models order: %+v", got.Models)
	}
}

func TestConcurrentFactsForSameRun(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	race := func(t *testing.T, first, second module.RunStatus) {
		t.Helper()
		tx, err := e.h.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.save("t", at, first)(ctx, tx); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- pgx.BeginFunc(ctx, e.h.DB, func(tx pgx.Tx) error {
				return e.save("t", at, second)(ctx, tx)
			})
		}()
		select {
		case err := <-done:
			t.Fatalf("second fact finished while the first transaction was open: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("second fact did not finish")
		}
	}

	// Newer fact arrives while the first fact is still open.
	race(t,
		module.RunStatus{RunID: "r1", Subject: "ann", Model: "m", Seq: 1, InputTokens: 50, CachedTokens: 5, OutputTokens: 5},
		module.RunStatus{RunID: "r1", Subject: "ann", Model: "m", Seq: 2, InputTokens: 120, CachedTokens: 20, OutputTokens: 15},
	)
	if got := e.summary("t", "", "?from=2026-12-10&to=2026-12-10").Total; got != (sumTotal{Runs: 1, InputTokens: 120, CachedTokens: 20, OutputTokens: 15}) {
		t.Fatalf("newer concurrent fact: %+v", got)
	}

	// Older fact arrives while the newer fact is still open.
	race(t,
		module.RunStatus{RunID: "r2", Subject: "ann", Model: "m", Seq: 2, InputTokens: 200, CachedTokens: 0, OutputTokens: 20},
		module.RunStatus{RunID: "r2", Subject: "ann", Model: "m", Seq: 1, InputTokens: 80, CachedTokens: 0, OutputTokens: 8},
	)
	if got := e.summary("t", "", "?from=2026-12-10&to=2026-12-10").Total; got != (sumTotal{Runs: 2, InputTokens: 320, CachedTokens: 20, OutputTokens: 35}) {
		t.Fatalf("older concurrent fact: %+v", got)
	}
}

func TestDayBoundary(t *testing.T) {
	e := newEnv(t)
	first := time.Date(2026, 12, 10, 23, 59, 0, 0, time.UTC)
	e.apply("t", first, module.RunStatus{RunID: "r1", Subject: "ann", Model: "m1", Agent: "a1", Seq: 1, InputTokens: 100, CachedTokens: 10, OutputTokens: 10})
	next := time.Date(2026, 12, 11, 0, 1, 0, 0, time.UTC)
	e.apply("t", next, module.RunStatus{RunID: "r1", Subject: "ann", Model: "m1", Agent: "a1", Seq: 2, InputTokens: 150, CachedTokens: 20, OutputTokens: 20})
	e.apply("t", next, module.RunStatus{RunID: "r2", Subject: "ann", Model: "m2", Agent: "", Seq: 1, InputTokens: 40, CachedTokens: 0, OutputTokens: 5})

	got := e.summary("t", "", "?from=2026-12-10&to=2026-12-11")
	if len(got.Days) != 2 {
		t.Fatalf("days: %+v", got.Days)
	}
	if d := dayOf(t, got, "2026-12-10"); d != (sumDay{Day: "2026-12-10", Runs: 1, InputTokens: 100, CachedTokens: 10, OutputTokens: 10}) {
		t.Fatalf("first day: %+v", d)
	}
	if d := dayOf(t, got, "2026-12-11"); d != (sumDay{Day: "2026-12-11", Runs: 1, InputTokens: 90, CachedTokens: 10, OutputTokens: 15}) {
		t.Fatalf("second day: %+v", d)
	}
	if got.Total != (sumTotal{Runs: 2, InputTokens: 190, CachedTokens: 20, OutputTokens: 25}) {
		t.Fatalf("total: %+v", got.Total)
	}
	if len(got.Agents) != 2 || got.Agents[1].Agent != "" {
		t.Fatalf("agents: %+v", got.Agents)
	}
}

func TestSummaryScopeAndWorkspace(t *testing.T) {
	e := newEnv(t, roleAccess{})
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	e.apply("t", at, module.RunStatus{RunID: "r1", Subject: "ann", Model: "m1", Agent: "default", Seq: 1, InputTokens: 100, CachedTokens: 20, OutputTokens: 10})
	e.apply("t", time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), module.RunStatus{RunID: "r2", Subject: "bob", Model: "m2", Agent: "", Seq: 1, InputTokens: 50, CachedTokens: 0, OutputTokens: 5})
	e.apply("other", at, module.RunStatus{RunID: "r3", Subject: "ann", Model: "m1", Agent: "default", Seq: 1, InputTokens: 999, CachedTokens: 0, OutputTokens: 999})

	own := e.summary("t", "ann", "?from=2026-12-10&to=2026-12-11")
	if own.Scope != "own" {
		t.Fatalf("own scope: %q", own.Scope)
	}
	if own.Total != (sumTotal{Runs: 1, InputTokens: 100, CachedTokens: 20, OutputTokens: 10}) {
		t.Fatalf("own: %+v", own.Total)
	}
	if len(own.Models) != 1 || own.Models[0].Model != "m1" || len(own.Agents) != 1 || own.Agents[0].Agent != "default" {
		t.Fatalf("own breakdown: %+v %+v", own.Models, own.Agents)
	}
	if d := dayOf(t, own, "2026-12-11"); d.Runs != 0 || d.InputTokens != 0 {
		t.Fatalf("day without use: %+v", d)
	}
	if mine := e.summary("t", "ann", "?from=2026-12-10&to=2026-12-11&mine=true"); mine.Total != own.Total {
		t.Fatalf("own with mine: %+v", mine.Total)
	}
	// A member's usage:read own narrows the wildcard read to their own runs.
	if member := e.summary("t", "member", "?from=2026-12-10&to=2026-12-11"); member.Scope != "own" || member.Total != (sumTotal{}) {
		t.Fatalf("member: %q %+v", member.Scope, member.Total)
	}

	all := e.summary("t", "boss", "?from=2026-12-10&to=2026-12-11")
	if all.Scope != "all" {
		t.Fatalf("all scope: %q", all.Scope)
	}
	if all.Total != (sumTotal{Runs: 2, InputTokens: 150, CachedTokens: 20, OutputTokens: 15}) {
		t.Fatalf("all: %+v", all.Total)
	}
	if len(all.Models) != 2 || all.Models[0].Model != "m1" || all.Models[1].Model != "m2" {
		t.Fatalf("all models: %+v", all.Models)
	}
	if len(all.Agents) != 2 || all.Agents[0].Agent != "default" || all.Agents[1].Agent != "" {
		t.Fatalf("all agents: %+v", all.Agents)
	}

	code, b := e.get("t", "boss", "/v1/usage/summary?from=2026-12-10&to=2026-12-11&mine=true")
	if code != 200 {
		t.Fatalf("boss mine: %d %s", code, b)
	}
	var bossMine sumSummary
	if err := json.Unmarshal([]byte(b), &bossMine); err != nil {
		t.Fatal(err)
	}
	if bossMine.Scope != "own" || bossMine.Total != (sumTotal{Runs: 0}) || len(bossMine.Days) != 2 || !strings.Contains(b, `"models":[]`) || !strings.Contains(b, `"agents":[]`) {
		t.Fatalf("boss mine: %s", b)
	}

	if code, _ := e.get("t", "carol", "/v1/usage/summary"); code != 403 {
		t.Fatalf("without permission: %d, want 403", code)
	}

	other := e.summary("other", "", "?from=2026-12-10&to=2026-12-11")
	if other.Total != (sumTotal{Runs: 1, InputTokens: 999, OutputTokens: 999}) {
		t.Fatalf("other workspace: %+v", other.Total)
	}

	def := e.summary("other", "", "")
	if len(def.Days) != 30 {
		t.Fatalf("default days: %d, want 30", len(def.Days))
	}
	today := time.Now().UTC()
	if def.Days[0].Day != today.AddDate(0, 0, -29).Format("2006-01-02") || def.Days[29].Day != today.Format("2006-01-02") {
		t.Fatalf("default range: %s .. %s", def.Days[0].Day, def.Days[len(def.Days)-1].Day)
	}
	if code, b := e.get("other", "", "/v1/usage/summary?from=2026-12-11&to=2026-12-10"); code != 400 || !strings.Contains(b, "from") {
		t.Fatalf("reversed range: %d %s", code, b)
	}
	if code, b := e.get("other", "", "/v1/usage/summary?from=1969-01-01&to=1970-01-02"); code != 400 || !strings.Contains(b, "366") {
		t.Fatalf("long range: %d %s", code, b)
	}
	if code, b := e.get("other", "", "/v1/usage/summary?from=not-a-day"); code != 400 {
		t.Fatalf("bad date: %d %s", code, b)
	}
	if code, b := e.get("other", "", "/v1/usage/summary?from=1969-01-01&to=1970-01-01"); code != 200 {
		t.Fatalf("366 days: %d %s", code, b)
	}
}

func TestModelUsageFact(t *testing.T) {
	e := newEnv(t)
	e.usageFact("t", module.ModelUsage{Subject: "ann", Model: "small", InputTokens: 10, CachedTokens: 4, OutputTokens: 5})
	e.drain()

	today := time.Now().UTC().Format("2006-01-02")
	got := e.summary("t", "", "")
	if d := dayOf(t, got, today); d != (sumDay{Day: today, Runs: 0, InputTokens: 10, CachedTokens: 4, OutputTokens: 5}) {
		t.Fatalf("day: %+v", d)
	}
	if got.Total != (sumTotal{Runs: 0, InputTokens: 10, CachedTokens: 4, OutputTokens: 5}) {
		t.Fatalf("total: %+v", got.Total)
	}
	if len(got.Models) != 1 || got.Models[0] != (sumModel{Model: "small", Runs: 0, InputTokens: 10, CachedTokens: 4, OutputTokens: 5}) {
		t.Fatalf("models: %+v", got.Models)
	}
	var runs int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM usage.runs WHERE tenant = 't'`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 0 {
		t.Fatalf("usage.runs rows: %d, want 0", runs)
	}

	// Another call on the same day and model adds its tokens and no run.
	e.usageFact("t", module.ModelUsage{Subject: "ann", Model: "small", InputTokens: 7, OutputTokens: 3})
	e.drain()
	got = e.summary("t", "", "")
	if d := dayOf(t, got, today); d != (sumDay{Day: today, Runs: 0, InputTokens: 17, CachedTokens: 4, OutputTokens: 8}) {
		t.Fatalf("day after second fact: %+v", d)
	}
	if len(got.Models) != 1 || got.Models[0] != (sumModel{Model: "small", Runs: 0, InputTokens: 17, CachedTokens: 4, OutputTokens: 8}) {
		t.Fatalf("models after second fact: %+v", got.Models)
	}

	// A model row that already counts runs keeps its run count.
	e.apply("t", time.Now().UTC(), module.RunStatus{RunID: "r1", Subject: "ann", Model: "small", Agent: "", Seq: 1, InputTokens: 100, OutputTokens: 10})
	e.usageFact("t", module.ModelUsage{Subject: "ann", Model: "small", InputTokens: 1, OutputTokens: 1})
	e.drain()
	got = e.summary("t", "", "")
	if d := dayOf(t, got, today); d.Runs != 1 || d.InputTokens != 118 || d.CachedTokens != 4 || d.OutputTokens != 19 {
		t.Fatalf("day with run and usage fact: %+v", d)
	}
}

func TestCleanupRemovesOldRuns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	e.apply("t", at, module.RunStatus{RunID: "r1", Subject: "ann", Model: "m", Seq: 1, InputTokens: 100, OutputTokens: 10})
	if _, err := e.h.DB.Exec(ctx, `UPDATE usage.runs SET updated_at = now() - interval '91 days' WHERE tenant = 't' AND run_id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	svc := &internalusage.Service{DB: e.h.DB}
	save, err := svc.Cleanup(ctx, module.Task{})
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, e.h.DB, func(tx pgx.Tx) error { return save(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.h.DB.QueryRow(ctx, `SELECT count(*) FROM usage.runs WHERE tenant = 't'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("old runs left: %d", n)
	}
	// A late fact starts the run over, so its whole total is counted again.
	e.apply("t", at, module.RunStatus{RunID: "r1", Subject: "ann", Model: "m", Seq: 2, InputTokens: 150, OutputTokens: 15})
	got := e.summary("t", "", "?from=2026-12-10&to=2026-12-10").Total
	if got != (sumTotal{Runs: 2, InputTokens: 250, OutputTokens: 25}) {
		t.Fatalf("after cleanup: %+v", got)
	}
}
