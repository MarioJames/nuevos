package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
)

func newPair(t *testing.T, modelURL string, opts run.Options) (a, b client) {
	url := testdb.New(t)
	return newInstance(t, url, modelURL, opts), newInstance(t, url, modelURL, opts)
}

// stop shuts the instance down without time to finish its runs.
func (c client) stop() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.engine.Close(ctx)
}

func (c client) cancel(id string, want run.Status) {
	c.t.Helper()
	start := time.Now()
	code, b := c.do("POST", "/v1/runs/"+id+"/cancel", "")
	if code != http.StatusAccepted || !strings.Contains(string(b), `"status":"`+string(want)+`"`) {
		c.t.Fatalf("cancel: %d %s, want %s", code, b, want)
	}
	if d := time.Since(start); d > time.Second {
		c.t.Fatalf("cancel took %s", d)
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func exec(t *testing.T, url, sql string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

func TestBrokenStreamIsRetriedWithoutThePartialAnswer(t *testing.T) {
	m := newFakeModel(t, "503", frames(`{"choices":[{"delta":{"content":"half"}}]}`), textReply("whole"), textReply("next"))
	c := newServer(t, m.URL)
	_, b := c.do("POST", "/v1/runs", `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	var got []string
	var ref struct{ ID string }
	for _, e := range parseSSE(b) {
		if e.event == "run" {
			_ = json.Unmarshal([]byte(e.data), &ref)
			continue
		}
		got = append(got, e.event+e.id)
	}
	if s := strings.Join(got, " "); s != "retry delta retry delta assistant3 status4" {
		t.Fatalf("events: %s", s)
	}
	c.input(ref.ID, `{"message":"more"}`, http.StatusAccepted)
	c.waitFor(ref.ID, run.Completed)
	if h := fmt.Sprint(m.request(3)["messages"]); strings.Contains(h, "half") || !strings.Contains(h, "whole") {
		t.Fatalf("history: %s", h)
	}
}

func TestRefusedRequestFailsAtOnce(t *testing.T) {
	m := newFakeModel(t, "400", textReply("ok"))
	c := newServer(t, m.URL)
	id := c.create(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	if v := c.waitFor(id, run.Failed); v.Error == nil || v.Error.Code != "model_http_error" || m.calls() != 1 {
		t.Fatalf("error: %+v after %d calls", v.Error, m.calls())
	}
	c.input(id, `{"message":"again"}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
}

func TestCancel(t *testing.T) {
	m := newFakeModel(t, frames(`{"choices":[{"delta":{"content":"half"}}]}`)+hang, callReply([3]string{"c1", "weather", `{}`}),
		hang, textReply("done"))
	a, b := newPair(t, m.URL, run.Options{})
	id := a.create(`{"model":"m","messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	until(t, "first model call", func() bool { return m.calls() == 1 })
	a.cancel(id, run.Cancelled) // in the middle of a model stream
	a.cancel(id, run.Cancelled)

	a.input(id, `{"message":"go on"}`, http.StatusAccepted)
	a.waitFor(id, run.Waiting)
	b.cancel(id, run.Cancelled) // waiting, cached by the other instance

	a.input(id, `{"tool_results":[{"call_id":"c1","content":"late"}]}`, http.StatusConflict)
	a.input(id, `{"message":"once more"}`, http.StatusAccepted)
	until(t, "third model call", func() bool { return m.calls() == 3 })
	b.cancel(id, run.Cancelled) // working on the other instance

	b.input(id, `{"message":"finish"}`, http.StatusAccepted)
	b.waitFor(id, run.Completed)
	h := fmt.Sprint(m.request(3)["messages"])
	if strings.Contains(h, "half") || strings.Contains(h, "late") || strings.Count(h, "tool_call_id:c1") != 1 {
		t.Fatalf("history: %s", h)
	}
}

// A stream opened on an instance that does not run the loop still gets every
// stored event once and in order, also when the instances take turns.
func TestStreamFollowsAnotherInstance(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "weather", `{}`}), callReply([3]string{"c2", "weather", `{}`}), textReply("done"))
	a, b := newPair(t, m.URL, run.Options{})
	id := a.create(`{"model":"m","messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	a.waitFor(id, run.Waiting)
	streams := make(chan string, 2)
	for _, c := range []client{a, b} {
		go func() {
			_, body := c.do("GET", "/v1/runs/"+id+"/events", "")
			var ids []string
			for _, e := range parseSSE(body) {
				if e.id != "" {
					ids = append(ids, e.id)
				}
			}
			streams <- strings.Join(ids, ",")
		}()
	}
	time.Sleep(100 * time.Millisecond)
	b.input(id, `{"tool_results":[{"call_id":"c1","content":"r1"}]}`, http.StatusAccepted)
	b.waitFor(id, run.Waiting)
	a.input(id, `{"tool_results":[{"call_id":"c2","content":"r2"}]}`, http.StatusAccepted)
	for range 2 {
		if got := <-streams; got != "1,2,3,4,5,6,7,8,9,10,11,12" {
			t.Fatalf("stream: %s", got)
		}
	}
}

// Instance b continues a run that a still has in its cache, and then stops.
func TestShutdownHandsRunsOver(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "weather", `{}`}), hang, textReply("done"))
	a, b := newPair(t, m.URL, run.Options{})
	id := a.create(`{"model":"m","messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	a.waitFor(id, run.Waiting)
	b.input(id, `{"tool_results":[{"call_id":"c1","content":"r1"}]}`, http.StatusAccepted)
	until(t, "model call on b", func() bool { return m.calls() == 2 })
	b.stop()
	start := time.Now()
	if v := a.waitFor(id, run.Completed); v.Output != "done" {
		t.Fatalf("output %q", v.Output)
	}
	if d := time.Since(start); d > 7*time.Second {
		t.Fatalf("handover took %s", d)
	}
	b.input(id, `{"message":"x"}`, http.StatusServiceUnavailable)
}

func TestStreamSurvivesLosingTheRun(t *testing.T) {
	m := newFakeModel(t, frames(`{"choices":[{"delta":{"content":"half"}}]}`)+hang, textReply("done"))
	url := testdb.New(t)
	c := newInstance(t, url, m.URL, run.Options{})
	stream := make(chan []byte)
	go func() {
		_, b := c.do("POST", "/v1/runs", `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		stream <- b
	}()
	until(t, "model call", func() bool { return m.calls() == 1 })
	exec(t, url, `UPDATE runs.runs SET lease_owner = 'other', lease_until = now() + interval '6 seconds'`)
	var got []string
	for _, e := range parseSSE(<-stream) {
		got = append(got, e.event+e.id)
	}
	// The second retry comes from taking the run over: it reaches clients of
	// every instance, also when the one that lost the run could not send one.
	if s := strings.Join(got, " "); s != "run delta retry retry delta assistant3 status4" {
		t.Fatalf("events: %s", s)
	}
}

// While the log cannot be written, a finished answer waits for the database,
// and a cancel still wins.
func TestDatabaseOutage(t *testing.T) {
	m := newFakeModel(t, textReply("kept"), textReply("dropped"))
	url := testdb.New(t)
	c := newInstance(t, url, m.URL, run.Options{})
	one := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	// Writing an answer fails while the table "outage" exists.
	exec(t, url, `CREATE FUNCTION fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.type = 'assistant' AND EXISTS (SELECT FROM pg_class WHERE relname = 'outage') THEN RAISE 'disk full'; END IF; RETURN NEW; END $$`)
	exec(t, url, `CREATE TRIGGER fail BEFORE INSERT ON runs.events FOR EACH ROW EXECUTE FUNCTION fail()`)

	exec(t, url, `CREATE TABLE outage ()`)
	id := c.create(one)
	until(t, "model call", func() bool { return m.calls() == 1 })
	time.Sleep(1500 * time.Millisecond)
	exec(t, url, `DROP TABLE outage`)
	if v := c.waitFor(id, run.Completed); v.Output != "kept" || m.calls() != 1 {
		t.Fatalf("output %q after %d model calls", v.Output, m.calls())
	}

	exec(t, url, `CREATE TABLE outage ()`)
	id = c.create(one)
	until(t, "model call", func() bool { return m.calls() == 2 })
	time.Sleep(200 * time.Millisecond)
	c.cancel(id, run.Cancelled)
}

type bank struct{ paid []string }

func (b *bank) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{Name: "pay", Needs: "write", Changes: true}}, nil
}

func (b *bank) Call(_ context.Context, _ module.Scope, _, arguments string) (string, error) {
	var in struct{ To string }
	if err := json.Unmarshal([]byte(arguments), &in); err != nil {
		return "", err
	}
	b.paid = append(b.paid, in.To)
	return "paid " + in.To, nil
}

// A server tool runs only after the caller approved the call, and a declined
// call reaches the model as a result.
func TestApproval(t *testing.T) {
	bank := &bank{}
	m := newFakeModel(t, callReply([3]string{"p1", "bank__pay", `{"to":"ann"}`}, [3]string{"p2", "bank__pay", `{"to":"bob"}`},
		[3]string{"w", "weather", `{}`}), textReply("done"))
	a, b := newPair(t, m.URL, run.Options{Toolsets: map[string]module.Toolset{"bank": bank}})

	body := `{"model":"m","toolsets":{"bank":{}},"approve_tools":[%q],"messages":[{"role":"user","content":"hi"}],` + tools + `}`
	if code, b := a.do("POST", "/v1/runs", fmt.Sprintf(body, "bank__pai")); code != http.StatusBadRequest {
		t.Fatalf("typo: %d %s", code, b)
	}
	id := a.create(fmt.Sprintf(body, "bank__pay"))
	if v := a.waitFor(id, run.Waiting); len(v.PendingApprovals) != 2 || len(v.PendingToolCalls) != 1 || len(bank.paid) != 0 {
		t.Fatalf("pending: %+v, paid: %v", v, bank.paid)
	}
	a.input(id, `{"tool_results":[{"call_id":"p1","content":"forged"}]}`, http.StatusConflict)
	a.input(id, `{"approvals":[{"call_id":"w","approved":true}]}`, http.StatusConflict)
	a.input(id, `{"approvals":[{"call_id":"p1","approved":true}]}`, http.StatusAccepted)
	// The other instance has to learn about the decision from the log.
	if v := b.waitFor(id, run.Waiting); len(v.PendingApprovals) != 1 || len(bank.paid) != 0 {
		t.Fatalf("after one approval: %+v, paid: %v", v, bank.paid)
	}
	b.input(id, `{"approvals":[{"call_id":"p1","approved":true}]}`, http.StatusConflict)
	b.input(id, `{"approvals":[{"call_id":"p2","approved":false}],"tool_results":[{"call_id":"w","content":"sunny"}]}`, http.StatusAccepted)
	b.waitFor(id, run.Completed)
	h := fmt.Sprint(m.request(1)["messages"])
	if fmt.Sprint(bank.paid) != "[ann]" || !strings.Contains(h, "paid ann") || strings.Count(h, "declined") != 1 || !strings.Contains(h, "sunny") {
		t.Fatalf("paid: %v, history: %s", bank.paid, h)
	}
}

type ops struct{ reads, writes atomic.Int32 }

func (o *ops) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{Name: "read", Needs: "read", Repeatable: true}, {Name: "write", Needs: "write"}}, nil
}

