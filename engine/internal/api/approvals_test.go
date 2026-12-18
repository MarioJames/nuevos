package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
)

// shop looks freely, and paying needs an approval. With block set, the first
// payment never returns.
type shop struct {
	mu    sync.Mutex
	paid  []string
	block bool
	gate  chan struct{} // holds the first payment until it closes
}

func (s *shop) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{Name: "look", Needs: "read", Repeatable: true}, {Name: "pay", Needs: "write", Changes: true}}, nil
}

func (s *shop) Call(ctx context.Context, _ module.Scope, name, arguments string) (string, error) {
	var in struct{ To string }
	_ = json.Unmarshal([]byte(arguments), &in)
	if name == "look" {
		return "price for " + in.To, nil
	}
	s.mu.Lock()
	s.paid = append(s.paid, in.To)
	first := len(s.paid) == 1
	s.mu.Unlock()
	if s.block && first {
		<-ctx.Done()
	}
	if s.gate != nil && first {
		select {
		case <-s.gate:
		case <-ctx.Done():
		}
	}
	return "paid " + in.To, nil
}

func (s *shop) payments() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprint(s.paid)
}

const shopRun = `{"model":"m","toolsets":{"shop":{}},"approve":"changes","messages":[{"role":"user","content":"hi"}]}`

func shopOptions(s *shop) run.Options {
	return run.Options{Toolsets: map[string]module.Toolset{"shop": s}}
}

func look(id, to string) [3]string { return [3]string{id, "shop__look", `{"to":"` + to + `"}`} }
func pay(id, to string) [3]string  { return [3]string{id, "shop__pay", `{"to":"` + to + `"}`} }

func (c client) view(id string) run.View {
	c.t.Helper()
	var v run.View
	if code, b := c.do("GET", "/v1/runs/"+id, ""); code != http.StatusOK || json.Unmarshal(b, &v) != nil {
		c.t.Fatalf("get: %d %s", code, b)
	}
	return v
}

func approvals(v run.View) (out []string) {
	for _, c := range v.PendingApprovals {
		out = append(out, c.ID)
	}
	return out
}

func eventTypes(c client, id string) string {
	var out []string
	for _, e := range c.events(id) {
		out = append(out, e.event)
	}
	return strings.Join(out, " ")
}

// The call that needs an approval does not hold up the one that does not. A
// decision while the model works is carried out after its answer.
func TestApprovalDoesNotBlockOtherCalls(t *testing.T) {
	shop := &shop{}
	m := newFakeModel(t, callReply(look("l", "ann"), pay("p", "ann")), textReply("looked"), textReply("paid"))
	release := make(chan struct{})
	m.before = func(n int) {
		if n == 2 {
			<-release
		}
	}
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	until(t, "the second model call", func() bool { return m.calls() == 2 })
	if v := c.view(id); v.Status != run.Running || fmt.Sprint(approvals(v)) != "[p]" {
		t.Fatalf("while the model works: %s %v", v.Status, approvals(v))
	}
	if h := m.history(1); !strings.Contains(h, "price for ann") || !strings.Contains(h, "Waiting for the user's approval") {
		t.Fatalf("history: %s", h)
	}
	c.input(id, `{"approvals":[{"call_id":"nope","approved":true}]}`, http.StatusConflict)
	c.input(id, `{"approvals":[{"call_id":"p","approved":true}]}`, http.StatusAccepted)
	c.input(id, `{"approvals":[{"call_id":"p","approved":false}]}`, http.StatusConflict) // the first decision counts
	close(release)
	c.waitFor(id, run.Completed)
	if shop.payments() != "[ann]" || m.calls() != 3 {
		t.Fatalf("paid %s with %d model calls", shop.payments(), m.calls())
	}
	if h := m.history(2); !strings.Contains(h, "the user approved it and it ran") || !strings.Contains(h, "paid ann") {
		t.Fatalf("history: %s", h)
	}
	if got := eventTypes(c, id); got != "user status assistant tool deferred assistant approval notice assistant status" {
		t.Fatalf("events: %s", got)
	}
}

