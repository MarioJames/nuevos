package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func (c client) upload(name string, data []byte) module.File {
	c.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	w, _ := form.CreateFormFile("file", name)
	_, _ = w.Write(data)
	form.Close()
	req, _ := http.NewRequest("POST", c.url+"/v1/runs/files", &body)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Tenant-ID", c.tenant)
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var f module.File
	if res.StatusCode != http.StatusCreated || json.Unmarshal(b, &f) != nil {
		c.t.Fatalf("upload: %d %s", res.StatusCode, b)
	}
	return f
}

func (m *fakeModel) history(i int) string {
	b, _ := json.Marshal(m.request(i)["messages"])
	return string(b)
}

func (c client) events(id string) []sse {
	_, b := c.do("GET", "/v1/runs/"+id+"/events", "")
	return parseSSE(b)
}

// echo is a fast server tool that answers at once.
type echo struct{}

func (echo) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{Name: "echo", Needs: "read", Description: "Echo.", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}}, nil
}

func (echo) Call(context.Context, module.Scope, string, string) (string, error) {
	return "echoed", nil
}

// A message that was accepted while the run works is never lost: not between two
// steps, and not when it arrives while the model gives its last answer.
func TestMessagesWhileRunning(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "echo__echo", `{}`}), textReply("first answer"), textReply("second answer"))
	c := newInstance(t, testdb.New(t), m.URL, run.Options{Toolsets: map[string]module.Toolset{"echo": echo{}}})
	ids := make(chan string, 1)
	m.before = func(call int) {
		id := <-ids
		ids <- id
		if call < 3 {
			c.input(id, fmt.Sprintf(`{"message":"note %d"}`, call), http.StatusAccepted)
		}
		if call == 1 { // only words are accepted now
			c.input(id, `{"tool_results":[{"call_id":"c1","content":"x"}]}`, http.StatusConflict)
		}
	}
	id := c.create(`{"toolsets":{"echo":{}},"messages":[{"role":"user","content":"hi"}]}`)
	ids <- id
	if v := c.waitFor(id, run.Completed); v.Output != "second answer" {
		t.Fatalf("%+v", v)
	}
	if h := m.history(1); !strings.Contains(h, "note 1") || strings.Index(h, "note 1") < strings.Index(h, "echoed") {
		t.Errorf("second request: %s", h)
	}
	if h := m.history(2); strings.Count(h, "note 1") != 1 || strings.Count(h, "note 2") != 1 || strings.Index(h, "note 2") < strings.Index(h, "first answer") {
		t.Errorf("third request: %s", h)
	}
	var kinds []string
	for _, e := range c.events(id) {
		kinds = append(kinds, e.event)
	}
	if got := strings.Join(kinds, " "); got != "user status assistant tool user assistant user assistant status" {
		t.Errorf("events: %s", got)
	}
}

