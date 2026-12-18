package main

import (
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

func readCodexTestdata(t *testing.T, name string) [][]byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "codex", name))
	if err != nil {
		t.Fatal(err)
	}
	var lines [][]byte
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, []byte(line))
		}
	}
	return lines
}

type codexRecorder struct {
	events []agentEvent
	sent   []map[string]any
}

func newCodexRecorder() *codexRecorder { return &codexRecorder{} }

func (r *codexRecorder) emit(ev agentEvent) {
	r.events = append(r.events, ev)
}

func (r *codexRecorder) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	r.sent = append(r.sent, m)
	return nil
}

func (r *codexRecorder) eventsOfType(typ string) []agentEvent {
	var out []agentEvent
	for _, ev := range r.events {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func codexSentByID(sent []map[string]any, id float64) map[string]any {
	for _, m := range sent {
		if got, ok := m["id"].(float64); ok && got == id {
			return m
		}
	}
	return nil
}

func codexMethodInJSON(t *testing.T, line []byte) string {
	t.Helper()
	var m struct {
		Method string `json:"method"`
		ID     any    `json:"id"`
	}
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatalf("testdata line is not JSON: %v", err)
	}
	if m.Method != "" {
		return m.Method
	}
	return fmt.Sprintf("response:%v", m.ID)
}

func TestCodexParsesDirectSession(t *testing.T) {
	lines := readCodexTestdata(t, "direct.jsonl")
	dir := "/tmp/work/run3"
	turn := agentTurn{
		Program: "codex",
		Dir:     dir,
		Message: "Run the command printf hello in the shell, then reply done.",
		Auth:    authSubscription,
	}
	rec := newCodexRecorder()
	sess := newCodexSession(turn, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	var final *agentEvent
	for _, line := range lines {
		if ev := sess.handleLine(line); ev != nil {
			if final != nil {
				t.Fatalf("more than one final event: %+v and %+v", *final, *ev)
			}
			final = ev
		}
	}
	if final == nil {
		t.Fatal("no final event")
	}
	if final.Type != "done" || final.Text != "done" {
		t.Fatalf("final = %+v, want done with text %q", *final, "done")
	}
	if final.InputTokens != 18875 || final.CachedTokens != 18780 || final.OutputTokens != 5 {
		t.Errorf("usage = in %d cached %d out %d, want 18875/18780/5", final.InputTokens, final.CachedTokens, final.OutputTokens)
	}

	sessions := rec.eventsOfType("session")
	if len(sessions) != 1 || sessions[0].Session != "01a28938-1b04-7602-85a0-fedabeb9f112" {
		t.Errorf("session events = %+v", sessions)
	}
	tools := rec.eventsOfType("tool")
	if len(tools) != 1 || tools[0].Name != "shell" || tools[0].ID != "exec-ea73641a-f65f-4091-8fc4-ed96ec4246b9" {
		t.Fatalf("tool events = %+v", tools)
	}
	var cmdIn struct {
		Command string `json:"command"`
		Cwd     string `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(tools[0].Input), &cmdIn); err != nil {
		t.Fatalf("tool input %q: %v", tools[0].Input, err)
	}
	if cmdIn.Command != "/bin/bash -lc 'printf hello'" || cmdIn.Cwd != dir {
		t.Errorf("tool input = %+v, want command and cwd", cmdIn)
	}
	results := rec.eventsOfType("result")
	if len(results) != 1 || results[0].ID != tools[0].ID || results[0].Failed || results[0].Output != "hello" {
		t.Errorf("result events = %+v", results)
	}
	var text strings.Builder
	for _, ev := range rec.eventsOfType("text") {
		text.WriteString(ev.Text)
	}
	if !strings.Contains(text.String(), "正在执行") || !strings.Contains(text.String(), "done") {
		t.Errorf("streamed text = %q, want commentary and final delta", text.String())
	}
	if perms := rec.eventsOfType("permission"); len(perms) != 0 {
		t.Errorf("direct mode emitted permissions: %+v", perms)
	}

	if len(rec.sent) < 4 {
		t.Fatalf("sent = %+v, want initialize, initialized, thread/start, turn/start", rec.sent)
	}
	init := rec.sent[0]
	if init["method"] != "initialize" || init["id"].(float64) != 1 {
		t.Errorf("first request = %+v, want initialize id 1", init)
	}
	initialized := rec.sent[1]
	if initialized["method"] != "initialized" || initialized["id"] != nil {
		t.Errorf("second message = %+v, want initialized notification", initialized)
	}
	threadReq := rec.sent[2]
	if threadReq["method"] != "thread/start" || threadReq["id"].(float64) != 2 {
		t.Errorf("third request = %+v, want thread/start id 2", threadReq)
	}
	threadParams := threadReq["params"].(map[string]any)
	if threadParams["cwd"] != dir || threadParams["approvalPolicy"] != "never" || threadParams["sandbox"] != "workspace-write" {
		t.Errorf("thread/start params = %+v", threadParams)
	}
	turnReq := rec.sent[3]
	if turnReq["method"] != "turn/start" || turnReq["id"].(float64) != 3 {
		t.Errorf("fourth request = %+v, want turn/start id 3", turnReq)
	}
	turnParams := turnReq["params"].(map[string]any)
	if turnParams["threadId"] != "01a28938-1b04-7602-85a0-fedabeb9f112" {
		t.Errorf("turn/start threadId = %v", turnParams["threadId"])
	}
	input := turnParams["input"].([]any)
	if len(input) != 1 || input[0].(map[string]any)["text"] != turn.Message {
		t.Errorf("turn/start input = %+v", input)
	}
}

func TestCodexResumeAndInterruptRequests(t *testing.T) {
	lines := readCodexTestdata(t, "direct.jsonl")
	dir := "/tmp/work/run9"
	turn := agentTurn{Program: "codex", Dir: dir, Session: "01a28938-1b04-7602-85a0-fedabeb9f112", Message: "again", Ask: true, Auth: authSubscription}
	rec := newCodexRecorder()
	sess := newCodexSession(turn, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	if ev := sess.handleLine(lines[0]); ev != nil {
		t.Fatalf("initialize response gave final %+v", *ev)
	}
	resume := codexSentByID(rec.sent, 2)
	if resume == nil || resume["method"] != "thread/resume" {
		t.Fatalf("resume request = %+v", rec.sent)
	}
	params := resume["params"].(map[string]any)
	if params["threadId"] != turn.Session || params["approvalPolicy"] != "untrusted" || params["cwd"] != dir || params["sandbox"] != "workspace-write" {
		t.Errorf("thread/resume params = %+v", params)
	}
	if ev := sess.handleLine(lines[1]); ev != nil {
		t.Fatalf("thread response gave final %+v", *ev)
	}
	if ev := sess.handleLine(lines[2]); ev != nil {
		t.Fatalf("turn response gave final %+v", *ev)
	}
	if err := sess.interrupt(); err != nil {
		t.Fatal(err)
	}
	interrupt := codexSentByID(rec.sent, 4)
	if interrupt == nil || interrupt["method"] != "turn/interrupt" {
		t.Fatalf("interrupt request = %+v", rec.sent)
	}
	ip := interrupt["params"].(map[string]any)
	if ip["threadId"] != "01a28938-1b04-7602-85a0-fedabeb9f112" || ip["turnId"] != "01a28938-1b36-7583-84bc-dc229e5424d8" {
		t.Errorf("turn/interrupt params = %+v", ip)
	}
}

func TestCodexCommandApproval(t *testing.T) {
	lines := readCodexTestdata(t, "approval.jsonl")
	dir := "/tmp/work/run7"
	turn := agentTurn{Program: "codex", Dir: dir, Message: "curl example.com", Ask: true, Auth: authSubscription}
	rec := newCodexRecorder()
	sess := newCodexSession(turn, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	reqIdx := -1
	for i, line := range lines {
		if codexMethodInJSON(t, line) == "item/commandExecution/requestApproval" {
			reqIdx = i
			break
		}
	}
	if reqIdx < 0 {
		t.Fatal("testdata has no command approval request")
	}
	var final *agentEvent
	for _, line := range lines[:reqIdx+1] {
		if ev := sess.handleLine(line); ev != nil {
			t.Fatalf("unexpected final before decision: %+v", *ev)
		}
	}
	perms := rec.eventsOfType("permission")
	if len(perms) != 1 {
		t.Fatalf("permission events = %+v", perms)
	}
	perm := perms[0]
	if perm.Request != "0" || perm.ID != "exec-ecf7ee2b-2542-4a98-b25b-8ef8c119954b" || perm.Name != "shell" {
		t.Errorf("permission = %+v", perm)
	}
	var in codexCommandInput
	if err := json.Unmarshal([]byte(perm.Input), &in); err != nil || !strings.Contains(in.Command, "curl -sI https://example.com") || in.Cwd != dir {
		t.Errorf("permission input = %q (err %v)", perm.Input, err)
	}
	if resp := codexSentByID(rec.sent, 0); resp != nil {
		t.Fatalf("answered before decision: %+v", resp)
	}
	sess.answer(agentDecision{Request: "0", Allow: true})
	resp := codexSentByID(rec.sent, 0)
	if resp == nil || resp["result"].(map[string]any)["decision"] != "accept" {
		t.Fatalf("approval response = %+v, want accept", resp)
	}
	sess.answer(agentDecision{Request: "0", Allow: false})
	sess.answer(agentDecision{Request: "unknown", Allow: true})
	answers := 0
	for _, m := range rec.sent {
		if _, ok := m["result"]; ok && fmt.Sprint(m["id"]) == "0" {
			answers++
		}
	}
	if answers != 1 {
		t.Errorf("answers for request 0 = %d, want 1 (duplicates ignored)", answers)
	}
	for _, line := range lines[reqIdx+1:] {
		if ev := sess.handleLine(line); ev != nil {
			if final != nil {
				t.Fatalf("more than one final event: %+v and %+v", *final, *ev)
			}
			final = ev
		}
	}
	if final == nil || final.Type != "done" || final.Text != "done" {
		t.Fatalf("final = %+v, want done", final)
	}
	foundResult := false
	for _, ev := range rec.eventsOfType("result") {
		if ev.ID == perm.ID {
			foundResult = true
			if ev.Failed || !strings.Contains(ev.Output, "HTTP/2 200") {
				t.Errorf("approved result = %+v, want successful curl output", ev)
			}
		}
	}
	if !foundResult {
		t.Errorf("no result for approval item %s in %+v", perm.ID, rec.eventsOfType("result"))
	}
}

func TestCodexCommandApprovalDeny(t *testing.T) {
	lines := readCodexTestdata(t, "approval.jsonl")
	dir := "/tmp/work/run7"
	turn := agentTurn{Program: "codex", Dir: dir, Message: "curl example.com", Ask: true, Auth: authSubscription}
	rec := newCodexRecorder()
	sess := newCodexSession(turn, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if ev := sess.handleLine(line); ev != nil {
			break
		}
	}
	perms := rec.eventsOfType("permission")
	if len(perms) != 1 {
		t.Fatalf("permission events = %+v", perms)
	}
	sess.answer(agentDecision{Request: perms[0].Request, Allow: false})
	resp := codexSentByID(rec.sent, 0)
	if resp == nil || resp["result"].(map[string]any)["decision"] != "decline" {
		t.Fatalf("denial response = %+v, want decline", resp)
	}
}

func TestCodexFileChangeApproval(t *testing.T) {
	lines := readCodexTestdata(t, "file_change.jsonl")
	dir := "/tmp/work/run8"
	turn := agentTurn{Program: "codex", Dir: dir, Message: "create /workspace/out.txt", Ask: true, Auth: authSubscription}
	rec := newCodexRecorder()
	sess := newCodexSession(turn, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	reqIdx := -1
	for i, line := range lines {
		if codexMethodInJSON(t, line) == "item/fileChange/requestApproval" {
			reqIdx = i
			break
		}
	}
	if reqIdx < 0 {
		t.Fatal("testdata has no file change approval request")
	}
	var final *agentEvent
	for _, line := range lines[:reqIdx+1] {
		if ev := sess.handleLine(line); ev != nil {
			t.Fatalf("unexpected final before decision: %+v", *ev)
		}
	}
	tools := rec.eventsOfType("tool")
	if len(tools) != 1 || tools[0].Name != "apply_patch" || tools[0].ID != "exec-9585cd70-f582-4deb-b4d7-f58591fc4d24" {
		t.Fatalf("tool events = %+v", tools)
	}
	if !strings.Contains(tools[0].Input, `"/workspace/out.txt"`) || !strings.Contains(tools[0].Input, `"diff":"hi\n"`) {
		t.Errorf("apply_patch input = %q", tools[0].Input)
	}
	perms := rec.eventsOfType("permission")
	if len(perms) != 1 || perms[0].Name != "apply_patch" || perms[0].ID != tools[0].ID || perms[0].Request != "0" {
		t.Fatalf("permission events = %+v", perms)
	}
	if perms[0].Input != tools[0].Input {
		t.Errorf("permission input = %q, want the item's changes %q", perms[0].Input, tools[0].Input)
	}
	sess.answer(agentDecision{Request: perms[0].Request, Allow: true})
	resp := codexSentByID(rec.sent, 0)
	if resp == nil || resp["result"].(map[string]any)["decision"] != "accept" {
		t.Fatalf("approval response = %+v, want accept", resp)
	}
	for _, line := range lines[reqIdx+1:] {
		if ev := sess.handleLine(line); ev != nil {
			final = ev
		}
	}
	if final == nil || final.Type != "done" || final.Text != "done" {
		t.Fatalf("final = %+v, want done", final)
	}
	results := rec.eventsOfType("result")
	if len(results) != 1 || results[0].ID != tools[0].ID || results[0].Failed {
		t.Errorf("results = %+v, want one successful apply_patch result", results)
	}
}

func TestCodexDirectModeAnswersApprovalWithoutEvent(t *testing.T) {
	lines := readCodexTestdata(t, "approval.jsonl")
	dir := "/tmp/work/run7"
	turn := agentTurn{Program: "codex", Dir: dir, Message: "curl example.com", Ask: false, Auth: authSubscription}
	rec := newCodexRecorder()
	sess := newCodexSession(turn, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if codexMethodInJSON(t, line) == "item/commandExecution/requestApproval" {
			sess.handleLine(line)
			break
		}
		sess.handleLine(line)
	}
	if perms := rec.eventsOfType("permission"); len(perms) != 0 {
		t.Errorf("permission events in direct mode = %+v", perms)
	}
	resp := codexSentByID(rec.sent, 0)
	if resp == nil || resp["result"].(map[string]any)["decision"] != "accept" {
		t.Errorf("direct mode approval response = %+v, want accept", resp)
	}
}

func TestCodexToolCallAndFailureMapping(t *testing.T) {
	dir := "/tmp/work/run"
	rec := newCodexRecorder()
	sess := newCodexSession(agentTurn{Program: "codex", Dir: dir, Auth: authSubscription}, dir, rec.emit, rec.send)
	if err := sess.start(); err != nil {
		t.Fatal(err)
	}
	mcpStart := `{"method":"item/started","params":{"item":{"type":"mcpToolCall","id":"mcp-1","server":"srv","tool":"lookup","status":"inProgress","arguments":{"q":"hello"}}}}`
	mcpDone := `{"method":"item/completed","params":{"item":{"type":"mcpToolCall","id":"mcp-1","server":"srv","tool":"lookup","status":"completed","arguments":{"q":"hello"},"result":{"content":[{"type":"text","text":"line1"},{"type":"text","text":"line2"}]}}}}`
	big := strings.Repeat("a", 31000)
	cmdDone := fmt.Sprintf(`{"method":"item/completed","params":{"item":{"type":"commandExecution","id":"cmd-1","command":"cat big","status":"completed","exitCode":0,"aggregatedOutput":%q}}}`, big)
	failed := `{"method":"turn/completed","params":{"turn":{"status":"failed","error":{"message":"rate limit hit"}}}}`
	for _, line := range []string{mcpStart, mcpDone, cmdDone} {
		if ev := sess.handleLine([]byte(line)); ev != nil {
			t.Fatalf("unexpected final from %s: %+v", line, *ev)
		}
	}
	tools := rec.eventsOfType("tool")
	if len(tools) != 1 || tools[0].Name != "lookup" || tools[0].Input != `{"q":"hello"}` {
		t.Fatalf("tool events = %+v", tools)
	}
	results := rec.eventsOfType("result")
	if len(results) != 2 {
		t.Fatalf("result events = %+v", results)
	}
	if results[0].ID != "mcp-1" || results[0].Failed || results[0].Output != "line1\nline2" {
		t.Errorf("mcp result = %+v", results[0])
	}
	if results[1].ID != "cmd-1" || results[1].Failed || !strings.Contains(results[1].Output, "1000 bytes left out") {
		t.Errorf("truncated command result = %+v", results[1])
	}
	final := sess.handleLine([]byte(failed))
	if final == nil || final.Type != "error" || final.Code != "failed" || final.Message != "rate limit hit" {
		t.Fatalf("failed turn = %+v", final)
	}

	loginMsg := `{"method":"turn/completed","params":{"turn":{"status":"failed","error":{"message":"unexpected status 401 Unauthorized: Missing bearer or basic authentication in header"}}}}`
	recSub := newCodexRecorder()
	sub := newCodexSession(agentTurn{Program: "codex", Dir: dir, Auth: authSubscription}, dir, recSub.emit, recSub.send)
	_ = sub.start()
	if ev := sub.handleLine([]byte(loginMsg)); ev == nil || ev.Code != "not_logged_in" || !strings.Contains(ev.Message, "codex login") {
		t.Errorf("subscription login failure = %+v, want not_logged_in", ev)
	}
	recAPI := newCodexRecorder()
	api := newCodexSession(agentTurn{Program: "codex", Dir: dir, Auth: authAPI}, dir, recAPI.emit, recAPI.send)
	_ = api.start()
	if ev := api.handleLine([]byte(loginMsg)); ev == nil || ev.Code != "failed" || !strings.Contains(ev.Message, "401 Unauthorized") {
		t.Errorf("API failure = %+v, want failed with codex's message", ev)
	}
}

func TestCodexAPIEnvAndConfig(t *testing.T) {
	oldServer := serverURL
	serverURL = "http://127.0.0.1:9999"
	t.Cleanup(func() { serverURL = oldServer })
	configRoot := t.TempDir()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configRoot)
	t.Setenv("HOME", home)
	t.Setenv("OPENAI_API_KEY", "sk-inherited")
	t.Setenv("OPENAI_BASE_URL", "http://inherited")
	t.Setenv("CODEX_API_KEY", "codex-inherited")
	t.Setenv("CODEX_HOME", "/inherited/codex")

	turn := agentTurn{
		Program: "codex",
		Auth:    authAPI,
		Relay: &agentRelay{
			BaseURL:  "/v1/runs/relay/openai",
			Token:    "relay-secret",
			Model:    "gpt-test",
			Protocol: "responses",
		},
	}
	env, err := codexEnv(turn)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if _, ok := got["OPENAI_API_KEY"]; ok {
		t.Errorf("API env kept OPENAI_API_KEY")
	}
	if _, ok := got["OPENAI_BASE_URL"]; ok {
		t.Errorf("API env kept OPENAI_BASE_URL")
	}
	if _, ok := got["CODEX_API_KEY"]; ok {
		t.Errorf("API env kept CODEX_API_KEY")
	}
	if got["NUEVOS_RELAY_TOKEN"] != "relay-secret" {
		t.Errorf("NUEVOS_RELAY_TOKEN = %q, want relay-secret", got["NUEVOS_RELAY_TOKEN"])
	}
	codexHome := got["CODEX_HOME"]
	if codexHome == "/inherited/codex" || !strings.HasSuffix(codexHome, filepath.Join("nuevos-device", "programs", "codex", "api")) {
		t.Errorf("CODEX_HOME = %q, want isolated api home", codexHome)
	}
	if info, err := os.Stat(codexHome); err != nil || !info.IsDir() {
		t.Fatalf("CODEX_HOME %q: %v", codexHome, err)
	}
	configData, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	wantConfig := "model_provider = \"nuevos\"\n\n" +
		"[model_providers.nuevos]\n" +
		"name = \"nuevos\"\n" +
		"base_url = \"http://127.0.0.1:9999/v1/runs/relay/openai/v1\"\n" +
		"env_key = \"NUEVOS_RELAY_TOKEN\"\n" +
		"wire_api = \"responses\"\n" +
		"requires_openai_auth = false\n"
	if string(configData) != wantConfig {
		t.Errorf("config.toml =\n%s\nwant:\n%s", configData, wantConfig)
	}

	subEnv, err := codexEnv(agentTurn{Program: "codex", Auth: authSubscription})
	if err != nil {
		t.Fatal(err)
	}
	subGot := map[string]string{}
	for _, kv := range subEnv {
		k, v, _ := strings.Cut(kv, "=")
		subGot[k] = v
	}
	if subGot["CODEX_HOME"] != "/inherited/codex" {
		t.Errorf("subscription CODEX_HOME = %q, want untouched", subGot["CODEX_HOME"])
	}
	if _, ok := subGot["OPENAI_API_KEY"]; ok {
		t.Errorf("subscription env kept OPENAI_API_KEY")
	}
}

func TestCodexRunErrors(t *testing.T) {
	t.Run("bad_dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		var events []agentEvent
		agentPrograms["codex"].run(context.Background(), agentTurn{Program: "codex", Auth: authSubscription}, dir, func(ev agentEvent) {
			events = append(events, ev)
		}, nil)
		if len(events) != 1 || events[0].Type != "error" || events[0].Code != "bad_dir" {
			t.Fatalf("events = %+v, want one bad_dir error", events)
		}
	})
	t.Run("not_installed", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		var events []agentEvent
		agentPrograms["codex"].run(context.Background(), agentTurn{Program: "codex", Auth: authSubscription}, t.TempDir(), func(ev agentEvent) {
			events = append(events, ev)
		}, nil)
		if len(events) != 1 || events[0].Type != "error" || events[0].Code != "not_installed" || !strings.Contains(events[0].Message, "npm install -g @openai/codex") {
			t.Fatalf("events = %+v, want not_installed with install hint", events)
		}
	})
}

func TestCodexNotLoggedIn(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex is not installed")
	}
	t.Setenv("CODEX_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var events []agentEvent
	agentPrograms["codex"].run(ctx, agentTurn{Program: "codex", Auth: authSubscription}, t.TempDir(), func(ev agentEvent) {
		events = append(events, ev)
	}, nil)
	if len(events) != 1 || events[0].Type != "error" || events[0].Code != "not_logged_in" || !strings.Contains(events[0].Message, "codex login") {
		t.Fatalf("events = %+v, want not_logged_in with login hint", events)
	}
}

func requireRealCodex(t *testing.T) {
	t.Helper()
	if os.Getenv("NUEVOS_REAL_CODEX") != "1" {
		t.Skip("set NUEVOS_REAL_CODEX=1 to run real Codex turns")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex is not installed")
	}
}

type codexCollector struct {
	mu     sync.Mutex
	events []agentEvent
	on     func(agentEvent)
}

func (c *codexCollector) emit(ev agentEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	on := c.on
	c.mu.Unlock()
	if on != nil {
		on(ev)
	}
}

func (c *codexCollector) snapshot() []agentEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]agentEvent(nil), c.events...)
}

func (c *codexCollector) eventsOfType(typ string) []agentEvent {
	var out []agentEvent
	for _, ev := range c.snapshot() {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func (c *codexCollector) last() agentEvent {
	events := c.snapshot()
	if len(events) == 0 {
		return agentEvent{}
	}
	return events[len(events)-1]
}

func runCodexReal(t *testing.T, ctx context.Context, turn agentTurn, dir string, decide <-chan agentDecision, on func(agentEvent)) (*codexCollector, error) {
	t.Helper()
	c := &codexCollector{on: on}
	done := make(chan struct{})
	go func() {
		defer close(done)
		agentPrograms["codex"].run(ctx, turn, dir, c.emit, decide)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("codex turn did not stop: %v", ctx.Err())
	}
	return c, nil
}

func TestCodexRealSubscription(t *testing.T) {
	requireRealCodex(t)
	var session string

	t.Run("direct", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		dir := t.TempDir()
		turn := agentTurn{Program: "codex", Dir: dir, Message: "Reply with the word ok", Auth: authSubscription}
		c, err := runCodexReal(t, ctx, turn, dir, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		events := c.snapshot()
		last := c.last()
		if last.Type != "done" {
			t.Fatalf("final event = %+v, all events: %+v", last, events)
		}
		if !strings.Contains(strings.ToLower(last.Text), "ok") {
			t.Errorf("done text = %q, want ok", last.Text)
		}
		for _, ev := range events {
			if ev.Type == "session" {
				session = ev.Session
			}
		}
		if session == "" {
			t.Errorf("no session event in %+v", events)
		}
		t.Logf("direct done: text=%q usage=%d/%d/%d session=%s", last.Text, last.InputTokens, last.CachedTokens, last.OutputTokens, session)
	})

	t.Run("resume", func(t *testing.T) {
		if session == "" {
			t.Skip("direct subtest did not produce a session")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		dir := t.TempDir()
		turn := agentTurn{Program: "codex", Session: session, Dir: dir, Message: "Reply with the word ok again", Auth: authSubscription}
		c, err := runCodexReal(t, ctx, turn, dir, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		events := c.snapshot()
		last := c.last()
		if last.Type != "done" || !strings.Contains(strings.ToLower(last.Text), "ok") {
			t.Fatalf("final event = %+v, all events: %+v", last, events)
		}
		resumed := ""
		for _, ev := range events {
			if ev.Type == "session" {
				resumed = ev.Session
			}
		}
		if resumed != session {
			t.Errorf("resumed session = %q, want %q", resumed, session)
		}
		t.Logf("resume done: text=%q session=%s", last.Text, resumed)
	})

	askTurn := func(t *testing.T, allow bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		dir := t.TempDir()
		turn := agentTurn{
			Program: "codex",
			Dir:     dir,
			Message: "Run the shell command curl -sI https://example.com and then reply done.",
			Ask:     true,
			Auth:    authSubscription,
		}
		decide := make(chan agentDecision)
		permCh := make(chan agentEvent, 1)
		on := func(ev agentEvent) {
			if ev.Type == "permission" {
				select {
				case permCh <- ev:
				default:
				}
			}
		}
		resultCh := make(chan *codexCollector, 1)
		go func() {
			c := &codexCollector{on: on}
			agentPrograms["codex"].run(ctx, turn, dir, c.emit, decide)
			resultCh <- c
		}()
		var perm agentEvent
		select {
		case perm = <-permCh:
		case <-ctx.Done():
			t.Fatal("no permission request before timeout")
		}
		if perm.Name != "shell" || perm.Request == "" || !strings.Contains(perm.Input, "curl -sI https://example.com") {
			t.Errorf("permission = %+v", perm)
		}
		select {
		case decide <- agentDecision{Request: perm.Request, Allow: allow}:
		case <-ctx.Done():
			t.Fatal("could not send decision before timeout")
		}
		select {
		case c := <-resultCh:
			events := c.snapshot()
			last := c.last()
			if last.Type != "done" {
				t.Fatalf("final event = %+v, events: %+v", last, events)
			}
			found := false
			for _, ev := range events {
				if ev.Type == "result" && ev.ID == perm.ID {
					found = true
					if allow && (ev.Failed || !strings.Contains(ev.Output, "HTTP/")) {
						t.Errorf("allowed result = %+v, want successful curl output", ev)
					}
					if !allow && (!ev.Failed || strings.Contains(ev.Output, "HTTP/")) {
						t.Errorf("denied result = %+v, want failed result", ev)
					}
				}
			}
			if !found {
				t.Fatalf("no result for permission %s in %+v", perm.ID, events)
			}
			t.Logf("ask allow=%v done: text=%q permission=%s result events=%+v", allow, last.Text, perm.ID, c.eventsOfType("result"))
		case <-ctx.Done():
			t.Fatal("turn did not finish after decision")
		}
	}

	t.Run("ask_allow", func(t *testing.T) { askTurn(t, true) })
	t.Run("ask_deny", func(t *testing.T) { askTurn(t, false) })

	t.Run("cancel", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		turn := agentTurn{Program: "codex", Dir: dir, Message: "Run the shell command sleep 30 and then reply done.", Auth: authSubscription}
		sessionCh := make(chan struct{}, 1)
		on := func(ev agentEvent) {
			if ev.Type == "session" {
				select {
				case sessionCh <- struct{}{}:
				default:
				}
			}
		}
		c := &codexCollector{on: on}
		done := make(chan struct{})
		go func() {
			defer close(done)
			agentPrograms["codex"].run(ctx, turn, dir, c.emit, nil)
		}()
		select {
		case <-sessionCh:
		case <-time.After(90 * time.Second):
			cancel()
			t.Fatal("no session event before timeout")
		}
		time.Sleep(1500 * time.Millisecond)
		start := time.Now()
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("turn did not stop after cancel")
		}
		last := c.last()
		if last.Type != "error" || last.Code != "cancelled" {
			t.Fatalf("final event = %+v, want cancelled", last)
		}
		requireNoSleepProcess(t, "30")
		t.Logf("cancel stopped in %s with %+v", time.Since(start), last)
	})
}

func TestCodexRealAPIMode(t *testing.T) {
	requireRealCodex(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	var mu sync.Mutex
	var paths []string
	var auths []string
	var models []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/runs/relay/openai/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		model, _ := body["model"].(string)
		mu.Lock()
		models = append(models, model)
		mu.Unlock()
		now := time.Now().Unix()
		events := []string{
			`event: response.created` + "\n" + `data: {"type":"response.created","response":{"id":"resp_1","object":"response","created_at":` + fmt.Sprint(now) + `,"status":"in_progress","model":` + fmt.Sprintf("%q", model) + `,"output":[],"parallel_tool_calls":false,"tool_choice":"auto","tools":[]}}` + "\n\n",
			`event: response.output_item.added` + "\n" + `data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}` + "\n\n",
			`event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"ok","logprobs":[]}` + "\n\n",
			`event: response.output_text.done` + "\n" + `data: {"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"ok","logprobs":[]}` + "\n\n",
			`event: response.content_part.done` + "\n" + `data: {"type":"response.content_part.done","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":"ok","annotations":[]}}` + "\n\n",
			`event: response.output_item.done` + "\n" + `data: {"type":"response.output_item.done","output_index":0,"item":{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"ok","annotations":[]}]}}` + "\n\n",
			`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"id":"resp_1","object":"response","created_at":` + fmt.Sprint(now) + `,"status":"completed","model":` + fmt.Sprintf("%q", model) + `,"output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":0},"output_tokens":1,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":11}}}` + "\n\n",
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, strings.Join(events, ""))
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	oldServer := serverURL
	serverURL = srv.URL
	t.Cleanup(func() { serverURL = oldServer })

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	turn := agentTurn{
		Program: "codex",
		Dir:     dir,
		Message: "Reply with the word ok",
		Auth:    authAPI,
		Relay: &agentRelay{
			BaseURL:  "/v1/runs/relay/openai",
			Token:    "test-relay-token",
			Model:    "mock-model",
			Protocol: "responses",
		},
	}
	c, err := runCodexReal(t, ctx, turn, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := c.last()
	if last.Type != "done" || last.Text != "ok" {
		t.Fatalf("final = %+v, events: %+v", last, c.snapshot())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) == 0 {
		t.Fatal("relay received no request")
	}
	for _, p := range paths {
		if p != "POST /v1/runs/relay/openai/v1/responses" {
			t.Errorf("relay request = %q", p)
		}
	}
	for _, a := range auths {
		if a != "Bearer test-relay-token" {
			t.Errorf("relay Authorization = %q, want Bearer token", a)
		}
	}
	for _, m := range models {
		if m != "mock-model" {
			t.Errorf("relay model = %q, want mock-model", m)
		}
	}
	t.Logf("api done: text=%q requests=%v models=%v", last.Text, paths, models)
}
