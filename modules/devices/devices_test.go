package devices_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/devices"
	devicesvc "github.com/MarioJames/nuevos/modules/devices/internal/devices"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type accessAll struct{}

func (accessAll) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
}

func (accessAll) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type env struct {
	t      *testing.T
	h      *host.Host
	handle http.Handler
	tools  module.Toolset
	svc    *devicesvc.Service
}

func newEnv(t *testing.T, url string) *env {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Offers.Add(accessAll{})
	h.URL = url
	def := module.Definition{Name: "devices", Open: devices.Open}
	if err := h.Open(ctx, def, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	handle, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	svc, ok := h.Tools["devices"].(*devicesvc.Service)
	if !ok {
		t.Fatal("the devices toolset is not the service")
	}
	return &env{t: t, h: h, handle: handle, tools: h.Tools["devices"], svc: svc}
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

func (e *env) doPublic(method, path, body string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (e *env) doDevice(token, method, path, body string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Device "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

type pairing struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
	Command   string `json:"command"`
}

func (e *env) newPairing(who string) pairing {
	e.t.Helper()
	code, b := e.do(who, "POST", "/v1/devices/pairings", `{}`)
	if code != 201 {
		e.t.Fatalf("create pairing as %q: %d %s", who, code, b)
	}
	var p pairing
	if err := json.Unmarshal([]byte(b), &p); err != nil {
		e.t.Fatalf("pairing %q: %v", b, err)
	}
	return p
}

type pairedDevice struct {
	Device string `json:"device"`
	Token  string `json:"token"`
}

func (e *env) pairWith(code, name string) (int, pairedDevice, string) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"code": code, "name": name, "os": "linux", "arch": "amd64"})
	status, b := e.doPublic("POST", "/v1/devices/link/pair", string(body))
	var dev pairedDevice
	_ = json.Unmarshal([]byte(b), &dev)
	return status, dev, b
}

// pairDevice pairs a fresh device for who and returns it.
func (e *env) pairDevice(who, name string) pairedDevice {
	e.t.Helper()
	p := e.newPairing(who)
	status, dev, b := e.pairWith(p.Code, name)
	if status != 201 {
		e.t.Fatalf("pair %q as %q: %d %s", name, who, status, b)
	}
	if !strings.HasPrefix(dev.Device, "d_") || len(dev.Token) != 43 {
		e.t.Fatalf("paired device: %+v", dev)
	}
	return dev
}

func (e *env) setSeen(id string, seen string) {
	e.t.Helper()
	sql := `UPDATE devices.devices SET seen_at = ` + seen + ` WHERE tenant = 't' AND id = $1`
	if _, err := e.h.DB.Exec(context.Background(), sql, id); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) online(id string)  { e.setSeen(id, "now()") }
func (e *env) offline(id string) { e.setSeen(id, "now() - interval '2 minutes'") }

func (e *env) scope(who, runID, callID string) module.Scope {
	return module.Scope{Tenant: "t", Subject: who, Owner: who, RunID: runID, CallID: callID}
}

func (e *env) call(who, runID, callID, tool, args string) (string, error) {
	e.t.Helper()
	return e.tools.Call(context.Background(), e.scope(who, runID, callID), tool, args)
}

// callOutcome is the answer of a tool call that ran beside the test.
type callOutcome struct {
	out string
	err error
}

// callAsync starts a tool call beside the test: device calls wait for the
// device to answer, so the test posts that answer from here while it waits.
func (e *env) callAsync(ctx context.Context, who, runID, callID, tool, args string) chan callOutcome {
	e.t.Helper()
	ch := make(chan callOutcome, 1)
	go func() {
		out, err := e.tools.Call(ctx, e.scope(who, runID, callID), tool, args)
		ch <- callOutcome{out: out, err: err}
	}()
	return ch
}

func awaitCall(t *testing.T, ch chan callOutcome) callOutcome {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("the tool call never answered")
		return callOutcome{}
	}
}

// waitCalls waits until n calls of tenant t exist.
func (e *env) waitCalls(n int) {
	e.t.Helper()
	waitFor(e.t, "the call to be made", func() bool { return e.callCount() >= n })
}

// postResult posts a result as the device with token, as the client would.
func (e *env) postResult(token, id, body string) (int, string) {
	e.t.Helper()
	return e.doDevice(token, "POST", "/v1/devices/link/calls/"+id, body)
}

type deviceItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Online  bool   `json:"online"`
	SeenAt  string `json:"seen_at"`
	Created string `json:"created_at"`
}

func (e *env) items(who string) []deviceItem {
	e.t.Helper()
	code, b := e.do(who, "GET", "/v1/devices/items", "")
	if code != 200 {
		e.t.Fatalf("items as %q: %d %s", who, code, b)
	}
	var out struct {
		Items []deviceItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(b), &out); err != nil || out.Items == nil {
		e.t.Fatalf("items %q: %v", b, err)
	}
	return out.Items
}