// What was written before somebody pressed stop stays in the conversation.
func TestMessageBeforeCancel(t *testing.T) {
	m := newFakeModel(t, hang, textReply("ok"))
	c := newServer(t, m.URL)
	began := make(chan bool, 2)
	m.before = func(int) { began <- true }
	id := c.create(`{"messages":[{"role":"user","content":"hi"}]}`)
	<-began
	c.input(id, `{"message":"wait"}`, http.StatusAccepted)
	c.do("POST", "/v1/runs/"+id+"/cancel", "")
	c.waitFor(id, run.Cancelled)
	c.input(id, `{"message":"go on"}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
	if h := m.history(1); strings.Count(h, "wait") != 1 || strings.Index(h, "go on") < strings.Index(h, "wait") {
		t.Errorf("history: %s", h)
	}
}

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 60)...)

func TestFiles(t *testing.T) {
	m := newFakeModel(t, textReply("a"), textReply("b"), textReply("c"))
	url := testdb.New(t)
	c := newInstance(t, url, m.URL, run.Options{})
	table, picture := c.upload("../报价.csv", []byte("item,price\nchair,120\n")), c.upload("photo.jpg", png)
	if table.Name != "报价.csv" || picture.Type != "image/png" || picture.Size != int64(len(png)) {
		t.Fatalf("%+v %+v", table, picture)
	}
	other := c
	other.tenant = "tenant-b"
	if code, _ := other.do("GET", "/v1/runs/files/"+table.ID, ""); code != http.StatusNotFound {
		t.Error("another workspace gets the file:", code)
	}
	body := `{"model":%q,"messages":[{"role":"user","content":"look","files":[%q,%q]}]}`
	if code, b := other.do("POST", "/v1/runs", fmt.Sprintf(body, "sees", table.ID, picture.ID)); code != http.StatusBadRequest {
		t.Errorf("another workspace sends the file: %d %s", code, b)
	}
	if code, b := c.do("POST", "/v1/runs", fmt.Sprintf(body, "m", table.ID, picture.ID)); code != http.StatusBadRequest || !strings.Contains(string(b), "no_images") {
		t.Errorf("a picture for a model without eyes: %d %s", code, b)
	}
	id := c.create(fmt.Sprintf(body, "sees", table.ID, picture.ID))
	c.waitFor(id, run.Completed)
	if h := m.history(0); !strings.Contains(h, "chair,120") || !strings.Contains(h, "data:image/png;base64,iVBOR") {
		t.Errorf("the model got %s", h)
	}
	if e := c.events(id)[0]; !strings.Contains(e.data, `"files":[{"id":"`+table.ID) || strings.Contains(e.data, "chair") {
		t.Errorf("event: %s", e.data)
	}
	// After a restart the model sees the same, and nobody else needs the file.
	b := newInstance(t, url, m.URL, run.Options{})
	b.input(id, `{"message":"and now?"}`, http.StatusAccepted)
	b.waitFor(id, run.Completed)
	if !strings.Contains(m.history(1), "data:image/png;base64,iVBOR") {
		t.Error("the picture is gone after a restart")
	}
	// Another model takes over the conversation without the picture.
	next := b.create(fmt.Sprintf(`{"model":"m","from":{"run":%q,"after":1}}`, id))
	b.waitFor(next, run.Completed)
	if h := m.history(2); strings.Contains(h, "base64") || !strings.Contains(h, "photo.jpg") || !strings.Contains(h, "chair,120") {
		t.Errorf("the other model got %s", h)
	}
	for i, r := range []string{id, next} {
		if code, _ := b.do("GET", "/v1/runs/files/"+picture.ID, ""); code != http.StatusOK {
			t.Fatal("file before deleting run", i, code)
		}
		b.do("DELETE", "/v1/runs/"+r, "")
	}
	if code, _ := b.do("GET", "/v1/runs/files/"+picture.ID, ""); code != http.StatusNotFound {
		t.Error("the file outlives its runs:", code)
	}
}

func TestFrom(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "weather", `{}`}), textReply("sunny"), textReply("rather sunny"), textReply("rain"))
	c := newServer(t, m.URL)
	id := c.create(`{"model":"m","messages":[{"role":"user","content":"Shanghai?"}],` + tools + `}`)
	c.waitFor(id, run.Waiting)
	c.input(id, `{"tool_results":[{"call_id":"c1","content":"30 degrees"}]}`, http.StatusAccepted)
	c.waitFor(id, run.Completed) // user 1, status 2, assistant 3, status 4, tool 5, status 6, assistant 7, status 8
	from := func(after int, rest string) string {
		return fmt.Sprintf(`{"model":"m","from":{"run":%q,"after":%d}%s}`, id, after, rest)
	}
	// In the middle of a call, after an answer without a new question, beyond the end.
	for _, after := range []int{3, 7, 99, -1, 0} {
		if code, b := c.do("POST", "/v1/runs", from(after, "")); code != http.StatusBadRequest {
			t.Errorf("after %d: %d %s", after, code, b)
		}
	}
	again := c.create(from(1, ""))
	c.waitFor(again, run.Completed)
	if h := m.history(2); strings.Contains(h, "degrees") || !strings.Contains(h, "Shanghai") {
		t.Errorf("history: %s", h)
	}
	more := c.create(from(7, `,"messages":[{"role":"user","content":"and tomorrow?"}]`))
	c.waitFor(more, run.Completed)
	if h := m.history(3); !strings.Contains(h, "30 degrees") || !strings.Contains(h, "tomorrow") {
		t.Errorf("history: %s", h)
	}
	other := c
	other.tenant = "tenant-b"
	if code, _ := other.do("POST", "/v1/runs", from(1, "")); code != http.StatusNotFound {
		t.Error("another workspace copies the history:", code)
	}
	if v := c.waitFor(id, run.Completed); v.Output != "sunny" {
		t.Errorf("the first version changed: %+v", v)
	}
}

// The question is still there after a restart, and the answer reaches the model.
func TestAsk(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "runs__ask", `{"questions":[]}`}), callReply([3]string{"c2", "runs__ask", `{"questions":[{"question":"Which city?","options":["Shanghai"]}]}`}), textReply("ok"))
	url := testdb.New(t)
	a := newInstance(t, url, m.URL, run.Options{})
	id := a.create(`{"toolsets":{"runs":{}},"messages":[{"role":"user","content":"weather"}]}`)
	a.waitFor(id, run.Waiting)
	a.engine.Close(context.Background())
	b := newInstance(t, url, m.URL, run.Options{})
	v := b.waitFor(id, run.Waiting)
	if len(v.PendingToolCalls) != 1 || v.PendingToolCalls[0].ID != "c2" {
		t.Fatalf("%+v", v)
	}
	b.input(id, `{"tool_results":[{"call_id":"c2","content":"Beijing"}]}`, http.StatusAccepted)
	b.waitFor(id, run.Completed)
	if !strings.Contains(m.history(2), "Beijing") {
		t.Error(m.history(2))
	}
}

