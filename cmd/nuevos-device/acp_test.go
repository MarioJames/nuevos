package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- a fake ACP agent, run as a helper process ---

// TestFakeACPProcess is the fake agent: the tests run this test binary
// with -test.run and NUEVOS_FAKE_ACP set, and it speaks ACP on stdio.
func TestFakeACPProcess(t *testing.T) {
	if os.Getenv("NUEVOS_FAKE_ACP") == "" {
		return
	}
	fakeACPMain()
	os.Exit(0)
}

type fakeACP struct {
	scenario string
	out      io.Writer
	log      *os.File
	promptID json.RawMessage
}

func (f *fakeACP) logLine(format string, args ...any) {
	if f.log != nil {
		fmt.Fprintf(f.log, format+"\n", args...)
	}
}

func (f *fakeACP) send(v map[string]any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = f.out.Write(append(data, '\n'))
}

func (f *fakeACP) update(update map[string]any) {
	f.send(map[string]any{
		"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{"sessionId": "fake-session-1", "update": update},
	})
}

func (f *fakeACP) result(id json.RawMessage, value any) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": value})
}

func fakeACPMain() {
	logPath := os.Getenv("NUEVOS_FAKE_ACP_LOG")
	var logFile *os.File
	if logPath != "" {
		logFile, _ = os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	}
	f := &fakeACP{scenario: os.Getenv("NUEVOS_FAKE_ACP"), out: os.Stdout, log: logFile}
	f.logLine("args %s", strings.Join(os.Args[1:], " "))
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		if line != "" {
			f.handle(line)
		}
		if err != nil {
			return
		}
	}
}

func (f *fakeACP) handle(line string) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}
	if msg.Method == "" {
		// An answer to our permission request.
		var parsed struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(msg.Result, &parsed)
		f.logLine("permission-answer %s %s", string(msg.ID), parsed.Outcome.OptionID)
		f.completeBasic()
		return
	}
	f.logLine("call %s %s", msg.Method, string(msg.Params))
	switch msg.Method {
	case "initialize":
		if f.scenario == "authfail" {
			f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
				"error": map[string]any{"code": -32000, "message": "You are not logged in."}})
			return
		}
		f.result(msg.ID, map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": map[string]any{"loadSession": f.scenario != "noload"},
		})
	case "session/new":
		f.result(msg.ID, map[string]any{
			"sessionId":     "fake-session-1",
			"configOptions": []map[string]any{{"id": "mode"}},
		})
	case "session/load":
		if f.scenario == "loadfail" {
			f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
				"error": map[string]any{"code": -32602, "message": "session does not belong to cwd"}})
			return
		}
		// A load replays the history; the client must not show it again.
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk",
			"content": map[string]any{"type": "text", "text": "old history"}})
		f.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "oldtool",
			"name": "write", "title": "write", "kind": "edit", "status": "completed",
			"rawInput": map[string]any{"path": "old.txt"}})
		f.result(msg.ID, map[string]any{
			"sessionId":     "fake-session-1",
			"configOptions": []map[string]any{{"id": "mode"}},
		})
	case "session/set_config_option":
		f.result(msg.ID, map[string]any{"configOptions": []any{}})
	case "session/cancel":
		f.logLine("cancelled")
		if f.promptID != nil {
			id := f.promptID
			f.promptID = nil
			f.result(id, map[string]any{"stopReason": "cancelled"})
		}
	case "session/prompt":
		f.promptID = msg.ID
		if f.scenario == "slow" {
			f.update(map[string]any{"sessionUpdate": "agent_message_chunk",
				"content": map[string]any{"type": "text", "text": "working"}})
			return
		}
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk",
			"content": map[string]any{"type": "text", "text": "hel"}})
		f.update(map[string]any{"sessionUpdate": "agent_thought_chunk",
			"content": map[string]any{"type": "text", "text": "secret thought"}})
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk",
			"content": map[string]any{"type": "text", "text": "lo"}})
		f.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc1",
			"name": "write", "title": "write", "kind": "edit", "status": "pending",
			"rawInput": map[string]any{}})
		f.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc1",
			"status": "in_progress", "kind": "edit",
			"rawInput": map[string]any{"path": "hello.txt", "content": "hi"}})
		f.send(map[string]any{
			"jsonrpc": "2.0", "id": 7, "method": "session/request_permission",
			"params": map[string]any{
				"sessionId": "fake-session-1",
				"toolCall": map[string]any{"toolCallId": "tc1", "name": "write", "title": "hello.txt",
					"kind": "edit", "rawInput": map[string]any{"path": "hello.txt", "content": "hi"}},
				"options": []map[string]any{
					{"optionId": "once", "kind": "allow_once", "name": "Allow once"},
					{"optionId": "always", "kind": "allow_always", "name": "Always allow"},
					{"optionId": "reject", "kind": "reject_once", "name": "Reject"},
				},
			},
		})
	}
}