func (e *env) callCount() int {
	e.t.Helper()
	var n int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM devices.calls WHERE tenant = 't'`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; {
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stream is an open device stream against a real server.
type stream struct {
	resp   *http.Response
	reader *bufio.Reader
	cancel context.CancelFunc
}

func (e *env) openStream(token string) *stream {
	e.t.Helper()
	srv := httptest.NewServer(e.handle)
	e.t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/devices/link/calls", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Device "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("stream: %d %s", resp.StatusCode, b)
	}
	for k, want := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-store",
		"X-Accel-Buffering": "no",
	} {
		if got := resp.Header.Get(k); got != want {
			e.t.Fatalf("stream header %s: %q, want %q", k, got, want)
		}
	}
	return &stream{resp: resp, reader: bufio.NewReader(resp.Body), cancel: cancel}
}

func readExact(t *testing.T, r io.Reader, want string) {
	t.Helper()
	type result struct {
		got string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		buf := make([]byte, len(want))
		_, err := io.ReadFull(r, buf)
		ch <- result{string(buf), err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("reading %q: %v (got %q)", want, res.err, res.got)
		}
		if res.got != want {
			t.Fatalf("stream wrote %q, want %q", res.got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no %q arrived within 5 seconds", want)
	}
}

type callEvent struct {
	ID    string          `json:"id"`
	Kind  string          `json:"kind"`
	Input json.RawMessage `json:"input"`
}

// readCallEvent reads one event: call from a stream.
func (st *stream) readCallEvent(t *testing.T) callEvent {
	t.Helper()
	type result struct {
		ev  callEvent
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var ev callEvent
		for {
			line, err := st.reader.ReadString('\n')
			if err != nil {
				ch <- result{ev, err}
				return
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case line == "":
				if ev.ID != "" {
					ch <- result{ev, nil}
					return
				}
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev)
			}
		}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("reading a call event: %v", res.err)
		}
		return res.ev
	case <-time.After(5 * time.Second):
		t.Fatal("no call event arrived within 5 seconds")
	}
	return callEvent{}
}

func inputField(t *testing.T, ev callEvent, field string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(ev.Input, &m); err != nil {
		t.Fatalf("call input %q: %v", ev.Input, err)
	}
	v, ok := m[field].(string)
	if !ok {
		t.Fatalf("call input has no string %q: %s", field, ev.Input)
	}
	return v
}

func TestPairing(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	before := time.Now()
	p := e.newPairing("ann")
	if !regexp.MustCompile(`^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{4}-[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{4}$`).MatchString(p.Code) {
		t.Fatalf("code format: %q", p.Code)
	}
	expires, err := time.Parse(time.RFC3339, p.ExpiresAt)
	if err != nil || expires.Before(before.Add(9*time.Minute)) || expires.After(before.Add(11*time.Minute)) {
		t.Fatalf("expires_at %q (%v)", p.ExpiresAt, err)
	}
	wantCommand := "nuevos-device connect --server https://nuevos.example.com --code " + p.Code
	if p.Command != wantCommand {
		t.Fatalf("command %q, want %q", p.Command, wantCommand)
	}

	// A long name is refused and does not use the code; the code also works
	// without the dash and in lower case.
	if status, _, b := e.pairWith(p.Code, strings.Repeat("a", 65)); status != 400 {
		t.Fatalf("long name: %d %s, want 400", status, b)
	}
	lower := strings.ToLower(strings.Replace(p.Code, "-", "", 1))
	status, dev, b := e.pairWith(lower, "  mocha-ubuntu  ")
	if status != 201 {
		t.Fatalf("pair with lower case code: %d %s", status, b)
	}
	if !strings.HasPrefix(dev.Device, "d_") || len(dev.Token) != 43 || strings.ContainsAny(dev.Token, "+/=") {
		t.Fatalf("paired device: %+v", dev)
	}
	items := e.items("ann")
	if len(items) != 1 || items[0].Name != "mocha-ubuntu" || items[0].OS != "linux" || items[0].Arch != "amd64" || items[0].Online {
		t.Fatalf("items after pairing: %+v", items)
	}

	// The code is used now, and a wrong code is refused the same way.
	if status, _, b := e.pairWith(p.Code, "again"); status != 400 || !strings.Contains(b, "invalid_code") {
		t.Fatalf("reuse code: %d %s, want 400 invalid_code", status, b)
	}
	if status, _, b := e.pairWith("AAAAAAAA", "wrong"); status != 400 || !strings.Contains(b, "invalid_code") {
		t.Fatalf("wrong code: %d %s, want 400 invalid_code", status, b)
	}

	// An expired code is refused too.
	p2 := e.newPairing("ann")
	if _, err := e.h.DB.Exec(context.Background(), `UPDATE devices.pairings SET expires_at = now() - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if status, _, b := e.pairWith(p2.Code, "late"); status != 400 || !strings.Contains(b, "invalid_code") {
		t.Fatalf("expired code: %d %s, want 400 invalid_code", status, b)
	}
}

func TestPairingRateLimit(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	for i := range 10 {
		status, _, b := e.pairWith("AAAAAAAA", "box")
		if status != 400 || !strings.Contains(b, "invalid_code") {
			t.Fatalf("attempt %d: %d %s, want 400 invalid_code", i+1, status, b)
		}
	}
	status, _, b := e.pairWith("AAAAAAAA", "box")
	if status != 429 || !strings.Contains(b, "too_many_attempts") {
		t.Fatalf("attempt 11: %d %s, want 429 too_many_attempts", status, b)
	}
}

func TestPairingNeedsURLAndPerson(t *testing.T) {
	e := newEnv(t, "")
	if code, b := e.do("ann", "POST", "/v1/devices/pairings", `{}`); code != 409 || !strings.Contains(b, "no_url") {
		t.Fatalf("pairing without a url: %d %s, want 409 no_url", code, b)
	}
	if code, b := e.do("", "POST", "/v1/devices/pairings", `{}`); code != 403 {
		t.Fatalf("pairing without a person: %d %s, want 403", code, b)
	}
}

func TestItemsBelongToOnePerson(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ann := e.pairDevice("ann", "annpc")
	bob := e.pairDevice("bob", "bobpc")

	// Even with every permission at range all, a person sees only their own.
	if got := e.items("ann"); len(got) != 1 || got[0].ID != ann.Device {
		t.Fatalf("ann items: %+v", got)
	}
	if got := e.items("bob"); len(got) != 1 || got[0].ID != bob.Device {
		t.Fatalf("bob items: %+v", got)
	}
	if got := e.items(""); len(got) != 0 {
		t.Fatalf("backend items: %+v, want none", got)
	}
	if code, b := e.do("", "PATCH", "/v1/devices/items/"+ann.Device, `{"name":"x"}`); code != 403 {
		t.Fatalf("backend renames: %d %s, want 403", code, b)
	}
	if code, b := e.do("", "DELETE", "/v1/devices/items/"+ann.Device, ""); code != 403 {
		t.Fatalf("backend removes: %d %s, want 403", code, b)
	}

	// Bob cannot rename or remove ann's device.
	if code, b := e.do("bob", "PATCH", "/v1/devices/items/"+ann.Device, `{"name":"taken"}`); code != 404 {
		t.Fatalf("bob renames ann's: %d %s, want 404", code, b)
	}
	if code, b := e.do("bob", "DELETE", "/v1/devices/items/"+ann.Device, ""); code != 404 {
		t.Fatalf("bob removes ann's: %d %s, want 404", code, b)
	}

	// Renaming trims, and refuses an empty or long name.
	code, b := e.do("ann", "PATCH", "/v1/devices/items/"+ann.Device, `{"name":"  desk  "}`)
	if code != 200 || !strings.Contains(b, `"name":"desk"`) {
		t.Fatalf("rename: %d %s", code, b)
	}
	for _, body := range []string{`{"name":""}`, `{"name":"   "}`, `{"name":"` + strings.Repeat("a", 65) + `"}`} {
		if code, b := e.do("ann", "PATCH", "/v1/devices/items/"+ann.Device, body); code != 400 {
			t.Errorf("rename %s: %d %s, want 400", body, code, b)
		}
	}
	if code, b := e.do("ann", "PATCH", "/v1/devices/items/d_missing", `{"name":"x"}`); code != 404 {
		t.Fatalf("rename missing: %d %s, want 404", code, b)
	}
	if got := e.items("ann"); len(got) != 1 || got[0].Name != "desk" {
		t.Fatalf("ann items after rename: %+v", got)
	}
}

func TestToolsOfferedOnlyForAPerson(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	tools, err := e.tools.Tools(context.Background(), e.scope("", "", ""))
	if err != nil || len(tools) != 0 {
		t.Fatalf("backend tools: %v %v, want none", tools, err)
	}
	if _, err := e.tools.Call(context.Background(), e.scope("", "run_1", "call_1"), "list", `{}`); err == nil {
		t.Fatal("list worked without a person")
	}

	tools, err = e.tools.Tools(context.Background(), e.scope("ann", "", ""))
	if err != nil || len(tools) != 5 {
		t.Fatalf("ann tools: %v %v", tools, err)
	}
	briefer, ok := e.tools.(module.Briefer)
	if !ok {
		t.Fatal("devices toolset does not implement module.Briefer")
	}
	if brief, err := briefer.Brief(context.Background(), e.scope("", "", "")); err != nil || brief != "" {
		t.Fatalf("backend brief: %q %v, want empty", brief, err)
	}
	brief, err := briefer.Brief(context.Background(), e.scope("ann", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(brief, "person's own computer") || !strings.Contains(brief, "devices__list") {
		t.Errorf("brief does not say what devices tools work on: %q", brief)
	}
	byName := map[string]module.Tool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
		if strings.Contains(tool.Description, brief) {
			t.Errorf("tool %s duplicates brief in description: %q", tool.Name, tool.Description)
		}
	}
	check := func(name, needs string, changes, repeatable bool) {
		tool, ok := byName[name]
		if !ok || tool.Needs != needs || !tool.Owned || tool.Changes != changes || tool.Repeatable != repeatable {
			t.Errorf("tool %s: %+v (found=%v), want needs=%s changes=%v repeatable=%v owned", name, tool, ok, needs, changes, repeatable)
		}
	}
	// run, write and edit change things but are repeatable: a repeated call
	// finds the existing row and waits for its result, so it makes no second call.
	check("list", "read", false, true)
	check("run", "write", true, true)
	check("read", "read", false, true)
	check("write", "write", true, true)
	check("edit", "write", true, true)
}

func TestListTool(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	out, err := e.call("ann", "run_1", "call_0", "list", `{}`)
	if err != nil || !strings.Contains(out, "No devices are paired") {
		t.Fatalf("list without devices: %q %v", out, err)
	}
	on := e.pairDevice("ann", "desk")
	off := e.pairDevice("ann", "laptop")
	e.online(on.Device)
	out, err = e.call("ann", "run_1", "call_1", "list", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"desk", on.Device, "linux/amd64", "online", "laptop", off.Device, "offline"} {
		if !strings.Contains(out, want) {
			t.Errorf("list %q does not contain %q", out, want)
		}
	}
	then := e.items("ann")
	if len(then) != 2 || !then[0].Online || then[1].Online {
		t.Fatalf("items online flags: %+v", then)
	}
}

func TestUnknownAndOfflineDevices(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")

	// Unknown names the person's devices in the error.
	_, err := e.call("ann", "run_1", "call_1", "run", `{"device":"nope","command":"ls"}`)
	if err == nil || !strings.Contains(err.Error(), "desk") {
		t.Fatalf("unknown device: %v, want an error naming desk", err)
	}

	// Offline (never seen) answers at once and makes no call.
	out, err := e.call("ann", "run_1", "call_2", "run", `{"device":"DESK","command":"ls"}`)
	want := "Error: the device desk is offline. Ask the person to start nuevos-device on it."
	if err != nil || out != want {
		t.Fatalf("offline device: %q %v, want %q", out, err, want)
	}
	if n := e.callCount(); n != 0 {
		t.Fatalf("offline call made %d calls, want 0", n)
	}
	_ = dev
}

func TestDuplicateNamesNeedTheID(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	one := e.pairDevice("ann", "same")
	two := e.pairDevice("ann", "same")
	e.online(one.Device)
	e.online(two.Device)
	_, err := e.call("ann", "run_1", "call_1", "run", `{"device":"SAME","command":"ls"}`)
	if err == nil || !strings.Contains(err.Error(), "several devices") || !strings.Contains(err.Error(), one.Device) || !strings.Contains(err.Error(), two.Device) {
		t.Fatalf("duplicate name: %v, want an error asking for an id", err)
	}
	pending := e.callAsync(context.Background(), "ann", "run_1", "call_2", "run", `{"device":"`+two.Device+`","command":"ls"}`)
	e.waitCalls(1)
	if code, b := e.postResult(two.Token, "run_1:call_2", `{"output":"done","error":""}`); code != 204 {
		t.Fatalf("post result: %d %s, want 204", code, b)
	}
	if got := awaitCall(t, pending); got.err != nil || got.out != "done" {
		t.Fatalf("call by id: %+v, want done", got)
	}
	if n := e.callCount(); n != 1 {
		t.Fatalf("calls by id: %d, want 1", n)
	}
}

func TestToolValidation(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	cases := []struct{ tool, args string }{
		{"run", `{"device":"desk","command":""}`},
		{"run", `{"device":"desk","command":"ls","timeout_ms":0}`},
		{"run", `{"device":"desk","command":"ls","timeout_ms":600001}`},
		{"run", `{"device":"desk","command":"ls","cwd":"relative/dir"}`},
		{"read", `{"device":"desk"}`},
		{"read", `{"device":"desk","path":"f.txt","offset":0}`},
		{"read", `{"device":"desk","path":"f.txt","limit":0}`},
		{"write", `{"device":"desk","path":"f.txt"}`},
		{"edit", `{"device":"desk","path":"f.txt","old":"","new":"x"}`},
		{"edit", `{"device":"desk","path":"f.txt","old":"a"}`},
		{"run", `{"command":"ls"}`},
		{"run", `not json`},
	}
	for i, tc := range cases {
		if _, err := e.call("ann", "run_1", "call_bad_"+string(rune('a'+i)), tc.tool, tc.args); err == nil {
			t.Errorf("%s %s worked, want an error", tc.tool, tc.args)
		}
	}
	if n := e.callCount(); n != 0 {
		t.Fatalf("invalid calls made %d calls, want 0", n)
	}
	// A windows cwd is fine.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := e.callAsync(ctx, "ann", "run_1", "call_ok", "run", `{"device":"desk","command":"dir","cwd":"C:\\work"}`)
	e.waitCalls(1)
	cancel()
	if got := awaitCall(t, pending); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("windows cwd call: %+v, want it made and then cancelled", got)
	}
}

func TestSecondCallWaitsForTheSameCall(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)

	// A second call with the same id, while the first still waits, makes no
	// second row and answers with the same result.
	first := e.callAsync(context.Background(), "ann", "run_1", "call_1", "run", `{"device":"desk","command":"ls"}`)
	e.waitCalls(1)
	second := e.callAsync(context.Background(), "ann", "run_1", "call_1", "run", `{"device":"desk","command":"ls"}`)
	time.Sleep(200 * time.Millisecond) // let the second call settle into waiting
	if code, b := e.postResult(dev.Token, "run_1:call_1", `{"output":"answer\n[exit code 0]","error":""}`); code != 204 {
		t.Fatalf("post result: %d %s, want 204", code, b)
	}
	for i, pending := range []chan callOutcome{first, second} {
		if got := awaitCall(t, pending); got.err != nil || got.out != "answer\n[exit code 0]" {
			t.Fatalf("call %d: %+v, want the posted answer", i+1, got)
		}
	}
	if n := e.callCount(); n != 1 {
		t.Fatalf("two calls with one id made %d calls, want 1", n)
	}

	// The same call again after it has its result answers at once with it.
	out, err := e.call("ann", "run_1", "call_1", "run", `{"device":"desk","command":"ls"}`)
	if err != nil || out != "answer\n[exit code 0]" {
		t.Fatalf("repeated call after the answer: %q %v", out, err)
	}
	if n := e.callCount(); n != 1 {
		t.Fatalf("repeated call made %d calls, want 1", n)
	}

	// A read call is stored with the model's inputs, without the device.
	pending := e.callAsync(context.Background(), "ann", "run_1", "call_2", "read", `{"device":"desk","path":"~/notes.txt","offset":3,"limit":5}`)
	e.waitCalls(2)
	var input, kind string
	if err := e.h.DB.QueryRow(context.Background(),
		`SELECT kind, input::text FROM devices.calls WHERE id = 'run_1:call_2'`).Scan(&kind, &input); err != nil {
		t.Fatal(err)
	}
	if kind != "read" || !strings.Contains(input, `"offset": 3`) || !strings.Contains(input, `"path": "~/notes.txt"`) || strings.Contains(input, "device") {
		t.Fatalf("stored call: kind=%q input=%s", kind, input)
	}
	if code, b := e.postResult(dev.Token, "run_1:call_2", `{"output":"lines","error":""}`); code != 204 {
		t.Fatalf("post read result: %d %s, want 204", code, b)
	}
	if got := awaitCall(t, pending); got.err != nil || got.out != "lines" {
		t.Fatalf("read call: %+v, want lines", got)
	}
}

