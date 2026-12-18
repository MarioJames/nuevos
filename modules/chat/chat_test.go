package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/chat"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type allowAll struct{}

func (allowAll) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
}

func (allowAll) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type startCall struct {
	By      server.Identity
	ID      string
	Request json.RawMessage
}

type fakeRunner struct {
	mu         sync.Mutex
	starts     []startCall
	deletes    []string
	failStart  error
	failDelete func(call int, id string) error
}

func (f *fakeRunner) Start(_ context.Context, by server.Identity, id string, request json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, startCall{By: by, ID: id, Request: append(json.RawMessage(nil), request...)})
	return f.failStart
}

func (f *fakeRunner) Check(context.Context, server.Identity, json.RawMessage) error { return nil }

func (f *fakeRunner) Delete(_ context.Context, _ server.Identity, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, id)
	if f.failDelete != nil {
		return f.failDelete(len(f.deletes), id)
	}
	return nil
}

func (f *fakeRunner) setFailStart(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failStart = err
}

func (f *fakeRunner) setFailDelete(fn func(int, string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failDelete = fn
}

func (f *fakeRunner) startCalls() []startCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]startCall(nil), f.starts...)
}

func (f *fakeRunner) deleteCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deletes...)
}

func (f *fakeRunner) resetDeletes() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = nil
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

func (f *fakeNotices) Notify(_ context.Context, _ pgx.Tx, tenant string, n module.Notice) error {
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

type modelCall struct {
	By     server.Identity
	System string
	User   string
}

type fakeModels struct {
	mu     sync.Mutex
	calls  []modelCall
	answer string
	err    error
}

func (f *fakeModels) Complete(_ context.Context, by server.Identity, system, user string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, modelCall{By: by, System: system, User: user})
	return f.answer, f.err
}

func (f *fakeModels) snapshot() []modelCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]modelCall(nil), f.calls...)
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
		Name:     "chat",
		Manifest: module.Manifest{Receives: []string{"runs.status"}},
		Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
			deps = d
			return chat.Open(ctx, d)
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
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", "t")
	r.Header.Set("X-Subject-ID", who)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

type version struct {
	RunID     string    `json:"run_id"`
	CreatedAt time.Time `json:"created_at"`
}

type conv struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Agent     string    `json:"agent"`
	RunID     string    `json:"run_id"`
	Status    string    `json:"status"`
	ActiveAt  time.Time `json:"active_at"`
	CreatedAt time.Time `json:"created_at"`
	Pinned    bool      `json:"pinned"`
	Versions  []version `json:"versions"`
}

func (e *env) create(who, body string) conv {
	e.t.Helper()
	code, b := e.do(who, "POST", "/v1/chat/conversations", body)
	if code != 201 {
		e.t.Fatalf("create: %d %s", code, b)
	}
	var c conv
	if err := json.Unmarshal([]byte(b), &c); err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) get(who, id string) (int, conv) {
	e.t.Helper()
	code, b := e.do(who, "GET", "/v1/chat/conversations/"+id, "")
	if code != 200 {
		return code, conv{}
	}
	var c conv
	if err := json.Unmarshal([]byte(b), &c); err != nil {
		e.t.Fatalf("get %s: %v: %s", id, err, b)
	}
	return code, c
}

type listResult struct {
	Items []conv `json:"items"`
	Total int    `json:"total"`
}