// completeBasic finishes the prompt after the permission answer.
func (f *fakeACP) completeBasic() {
	if f.promptID == nil {
		return
	}
	id := f.promptID
	f.promptID = nil
	f.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc1",
		"status": "completed", "kind": "edit",
		"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "made it"}}}})
	f.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc2",
		"name": "bash", "title": "false", "kind": "execute", "status": "pending",
		"rawInput": map[string]any{"command": "false"}})
	f.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc2",
		"status": "failed", "kind": "execute",
		"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "boom"}}}})
	f.result(id, map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"inputTokens": 11, "outputTokens": 5, "cachedReadTokens": 3},
	})
}

// --- test harness ---

type acpTestRun struct {
	mu     sync.Mutex
	events []agentEvent
	done   chan struct{}
	cancel context.CancelFunc
}

func startACPTestRun(t *testing.T, p *acpProgram, turn agentTurn, dir string, timeout time.Duration, answer func(agentEvent) (agentDecision, bool)) *acpTestRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	r := &acpTestRun{done: make(chan struct{}), cancel: cancel}
	decide := make(chan agentDecision, 16)
	emit := func(ev agentEvent) {
		r.mu.Lock()
		r.events = append(r.events, ev)
		r.mu.Unlock()
		if ev.Type == "permission" && answer != nil {
			if decision, ok := answer(ev); ok {
				go func() { decide <- decision }()
			}
		}
	}
	go func() {
		defer close(r.done)
		p.run(ctx, turn, dir, emit, decide)
	}()
	t.Cleanup(cancel)
	return r
}

func (r *acpTestRun) snapshot() []agentEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentEvent(nil), r.events...)
}

func (r *acpTestRun) wait(t *testing.T, what string, pred func(agentEvent) bool) []agentEvent {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		events := r.snapshot()
		for _, ev := range events {
			if pred(ev) {
				return events
			}
		}
		select {
		case <-r.done:
			t.Fatalf("turn ended before %s; events: %+v", what, r.snapshot())
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; events: %+v", what, r.snapshot())
		}
	}
}

func (r *acpTestRun) finish(t *testing.T) []agentEvent {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(60 * time.Second):
		t.Fatalf("turn did not end; events: %+v", r.snapshot())
	}
	events := r.snapshot()
	if len(events) == 0 {
		t.Fatal("turn emitted no events")
	}
	last := events[len(events)-1]
	if last.Type != "done" && last.Type != "error" {
		t.Fatalf("last event is %q, want done or error; events: %+v", last.Type, events)
	}
	for _, ev := range events[:len(events)-1] {
		if ev.Type == "done" || ev.Type == "error" {
			t.Fatalf("event of type %q before the last; events: %+v", ev.Type, events)
		}
	}
	return events
}

func acpEventsOf(events []agentEvent, typ string) []agentEvent {
	var out []agentEvent
	for _, ev := range events {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func acpFakeProgram(t *testing.T, real *acpProgram, scenario string) (*acpProgram, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "fake.log")
	t.Setenv("NUEVOS_FAKE_ACP", scenario)
	t.Setenv("NUEVOS_FAKE_ACP_LOG", logPath)
	clone := *real
	clone.bin = os.Args[0]
	clone.prefix = []string{"-test.run=^TestFakeACPProcess$"}
	return &clone, logPath
}

func acpFakeLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading fake log: %v", err)
	}
	return string(data)
}

func acpAllowAnswer(ev agentEvent) (agentDecision, bool) {
	return agentDecision{Request: ev.Request, Allow: true}, true
}

func acpDenyAnswer(ev agentEvent) (agentDecision, bool) {
	return agentDecision{Request: ev.Request, Allow: false}, true
}

// --- fake-agent tests ---

func TestACPContractRegistered(t *testing.T) {
	for _, name := range []string{"opencode", "antigravity"} {
		if agentPrograms[name] == nil {
			t.Errorf("agentPrograms[%q] is not registered", name)
		}
	}
}

func TestACPFakeAskAllowed(t *testing.T) {
	prog, logPath := acpFakeProgram(t, agentPrograms["opencode"].(*acpProgram), "basic")
	turn := agentTurn{Program: "opencode", Dir: t.TempDir(), Message: "make it", Ask: true, Auth: authSubscription}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, acpAllowAnswer)
	events := r.finish(t)

	sessions := acpEventsOf(events, "session")
	if len(sessions) != 1 || sessions[0].Session != "fake-session-1" {
		t.Fatalf("session events = %+v", sessions)
	}
	var text string
	for _, ev := range acpEventsOf(events, "text") {
		text += ev.Text
	}
	if text != "hello" {
		t.Errorf("text = %q, want %q (thoughts must not appear); events: %+v", text, "hello", events)
	}
	tools := map[string]agentEvent{}
	for _, ev := range acpEventsOf(events, "tool") {
		tools[ev.ID] = ev
	}
	tc1, ok := tools["tc1"]
	if !ok || tc1.Name != "write" || !strings.Contains(tc1.Input, "hello.txt") {
		t.Errorf("tc1 tool event = %+v, want name write with the file path in its input", tc1)
	}
	results := map[string]agentEvent{}
	for _, ev := range acpEventsOf(events, "result") {
		results[ev.ID] = ev
	}
	if res := results["tc1"]; res.Output != "made it" || res.Failed {
		t.Errorf("tc1 result = %+v, want output %q, not failed", res, "made it")
	}
	if res := results["tc2"]; res.Output != "boom" || !res.Failed {
		t.Errorf("tc2 result = %+v, want failed output %q", res, "boom")
	}
	perms := acpEventsOf(events, "permission")
	if len(perms) != 1 || perms[0].Request != "7" || perms[0].ID != "tc1" || perms[0].Name != "write" || !strings.Contains(perms[0].Input, "hi") {
		t.Fatalf("permission events = %+v", perms)
	}
	done := events[len(events)-1]
	if done.Text != "hello" || done.InputTokens != 11 || done.OutputTokens != 5 || done.CachedTokens != 3 {
		t.Errorf("done = %+v, want text hello and usage 11/5/3", done)
	}
	if log := acpFakeLog(t, logPath); !strings.Contains(log, "permission-answer 7 once") {
		t.Errorf("fake log does not show the allow_once answer:\n%s", log)
	}
	if log := acpFakeLog(t, logPath); strings.Contains(log, "set_config_option") {
		t.Errorf("opencode must not get set_config_option:\n%s", log)
	}
}