func TestStreamSendsOpenCallsOnConnect(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	callCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := e.callAsync(callCtx, "ann", "run_1", "call_1", "run", `{"device":"desk","command":"ls -la"}`)
	e.waitCalls(1)

	st := e.openStream(dev.Token)
	readExact(t, st.reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")
	ev := st.readCallEvent(t)
	if ev.ID != "run_1:call_1" || ev.Kind != "run" || inputField(t, ev, "command") != "ls -la" {
		t.Fatalf("call event: %+v input=%s", ev, ev.Input)
	}
	st.cancel()
	st.resp.Body.Close()

	// A reconnect sends the still open call again.
	st2 := e.openStream(dev.Token)
	readExact(t, st2.reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")
	if ev2 := st2.readCallEvent(t); ev2.ID != "run_1:call_1" {
		t.Fatalf("reconnect call event: %+v", ev2)
	}

	cancel()
	if got := awaitCall(t, pending); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("waiting call after cancel: %+v, want context.Canceled", got)
	}
}

func TestStreamSendsNewCallAfterNotify(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	st := e.openStream(dev.Token)
	readExact(t, st.reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")

	// The open stream marked the device seen, so it is online for tools.
	pending := e.callAsync(context.Background(), "ann", "run_9", "call_9", "write", `{"device":"desk","path":"a/b.txt","content":"hi"}`)
	ev := st.readCallEvent(t)
	if ev.ID != "run_9:call_9" || ev.Kind != "write" || inputField(t, ev, "path") != "a/b.txt" {
		t.Fatalf("new call event: %+v input=%s", ev, ev.Input)
	}
	if code, b := e.postResult(dev.Token, "run_9:call_9", `{"output":"Wrote 2 bytes to a/b.txt","error":""}`); code != 204 {
		t.Fatalf("post result: %d %s, want 204", code, b)
	}
	if got := awaitCall(t, pending); got.err != nil || got.out != "Wrote 2 bytes to a/b.txt" {
		t.Fatalf("write call: %+v, want the posted answer", got)
	}
}

func TestStreamUnknownToken(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	for _, token := range []string{"wrong-token", dev.Token + "x"} {
		r := httptest.NewRequest("GET", "/v1/devices/link/calls", nil)
		r.Header.Set("Authorization", "Device "+token)
		w := httptest.NewRecorder()
		e.handle.ServeHTTP(w, r)
		if w.Code != 401 || !strings.Contains(w.Body.String(), "unknown_device") {
			t.Fatalf("stream with a bad token: %d %s, want 401 unknown_device", w.Code, w.Body.String())
		}
	}
	// Without the Device scheme there is no device either.
	r := httptest.NewRequest("GET", "/v1/devices/link/calls", nil)
	r.Header.Set("Authorization", "Bearer "+dev.Token)
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("stream with a bearer token: %d %s, want 401", w.Code, w.Body.String())
	}
}

func TestResultPostedTwiceFirstWins(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	bob := e.pairDevice("bob", "bobpc")
	e.online(dev.Device)
	first := e.callAsync(context.Background(), "ann", "run_1", "call_1", "read", `{"device":"desk","path":"notes.txt"}`)
	second := e.callAsync(context.Background(), "ann", "run_1", "call_2", "run", `{"device":"desk","command":"false"}`)
	third := e.callAsync(context.Background(), "ann", "run_1", "call_3", "read", `{"device":"desk","path":"bare.txt"}`)
	e.waitCalls(3)

	// Another device cannot answer ann's call.
	if code, b := e.postResult(bob.Token, "run_1:call_1", `{"output":"x","error":""}`); code != 404 {
		t.Fatalf("bob answers ann's call: %d %s, want 404", code, b)
	}
	// An unknown call is 404, and a body over 256 KiB is 413.
	if code, b := e.postResult(dev.Token, "run_1:nope", `{"output":"x","error":""}`); code != 404 {
		t.Fatalf("unknown call: %d %s, want 404", code, b)
	}
	big, _ := json.Marshal(map[string]string{"output": strings.Repeat("x", 300_000), "error": ""})
	if code, b := e.postResult(dev.Token, "run_1:call_1", string(big)); code != 413 {
		t.Fatalf("oversized result: %d %s, want 413", code, b)
	}

	// Each waiting call answers with the result posted for it, through the
	// HTTP route, in the shape the model sees.
	if code, b := e.postResult(dev.Token, "run_1:call_1", `{"output":"hello\n","error":""}`); code != 204 {
		t.Fatalf("post result: %d %s, want 204", code, b)
	}
	if code, b := e.postResult(dev.Token, "run_1:call_2", `{"output":"","error":"boom"}`); code != 204 {
		t.Fatalf("post error result: %d %s, want 204", code, b)
	}
	// The bare call id works too for a call that is still open.
	if code, b := e.postResult(dev.Token, "call_3", `{"output":"bare","error":""}`); code != 204 {
		t.Fatalf("result by bare call id: %d %s, want 204", code, b)
	}
	for _, tc := range []struct {
		name    string
		pending chan callOutcome
		want    string
	}{
		{"output", first, "hello\n"},
		{"error", second, "Error: boom"},
		{"bare id", third, "bare"},
	} {
		if got := awaitCall(t, tc.pending); got.err != nil || got.out != tc.want {
			t.Errorf("%s result: %+v, want %q", tc.name, got, tc.want)
		}
	}

	// A second result for call_1 is answered and ignored: the stored output
	// stays the first, and a call repeated with that id still answers with it.
	if code, b := e.postResult(dev.Token, "run_1:call_1", `{"output":"second","error":""}`); code != 204 {
		t.Fatalf("second result: %d %s, want 204", code, b)
	}
	var output string
	if err := e.h.DB.QueryRow(context.Background(), `SELECT output FROM devices.calls WHERE id = 'run_1:call_1'`).Scan(&output); err != nil {
		t.Fatal(err)
	}
	if output != "hello\n" {
		t.Fatalf("stored output %q, want the first result", output)
	}
	out, err := e.call("ann", "run_1", "call_1", "read", `{"device":"desk","path":"notes.txt"}`)
	if err != nil || out != "hello\n" {
		t.Fatalf("repeated call after the second result: %q %v, want the first result", out, err)
	}
}

func TestCallTimesOutItself(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	// A short command timeout and a short extra wait, instead of a minute.
	e.svc.ExtraWait = 200 * time.Millisecond
	pending := e.callAsync(context.Background(), "ann", "run_1", "call_1", "run", `{"device":"desk","command":"sleep 9","timeout_ms":100}`)
	got := awaitCall(t, pending)
	if got.err != nil || got.out != "Error: the device did not answer in time" {
		t.Fatalf("timed-out call: %+v, want the timeout error as its answer", got)
	}
	var errText string
	var done bool
	if err := e.h.DB.QueryRow(context.Background(),
		`SELECT error, done_at IS NOT NULL FROM devices.calls WHERE id = 'run_1:call_1'`).Scan(&errText, &done); err != nil {
		t.Fatal(err)
	}
	if errText != "the device did not answer in time" || !done {
		t.Fatalf("stored call: error=%q done=%v, want the timeout stored", errText, done)
	}
}

func TestCancelledCallReturnsPromptly(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	ctx, cancel := context.WithCancel(context.Background())
	pending := e.callAsync(ctx, "ann", "run_1", "call_1", "read", `{"device":"desk","path":"notes.txt"}`)
	e.waitCalls(1)
	cancel()
	if got := awaitCall(t, pending); !errors.Is(got.err, context.Canceled) || got.out != "" {
		t.Fatalf("cancelled call: %+v, want context.Canceled at once", got)
	}
	// The row stays open; the device may still answer it later.
	var open int
	if err := e.h.DB.QueryRow(context.Background(),
		`SELECT count(*) FROM devices.calls WHERE id = 'run_1:call_1' AND done_at IS NULL`).Scan(&open); err != nil {
		t.Fatal(err)
	}
	if open != 1 {
		t.Fatalf("open calls after cancel: %d, want 1", open)
	}
}

func TestExpireEndsOrphanCalls(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	// Make a call whose waiting caller then goes away, as after a crash.
	ctx, cancel := context.WithCancel(context.Background())
	pending := e.callAsync(ctx, "ann", "run_1", "call_1", "run", `{"device":"desk","command":"sleep 9"}`)
	e.waitCalls(1)
	cancel()
	if got := awaitCall(t, pending); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("abandoned call: %+v, want context.Canceled", got)
	}
	e.newPairing("ann")
	if _, err := e.h.DB.Exec(context.Background(), `
		UPDATE devices.calls SET deadline = now() - interval '1 second' WHERE id = 'run_1:call_1';
		UPDATE devices.pairings SET expires_at = now() - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Expire(context.Background(), module.Task{}); err != nil {
		t.Fatal(err)
	}
	var errText string
	var done bool
	if err := e.h.DB.QueryRow(context.Background(),
		`SELECT error, done_at IS NOT NULL FROM devices.calls WHERE id = 'run_1:call_1'`).Scan(&errText, &done); err != nil {
		t.Fatal(err)
	}
	if errText != "the device did not answer in time" || !done {
		t.Fatalf("expired call: error=%q done=%v", errText, done)
	}
	var pairings int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM devices.pairings`).Scan(&pairings); err != nil {
		t.Fatal(err)
	}
	if pairings != 0 {
		t.Fatalf("pairings after expiry: %d, want 0", pairings)
	}
	// Expiring again changes nothing.
	if _, err := e.svc.Expire(context.Background(), module.Task{}); err != nil {
		t.Fatal(err)
	}
	var finished int
	if err := e.h.DB.QueryRow(context.Background(),
		`SELECT count(*) FROM devices.calls WHERE done_at IS NOT NULL`).Scan(&finished); err != nil {
		t.Fatal(err)
	}
	if finished != 1 {
		t.Fatalf("finished calls after second expiry: %d, want 1", finished)
	}
}

