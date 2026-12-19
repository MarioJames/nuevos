package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/llm"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

const key = "test-key"

// fakeModel answers each request with the next scripted stream body. A reply
// "503" is sent as that HTTP status, and hang never ends.
type fakeModel struct {
	*httptest.Server
	mu       sync.Mutex
	replies  []string
	requests []map[string]any
	before   func(call int) // runs before the answer, when set
}

func newFakeModel(t *testing.T, replies ...string) *fakeModel {
	m := &fakeModel{replies: replies}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply := "418" // no scripted reply left
		m.mu.Lock()
		m.requests = append(m.requests, body)
		if len(m.replies) > 0 {
			reply, m.replies = m.replies[0], m.replies[1:]
		}
		n := len(m.requests)
		m.mu.Unlock()
		if m.before != nil {
			m.before(n)
		}
		if code, err := strconv.Atoi(reply); err == nil {
			http.Error(w, "scripted failure", code)
			return
		}
		text, hangs := strings.CutSuffix(reply, hang)
		_, _ = io.WriteString(w, text)
		if hangs {
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}
	}))
	t.Cleanup(m.Close)
	return m
}

const hang = "<hang>"

func (m *fakeModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

func (m *fakeModel) request(i int) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests[i]
}

func frames(data ...string) string {
	var b strings.Builder
	for _, d := range data {
		b.WriteString("data: " + d + "\n\n")
	}
	return b.String()
}