func TestACPFakeAskDenied(t *testing.T) {
	prog, logPath := acpFakeProgram(t, agentPrograms["antigravity"].(*acpProgram), "basic")
	turn := agentTurn{Program: "antigravity", Dir: t.TempDir(), Message: "make it", Ask: true, Auth: authSubscription}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, acpDenyAnswer)
	r.finish(t)
	log := acpFakeLog(t, logPath)
	if !strings.Contains(log, "permission-answer 7 reject") {
		t.Errorf("fake log does not show the reject answer:\n%s", log)
	}
	if !strings.Contains(log, `"configId":"mode"`) || !strings.Contains(log, `"value":"default"`) {
		t.Errorf("antigravity ask mode must set the mode option to default:\n%s", log)
	}
	if strings.Contains(log, "dangerously-skip-permissions") {
		t.Errorf("antigravity ask mode must not skip permissions:\n%s", log)
	}
}

func TestACPFakeDirectAnswersAllow(t *testing.T) {
	prog, logPath := acpFakeProgram(t, agentPrograms["antigravity"].(*acpProgram), "basic")
	turn := agentTurn{Program: "antigravity", Dir: t.TempDir(), Message: "make it", Ask: false, Auth: authSubscription}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
	events := r.finish(t)
	if perms := acpEventsOf(events, "permission"); len(perms) != 0 {
		t.Fatalf("direct mode emitted permission events: %+v", perms)
	}
	log := acpFakeLog(t, logPath)
	if !strings.Contains(log, "permission-answer 7 once") {
		t.Errorf("direct mode did not answer allow_once:\n%s", log)
	}
	if !strings.Contains(log, "--dangerously-skip-permissions") {
		t.Errorf("antigravity direct mode must pass --dangerously-skip-permissions:\n%s", log)
	}
}

func TestACPFakeLoadReplaysNothing(t *testing.T) {
	prog, logPath := acpFakeProgram(t, agentPrograms["opencode"].(*acpProgram), "basic")
	turn := agentTurn{Program: "opencode", Dir: t.TempDir(), Message: "again", Ask: false, Auth: authSubscription, Session: "fake-session-1"}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
	events := r.finish(t)
	for _, ev := range events {
		if strings.Contains(ev.Text+ev.Output+ev.Input, "old history") || strings.Contains(ev.Text+ev.Output+ev.Input, "old.txt") {
			t.Fatalf("load replay leaked into events: %+v", ev)
		}
	}
	if done := events[len(events)-1]; done.Text != "hello" {
		t.Errorf("done text = %q, want only this turn's answer", done.Text)
	}
	if log := acpFakeLog(t, logPath); !strings.Contains(log, "call session/load") {
		t.Errorf("client did not load the session:\n%s", log)
	}
}

func TestACPFakeNoLoadCapabilityStartsNew(t *testing.T) {
	prog, logPath := acpFakeProgram(t, agentPrograms["opencode"].(*acpProgram), "noload")
	turn := agentTurn{Program: "opencode", Dir: t.TempDir(), Message: "hi", Ask: false, Auth: authSubscription, Session: "gone"}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
	events := r.finish(t)
	log := acpFakeLog(t, logPath)
	if strings.Contains(log, "call session/load") || !strings.Contains(log, "call session/new") {
		t.Errorf("without loadSession the client must start a new session:\n%s", log)
	}
	if sessions := acpEventsOf(events, "session"); len(sessions) != 1 || sessions[0].Session != "fake-session-1" {
		t.Errorf("session events = %+v", sessions)
	}
}

func TestACPFakeLoadFailure(t *testing.T) {
	prog, _ := acpFakeProgram(t, agentPrograms["opencode"].(*acpProgram), "loadfail")
	turn := agentTurn{Program: "opencode", Dir: t.TempDir(), Message: "hi", Ask: false, Auth: authSubscription, Session: "fake-session-1"}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
	events := r.finish(t)
	last := events[len(events)-1]
	if last.Type != "error" || last.Code != "failed" || !strings.Contains(last.Message, "could not continue") {
		t.Fatalf("last event = %+v, want a failed error about continuing the session", last)
	}
}