func (e *env) list(who, query string) listResult {
	e.t.Helper()
	code, b := e.do(who, "GET", "/v1/chat/conversations"+query, "")
	if code != 200 {
		e.t.Fatalf("list: %d %s", code, b)
	}
	var l listResult
	if err := json.Unmarshal([]byte(b), &l); err != nil {
		e.t.Fatal(err)
	}
	return l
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

func (e *env) waitStatus(who, id, want string) conv {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		code, b := e.do(who, "GET", "/v1/chat/conversations/"+id, "")
		last = fmt.Sprintf("%d %s", code, b)
		if code == 200 {
			var c conv
			if json.Unmarshal([]byte(b), &c) == nil && c.Status == want {
				return c
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("conversation %s did not reach status %q: %s", id, want, last)
	return conv{}
}

func (e *env) drainFacts() {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM platform.river_job
			WHERE queue = 'chat' AND args ->> 'name' = 'runs.status'
				AND state IN ('available', 'running', 'retryable', 'scheduled')`).Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatal("chat facts were not processed")
}

func (e *env) waitTitle(who, id, want string) conv {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		code, b := e.do(who, "GET", "/v1/chat/conversations/"+id, "")
		last = fmt.Sprintf("%d %s", code, b)
		if code == 200 {
			var c conv
			if json.Unmarshal([]byte(b), &c) == nil && c.Title == want {
				return c
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("conversation %s did not reach title %q: %s", id, want, last)
	return conv{}
}

// drainWork waits until no chat job of the named work is left.
func (e *env) drainWork(name string) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM platform.river_job
			WHERE queue = 'chat' AND args ->> 'name' = $1
				AND state IN ('available', 'running', 'retryable', 'scheduled')`, name).Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("chat work %q was not processed", name)
}

func (e *env) count(table, conversationID string) int {
	e.t.Helper()
	var n int
	col := "id"
	if table == "versions" {
		col = "conversation_id"
	}
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM chat.`+table+` WHERE tenant = 't' AND `+col+` = $1`, conversationID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func decodeRequest(t *testing.T, call startCall) runRequest {
	t.Helper()
	var req runRequest
	if err := json.Unmarshal(call.Request, &req); err != nil {
		t.Fatalf("request %s: %v", call.Request, err)
	}
	return req
}

type runMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Files   []string `json:"files"`
}

type runFrom struct {
	Run   string `json:"run"`
	After int64  `json:"after"`
}

type runRequest struct {
	Agent    string       `json:"agent"`
	Model    string       `json:"model"`
	Approve  string       `json:"approve"`
	Effort   string       `json:"effort"`
	Messages []runMessage `json:"messages"`
	From     *runFrom     `json:"from"`
}

func TestCreateStartsRunAndTitle(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{
		`{"agent":"default","message":""}`,
		`{"message":"hello"}`,
		`{"agent":"default","message":"hello","approve":"everything"}`,
	} {
		if code, b := e.do("ann", "POST", "/v1/chat/conversations", body); code != 400 {
			t.Errorf("%s: %d %s, want 400", body, code, b)
		}
	}
	if calls := e.runner.startCalls(); len(calls) != 0 {
		t.Fatalf("refused requests started runs: %d", len(calls))
	}

	c := e.create("ann", `{"agent":"a_1","message":"  First   line \nsecond line","files":["file_1"],"model":"m","approve":"changes"}`)
	if !strings.HasPrefix(c.ID, "c_") || c.ID != strings.ToLower(c.ID) {
		t.Fatalf("id %q is not c_ followed by lower case", c.ID)
	}
	if !strings.HasPrefix(c.RunID, "run_") {
		t.Fatalf("run id %q", c.RunID)
	}
	if c.Title != "First line" || c.Agent != "a_1" || c.Status != "running" {
		t.Fatalf("created conversation: %+v", c)
	}
	if c.ActiveAt.IsZero() || c.CreatedAt.IsZero() {
		t.Fatalf("missing times: %+v", c)
	}
	calls := e.runner.startCalls()
	if len(calls) != 1 {
		t.Fatalf("start calls: %d", len(calls))
	}
	if calls[0].ID != c.RunID || calls[0].By.Tenant != "t" || calls[0].By.Subject != "ann" {
		t.Fatalf("start call: %+v", calls[0])
	}
	req := decodeRequest(t, calls[0])
	if req.Agent != "a_1" || req.Model != "m" || req.Approve != "changes" || req.From != nil {
		t.Fatalf("request: %+v", req)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != "user" || req.Messages[0].Content != "  First   line \nsecond line" || len(req.Messages[0].Files) != 1 || req.Messages[0].Files[0] != "file_1" {
		t.Fatalf("messages: %+v", req.Messages)
	}

	_, detail := e.get("ann", c.ID)
	if detail.Title != c.Title || detail.RunID != c.RunID || len(detail.Versions) != 1 || detail.Versions[0].RunID != c.RunID {
		t.Fatalf("detail: %+v", detail)
	}

	filesOnly := e.create("ann", `{"agent":"default","message":"","files":["file_9"]}`)
	if filesOnly.Title != "" {
		t.Fatalf("files-only title %q, want empty", filesOnly.Title)
	}
	calls = e.runner.startCalls()
	raw := string(calls[len(calls)-1].Request)
	if strings.Contains(raw, `"content"`) || strings.Contains(raw, `"model"`) || strings.Contains(raw, `"approve"`) {
		t.Fatalf("empty fields were not omitted: %s", raw)
	}
	req = decodeRequest(t, calls[len(calls)-1])
	if req.Agent != "default" || len(req.Messages) != 1 || len(req.Messages[0].Files) != 1 || req.Messages[0].Files[0] != "file_9" {
		t.Fatalf("files-only request: %+v", req)
	}

	long := strings.Repeat("中", 61)
	cn := e.create("ann", fmt.Sprintf(`{"agent":"default","message":%q}`, long))
	if !utf8.ValidString(cn.Title) || len([]rune(cn.Title)) != 60 || !strings.HasSuffix(cn.Title, "…") {
		t.Fatalf("cut title %q: valid=%v runes=%d", cn.Title, utf8.ValidString(cn.Title), len([]rune(cn.Title)))
	}
	if want := strings.Repeat("中", 59) + "…"; cn.Title != want {
		t.Fatalf("cut title %q, want %q", cn.Title, want)
	}
}

func TestListOrderSearchRenameAndPrivacy(t *testing.T) {
	e := newEnv(t)
	c1 := e.create("ann", `{"agent":"default","message":"Alpha one"}`)
	c2 := e.create("ann", `{"agent":"a_x","message":"Beta two"}`)
	c3 := e.create("ann", `{"agent":"default","message":"Gamma alpha"}`)
	if _, err := e.h.DB.Exec(context.Background(), `UPDATE chat.conversations SET active_at = now() - interval '2 minutes' WHERE id = $1`, c1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.DB.Exec(context.Background(), `UPDATE chat.conversations SET active_at = now() - interval '1 minute' WHERE id = $1`, c2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.DB.Exec(context.Background(), `UPDATE chat.conversations SET active_at = now() WHERE id = $1`, c3.ID); err != nil {
		t.Fatal(err)
	}

	all := e.list("ann", "")
	if all.Total != 3 || len(all.Items) != 3 || all.Items[0].ID != c3.ID || all.Items[1].ID != c2.ID || all.Items[2].ID != c1.ID {
		t.Fatalf("order: %+v", all.Items)
	}
	found := e.list("ann", "?search=ALPHA")
	if found.Total != 2 || len(found.Items) != 2 || found.Items[0].ID != c3.ID || found.Items[1].ID != c1.ID {
		t.Fatalf("search: %+v", found)
	}
	byAgent := e.list("ann", "?agent=a_x")
	if byAgent.Total != 1 || len(byAgent.Items) != 1 || byAgent.Items[0].ID != c2.ID {
		t.Fatalf("agent filter: %+v", byAgent)
	}
	both := e.list("ann", "?search=alpha&agent=default")
	if both.Total != 2 || len(both.Items) != 2 || both.Items[0].ID != c3.ID || both.Items[1].ID != c1.ID {
		t.Fatalf("search and agent: %+v", both)
	}
	page := e.list("ann", "?page=2&size=1")
	if page.Total != 3 || len(page.Items) != 1 || page.Items[0].ID != c2.ID {
		t.Fatalf("page: %+v", page)
	}

	code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c1.ID, `{"title":"Renamed"}`)
	if code != 200 || !strings.Contains(b, `"title":"Renamed"`) {
		t.Fatalf("rename: %d %s", code, b)
	}
	if _, detail := e.get("ann", c1.ID); detail.Title != "Renamed" {
		t.Fatalf("title after rename: %q", detail.Title)
	}

	if bob := e.list("bob", ""); bob.Total != 0 {
		t.Fatalf("bob sees %d conversations", bob.Total)
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/v1/chat/conversations/" + c1.ID, ""},
		{"PATCH", "/v1/chat/conversations/" + c1.ID, `{"title":"Bob"}`},
		{"DELETE", "/v1/chat/conversations/" + c1.ID, ""},
		{"POST", "/v1/chat/conversations/" + c1.ID + "/versions", `{"after":1,"message":"bob"}`},
		{"PUT", "/v1/chat/conversations/" + c1.ID + "/version", `{"run_id":"` + c1.RunID + `"}`},
	} {
		if code, b := e.do("bob", c.method, c.path, c.body); code != 404 {
			t.Errorf("bob %s %s: %d %s, want 404", c.method, c.path, code, b)
		}
	}
	if len(e.runner.startCalls()) != 3 || len(e.runner.deleteCalls()) != 0 {
		t.Fatalf("bob changed runs: starts=%d deletes=%d", len(e.runner.startCalls()), len(e.runner.deleteCalls()))
	}
	if code, _ := e.get("", c1.ID); code != 200 {
		t.Fatalf("a backend cannot see the conversation: %d", code)
	}
	if backend := e.list("", ""); backend.Total != 3 {
		t.Fatalf("a backend sees %d conversations, want 3", backend.Total)
	}
}

func TestFailedStartChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.runner.setFailStart(server.Invalid("unknown agent"))
	code, b := e.do("ann", "POST", "/v1/chat/conversations", `{"agent":"missing","message":"hi"}`)
	if code != 400 || !strings.Contains(b, "unknown agent") {
		t.Fatalf("failed create: %d %s", code, b)
	}
	if l := e.list("ann", ""); l.Total != 0 {
		t.Fatalf("failed create left conversations: %+v", l)
	}
	var convs, versions int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM chat.conversations`).Scan(&convs); err != nil {
		t.Fatal(err)
	}
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM chat.versions`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if convs != 0 || versions != 0 {
		t.Fatalf("failed create left rows: conversations=%d versions=%d", convs, versions)
	}

	e.runner.setFailStart(nil)
	c := e.create("ann", `{"agent":"default","message":"hello"}`)
	e.fact(module.RunStatus{RunID: c.RunID, Status: "completed", Seq: 1})
	e.waitStatus("ann", c.ID, "completed")

	e.runner.setFailStart(server.Fail(403, "forbidden", "no"))
	code, b = e.do("ann", "POST", "/v1/chat/conversations/"+c.ID+"/versions", `{"after":1,"message":"again"}`)
	if code != 403 || !strings.Contains(b, "no") {
		t.Fatalf("failed version: %d %s", code, b)
	}
	_, detail := e.get("ann", c.ID)
	if detail.RunID != c.RunID || detail.Status != "completed" || len(detail.Versions) != 1 || e.count("versions", c.ID) != 1 {
		t.Fatalf("failed version changed the conversation: %+v", detail)
	}
}

func setEqual(t *testing.T, got []string, want []string) {
	t.Helper()
	g, w := append([]string(nil), got...), append([]string(nil), want...)
	sort.Strings(g)
	sort.Strings(w)
	if strings.Join(g, ",") != strings.Join(w, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestVersionsSwitchAndStatus(t *testing.T) {
	e := newEnv(t)
	c := e.create("ann", `{"agent":"a_1","message":"first"}`)
	run1 := c.RunID

	code, b := e.do("ann", "POST", "/v1/chat/conversations/"+c.ID+"/versions", `{"after":1,"message":"second"}`)
	if code != 200 {
		t.Fatalf("version while running: %d %s", code, b)
	}
	var v2 conv
	if err := json.Unmarshal([]byte(b), &v2); err != nil {
		t.Fatal(err)
	}
	run2 := v2.RunID
	if run2 == run1 || v2.Status != "running" || v2.RunID != run2 {
		t.Fatalf("second version: %+v", v2)
	}
	calls := e.runner.startCalls()
	req := decodeRequest(t, calls[len(calls)-1])
	if req.Agent != "a_1" || req.From == nil || req.From.Run != run1 || req.From.After != 1 {
		t.Fatalf("version request: %+v", req)
	}
	if len(req.Messages) != 1 || req.Messages[0].Content != "second" {
		t.Fatalf("version message: %+v", req.Messages)
	}

	e.fact(module.RunStatus{RunID: run2, Status: "waiting", Seq: 4})
	e.waitStatus("ann", c.ID, "waiting")

	code, b = e.do("ann", "PUT", "/v1/chat/conversations/"+c.ID+"/version", `{"run_id":"`+run1+`"}`)
	if code != 200 {
		t.Fatalf("switch to first: %d %s", code, b)
	}
	var sw conv
	if err := json.Unmarshal([]byte(b), &sw); err != nil {
		t.Fatal(err)
	}
	if sw.RunID != run1 || sw.Status != "running" {
		t.Fatalf("switch to first: %+v", sw)
	}

	e.fact(module.RunStatus{RunID: run1, Status: "waiting", Seq: 5})
	e.waitStatus("ann", c.ID, "waiting")
	e.fact(module.RunStatus{RunID: run1, Status: "completed", Seq: 3})
	e.drainFacts()
	if _, now := e.get("ann", c.ID); now.Status != "waiting" {
		t.Fatalf("an older fact changed the status: %+v", now)
	}
	e.fact(module.RunStatus{RunID: run1, Status: "completed", Seq: 6})
	e.waitStatus("ann", c.ID, "completed")

	code, b = e.do("ann", "PUT", "/v1/chat/conversations/"+c.ID+"/version", `{"run_id":"`+run2+`"}`)
	if code != 200 || !strings.Contains(b, `"status":"waiting"`) {
		t.Fatalf("switch back to second: %d %s", code, b)
	}

	code, b = e.do("ann", "POST", "/v1/chat/conversations/"+c.ID+"/versions", `{"after":9,"message":"third"}`)
	if code != 200 {
		t.Fatalf("third version: %d %s", code, b)
	}
	var v3 conv
	if err := json.Unmarshal([]byte(b), &v3); err != nil {
		t.Fatal(err)
	}
	run3 := v3.RunID
	calls = e.runner.startCalls()
	req = decodeRequest(t, calls[len(calls)-1])
	if req.From == nil || req.From.Run != run2 || req.From.After != 9 {
		t.Fatalf("third version request: %+v", req)
	}
	_, detail := e.get("ann", c.ID)
	if len(detail.Versions) != 3 || detail.Versions[0].RunID != run1 || detail.Versions[1].RunID != run2 || detail.Versions[2].RunID != run3 {
		t.Fatalf("versions order: %+v", detail.Versions)
	}

	e.fact(module.RunStatus{RunID: run3, Status: "completed", Seq: 2})
	e.waitStatus("ann", c.ID, "completed")

	code, b = e.do("ann", "POST", "/v1/chat/conversations/"+c.ID+"/versions", `{"after":11}`)
	if code != 200 {
		t.Fatalf("answer again version: %d %s", code, b)
	}
	calls = e.runner.startCalls()
	req = decodeRequest(t, calls[len(calls)-1])
	if req.From == nil || req.From.Run != run3 || req.From.After != 11 || len(req.Messages) != 0 {
		t.Fatalf("answer again request: %+v", req)
	}
	if raw := string(calls[len(calls)-1].Request); strings.Contains(raw, `"messages"`) {
		t.Fatalf("empty messages were not omitted: %s", raw)
	}

	other := e.create("ann", `{"agent":"default","message":"other"}`)
	for _, runID := range []string{"run_missing", other.RunID} {
		if code, b := e.do("ann", "PUT", "/v1/chat/conversations/"+c.ID+"/version", `{"run_id":"`+runID+`"}`); code != 404 {
			t.Errorf("switch to %s: %d %s, want 404", runID, code, b)
		}
	}
}

func TestDeleteCallsRunnerForEveryVersion(t *testing.T) {
	e := newEnv(t)
	c := e.create("ann", `{"agent":"default","message":"one"}`)
	var runs []string
	runs = append(runs, c.RunID)
	for _, body := range []string{`{"after":1,"message":"two"}`, `{"after":2,"message":"three"}`} {
		code, b := e.do("ann", "POST", "/v1/chat/conversations/"+c.ID+"/versions", body)
		if code != 200 {
			t.Fatalf("version: %d %s", code, b)
		}
		var v conv
		if err := json.Unmarshal([]byte(b), &v); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, v.RunID)
	}

	e.runner.setFailDelete(func(call int, _ string) error {
		if call == 2 {
			return errors.New("runner failed")
		}
		return nil
	})
	if code, b := e.do("ann", "DELETE", "/v1/chat/conversations/"+c.ID, ""); code != 500 {
		t.Fatalf("delete with failure: %d %s, want 500", code, b)
	}
	if code, _ := e.get("ann", c.ID); code != 200 {
		t.Fatalf("conversation disappeared after a failed delete: %d", code)
	}
	if calls := e.runner.deleteCalls(); len(calls) != 2 || calls[0] != runs[0] || calls[1] != runs[1] {
		t.Fatalf("deletes before failure: %v", calls)
	}

	e.runner.setFailDelete(nil)
	e.runner.resetDeletes()
	if code, b := e.do("ann", "DELETE", "/v1/chat/conversations/"+c.ID, ""); code != 204 {
		t.Fatalf("retry delete: %d %s", code, b)
	}
	setEqual(t, e.runner.deleteCalls(), runs)
	if code, _ := e.get("ann", c.ID); code != 404 {
		t.Fatalf("get after delete: %d", code)
	}
	if e.count("conversations", c.ID) != 0 || e.count("versions", c.ID) != 0 {
		t.Fatalf("rows remain after delete")
	}
	if code, _ := e.do("ann", "DELETE", "/v1/chat/conversations/"+c.ID, ""); code != 404 {
		t.Fatalf("second delete: %d", code)
	}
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
	c := e.create("ann", `{"agent":"default","message":"Need an answer"}`)
	key := "chat/" + c.ID

	e.fact(module.RunStatus{RunID: c.RunID, Subject: "ann", Status: "waiting", Seq: 2})
	e.waitNotices(1, 0)
	n, s := e.notices.snapshot()
	if want := (module.Notice{Subject: "ann", Key: key, Kind: "waiting", Title: "Need an answer", Href: "/chat/" + c.ID}); n[0] != want || len(s) != 0 {
		t.Fatalf("waiting notice: %+v settled=%v, want %+v", n[0], s, want)
	}

	// Reading the conversation changes nothing.
	if code, _ := e.get("ann", c.ID); code != 200 {
		t.Fatalf("get: %d", code)
	}
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 1 || len(s) != 0 {
		t.Fatalf("reading the conversation changed notices: %d notified, %d settled", len(n), len(s))
	}

	// Any other status settles, even when the fact names someone else:
	// the notice belongs to the person who owns the conversation.
	e.fact(module.RunStatus{RunID: c.RunID, Subject: "bob", Status: "running", Seq: 3})
	e.waitNotices(1, 1)
	_, s = e.notices.snapshot()
	if s[0] != (settleCall{Tenant: "t", Subject: "ann", Key: key}) {
		t.Fatalf("settled: %+v", s[0])
	}

	e.fact(module.RunStatus{RunID: c.RunID, Subject: "bob", Status: "waiting", Seq: 5})
	e.waitNotices(2, 1)
	n, _ = e.notices.snapshot()
	if n[1].Subject != "ann" {
		t.Fatalf("notice went to %q, want the owner ann", n[1].Subject)
	}

	// An older fact and a repeated one do not overwrite the newer one.
	e.fact(module.RunStatus{RunID: c.RunID, Subject: "ann", Status: "completed", Seq: 4})
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 2 || len(s) != 1 {
		t.Fatalf("older fact changed notices: %d notified, %d settled", len(n), len(s))
	}
	if _, now := e.get("ann", c.ID); now.Status != "waiting" {
		t.Fatalf("older fact changed the status: %+v", now)
	}
	e.fact(module.RunStatus{RunID: c.RunID, Subject: "ann", Status: "completed", Seq: 6})
	e.waitNotices(2, 2)
	e.fact(module.RunStatus{RunID: c.RunID, Subject: "ann", Status: "waiting", Seq: 6})
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 2 || len(s) != 2 {
		t.Fatalf("repeated fact changed notices: %d notified, %d settled", len(n), len(s))
	}

	// A run that is no conversation of anyone is ignored.
	e.fact(module.RunStatus{RunID: "run_unknown", Subject: "ann", Status: "waiting", Seq: 9})
	e.drainFacts()
	if n, s := e.notices.snapshot(); len(n) != 2 || len(s) != 2 {
		t.Fatalf("unknown run changed notices: %d notified, %d settled", len(n), len(s))
	}

	// Deleting the conversation settles its notice.
	e.fact(module.RunStatus{RunID: c.RunID, Subject: "ann", Status: "waiting", Seq: 7})
	e.waitNotices(3, 2)
	if code, b := e.do("ann", "DELETE", "/v1/chat/conversations/"+c.ID, ""); code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	_, s = e.notices.snapshot()
	if len(s) != 3 || s[2] != (settleCall{Tenant: "t", Subject: "ann", Key: key}) {
		t.Fatalf("settled after delete: %+v", s)
	}
}

// signalNote is a signal as the stream carries it.
type signalNote struct {
	Tenant  string `json:"t"`
	Subject string `json:"s"`
	Topic   string `json:"m"`
}

// listener holds one connection of the test database open to hear signals.
type listener struct {
	t    *testing.T
	conn *pgxpool.Conn
}

func listen(t *testing.T, db *pgxpool.Pool) *listener {
	t.Helper()
	conn, err := db.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Release)
	if _, err := conn.Exec(context.Background(), `LISTEN nuevos_signals`); err != nil {
		t.Fatal(err)
	}
	return &listener{t: t, conn: conn}
}

func (l *listener) next() signalNote {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n, err := l.conn.Conn().WaitForNotification(ctx)
	if err != nil {
		l.t.Fatalf("no signal: %v", err)
	}
	var got signalNote
	if err := json.Unmarshal([]byte(n.Payload), &got); err != nil {
		l.t.Fatalf("signal %q: %v", n.Payload, err)
	}
	return got
}

func (l *listener) expect(topic, subject string) {
	l.t.Helper()
	if got, want := l.next(), (signalNote{Tenant: "t", Subject: subject, Topic: topic}); got != want {
		l.t.Fatalf("signal %+v, want %+v", got, want)
	}
}

func TestSignals(t *testing.T) {
	e := newEnv(t)
	l := listen(t, e.h.DB)

	c := e.create("ann", `{"agent":"default","message":"one"}`)
	l.expect("chat", "ann")

	// Renaming signals the owner.
	if code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, `{"title":"Renamed"}`); code != 200 {
		t.Fatalf("rename: %d %s", code, b)
	}
	l.expect("chat", "ann")

	// A status fact for a known conversation signals its owner.
	e.fact(module.RunStatus{RunID: c.RunID, Status: "running", Seq: 2})
	l.expect("chat", "ann")

	// An older fact changes only active_at, and still signals.
	e.fact(module.RunStatus{RunID: c.RunID, Status: "completed", Seq: 1})
	l.expect("chat", "ann")

	// Switching the version signals too.
	if code, b := e.do("ann", "PUT", "/v1/chat/conversations/"+c.ID+"/version", `{"run_id":"`+c.RunID+`"}`); code != 200 {
		t.Fatalf("switch: %d %s", code, b)
	}
	l.expect("chat", "ann")

	// Deleting signals the owner.
	if code, b := e.do("ann", "DELETE", "/v1/chat/conversations/"+c.ID, ""); code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	l.expect("chat", "ann")
}

func ids(items []conv) []string {
	out := make([]string, len(items))
	for i, c := range items {
		out[i] = c.ID
	}
	return out
}

func TestPinOrderAndPaging(t *testing.T) {
	e := newEnv(t)
	c1 := e.create("ann", `{"agent":"default","message":"One"}`)
	c2 := e.create("ann", `{"agent":"default","message":"Two"}`)
	c3 := e.create("ann", `{"agent":"default","message":"Three"}`)
	c4 := e.create("ann", `{"agent":"default","message":"Four"}`)

	// Pinning is off at first.
	if _, detail := e.get("ann", c1.ID); detail.Pinned {
		t.Fatalf("new conversation is pinned: %+v", detail)
	}
	// Pin c1, then c2 through the API.
	for _, c := range []conv{c1, c2} {
		code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, `{"pinned":true}`)
		if code != 200 || !strings.Contains(b, `"pinned":true`) {
			t.Fatalf("pin %s: %d %s", c.ID, code, b)
		}
	}
	// Deterministic times: c2 pinned newest, c1 next; c4 is the most active
	// overall but stays behind the pinned ones.
	ctx := context.Background()
	for _, set := range []struct{ id, sql string }{
		{c1.ID, `UPDATE chat.conversations SET pinned_at = '2026-01-01 10:00+00', active_at = '2026-01-01 08:00+00' WHERE id = $1`},
		{c2.ID, `UPDATE chat.conversations SET pinned_at = '2026-01-01 11:00+00', active_at = '2026-01-01 07:00+00' WHERE id = $1`},
		{c3.ID, `UPDATE chat.conversations SET active_at = '2026-01-01 12:00+00' WHERE id = $1`},
		{c4.ID, `UPDATE chat.conversations SET active_at = '2026-01-01 13:00+00' WHERE id = $1`},
	} {
		if _, err := e.h.DB.Exec(ctx, set.sql, set.id); err != nil {
			t.Fatal(err)
		}
	}

	all := e.list("ann", "")
	if all.Total != 4 || strings.Join(ids(all.Items), ",") != strings.Join([]string{c2.ID, c1.ID, c4.ID, c3.ID}, ",") {
		t.Fatalf("order: %+v", ids(all.Items))
	}
	if !all.Items[0].Pinned || !all.Items[1].Pinned || all.Items[2].Pinned || all.Items[3].Pinned {
		t.Fatalf("pinned flags: %+v", all.Items)
	}
	// A page that ends inside the pinned ones, one crossing the boundary,
	// and the rest.
	for _, page := range []struct {
		query string
		want  []string
	}{
		{"?page=1&size=2", []string{c2.ID, c1.ID}},
		{"?page=2&size=2", []string{c4.ID, c3.ID}},
		{"?page=1&size=3", []string{c2.ID, c1.ID, c4.ID}},
		{"?page=2&size=3", []string{c3.ID}},
		{"?page=2&size=1", []string{c1.ID}},
	} {
		got := e.list("ann", page.query)
		if got.Total != 4 || strings.Join(ids(got.Items), ",") != strings.Join(page.want, ",") {
			t.Errorf("%s: got %v, want %v", page.query, ids(got.Items), page.want)
		}
	}

	// Unpinning puts c2 back in activity order.
	if code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c2.ID, `{"pinned":false}`); code != 200 || !strings.Contains(b, `"pinned":false`) {
		t.Fatalf("unpin: %d %s", code, b)
	}
	if _, detail := e.get("ann", c2.ID); detail.Pinned {
		t.Fatalf("c2 still pinned: %+v", detail)
	}
	rest := e.list("ann", "")
	if strings.Join(ids(rest.Items), ",") != strings.Join([]string{c1.ID, c4.ID, c3.ID, c2.ID}, ",") {
		t.Fatalf("order after unpin: %+v", ids(rest.Items))
	}
}

func TestPatchValidation(t *testing.T) {
	e := newEnv(t)
	c := e.create("ann", `{"agent":"default","message":"Hello there"}`)

	for _, body := range []string{`{}`, `{"title":""}`, `{"title":null}`, `{"pinned":null}`} {
		if code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, body); code != 400 {
			t.Errorf("%s: %d %s, want 400", body, code, b)
		}
	}
	// Both fields at once.
	code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, `{"title":"Both changed","pinned":true}`)
	if code != 200 || !strings.Contains(b, `"title":"Both changed"`) || !strings.Contains(b, `"pinned":true`) {
		t.Fatalf("both fields: %d %s", code, b)
	}
	// Title alone leaves the pin alone.
	if code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, `{"title":"Title only"}`); code != 200 {
		t.Fatalf("title only: %d %s", code, b)
	}
	if _, detail := e.get("ann", c.ID); detail.Title != "Title only" || !detail.Pinned {
		t.Fatalf("after title only: %+v", detail)
	}
	// Pin alone leaves the title alone.
	if code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, `{"pinned":false}`); code != 200 {
		t.Fatalf("pin only: %d %s", code, b)
	}
	if _, detail := e.get("ann", c.ID); detail.Title != "Title only" || detail.Pinned {
		t.Fatalf("after pin only: %+v", detail)
	}
	// Somebody else's conversation stays invisible.
	if code, _ := e.do("bob", "PATCH", "/v1/chat/conversations/"+c.ID, `{"pinned":true}`); code != 404 {
		t.Errorf("bob pin: %d, want 404", code)
	}
	if code, _ := e.do("ann", "PATCH", "/v1/chat/conversations/c_missing", `{"pinned":true}`); code != 404 {
		t.Errorf("pin missing: %d, want 404", code)
	}
}

func TestEffort(t *testing.T) {
	e := newEnv(t)
	for _, effort := range []string{"low", "medium", "high"} {
		before := len(e.runner.startCalls())
		c := e.create("ann", fmt.Sprintf(`{"agent":"default","message":"think %s","effort":%q}`, effort, effort))
		calls := e.runner.startCalls()
		if len(calls) != before+1 {
			t.Fatalf("%s: %d starts, want %d", effort, len(calls), before+1)
		}
		req := decodeRequest(t, calls[len(calls)-1])
		if req.Effort != effort || calls[len(calls)-1].ID != c.RunID {
			t.Fatalf("%s: request effort %q: %+v", effort, req.Effort, req)
		}
	}
	// Without effort the field stays out of the request.
	plain := e.create("ann", `{"agent":"default","message":"plain"}`)
	calls := e.runner.startCalls()
	if raw := string(calls[len(calls)-1].Request); strings.Contains(raw, `"effort"`) || calls[len(calls)-1].ID != plain.RunID {
		t.Fatalf("effort sent without a choice: %s", raw)
	}
	// Anything else is refused before a run starts, on create and on a version.
	before := len(e.runner.startCalls())
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/v1/chat/conversations", `{"agent":"default","message":"x","effort":"extreme"}`},
		{"POST", "/v1/chat/conversations/" + plain.ID + "/versions", `{"after":1,"message":"x","effort":"max"}`},
	} {
		if code, b := e.do("ann", tc.method, tc.path, tc.body); code != 400 {
			t.Errorf("%s %s: %d %s, want 400", tc.method, tc.path, code, b)
		}
	}
	if got := len(e.runner.startCalls()); got != before {
		t.Fatalf("refused effort started runs: %d starts, want %d", got, before)
	}
	// A version carries its effort as well.
	code, b := e.do("ann", "POST", "/v1/chat/conversations/"+plain.ID+"/versions", `{"after":1,"message":"again","effort":"low"}`)
	if code != 200 {
		t.Fatalf("version with effort: %d %s", code, b)
	}
	calls = e.runner.startCalls()
	if req := decodeRequest(t, calls[len(calls)-1]); req.Effort != "low" {
		t.Fatalf("version effort %q, want low", req.Effort)
	}
}

func TestGeneratedTitle(t *testing.T) {
	e := newEnv(t)
	models := &fakeModels{answer: "“Quarterly growth plan.”"}
	e.h.Offers.Add(models)

	message := "We need a plan to grow subscriptions in the next quarter, please draft one with milestones."
	c := e.create("ann", fmt.Sprintf(`{"agent":"default","message":%q}`, message))
	if c.Title != titlePrefix(message) {
		t.Fatalf("first title %q, want the cut first message", c.Title)
	}
	e.fact(module.RunStatus{RunID: c.RunID, Status: "completed", Seq: 1})
	got := e.waitTitle("ann", c.ID, "Quarterly growth plan")
	if got.Title != "Quarterly growth plan" {
		t.Fatalf("generated title: %+v", got)
	}
	calls := models.snapshot()
	if len(calls) != 1 {
		t.Fatalf("model calls: %d, want 1", len(calls))
	}
	if calls[0].By.Tenant != "t" || calls[0].By.Subject != "ann" {
		t.Fatalf("model call identity: %+v, want tenant t subject ann", calls[0].By)
	}
	// The message is quoted, not sent as a question the model would answer.
	if !strings.Contains(calls[0].System, "Do not answer it") {
		t.Fatalf("system prompt: %q", calls[0].System)
	}
	if want := "<message>\n" + message + "\n</message>"; calls[0].User != want {
		t.Fatalf("user message: %q, want %q", calls[0].User, want)
	}

	// A later answer of the first version does not ask again.
	e.fact(module.RunStatus{RunID: c.RunID, Status: "completed", Seq: 5})
	e.drainWork("title")
	if n := len(models.snapshot()); n != 1 {
		t.Fatalf("model calls after a later answer: %d, want 1", n)
	}

	// Only the first version generates a title.
	code, b := e.do("ann", "POST", "/v1/chat/conversations/"+c.ID+"/versions", `{"after":1,"message":"and shorter"}`)
	if code != 200 {
		t.Fatalf("second version: %d %s", code, b)
	}
	var v2 conv
	if err := json.Unmarshal([]byte(b), &v2); err != nil {
		t.Fatal(err)
	}
	e.fact(module.RunStatus{RunID: v2.RunID, Status: "completed", Seq: 1})
	e.drainWork("title")
	if _, detail := e.get("ann", c.ID); detail.Title != "Quarterly growth plan" {
		t.Fatalf("second version changed the title: %+v", detail)
	}
	if n := len(models.snapshot()); n != 1 {
		t.Fatalf("model calls after second version: %d, want 1", n)
	}

	// An empty answer keeps the first title.
	models.mu.Lock()
	models.answer = "  \n "
	models.mu.Unlock()
	empty := e.create("ann", `{"agent":"default","message":"A plain first message"}`)
	e.fact(module.RunStatus{RunID: empty.RunID, Status: "completed", Seq: 1})
	e.drainWork("title")
	if _, detail := e.get("ann", empty.ID); detail.Title != "A plain first message" {
		t.Fatalf("empty answer changed the title: %+v", detail)
	}
}

// titlePrefix is the first title of a one-line message: the message itself,
// cut at 60 characters with an ellipsis. All test messages here fit.
func titlePrefix(message string) string {
	runes := []rune(message)
	if len(runes) <= 60 {
		return message
	}
	return string(runes[:59]) + "…"
}

func TestGeneratedTitleKeepsRenamed(t *testing.T) {
	e := newEnv(t)
	models := &fakeModels{answer: "Generated words"}
	e.h.Offers.Add(models)

	c := e.create("ann", `{"agent":"default","message":"Something to rename"}`)
	if code, b := e.do("ann", "PATCH", "/v1/chat/conversations/"+c.ID, `{"title":"My own title"}`); code != 200 {
		t.Fatalf("rename: %d %s", code, b)
	}
	e.fact(module.RunStatus{RunID: c.RunID, Status: "completed", Seq: 1})
	e.drainWork("title")
	if _, detail := e.get("ann", c.ID); detail.Title != "My own title" {
		t.Fatalf("renamed title was overwritten: %+v", detail)
	}
	if calls := models.snapshot(); len(calls) != 0 {
		t.Fatalf("model was asked for a renamed conversation: %+v", calls)
	}
}

func TestGeneratedTitleWithoutModels(t *testing.T) {
	e := newEnv(t) // no Models offer
	c := e.create("ann", `{"agent":"default","message":"Kept as it is"}`)
	e.fact(module.RunStatus{RunID: c.RunID, Status: "completed", Seq: 1})
	e.drainWork("title")
	if _, detail := e.get("ann", c.ID); detail.Title != "Kept as it is" {
		t.Fatalf("title changed without a model offer: %+v", detail)
	}
}