func TestRemovalAnswersWaitingCallEndsStreamAndKillsToken(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	dev := e.pairDevice("ann", "desk")
	st := e.openStream(dev.Token)
	readExact(t, st.reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")
	pending := e.callAsync(context.Background(), "ann", "run_1", "call_1", "read", `{"device":"desk","path":"notes.txt"}`)
	if ev := st.readCallEvent(t); ev.ID != "run_1:call_1" {
		t.Fatalf("call event before removal: %+v", ev)
	}

	if code, b := e.do("ann", "DELETE", "/v1/devices/items/"+dev.Device, ""); code != 204 {
		t.Fatalf("remove device: %d %s, want 204", code, b)
	}

	// The waiting call answers with the removal error.
	if got := awaitCall(t, pending); got.err != nil || got.out != "Error: the device was removed" {
		t.Fatalf("waiting call after removal: %+v, want the removal error", got)
	}

	// The open stream ends.
	type result struct {
		body string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(st.reader)
		ch <- result{string(b), err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("stream after removal: %v (%q)", res.err, res.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream stayed open after the device was removed")
	}

	// The token stops working at once.
	r := httptest.NewRequest("GET", "/v1/devices/link/calls", nil)
	r.Header.Set("Authorization", "Device "+dev.Token)
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "unknown_device") {
		t.Fatalf("stream with removed token: %d %s, want 401 unknown_device", w.Code, w.Body.String())
	}
	if code, b := e.doDevice(dev.Token, "POST", "/v1/devices/link/calls/run_1:call_1", `{"output":"x","error":""}`); code != 401 {
		t.Fatalf("result with removed token: %d %s, want 401", code, b)
	}
	if got := e.items("ann"); len(got) != 0 {
		t.Fatalf("items after removal: %+v", got)
	}
}

func (e *env) identity(who string) server.Identity {
	return server.Identity{Tenant: "t", Subject: who}
}

func agentTurnFor(device string) module.ExternalTurn {
	return module.ExternalTurn{
		Program: module.ProgramClaudeCode,
		Device:  device,
		Dir:     "/tmp",
		Message: "Reply with the word ok",
		Ask:     true,
		Auth:    module.AuthSubscription,
	}
}

func (e *env) postAgentEvents(token, id, body string) (int, string) {
	e.t.Helper()
	return e.doDevice(token, "POST", "/v1/devices/link/calls/"+id+"/events", body)
}

// readEvent reads one named stream event with its data.
func (st *stream) readEvent(t *testing.T) (string, string) {
	t.Helper()
	type result struct {
		name string
		data string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		var name, data string
		for {
			line, err := st.reader.ReadString('\n')
			if err != nil {
				ch <- result{name, data, err}
				return
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case line == "":
				if name != "" || data != "" {
					ch <- result{name, data, nil}
					return
				}
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("reading a stream event: %v", res.err)
		}
		return res.name, res.data
	case <-time.After(5 * time.Second):
		t.Fatal("no stream event arrived within 5 seconds")
		return "", ""
	}
}

func checkNotFound(t *testing.T, err error) {
	t.Helper()
	var se *server.Error
	if !errors.As(err, &se) || se.Status != 404 {
		t.Fatalf("error %v, want *server.Error 404", err)
	}
}

func TestExternalOfferedAndBeginChecksOwner(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, ok := module.Find[module.External](e.h.Offers)
	if !ok || ext == nil {
		t.Fatal("module.External is not offered")
	}
	annDev := e.pairDevice("ann", "annpc")
	bobDev := e.pairDevice("bob", "bobpc")
	e.online(annDev.Device)

	// Another person's device, and an unknown device, are both 404.
	checkNotFound(t, ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(bobDev.Device)))
	checkNotFound(t, ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor("d_missing")))
	if n := e.callCount(); n != 0 {
		t.Fatalf("refused begins made %d calls, want 0", n)
	}

	// A begin is repeatable: the second starts nothing.
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(annDev.Device)); err != nil {
		t.Fatal(err)
	}
	again := agentTurnFor(annDev.Device)
	again.Message = "a different message"
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", again); err != nil {
		t.Fatal(err)
	}
	if n := e.callCount(); n != 1 {
		t.Fatalf("repeated begin made %d calls, want 1", n)
	}

	// Another person finds neither the turn nor a way to act on it.
	checkNotFound(t, ext.Begin(context.Background(), e.identity("bob"), "run_1:1", agentTurnFor(bobDev.Device)))
	_, err := ext.Events(context.Background(), e.identity("bob"), "run_1:1", 0, 0)
	checkNotFound(t, err)
	checkNotFound(t, ext.Decide(context.Background(), e.identity("bob"), "run_1:1", "req_1", true))
	checkNotFound(t, ext.Cancel(context.Background(), e.identity("bob"), "run_1:1"))
	_, err = ext.Events(context.Background(), e.identity("ann"), "run_missing:1", 0, 0)
	checkNotFound(t, err)
}