func TestACPFakeCancel(t *testing.T) {
	prog, logPath := acpFakeProgram(t, agentPrograms["opencode"].(*acpProgram), "slow")
	turn := agentTurn{Program: "opencode", Dir: t.TempDir(), Message: "work", Ask: false, Auth: authSubscription}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
	r.wait(t, "working text", func(ev agentEvent) bool { return ev.Type == "text" && ev.Text == "working" })
	r.cancel()
	events := r.finish(t)
	last := events[len(events)-1]
	if last.Type != "error" || last.Code != "cancelled" {
		t.Fatalf("last event = %+v, want cancelled", last)
	}
	if log := acpFakeLog(t, logPath); !strings.Contains(log, "call session/cancel") {
		t.Errorf("client did not send session/cancel:\n%s", log)
	}
}

func TestACPFakeNotLoggedIn(t *testing.T) {
	for name, login := range map[string]string{"opencode": "opencode auth login", "antigravity": "agy login"} {
		t.Run(name, func(t *testing.T) {
			prog, _ := acpFakeProgram(t, agentPrograms[name].(*acpProgram), "authfail")
			turn := agentTurn{Program: name, Dir: t.TempDir(), Message: "hi", Ask: false, Auth: authSubscription}
			r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
			events := r.finish(t)
			last := events[len(events)-1]
			if last.Code != "not_logged_in" || !strings.Contains(last.Message, login) {
				t.Fatalf("last event = %+v, want not_logged_in mentioning %q", last, login)
			}
		})
	}
}

func TestACPFakeAPIAuthFailureIsNotNotLoggedIn(t *testing.T) {
	prog, _ := acpFakeProgram(t, agentPrograms["opencode"].(*acpProgram), "authfail")
	turn := agentTurn{Program: "opencode", Dir: t.TempDir(), Message: "hi", Ask: false, Auth: authAPI,
		Relay: &agentRelay{BaseURL: "/v1/runs/relay/openai", Token: "tok", Model: "m", Protocol: "chat"}}
	r := startACPTestRun(t, prog, turn, turn.Dir, 30*time.Second, nil)
	events := r.finish(t)
	last := events[len(events)-1]
	if last.Code != "failed" || !strings.Contains(last.Message, "relay refused") || strings.Contains(last.Message, "opencode auth login") {
		t.Fatalf("last event = %+v, want a failed access-ended message with no local sign-in hint", last)
	}
}

func TestACPPreStartFailures(t *testing.T) {
	dir := t.TempDir()
	collect := func(p *acpProgram, turn agentTurn) agentEvent {
		var events []agentEvent
		p.run(context.Background(), turn, dir, func(ev agentEvent) { events = append(events, ev) }, nil)
		if len(events) != 1 {
			t.Fatalf("events = %+v, want exactly one error", events)
		}
		return events[0]
	}

	agy := *agentPrograms["antigravity"].(*acpProgram)
	agy.bin = "nuevos-no-such-binary"
	ev := collect(&agy, agentTurn{Program: "antigravity", Message: "hi", Auth: authAPI, Relay: &agentRelay{BaseURL: "/v1/runs/relay/openai", Token: "t", Model: "m", Protocol: "chat"}})
	if ev.Code != "failed" || !strings.Contains(ev.Message, "own sign-in") {
		t.Errorf("antigravity api = %+v, want a failed error about its own sign-in (before any install check)", ev)
	}

	oc := *agentPrograms["opencode"].(*acpProgram)
	oc.bin = "nuevos-no-such-binary"
	ev = collect(&oc, agentTurn{Program: "opencode", Message: "hi", Auth: authSubscription})
	if ev.Code != "not_installed" || !strings.Contains(ev.Message, "npm install -g opencode-ai") {
		t.Errorf("missing opencode = %+v, want not_installed with the npm hint", ev)
	}

	ev = collect(&agy, agentTurn{Program: "antigravity", Message: "hi", Auth: authSubscription})
	if ev.Code != "not_installed" || !strings.Contains(ev.Message, "antigravity.google/cli/install.sh") {
		t.Errorf("missing agy = %+v, want not_installed with the official install command", ev)
	}

	oc.bin = agentPrograms["opencode"].(*acpProgram).bin
	ev = collect(&oc, agentTurn{Program: "opencode", Message: "hi", Auth: authAPI})
	if ev.Code != "failed" {
		t.Errorf("opencode api without a relay = %+v, want failed", ev)
	}
}

// --- configuration tests ---

func acpEnvValue(env []string, key string) string {
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if k == key {
			return v
		}
	}
	return ""
}