func textReply(parts ...string) string {
	var out []string
	for _, p := range parts {
		out = append(out, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, p))
	}
	return frames(append(out, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":4}}}`, "[DONE]")...)
}

// callReply streams tool calls with the arguments split in two, like real providers do.
func callReply(calls ...[3]string) string {
	var out []string
	for i, c := range calls {
		half := len(c[2]) / 2
		out = append(out,
			fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"id":%q,"function":{"name":%q,"arguments":%q}}]}}]}`, i, c[0], c[1], c[2][:half]),
			fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"function":{"arguments":%q}}]}}]}`, i, c[2][half:]))
	}
	return frames(append(out, `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]")...)
}

type client struct {
	t      *testing.T
	url    string
	tenant string
	engine *run.Engine
	store  *store.Store
}

// newServer starts one instance with its own database.
func newServer(t *testing.T, modelURL string) client {
	t.Helper()
	return newInstance(t, testdb.New(t), modelURL, run.Options{})
}

func newInstance(t *testing.T, dbURL, modelURL string, opts run.Options) client {
	t.Helper()
	return newInstanceWith(t, dbURL, modelURL, opts, &module.Offers{})
}

func newInstanceWith(t *testing.T, dbURL, modelURL string, opts run.Options, offers *module.Offers) client {
	t.Helper()
	st, err := store.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	opts.Models = map[string]llm.Model{
		"m":     {Protocol: llm.Chat{}, BaseURL: modelURL, APIKey: "k", Name: "real-model", Effort: "medium"},
		"small": {Protocol: llm.Chat{}, BaseURL: modelURL, APIKey: "k", Name: "small", ContextWindow: 1000, Effort: "high"},
		"sees":  {Protocol: llm.Chat{}, BaseURL: modelURL, APIKey: "k", Name: "sees", Images: true},
		"early": {Protocol: llm.Chat{}, BaseURL: modelURL, APIKey: "k", Name: "early", ContextWindow: 100000, CompactAt: 500},
		"roomy": {Protocol: llm.Chat{}, BaseURL: modelURL, APIKey: "k", Name: "roomy", ContextWindow: 100000, CompactAt: 5000},
	}
	opts.Default = "m"
	who := server.New("test", server.Backend(key))
	opts.Rights = who.Rights
	srv := httptest.NewUnstartedServer(nil)
	engine := run.NewEngine(st, opts)
	srv.Config.Handler = api.New(st, engine, who, offers)
	srv.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		engine.Close(ctx)
		srv.Close()
		st.Close()
	})
	return client{t, srv.URL, "tenant-a", engine, st}
}

func (c client) do(method, path, body string) (int, []byte) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Tenant-ID", c.tenant)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func (c client) create(body string) string {
	c.t.Helper()
	code, b := c.do("POST", "/v1/runs", body)
	var v struct{ ID string }
	if code != http.StatusCreated || json.Unmarshal(b, &v) != nil {
		c.t.Fatalf("create: %d %s", code, b)
	}
	return v.ID
}

func (c client) input(id, body string, want int) {
	c.t.Helper()
	if code, b := c.do("POST", "/v1/runs/"+id+"/input", body); code != want {
		c.t.Fatalf("input: got %d, want %d: %s", code, want, b)
	}
}

func (c client) waitFor(id string, want run.Status) run.View {
	c.t.Helper()
	var v run.View
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		code, b := c.do("GET", "/v1/runs/"+id, "")
		if code != http.StatusOK || json.Unmarshal(b, &v) != nil {
			c.t.Fatalf("get: %d %s", code, b)
		}
		if v.Status == want {
			return v
		}
	}
	c.t.Fatalf("run is %s (%+v), want %s", v.Status, v.Error, want)
	return v
}

type sse struct{ id, event, data string }

func parseSSE(b []byte) (out []sse) {
	var cur sse
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		switch k, v, _ := strings.Cut(sc.Text(), ": "); k {
		case "id":
			cur.id = v
		case "event":
			cur.event = v
		case "data":
			cur.data = v
		case "":
			if cur.event != "" {
				out = append(out, cur)
			}
			cur = sse{}
		}
	}
	return out
}

const tools = `"tools":[{"name":"weather","description":"d","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}]`

func TestToolLoopRunsToCompletion(t *testing.T) {
	m := newFakeModel(t,
		callReply([3]string{"c1", "weather", `{"city":"上海"}`}, [3]string{"c2", "weather", `{"city":"北京"}`}),
		textReply("上海晴，", "北京雪"))
	c := newServer(t, m.URL)
	id := c.create(`{"model":"m","system":"be brief","messages":[{"role":"user","content":"天气?"}],` + tools + `}`)

	v := c.waitFor(id, run.Waiting)
	if len(v.PendingToolCalls) != 2 || v.PendingToolCalls[0].Arguments != `{"city":"上海"}` {
		t.Fatalf("pending calls: %+v", v.PendingToolCalls)
	}
	// Results arrive separately; the model must not be called with one missing.
	// NUL bytes are legal in tool output and must survive storage.
	c.input(id, `{"tool_results":[{"call_id":"c2","content":"snow\u0000"}]}`, http.StatusAccepted)
	if v := c.waitFor(id, run.Waiting); len(v.PendingToolCalls) != 1 || v.PendingToolCalls[0].ID != "c1" {
		t.Fatalf("pending calls after one result: %+v", v.PendingToolCalls)
	}
	c.input(id, `{"tool_results":[{"call_id":"c2","content":"again"}]}`, http.StatusConflict)
	c.input(id, `{"message":"hurry"}`, http.StatusConflict)
	c.input(id, `{"tool_results":[{"call_id":"c1","content":"sunny"}]}`, http.StatusAccepted)

	v = c.waitFor(id, run.Completed)
	if v.Output != "上海晴，北京雪" || v.Usage != (store.Usage{InputTokens: 10, CachedTokens: 4, OutputTokens: 5}) {
		t.Fatalf("result: %+v", v)
	}
	if first := m.request(0); first["model"] != "real-model" || len(first["tools"].([]any)) != 1 {
		t.Fatalf("the model did not get the tools: %v", first)
	}
	got := m.request(1)["messages"].([]any)
	if len(got) != 5 || got[0].(map[string]any)["role"] != "system" ||
		got[3].(map[string]any)["content"] != "snow\x00" || got[4].(map[string]any)["tool_call_id"] != "c1" {
		t.Fatalf("history sent with the second request: %v", got)
	}
}

func TestUnusableCallsGoBackToTheModel(t *testing.T) {
	m := newFakeModel(t,
		callReply([3]string{"c1", "weather", `{"city":"上`}, [3]string{"c2", "nope", `{}`}),
		textReply("ok"))
	c := newServer(t, m.URL)
	id := c.create(`{"model":"m","messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	c.waitFor(id, run.Completed)
	got := m.request(1)["messages"].([]any)
	if len(got) != 4 || !strings.Contains(fmt.Sprint(got[2]), "not a valid JSON object") || !strings.Contains(fmt.Sprint(got[3]), "no tool named") {
		t.Fatalf("history: %v", got)
	}
}

func TestTurnLimitLeavesRunUsable(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "weather", `{}`}), textReply("done"))
	c := newServer(t, m.URL)
	id := c.create(`{"model":"m","max_turns":1,"messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	if v := c.waitFor(id, run.Failed); v.Error == nil || v.Error.Code != "max_turns" {
		t.Fatalf("error: %+v", v.Error)
	}
	if m.request(0)["tool_choice"] != "none" {
		t.Fatal("the last allowed turn must forbid tool calls")
	}
	c.input(id, `{"message":"continue"}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
}

// Two instances share the database. The first still caches an old state when
// the second continues the run, and must notice instead of forking the history.
func TestInstancesContinueEachOthersRuns(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "weather", `{}`}), callReply([3]string{"c2", "weather", `{}`}),
		textReply("first"), textReply("second"), textReply("third"))
	a, b := newPair(t, m.URL, run.Options{})
	id := a.create(`{"model":"m","messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	a.waitFor(id, run.Waiting)
	b.input(id, `{"tool_results":[{"call_id":"c1","content":"r1"}]}`, http.StatusAccepted)
	b.waitFor(id, run.Waiting)
	a.input(id, `{"tool_results":[{"call_id":"c2","content":"r2"}]}`, http.StatusAccepted)
	a.waitFor(id, run.Completed)

	// Both now hold a settled copy; b's is one answer behind.
	b.input(id, `{"message":"next"}`, http.StatusAccepted)
	b.waitFor(id, run.Completed)
	a.input(id, `{"message":"last"}`, http.StatusAccepted)
	if v := a.waitFor(id, run.Completed); v.Output != "third" {
		t.Fatalf("output: %q", v.Output)
	}
	got := fmt.Sprint(m.request(4)["messages"])
	for _, want := range []string{"r1", "r2", "first", "next", "second", "last"} {
		if strings.Count(got, want) != 1 {
			t.Fatalf("history must hold %q once: %s", want, got)
		}
	}
}

func TestEventStream(t *testing.T) {
	m := newFakeModel(t, textReply("hel", "lo"), textReply("bye"))
	c := newServer(t, m.URL)
	code, b := c.do("POST", "/v1/runs", `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	live := parseSSE(b)
	if code != http.StatusCreated || len(live) != 5 {
		t.Fatalf("stream: %d %s", code, b)
	}
	if live[0].event != "run" || live[1].data != `{"text":"hel"}` || live[2].data != `{"text":"lo"}` || live[4].event != "status" {
		t.Fatalf("stream: %+v", live)
	}
	var ref struct{ ID string }
	_ = json.Unmarshal([]byte(live[0].data), &ref)
	c.input(ref.ID, `{"message":"more"}`, http.StatusAccepted)
	c.waitFor(ref.ID, run.Completed)

	// A replay passes the first "completed" in the middle of the log and ends at the last one.
	_, b = c.do("GET", "/v1/runs/"+ref.ID+"/events", "")
	var ids []string
	for _, e := range parseSSE(b) {
		ids = append(ids, e.id)
	}
	if got := strings.Join(ids, ","); got != "1,2,3,4,5,6,7,8" {
		t.Fatalf("full replay: %s", got)
	}
	_, b = c.do("GET", "/v1/runs/"+ref.ID+"/events?after=6", "")
	if got := parseSSE(b); len(got) != 2 || got[0].id != "7" {
		t.Fatalf("resumed replay: %+v", got)
	}
	if _, b = c.do("GET", "/v1/runs/"+ref.ID+"/events?after=8", ""); len(b) != 0 {
		t.Fatalf("nothing is left after the last event: %s", b)
	}
}

func TestAccess(t *testing.T) {
	m := newFakeModel(t, textReply("secret"))
	c := newServer(t, m.URL)
	id := c.create(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	c.waitFor(id, run.Completed)

	other := c
	other.tenant = "tenant-b"
	for _, r := range [][3]string{{"GET", "", ""}, {"GET", "/events", ""}, {"POST", "/input", `{"message":"x"}`}, {"POST", "/cancel", ""}} {
		if code, b := other.do(r[0], "/v1/runs/"+id+r[1], r[2]); code != http.StatusNotFound {
			t.Errorf("%s %s as another tenant: %d %s", r[0], r[1], code, b)
		}
	}
	if code, b := c.do("GET", "/v1/runs/options", ""); code != http.StatusOK || strings.TrimSpace(string(b)) !=
		`{"models":[{"name":"m","images":false,"effort":"medium","protocol":"chat"},{"name":"early","images":false,"effort":"","protocol":"chat"},{"name":"roomy","images":false,"effort":"","protocol":"chat"},{"name":"sees","images":true,"effort":"","protocol":"chat"},{"name":"small","images":false,"effort":"high","protocol":"chat"}],"programs":[],"toolsets":["runs"]}` {
		t.Errorf("options: %d %s", code, b)
	}
	for _, header := range []string{"", "Bearer ", "Bearer wrong"} {
		req, _ := http.NewRequest("GET", c.url+"/v1/runs/"+id, nil)
		req.Header.Set("Authorization", header)
		req.Header.Set("X-Tenant-ID", c.tenant)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("Authorization %q: %d", header, res.StatusCode)
		}
	}
}