func TestExternalOfflineAtBegin(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	dev := e.pairDevice("ann", "desk") // never seen, so offline

	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}
	events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 0, 0)
	if err != nil || len(events) != 1 || events[0].Seq != 1 || events[0].Type != module.ExternalError || events[0].Code != module.ExternalOffline {
		t.Fatalf("offline events: %+v %v, want one offline error at seq 1", events, err)
	}
	// Repeating the begin starts nothing and adds no second event.
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}
	events, err = ext.Events(context.Background(), e.identity("ann"), "run_1:1", 0, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("events after repeated begin: %+v %v, want still one", events, err)
	}
	if events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 1, 0); err != nil || len(events) != 0 {
		t.Fatalf("events after seq 1: %+v %v, want none", events, err)
	}
}

func TestExternalEventsStoredInOrderGapAndDone(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	dev := e.pairDevice("ann", "desk")
	bob := e.pairDevice("bob", "bobpc")
	e.online(dev.Device)
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}

	// Another device cannot post to this turn.
	if code, b := e.postAgentEvents(bob.Token, "run_1:1", `{"events":[{"seq":1,"type":"text","text":"hi"}]}`); code != 404 {
		t.Fatalf("bob posts to ann's turn: %d %s, want 404", code, b)
	}
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[
		{"seq":1,"type":"text","text":"hi"},
		{"seq":2,"type":"tool","id":"tool_1","name":"Bash","input":"{\"command\":\"ls\"}"}]}`); code != 204 {
		t.Fatalf("post events: %d %s, want 204", code, b)
	}
	// Duplicates are ignored, so a resent batch is safe.
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[
		{"seq":1,"type":"text","text":"hi again"},
		{"seq":2,"type":"tool","id":"tool_1","name":"Bash","input":"{}"}]}`); code != 204 {
		t.Fatalf("repost events: %d %s, want 204", code, b)
	}
	// A gap answers 409 with the last seq stored.
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[{"seq":4,"type":"done","text":"ok"}]}`); code != 409 || !strings.Contains(b, `"code":"gap"`) || !strings.Contains(b, `"last":2`) {
		t.Fatalf("gap events: %d %s, want 409 gap last 2", code, b)
	}
	// Types and sizes are checked before anything is stored.
	big, _ := json.Marshal(map[string]any{"events": []map[string]any{{"seq": 3, "type": "result", "id": "tool_1", "output": strings.Repeat("x", 30001)}}})
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", string(big)); code != 400 {
		t.Fatalf("oversized output: %d %s, want 400", code, b)
	}
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[{"seq":3,"type":"nope"}]}`); code != 400 {
		t.Fatalf("unknown type: %d %s, want 400", code, b)
	}
	many, _ := json.Marshal(struct {
		Events []module.ExternalEvent `json:"events"`
	}{Events: func() []module.ExternalEvent {
		out := make([]module.ExternalEvent, 65)
		for i := range out {
			out[i] = module.ExternalEvent{Seq: int64(i + 3), Type: module.ExternalText, Text: "x"}
		}
		return out
	}()})
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", string(many)); code != 400 {
		t.Fatalf("65 events: %d %s, want 400", code, b)
	}
	var count int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM devices.agent_events WHERE call_id = 'run_1:1'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("stored events after refused posts: %d (%v), want 2", count, err)
	}

	// Done finishes the turn; later events are ignored with 204.
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[{"seq":3,"type":"done","text":"ok","input_tokens":10,"output_tokens":2},{"seq":4,"type":"text","text":"late"}]}`); code != 204 {
		t.Fatalf("post done: %d %s, want 204", code, b)
	}
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[{"seq":4,"type":"text","text":"late"}]}`); code != 204 {
		t.Fatalf("post after done: %d %s, want 204", code, b)
	}
	events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 0, 0)
	if err != nil || len(events) != 3 {
		t.Fatalf("events: %+v %v, want 3", events, err)
	}
	if events[0].Seq != 1 || events[0].Text != "hi" || events[1].Seq != 2 || events[1].Name != "Bash" ||
		events[2].Seq != 3 || events[2].Type != module.ExternalDone || events[2].Text != "ok" || events[2].InputTokens != 10 || events[2].OutputTokens != 2 {
		t.Fatalf("stored events in order: %+v", events)
	}
	events, err = ext.Events(context.Background(), e.identity("ann"), "run_1:1", 2, 0)
	if err != nil || len(events) != 1 || events[0].Seq != 3 {
		t.Fatalf("events after 2: %+v %v, want only seq 3", events, err)
	}
}