func TestACPEnvAndConfig(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "must-not-leak")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	old := serverURL
	serverURL = "http://server.example:3011"
	t.Cleanup(func() { serverURL = old })

	p := agentPrograms["opencode"].(*acpProgram)

	// Subscription, direct: inherited credentials are dropped and no
	// config content is added.
	env, fail := p.envFor(agentTurn{Auth: authSubscription})
	if fail != nil {
		t.Fatal(fail.message)
	}
	if v := acpEnvValue(env, "ANTHROPIC_API_KEY"); v != "" {
		t.Errorf("subscription env keeps ANTHROPIC_API_KEY=%q", v)
	}
	if v := acpEnvValue(env, "OPENCODE_CONFIG_CONTENT"); v != "" {
		t.Errorf("direct subscription env sets config content %q", v)
	}

	// Subscription, ask: edits and commands must ask.
	env, fail = p.envFor(agentTurn{Auth: authSubscription, Ask: true})
	if fail != nil {
		t.Fatal(fail.message)
	}
	var subCfg struct {
		Permission map[string]string `json:"permission"`
		Provider   map[string]any    `json:"provider"`
	}
	if err := json.Unmarshal([]byte(acpEnvValue(env, "OPENCODE_CONFIG_CONTENT")), &subCfg); err != nil {
		t.Fatal(err)
	}
	if subCfg.Permission["edit"] != "ask" || subCfg.Permission["bash"] != "ask" || len(subCfg.Provider) != 0 {
		t.Errorf("ask subscription config = %+v", subCfg)
	}

	for _, tc := range []struct {
		protocol string
		npm      string
		base     string
	}{
		{"anthropic", "@ai-sdk/anthropic", "http://server.example:3011/v1/runs/relay/anthropic/v1"},
		{"chat", "@ai-sdk/openai-compatible", "http://server.example:3011/v1/runs/relay/openai/v1"},
		{"responses", "@ai-sdk/openai", "http://server.example:3011/v1/runs/relay/openai/v1"},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			turn := agentTurn{Auth: authAPI, Ask: true, Relay: &agentRelay{
				BaseURL: "/v1/runs/relay/openai", Token: "run-token", Model: "test-model", Protocol: tc.protocol,
			}}
			if tc.protocol == "anthropic" {
				turn.Relay.BaseURL = "/v1/runs/relay/anthropic"
			}
			env, fail := p.envFor(turn)
			if fail != nil {
				t.Fatalf("envFor: %s", fail.message)
			}
			var cfg struct {
				Provider map[string]struct {
					NPM     string `json:"npm"`
					Options struct {
						BaseURL string `json:"baseURL"`
						APIKey  string `json:"apiKey"`
					} `json:"options"`
					Models map[string]any `json:"models"`
				} `json:"provider"`
				Model            string         `json:"model"`
				EnabledProviders []string       `json:"enabled_providers"`
				Permission       map[string]any `json:"permission"`
			}
			if err := json.Unmarshal([]byte(acpEnvValue(env, "OPENCODE_CONFIG_CONTENT")), &cfg); err != nil {
				t.Fatal(err)
			}
			provider := cfg.Provider["nuevos"]
			if provider.NPM != tc.npm || provider.Options.BaseURL != tc.base || provider.Options.APIKey != "run-token" {
				t.Errorf("provider = %+v, want npm %s at %s with the run token", provider, tc.npm, tc.base)
			}
			if _, ok := provider.Models["test-model"]; !ok {
				t.Errorf("provider models = %v, want test-model", provider.Models)
			}
			if cfg.Model != "nuevos/test-model" || len(cfg.EnabledProviders) != 1 || cfg.EnabledProviders[0] != "nuevos" {
				t.Errorf("cfg model/enabled = %q %v", cfg.Model, cfg.EnabledProviders)
			}
			if cfg.Permission["edit"] != "ask" {
				t.Errorf("ask api config permission = %v", cfg.Permission)
			}
			home := acpEnvValue(env, "XDG_CONFIG_HOME")
			if !strings.HasSuffix(home, filepath.Join("nuevos-device", "programs", "opencode", "api", "config")) {
				t.Errorf("XDG_CONFIG_HOME = %q, want the isolated api home", home)
			}
			for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
				if v := acpEnvValue(env, key); !strings.Contains(v, filepath.Join("opencode", "api")) {
					t.Errorf("%s = %q, want under the isolated api home", key, v)
				}
			}
			if v := acpEnvValue(env, "ANTHROPIC_API_KEY"); v != "" {
				t.Errorf("api env keeps the inherited key %q", v)
			}
		})
	}

	_, fail = p.envFor(agentTurn{Auth: authAPI, Relay: &agentRelay{BaseURL: "/x", Token: "t", Model: "m", Protocol: "carrier-pigeon"}})
	if fail == nil || fail.code != "failed" {
		t.Errorf("unknown protocol failure = %+v, want failed", fail)
	}
}

func TestACPParsingHelpers(t *testing.T) {
	if got := acpIDKey(json.RawMessage(`"req-9"`)); got != "req-9" {
		t.Errorf("string id = %q", got)
	}
	if got := acpIDKey(json.RawMessage(`7`)); got != "7" {
		t.Errorf("numeric id = %q", got)
	}
	if got := acpInputText(json.RawMessage(`{}`), nil); got != "" {
		t.Errorf("empty rawInput = %q, want empty", got)
	}
	if got := acpInputText(nil, json.RawMessage(`{"a":1}`)); got != `{"a":1}` {
		t.Errorf("args fallback = %q", got)
	}
	content := json.RawMessage(`[{"type":"content","content":{"type":"text","text":"out"}}]`)
	if got := acpOutputText(content, nil); got != "out" {
		t.Errorf("content output = %q", got)
	}
	diff := json.RawMessage(`[{"type":"diff","path":"f","newText":"new"}]`)
	if got := acpOutputText(diff, nil); got != "new" {
		t.Errorf("diff output = %q", got)
	}
	if got := acpOutputText(nil, json.RawMessage(`"raw"`)); got != "raw" {
		t.Errorf("raw string output = %q", got)
	}
	if got := acpOutputText(nil, json.RawMessage(`{"output":"from output","exit_code":0}`)); got != "from output" {
		t.Errorf("raw object output = %q", got)
	}
	if got := acpOutputText(nil, json.RawMessage(`{"error":"bad"}`)); got != "bad" {
		t.Errorf("raw error output = %q", got)
	}
	for _, s := range []string{"You are not logged in", "Please sign in first", "401 Unauthorized"} {
		if !acpLooksLikeLogin(s) {
			t.Errorf("login detection missed %q", s)
		}
	}
	if acpLooksLikeLogin("the file has 401 lines") {
		t.Errorf("login detection must not fire on plain numbers")
	}
}