type agents map[string]string

func (a agents) Agent(_ context.Context, _ server.Identity, id string) (json.RawMessage, error) {
	if v, ok := a[id]; ok {
		return json.RawMessage(v), nil
	}
	return nil, server.Fail(http.StatusNotFound, "not_found", "there is no agent "+id)
}

type writer struct{}

func (writer) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{Name: "read", Needs: "read"}, {Name: "send", Needs: "write", Changes: true}}, nil
}
func (writer) Call(_ context.Context, s module.Scope, name, _ string) (string, error) {
	return name + " " + string(s.Grant), nil
}

func TestAgents(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "mail__read", `{}`}, [3]string{"c2", "mail__send", `{}`}), textReply("ok"), textReply("ok"), textReply("ok"))
	offers := &module.Offers{}
	offers.Add(agents{
		"all":  `{"system":"You help."}`,
		"some": `{"model":"small","system":"You help.","toolsets":{"mail":{"box":"in"},"gone":{}}}`,
	})
	c := newInstanceWith(t, testdb.New(t), m.URL, run.Options{Toolsets: map[string]module.Toolset{"mail": writer{}}}, offers)
	if code, _ := c.do("POST", "/v1/runs", `{"agent":"nope","messages":[{"role":"user","content":"hi"}]}`); code != http.StatusNotFound {
		t.Error("unknown agent:", code)
	}
	id := c.create(`{"agent":"all","approve":"changes","messages":[{"role":"user","content":"hi"}]}`)
	v := c.waitFor(id, run.Waiting)
	if len(v.PendingApprovals) != 1 || v.PendingApprovals[0].Name != "mail__send" {
		t.Fatalf("%+v", v)
	}
	if r := m.request(0); r["model"] != "real-model" || len(r["tools"].([]any)) != 3 {
		t.Errorf("request: %v", r)
	}
	// The read ran, so the model went on while the send waits.
	if h := m.history(1); !strings.Contains(h, "Waiting for the user's approval") || m.calls() != 2 {
		t.Fatalf("%d calls, history: %s", m.calls(), h)
	}
	c.input(id, `{"approvals":[{"call_id":"c2","approved":true}]}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
	if h := m.history(2); !strings.Contains(h, "the user approved it and it ran") {
		t.Fatalf("history: %s", h)
	}
	id = c.create(`{"agent":"some","toolsets":{"runs":{}},"system":"You win.","messages":[{"role":"user","content":"hi"}]}`)
	c.waitFor(id, run.Completed)
	if r := m.request(3); r["model"] != "small" || len(r["tools"].([]any)) != 3 || !strings.Contains(m.history(3), "You win.") {
		t.Errorf("request: %v", r)
	}
}

// Modules hear about every new status, and only about those that were stored.
func TestStatusFacts(t *testing.T) {
	ctx := context.Background()
	m := newFakeModel(t, callReply([3]string{"c1", "weather", `{}`}), "400")
	st, err := store.Open(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var mu sync.Mutex
	var told []string
	fail := true
	st.Publish = func(_ context.Context, _ pgx.Tx, tenant string, s module.RunStatus) error {
		mu.Lock()
		defer mu.Unlock()
		if s.Status == "waiting" && fail {
			fail = false
			return errors.New("the database has a moment")
		}
		told = append(told, fmt.Sprint(tenant, s.Status, s.Seq, s.Error))
		return nil
	}
	srv := server.New("test", server.Backend(key))
	engine := run.NewEngine(st, run.Options{Rights: srv.Rights, Default: "m", Models: map[string]llm.Model{"m": {Protocol: llm.Chat{}, BaseURL: m.URL, Name: "m"}}})
	defer engine.Close(ctx)
	offers := &module.Offers{}
	web := serve(t, api.New(st, engine, srv, offers))
	c := client{t, web, "tenant-a", engine, st}
	id := c.create(`{"messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	c.waitFor(id, run.Waiting)
	c.input(id, `{"tool_results":[{"call_id":"c1","content":"x"}]}`, http.StatusAccepted)
	c.waitFor(id, run.Failed)
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(told, " "); got != "tenant-arunning2 tenant-awaiting4 tenant-arunning6 tenant-afailed7model_http_error" {
		t.Error(got)
	}
}

func serve(t *testing.T, h http.Handler) string {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}