func TestExternalEventsWaitsAndWakes(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		events []module.ExternalEvent
		err    error
	}
	ch := make(chan outcome, 1)
	go func() {
		events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 0, 5*time.Second)
		ch <- outcome{events, err}
	}()
	select {
	case got := <-ch:
		t.Fatalf("events returned before any was posted: %+v", got)
	case <-time.After(150 * time.Millisecond):
	}
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[{"seq":1,"type":"text","text":"hi"}]}`); code != 204 {
		t.Fatalf("post event: %d %s, want 204", code, b)
	}
	select {
	case got := <-ch:
		if got.err != nil || len(got.events) != 1 || got.events[0].Text != "hi" {
			t.Fatalf("woken events: %+v err=%v, want seq 1 hi", got.events, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting Events did not wake on a new event")
	}

	// A wait that passes returns none.
	events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 1, 200*time.Millisecond)
	if err != nil || len(events) != 0 {
		t.Fatalf("events after a passing wait: %+v %v, want none", events, err)
	}
}

func TestExternalDecideAndCancelReachStreamAndResend(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	dev := e.pairDevice("ann", "desk")
	st := e.openStream(dev.Token)
	readExact(t, st.reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")

	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}
	name, data := st.readEvent(t)
	if name != "call" || !strings.Contains(data, `"id":"run_1:1"`) || !strings.Contains(data, `"kind":"agent"`) ||
		!strings.Contains(data, `"program":"claude-code"`) || !strings.Contains(data, `"device":"`+dev.Device+`"`) {
		t.Fatalf("agent call event: %s %s", name, data)
	}

	if err := ext.Decide(context.Background(), e.identity("ann"), "run_1:1", "req_1", true); err != nil {
		t.Fatal(err)
	}
	name, data = st.readEvent(t)
	var decision struct {
		Call    string `json:"call"`
		Request string `json:"request"`
		Allow   bool   `json:"allow"`
	}
	if name != "decision" {
		t.Fatalf("decision event name: %q data %s, want decision", name, data)
	}
	if err := json.Unmarshal([]byte(data), &decision); err != nil || decision.Call != "run_1:1" || decision.Request != "req_1" || !decision.Allow {
		t.Fatalf("decision event: %s (%v)", data, err)
	}
	// The same decision again is stored once and not sent again live.
	if err := ext.Decide(context.Background(), e.identity("ann"), "run_1:1", "req_1", false); err != nil {
		t.Fatal(err)
	}
	if err := ext.Cancel(context.Background(), e.identity("ann"), "run_1:1"); err != nil {
		t.Fatal(err)
	}
	name, data = st.readEvent(t)
	var cancelMsg struct {
		Call string `json:"call"`
	}
	if name != "cancel" {
		t.Fatalf("cancel event name: %q data %s, want cancel (a repeated decision came first)", name, data)
	}
	if err := json.Unmarshal([]byte(data), &cancelMsg); err != nil || cancelMsg.Call != "run_1:1" {
		t.Fatalf("cancel event: %s (%v)", data, err)
	}
	st.cancel()
	st.resp.Body.Close()

	// A reconnect repeats the open call, the decision and the cancel.
	st2 := e.openStream(dev.Token)
	readExact(t, st2.reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")
	name, data = st2.readEvent(t)
	if name != "call" || !strings.Contains(data, `"id":"run_1:1"`) {
		t.Fatalf("reconnect call event: %s %s", name, data)
	}
	seen := map[string]string{}
	for range 2 {
		n, d := st2.readEvent(t)
		seen[n] = d
	}
	if _, ok := seen["decision"]; !ok {
		t.Fatalf("reconnect did not resend the decision: %v", seen)
	}
	if _, ok := seen["cancel"]; !ok {
		t.Fatalf("reconnect did not resend the cancel: %v", seen)
	}
	if err := json.Unmarshal([]byte(seen["decision"]), &decision); err != nil || !decision.Allow || decision.Request != "req_1" {
		t.Fatalf("resent decision: %s (%v), want the first allow=true", seen["decision"], err)
	}
	st2.cancel()
	st2.resp.Body.Close()
}

func TestExternalCancelWithoutAnswerEndsCancelled(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	e.svc.CancelTimeout = 150 * time.Millisecond
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}
	if err := ext.Cancel(context.Background(), e.identity("ann"), "run_1:1"); err != nil {
		t.Fatal(err)
	}
	events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 0, 5*time.Second)
	if err != nil || len(events) != 1 || events[0].Type != module.ExternalError || events[0].Code != module.ExternalCancelled {
		t.Fatalf("cancelled turn events: %+v %v, want one cancelled error", events, err)
	}
	// A decision for the finished turn is ignored, and cancelling again is fine.
	if err := ext.Decide(context.Background(), e.identity("ann"), "run_1:1", "req_1", true); err != nil {
		t.Fatal(err)
	}
	if err := ext.Cancel(context.Background(), e.identity("ann"), "run_1:1"); err != nil {
		t.Fatal(err)
	}
	var decisions int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM devices.agent_decisions WHERE call_id = 'run_1:1'`).Scan(&decisions); err != nil || decisions != 0 {
		t.Fatalf("decisions of a finished turn: %d (%v), want 0", decisions, err)
	}
}