// --- real runs (owner's subscriptions; opt in with NUEVOS_REAL_ACP=1) ---

func acpRealProgram(t *testing.T, name string) *acpProgram {
	t.Helper()
	p, ok := agentPrograms[name].(*acpProgram)
	if !ok {
		t.Fatalf("no program registered for %s", name)
	}
	if _, err := exec.LookPath(p.bin); err != nil {
		t.Skipf("%s is not on PATH here", p.bin)
	}
	return p
}

func TestACPReal(t *testing.T) {
	if os.Getenv("NUEVOS_REAL_ACP") != "1" {
		t.Skip("set NUEVOS_REAL_ACP=1 to run the real programs")
	}
	timeout := 3 * time.Minute

	runTurn := func(t *testing.T, p *acpProgram, turn agentTurn, answer func(agentEvent) (agentDecision, bool)) []agentEvent {
		t.Helper()
		r := startACPTestRun(t, p, turn, turn.Dir, timeout, answer)
		return r.finish(t)
	}

	t.Run("opencode-direct", func(t *testing.T) {
		p := acpRealProgram(t, "opencode")
		dir := t.TempDir()
		events := runTurn(t, p, agentTurn{Program: "opencode", Dir: dir, Message: "Reply with the word ok", Auth: authSubscription}, nil)
		done := events[len(events)-1]
		if done.Type != "done" || !strings.Contains(strings.ToLower(done.Text), "ok") {
			t.Fatalf("last event = %+v", done)
		}
		t.Logf("opencode direct: done text %q usage in=%d out=%d cached=%d", done.Text, done.InputTokens, done.OutputTokens, done.CachedTokens)
	})

	t.Run("opencode-ask-allowed", func(t *testing.T) {
		p := acpRealProgram(t, "opencode")
		dir := t.TempDir()
		events := runTurn(t, p, agentTurn{Program: "opencode", Dir: dir, Message: "Create a file named hello.txt containing the word hi, using your file tools. Then reply done.", Ask: true, Auth: authSubscription}, acpAllowAnswer)
		if len(acpEventsOf(events, "permission")) == 0 {
			t.Fatalf("no permission request arrived; events: %+v", events)
		}
		data, err := os.ReadFile(filepath.Join(dir, "hello.txt"))
		if err != nil || !strings.Contains(string(data), "hi") {
			t.Fatalf("hello.txt = %q, err %v", data, err)
		}
		t.Logf("opencode ask allowed: permission approved, file contains %q", data)
	})

	t.Run("opencode-ask-denied", func(t *testing.T) {
		p := acpRealProgram(t, "opencode")
		dir := t.TempDir()
		events := runTurn(t, p, agentTurn{Program: "opencode", Dir: dir, Message: "Create a file named denied.txt containing the word hi, using your file tools. Then reply done.", Ask: true, Auth: authSubscription}, acpDenyAnswer)
		if len(acpEventsOf(events, "permission")) == 0 {
			t.Fatalf("no permission request arrived; events: %+v", events)
		}
		if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !os.IsNotExist(err) {
			t.Fatalf("denied.txt exists (err %v); events: %+v", err, events)
		}
		t.Logf("opencode ask denied: permission denied, no file created")
	})

	t.Run("opencode-continued", func(t *testing.T) {
		p := acpRealProgram(t, "opencode")
		dir := t.TempDir()
		first := runTurn(t, p, agentTurn{Program: "opencode", Dir: dir, Message: "Create a file named note.txt containing the word banana, using your file tools. Then reply done.", Auth: authSubscription}, nil)
		sessions := acpEventsOf(first, "session")
		if len(sessions) != 1 {
			t.Fatalf("first turn sessions = %+v", sessions)
		}
		second := runTurn(t, p, agentTurn{Program: "opencode", Dir: dir, Message: "What word is in note.txt? Reply with that word only.", Auth: authSubscription, Session: sessions[0].Session}, nil)
		done := second[len(second)-1]
		if done.Type != "done" || !strings.Contains(strings.ToLower(done.Text), "banana") {
			t.Fatalf("continued turn last event = %+v; events: %+v", done, second)
		}
		t.Logf("opencode continued: session %s, answer %q", sessions[0].Session, done.Text)
	})

	t.Run("opencode-cancel", func(t *testing.T) {
		p := acpRealProgram(t, "opencode")
		dir := t.TempDir()
		r := startACPTestRun(t, p, agentTurn{Program: "opencode", Dir: dir, Message: "Run the shell command: sleep 30. Then reply done.", Auth: authSubscription}, dir, timeout, nil)
		r.wait(t, "a tool step", func(ev agentEvent) bool { return ev.Type == "tool" })
		r.cancel()
		events := r.finish(t)
		last := events[len(events)-1]
		if last.Code != "cancelled" {
			t.Fatalf("last event = %+v, want cancelled", last)
		}
		requireNoSleepProcess(t, "30")
		t.Logf("opencode cancel: cancelled cleanly")
	})

	t.Run("antigravity-direct", func(t *testing.T) {
		p := acpRealProgram(t, "antigravity")
		dir := t.TempDir()
		events := runTurn(t, p, agentTurn{Program: "antigravity", Dir: dir, Message: "Reply with the word ok", Auth: authSubscription}, nil)
		done := events[len(events)-1]
		if done.Type != "done" || !strings.Contains(strings.ToLower(done.Text), "ok") {
			t.Fatalf("last event = %+v; events: %+v", done, events)
		}
		t.Logf("antigravity direct: done text %q usage in=%d out=%d cached=%d", done.Text, done.InputTokens, done.OutputTokens, done.CachedTokens)
	})

	t.Run("antigravity-ask-allowed", func(t *testing.T) {
		p := acpRealProgram(t, "antigravity")
		dir := t.TempDir()
		r := startACPTestRun(t, p, agentTurn{Program: "antigravity", Dir: dir, Message: "Create a file named hello.txt containing the word hi, using your file tools. Then reply done.", Ask: true, Auth: authSubscription}, dir, timeout, acpAllowAnswer)
		events := r.finish(t)
		data, err := os.ReadFile(filepath.Join(dir, "hello.txt"))
		if err != nil || !strings.Contains(string(data), "hi") {
			t.Fatalf("hello.txt = %q, err %v; events: %+v", data, err, events)
		}
		if len(acpEventsOf(events, "permission")) == 0 {
			t.Logf("antigravity sent no permission request on this computer (its own settings auto-approve); the file was still created")
		} else {
			t.Logf("antigravity ask allowed: permission approved, file contains %q", data)
		}
	})

	t.Run("antigravity-ask-denied", func(t *testing.T) {
		p := acpRealProgram(t, "antigravity")
		dir := t.TempDir()
		r := startACPTestRun(t, p, agentTurn{Program: "antigravity", Dir: dir, Message: "Create a file named denied.txt containing the word hi, using your file tools. Then reply done.", Ask: true, Auth: authSubscription}, dir, timeout, acpDenyAnswer)
		events := r.finish(t)
		if len(acpEventsOf(events, "permission")) == 0 {
			t.Skip("antigravity asked for no permission on this computer (its own settings auto-approve), so a denial cannot be exercised here")
		}
		if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !os.IsNotExist(err) {
			t.Fatalf("denied.txt exists (err %v)", err)
		}
		t.Logf("antigravity ask denied: permission denied, no file created")
	})

	t.Run("antigravity-continued", func(t *testing.T) {
		p := acpRealProgram(t, "antigravity")
		dir := t.TempDir()
		first := runTurn(t, p, agentTurn{Program: "antigravity", Dir: dir, Message: "Create a file named note.txt containing the word banana, using your file tools. Then reply done.", Auth: authSubscription}, nil)
		sessions := acpEventsOf(first, "session")
		if len(sessions) != 1 {
			t.Fatalf("first turn sessions = %+v", sessions)
		}
		second := runTurn(t, p, agentTurn{Program: "antigravity", Dir: dir, Message: "What word is in note.txt? Reply with that word only.", Auth: authSubscription, Session: sessions[0].Session}, nil)
		done := second[len(second)-1]
		if done.Type != "done" || !strings.Contains(strings.ToLower(done.Text), "banana") {
			t.Fatalf("continued turn last event = %+v; events: %+v", done, second)
		}
		t.Logf("antigravity continued: session %s, answer %q", sessions[0].Session, done.Text)
	})

	t.Run("antigravity-cancel", func(t *testing.T) {
		p := acpRealProgram(t, "antigravity")
		dir := t.TempDir()
		r := startACPTestRun(t, p, agentTurn{Program: "antigravity", Dir: dir, Message: "Run the shell command: sleep 30. Then reply done.", Auth: authSubscription}, dir, timeout, nil)
		r.wait(t, "a tool step", func(ev agentEvent) bool { return ev.Type == "tool" })
		r.cancel()
		events := r.finish(t)
		last := events[len(events)-1]
		if last.Code != "cancelled" {
			t.Fatalf("last event = %+v, want cancelled", last)
		}
		requireNoSleepProcess(t, "30")
		t.Logf("antigravity cancel: cancelled cleanly")
	})

	for _, tc := range []struct{ protocol, basePath, wantPath string }{
		{"anthropic", "/v1/runs/relay/anthropic", "/v1/runs/relay/anthropic/v1/messages"},
		{"chat", "/v1/runs/relay/openai", "/v1/runs/relay/openai/v1/chat/completions"},
		{"responses", "/v1/runs/relay/openai", "/v1/runs/relay/openai/v1/responses"},
	} {
		t.Run("opencode-api-"+tc.protocol, func(t *testing.T) {
			p := acpRealProgram(t, "opencode")
			relay := newACPTestRelay(t, tc.protocol)
			old := serverURL
			serverURL = relay.server.URL
			t.Cleanup(func() { serverURL = old })
			dir := t.TempDir()
			turn := agentTurn{Program: "opencode", Dir: dir, Message: "Reply with the word ok", Auth: authAPI, Relay: &agentRelay{
				BaseURL: tc.basePath, Token: "test-token-123", Model: "test-model", Protocol: tc.protocol,
			}}
			events := runTurn(t, p, turn, nil)
			done := events[len(events)-1]
			if done.Type != "done" || !strings.Contains(strings.ToLower(done.Text), "ok") {
				t.Fatalf("last event = %+v; events: %+v", done, events)
			}
			seen := relay.seenOn(tc.wantPath)
			if len(seen) == 0 {
				t.Fatalf("no request reached %s; relay saw %+v", tc.wantPath, relay.requests())
			}
			t.Logf("opencode api %s: %d request(s) on %s with the run token and model", tc.protocol, len(seen), tc.wantPath)
		})
	}
}