func (o *ops) Call(ctx context.Context, _ module.Scope, name, _ string) (string, error) {
	n := &o.writes
	if name == "read" {
		n = &o.reads
	}
	if n.Add(1) == 1 {
		<-ctx.Done() // the first call never returns
	}
	return "fresh", nil
}

// The instance stops while two server tools run. The read-only one runs again.
// The other one must not, and the model has to learn that its outcome is unknown.
func TestTakeoverRepeatsOnlyRepeatableTools(t *testing.T) {
	ops := &ops{}
	m := newFakeModel(t, callReply([3]string{"r", "ops__read", `{}`}, [3]string{"w", "ops__write", `{}`}, [3]string{"c", "weather", `{}`}),
		textReply("done"))
	a, c := newPair(t, m.URL, run.Options{Toolsets: map[string]module.Toolset{"ops": ops}})
	id := a.create(`{"model":"m","toolsets":{"ops":{}},"messages":[{"role":"user","content":"hi"}],` + tools + `}`)
	until(t, "both tools start", func() bool { return ops.reads.Load() == 1 && ops.writes.Load() == 1 })
	a.stop()

	v := c.waitFor(id, run.Waiting) // the caller's own tool is asked for after the server tools
	if len(v.PendingToolCalls) != 1 || v.PendingToolCalls[0].ID != "c" {
		t.Fatalf("pending: %+v", v.PendingToolCalls)
	}
	c.input(id, `{"tool_results":[{"call_id":"c","content":"sunny"}]}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
	if ops.reads.Load() != 2 || ops.writes.Load() != 1 {
		t.Fatalf("read ran %d times, write %d times", ops.reads.Load(), ops.writes.Load())
	}
	h := fmt.Sprint(m.request(1)["messages"])
	if !strings.Contains(h, "fresh") || strings.Count(h, "outcome is unknown") != 1 {
		t.Fatalf("history: %s", h)
	}
}

func TestHistoryIsCompactedBeforeItOverflows(t *testing.T) {
	m := newFakeModel(t, textReply("THE SUMMARY"), textReply("done"))
	c := newServer(t, m.URL)
	var msgs []string
	for i := range 10 { // about 1,100 estimated tokens for a window of 1,000
		msgs = append(msgs, fmt.Sprintf(`{"role":%q,"content":"msg%d %s"}`, []string{"assistant", "user"}[i%2], i, strings.Repeat("x", 300)))
	}
	id := c.create(`{"model":"small","messages":[` + strings.Join(msgs, ",") + `]}`)
	v := c.waitFor(id, run.Completed)
	if v.Usage.OutputTokens != 10 { // the summary costs tokens too
		t.Fatalf("usage: %+v", v.Usage)
	}
	ask, rest := fmt.Sprint(m.request(0)["messages"]), fmt.Sprint(m.request(1)["messages"])
	if !strings.Contains(ask, "msg0") || strings.Contains(ask, "msg9") {
		t.Fatalf("summary request: %s", ask)
	}
	if strings.Contains(rest, "msg0") || !strings.Contains(rest, "THE SUMMARY") || !strings.Contains(rest, "msg9") {
		t.Fatalf("request after compaction: %s", rest)
	}
	// The stored log keeps the original messages.
	if _, b := c.do("GET", "/v1/runs/"+id+"/events", ""); !strings.Contains(string(b), "msg0") || !strings.Contains(string(b), "event: compact") {
		t.Fatalf("log: %s", b)
	}
}

// The same history of about 1,100 estimated tokens is compacted for a model
// with compact_at 500 in a window of 100000, and sent whole for one with
// compact_at 5000.
func TestHistoryCompactsAtCompactAt(t *testing.T) {
	history := func() string {
		var msgs []string
		for i := range 10 {
			msgs = append(msgs, fmt.Sprintf(`{"role":%q,"content":"msg%d %s"}`, []string{"assistant", "user"}[i%2], i, strings.Repeat("x", 300)))
		}
		return strings.Join(msgs, ",")
	}

	t.Run("starts at compact_at", func(t *testing.T) {
		m := newFakeModel(t, textReply("THE SUMMARY"), textReply("done"))
		c := newServer(t, m.URL)
		id := c.create(`{"model":"early","messages":[` + history() + `]}`)
		c.waitFor(id, run.Completed)
		ask, rest := fmt.Sprint(m.request(0)["messages"]), fmt.Sprint(m.request(1)["messages"])
		if !strings.Contains(ask, "msg0") || strings.Contains(ask, "msg9") {
			t.Fatalf("summary request: %s", ask)
		}
		if strings.Contains(rest, "msg0") || !strings.Contains(rest, "THE SUMMARY") || !strings.Contains(rest, "msg9") {
			t.Fatalf("request after compaction: %s", rest)
		}
	})

	t.Run("not before compact_at", func(t *testing.T) {
		m := newFakeModel(t, textReply("done"))
		c := newServer(t, m.URL)
		id := c.create(`{"model":"roomy","messages":[` + history() + `]}`)
		c.waitFor(id, run.Completed)
		first := fmt.Sprint(m.request(0)["messages"])
		if !strings.Contains(first, "msg0") || !strings.Contains(first, "msg9") {
			t.Fatalf("first request: %s", first)
		}
		if _, b := c.do("GET", "/v1/runs/"+id+"/events", ""); strings.Contains(string(b), "event: compact") {
			t.Fatalf("log holds a compaction: %s", b)
		}
	})
}