// After the answer the run waits for the decisions, and each one reaches the model.
func TestDecisionsAfterTheAnswer(t *testing.T) {
	shop := &shop{}
	m := newFakeModel(t, callReply(look("l", "ann"), pay("p1", "ann"), pay("p2", "bob")), textReply("waiting"), textReply("done"))
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	if v := c.waitFor(id, run.Waiting); fmt.Sprint(approvals(v)) != "[p1 p2]" || v.Output != "waiting" {
		t.Fatalf("waiting: %+v", v)
	}
	c.input(id, `{"approvals":[{"call_id":"p1","approved":true},{"call_id":"p2","approved":false}]}`, http.StatusAccepted)
	if v := c.waitFor(id, run.Completed); len(v.PendingApprovals) != 0 {
		t.Fatalf("completed: %+v", v)
	}
	h := m.history(2)
	if shop.payments() != "[ann]" || !strings.Contains(h, "paid ann") || !strings.Contains(h, "the user declined it, so it did not run") {
		t.Fatalf("paid %s, history: %s", shop.payments(), h)
	}
	c.input(id, `{"approvals":[{"call_id":"p2","approved":true}]}`, http.StatusConflict)
}

// When only calls that need approval are left, they wait in their place. A
// message moves them out of the way, and they can still be approved.
func TestMessageWhileApprovalsWait(t *testing.T) {
	shop := &shop{}
	m := newFakeModel(t, callReply(pay("p", "ann")), textReply("noted"), textReply("done"))
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	if v := c.waitFor(id, run.Waiting); fmt.Sprint(approvals(v)) != "[p]" || m.calls() != 1 {
		t.Fatalf("waiting: %+v after %d calls", v, m.calls())
	}
	c.input(id, `{"message":"first tell me the price"}`, http.StatusAccepted)
	if v := c.waitFor(id, run.Waiting); fmt.Sprint(approvals(v)) != "[p]" || v.Output != "noted" {
		t.Fatalf("after the message: %+v", v)
	}
	h := m.history(1)
	if i, j := strings.Index(h, "Waiting for the user's approval"), strings.Index(h, "first tell me the price"); i < 0 || j < i {
		t.Fatalf("history: %s", h)
	}
	c.input(id, `{"approvals":[{"call_id":"p","approved":true}]}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
	if shop.payments() != "[ann]" {
		t.Fatalf("paid %s", shop.payments())
	}
}

// A call approved in its place runs before a message that arrives while
// another call still waits, so the message comes after its result.
func TestMessageAfterAnApprovedCall(t *testing.T) {
	shop := &shop{gate: make(chan struct{})}
	m := newFakeModel(t, callReply(pay("p1", "ann"), pay("p2", "bob")), textReply("noted"))
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	c.waitFor(id, run.Waiting)
	c.input(id, `{"approvals":[{"call_id":"p1","approved":true}]}`, http.StatusAccepted)
	if v := c.waitFor(id, run.Waiting); fmt.Sprint(approvals(v)) != "[p2]" || shop.payments() != "[]" {
		t.Fatalf("after one approval: %+v, paid %s", v, shop.payments())
	}
	c.input(id, `{"message":"what does bob get?"}`, http.StatusAccepted)
	until(t, "the payment to ann starts", func() bool { return shop.payments() == "[ann]" })
	// p2 gave up its place with the message, so a decision on it is taken while p1 still runs.
	c.input(id, `{"approvals":[{"call_id":"p2","approved":false}]}`, http.StatusAccepted)
	close(shop.gate)
	c.waitFor(id, run.Completed)
	h := m.history(1) // the message and the decision reach the model together
	paid, waits, msg := strings.Index(h, "paid ann"), strings.Index(h, "Waiting for the user's approval"), strings.Index(h, "what does bob get?")
	if shop.payments() != "[ann]" || paid < 0 || waits < 0 || msg < paid || msg < waits || !strings.Contains(h, "declined") {
		t.Fatalf("paid %s, history: %s", shop.payments(), h)
	}
}

// A model that asks again for a call that waits gets a pointer to it.
func TestRepeatedCallIsRefused(t *testing.T) {
	shop := &shop{}
	m := newFakeModel(t, callReply(look("l", "ann"), pay("p1", "ann")), callReply([3]string{"p2", "shop__pay", `{ "to": "ann" }`}), textReply("ok"))
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	if v := c.waitFor(id, run.Waiting); fmt.Sprint(approvals(v)) != "[p1]" {
		t.Fatalf("waiting: %+v", v)
	}
	if h := m.history(2); !strings.Contains(h, "already waits for the user's approval as call p1") {
		t.Fatalf("history: %s", h)
	}
}

// Stopping a run settles its deferred calls, so no decision can start them later.
func TestCancelSettlesDeferredCalls(t *testing.T) {
	shop := &shop{}
	m := newFakeModel(t, callReply(look("l", "ann"), pay("p", "ann")), textReply("ok"), textReply("again"))
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	c.waitFor(id, run.Waiting)
	c.cancel(id, run.Cancelled)
	if v := c.view(id); len(v.PendingApprovals) != 0 {
		t.Fatalf("after cancel: %+v", v)
	}
	c.input(id, `{"approvals":[{"call_id":"p","approved":true}]}`, http.StatusConflict)
	c.input(id, `{"message":"go on"}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
	if h := m.history(2); !strings.Contains(h, "the run was stopped before the user decided") || shop.payments() != "[]" {
		t.Fatalf("paid %s, history: %s", shop.payments(), h)
	}
}

// An approved call that ran when its instance stopped is not repeated.
func TestTakeoverDoesNotRepeatAnApprovedCall(t *testing.T) {
	shop := &shop{block: true}
	m := newFakeModel(t, callReply(look("l", "ann"), pay("p", "ann")), textReply("ok"), textReply("checked"))
	a, b := newPair(t, m.URL, shopOptions(shop))
	id := a.create(shopRun)
	a.waitFor(id, run.Waiting)
	a.input(id, `{"approvals":[{"call_id":"p","approved":true}]}`, http.StatusAccepted)
	until(t, "the payment starts", func() bool { return shop.payments() == "[ann]" })
	a.stop()
	b.waitFor(id, run.Completed)
	if h := m.history(2); shop.payments() != "[ann]" || !strings.Contains(h, "outcome is unknown") {
		t.Fatalf("paid %s, history: %s", shop.payments(), h)
	}
}

// A copy of the history leaves the approval behind.
func TestCopyLeavesTheApprovalBehind(t *testing.T) {
	shop := &shop{}
	m := newFakeModel(t, callReply(look("l", "ann"), pay("p", "ann")), textReply("ok"), textReply("copied"))
	c := newInstance(t, testdb.New(t), m.URL, shopOptions(shop))
	id := c.create(shopRun)
	c.waitFor(id, run.Waiting)
	row, err := c.store.Run(context.Background(), c.tenant, id) // its event stream stays open while it waits
	if err != nil {
		t.Fatal(err)
	}
	copied := c.create(fmt.Sprintf(`{"model":"m","toolsets":{"shop":{}},"approve":"changes","from":{"run":%q,"after":%d},"messages":[{"role":"user","content":"and now?"}]}`, id, row.LastSeq))
	if v := c.waitFor(copied, run.Completed); len(v.PendingApprovals) != 0 {
		t.Fatalf("copy: %+v", v)
	}
	if h := m.history(2); !strings.Contains(h, "It did not run here") {
		t.Fatalf("history: %s", h)
	}
	if v := c.view(id); fmt.Sprint(approvals(v)) != "[p]" {
		t.Fatalf("the original: %+v", v)
	}
}