func TestExternalExpireDeletesOldTurnEventsAndDecisions(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}
	if err := ext.Decide(context.Background(), e.identity("ann"), "run_1:1", "req_1", true); err != nil {
		t.Fatal(err)
	}
	if code, b := e.postAgentEvents(dev.Token, "run_1:1", `{"events":[{"seq":1,"type":"done","text":"ok"}]}`); code != 204 {
		t.Fatalf("post done: %d %s, want 204", code, b)
	}
	if _, err := e.h.DB.Exec(context.Background(), `UPDATE devices.calls SET done_at = now() - interval '31 days' WHERE id = 'run_1:1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Expire(context.Background(), module.Task{}); err != nil {
		t.Fatal(err)
	}
	var events, decisions int
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM devices.agent_events WHERE call_id = 'run_1:1'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if err := e.h.DB.QueryRow(context.Background(), `SELECT count(*) FROM devices.agent_decisions WHERE call_id = 'run_1:1'`).Scan(&decisions); err != nil {
		t.Fatal(err)
	}
	if events != 0 || decisions != 0 {
		t.Fatalf("old turn left %d events and %d decisions, want 0 and 0", events, decisions)
	}
}

func TestExternalDeviceGoingOfflineEndsTurn(t *testing.T) {
	e := newEnv(t, "https://nuevos.example.com")
	ext, _ := module.Find[module.External](e.h.Offers)
	dev := e.pairDevice("ann", "desk")
	e.online(dev.Device)
	if err := ext.Begin(context.Background(), e.identity("ann"), "run_1:1", agentTurnFor(dev.Device)); err != nil {
		t.Fatal(err)
	}
	e.offline(dev.Device) // seen two minutes ago
	if _, err := e.svc.Expire(context.Background(), module.Task{}); err != nil {
		t.Fatal(err)
	}
	events, err := ext.Events(context.Background(), e.identity("ann"), "run_1:1", 0, 0)
	if err != nil || len(events) != 1 || events[0].Seq != 1 || events[0].Type != module.ExternalError || events[0].Code != module.ExternalOffline {
		t.Fatalf("offline turn events: %+v %v, want one offline error at seq 1", events, err)
	}
}