// --- a local relay double for the real API-mode run ---

type acpRelayRequest struct {
	Path   string
	Auth   string
	APIKey string
	Model  string
}

type acpTestRelay struct {
	server *httptest.Server
	mu     sync.Mutex
	reqs   []acpRelayRequest
}

func newACPTestRelay(t *testing.T, protocol string) *acpTestRelay {
	t.Helper()
	r := &acpTestRelay{}
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var parsed struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &parsed)
		r.mu.Lock()
		r.reqs = append(r.reqs, acpRelayRequest{Path: req.URL.Path, Auth: req.Header.Get("Authorization"), APIKey: req.Header.Get("X-Api-Key"), Model: parsed.Model})
		r.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		switch protocol {
		case "anthropic":
			events := []string{
				`event: message_start` + "\ndata: " + fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`, parsed.Model),
				"event: content_block_start\ndata: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				"event: content_block_delta\ndata: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				"event: content_block_stop\ndata: " + `{"type":"content_block_stop","index":0}`,
				"event: message_delta\ndata: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":3}}`,
				"event: message_stop\ndata: " + `{"type":"message_stop"}`,
			}
			for _, event := range events {
				fmt.Fprintln(w, event)
				fmt.Fprintln(w)
			}
		case "responses":
			events := []map[string]any{
				{"type": "response.created", "response": map[string]any{"id": "resp_1", "object": "response", "model": parsed.Model, "status": "in_progress", "output": []any{}}},
				{"type": "response.output_item.added", "response_id": "resp_1", "output_index": 0, "item": map[string]any{"id": "item_1", "type": "message", "role": "assistant", "content": []any{}}},
				{"type": "response.content_part.added", "response_id": "resp_1", "item_id": "item_1", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": ""}},
				{"type": "response.output_text.delta", "response_id": "resp_1", "item_id": "item_1", "output_index": 0, "content_index": 0, "delta": "ok"},
				{"type": "response.output_text.done", "response_id": "resp_1", "item_id": "item_1", "output_index": 0, "content_index": 0, "text": "ok"},
				{"type": "response.content_part.done", "response_id": "resp_1", "item_id": "item_1", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": "ok"}},
				{"type": "response.output_item.done", "response_id": "resp_1", "output_index": 0, "item": map[string]any{"id": "item_1", "type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
				{"type": "response.completed", "response": map[string]any{"id": "resp_1", "object": "response", "model": parsed.Model, "status": "completed", "usage": map[string]any{"input_tokens": 10, "output_tokens": 3, "total_tokens": 13}}},
			}
			flusher, _ := w.(http.Flusher)
			for _, event := range events {
				data, _ := json.Marshal(event)
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
				if flusher != nil {
					flusher.Flush()
				}
			}
		default: // chat
			chunks := []map[string]any{
				{"id": "chat1", "object": "chat.completion.chunk", "model": parsed.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": ""}, "finish_reason": nil}}},
				{"id": "chat1", "object": "chat.completion.chunk", "model": parsed.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "ok"}, "finish_reason": nil}}},
				{"id": "chat1", "object": "chat.completion.chunk", "model": parsed.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13}},
			}
			for _, chunk := range chunks {
				data, _ := json.Marshal(chunk)
				fmt.Fprintf(w, "data: %s\n\n", data)
			}
			fmt.Fprintln(w, "data: [DONE]")
			fmt.Fprintln(w)
		}
	}))
	t.Cleanup(r.server.Close)
	return r
}

func (r *acpTestRelay) requests() []acpRelayRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]acpRelayRequest(nil), r.reqs...)
}

// seenOn returns the requests on path that carried the run token and the
// test model.
func (r *acpTestRelay) seenOn(path string) []acpRelayRequest {
	var out []acpRelayRequest
	for _, req := range r.requests() {
		if req.Path != path || req.Model != "test-model" {
			continue
		}
		if strings.Contains(req.Auth, "test-token-123") || strings.Contains(req.APIKey, "test-token-123") {
			out = append(out, req)
		}
	}
	return out
}
