package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func readTestdataLines(t *testing.T, name string) [][]byte {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "claude", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		if len(sc.Bytes()) > 0 {
			lines = append(lines, append([]byte(nil), sc.Bytes()...))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

type claudeCollect struct {
	events   []agentEvent
	controls []string
	parser   *claudeParser
}

func newClaudeCollect(ask bool) *claudeCollect {
	c := &claudeCollect{}
	c.parser = newClaudeParser(func(ev agentEvent) {
		c.events = append(c.events, ev)
	}, ask, func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		c.controls = append(c.controls, string(b))
		return nil
	})
	return c
}

func (c *claudeCollect) feed(t *testing.T, name string, onPermission func()) {
	t.Helper()
	for _, line := range readTestdataLines(t, name) {
		if c.parser.handleLine(line) {
			return
		}
		if onPermission != nil {
			for _, ev := range c.events {
				if ev.Type == "permission" {
					onPermission()
					onPermission = nil
				}
			}
		}
	}
}

func eventTypes(evs []agentEvent) []string {
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Type)
	}
	return out
}

func TestClaudeParserDirect(t *testing.T) {
	c := newClaudeCollect(false)
	c.feed(t, "direct.jsonl", nil)
	if got, want := strings.Join(eventTypes(c.events), ","), "session,text"; got != want {
		t.Fatalf("events = %v, want %s (%+v)", eventTypes(c.events), want, c.events)
	}
	if c.events[0].Session != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("session = %q", c.events[0].Session)
	}
	if c.events[1].Text != "ok" {
		t.Errorf("text = %q", c.events[1].Text)
	}
	fin := claudeFinishEvent(c.parser.result, c.parser.sawAuthError, c.parser.errorText, "", "", false, authSubscription)
	if fin.Type != "done" || fin.Text != "ok" || fin.InputTokens != 2 || fin.CachedTokens != 0 || fin.OutputTokens != 120 {
		t.Errorf("finish = %+v, want done ok with usage 2/0/120", fin)
	}
}

func TestClaudeParserTool(t *testing.T) {
	c := newClaudeCollect(false)
	c.feed(t, "tool.jsonl", nil)
	types := strings.Join(eventTypes(c.events), ",")
	if types != "session,tool,result,text" {
		t.Fatalf("events = %s (%+v)", types, c.events)
	}
	tool := c.events[1]
	if tool.Name != "Write" || !strings.HasPrefix(tool.ID, "toolu_") || !strings.Contains(tool.Input, `"file_path":"a.txt"`) {
		t.Errorf("tool event = %+v", tool)
	}
	res := c.events[2]
	if res.ID != tool.ID || res.Failed || !strings.Contains(res.Output, "File created successfully") {
		t.Errorf("result event = %+v", res)
	}
	fin := claudeFinishEvent(c.parser.result, c.parser.sawAuthError, c.parser.errorText, "", "", false, authSubscription)
	if fin.Type != "done" || fin.InputTokens != 4 || fin.CachedTokens != 50700 || fin.OutputTokens != 485 {
		t.Errorf("finish = %+v", fin)
	}
	// A subagent's tool result is not a turn event.
	before := len(c.events)
	c.parser.handleLine([]byte(`{"type":"user","parent_tool_use_id":"agent1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"inner1","content":"inner"}]}}`))
	if len(c.events) != before {
		t.Errorf("subagent tool_result leaked as an event: %+v", c.events[before:])
	}
}

func TestClaudeParserPermissionAllowAndDeny(t *testing.T) {
	for _, tc := range []struct {
		name       string
		allow      bool
		want       string
		wantResult string
	}{
		{"allow", true, `"behavior":"allow"`, "Example Domain"},
		{"deny", false, `"behavior":"deny"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClaudeCollect(true)
			var perm *agentEvent
			c.feed(t, "permission.jsonl", func() {
				for i := range c.events {
					if c.events[i].Type == "permission" {
						perm = &c.events[i]
						c.parser.answer(agentDecision{Request: c.events[i].Request, Allow: tc.allow})
					}
				}
			})
			if perm == nil {
				t.Fatalf("no permission event in %+v", c.events)
			}
			if perm.Name != "WebFetch" || perm.Request != "00000000-0000-0000-0000-000000000001" ||
				!strings.HasPrefix(perm.ID, "toolu_") || !strings.Contains(perm.Input, "example.com") {
				t.Errorf("permission event = %+v", perm)
			}
			if len(c.controls) != 1 || !strings.Contains(c.controls[0], tc.want) ||
				!strings.Contains(c.controls[0], `"request_id":"00000000-0000-0000-0000-000000000001"`) {
				t.Errorf("controls = %v, want one with %s", c.controls, tc.want)
			}
			if search := tc.wantResult; search != "" {
				found := false
				for _, ev := range c.events {
					if ev.Type == "result" && ev.Output == search {
						found = true
					}
				}
				if !found {
					t.Errorf("no result event with output %q in %+v", search, c.events)
				}
			}
			// A repeated decision for the answered request is ignored.
			c.parser.answer(agentDecision{Request: perm.Request, Allow: tc.allow})
			if len(c.controls) != 1 {
				t.Errorf("controls after repeat = %v, want still 1", c.controls)
			}
		})
	}
}

func TestClaudeParserPartialNoDuplicate(t *testing.T) {
	c := newClaudeCollect(false)
	c.feed(t, "partial.jsonl", nil)
	var texts []string
	for _, ev := range c.events {
		if ev.Type == "text" {
			texts = append(texts, ev.Text)
		}
	}
	if len(texts) != 1 || texts[0] != "ok" {
		t.Errorf("text events = %v, want exactly one ok (partial only, assistant copy suppressed)", texts)
	}
}

func TestClaudeFinishNotLoggedInAndBadResume(t *testing.T) {
	c := newClaudeCollect(false)
	c.feed(t, "notloggedin.jsonl", nil)
	fin := claudeFinishEvent(c.parser.result, c.parser.sawAuthError, c.parser.errorText, "", "", false, authSubscription)
	if fin.Type != "error" || fin.Code != "not_logged_in" || !strings.Contains(fin.Message, "claude auth login") {
		t.Errorf("not logged in finish = %+v", fin)
	}
	// The synthetic "Not logged in" text must not show up as a text event.
	for _, ev := range c.events {
		if ev.Type == "text" && strings.Contains(ev.Text, "Not logged in") {
			t.Errorf("synthetic login text leaked as text event: %+v", ev)
		}
	}

	c2 := newClaudeCollect(false)
	c2.feed(t, "badresume.jsonl", nil)
	fin = claudeFinishEvent(c2.parser.result, c2.parser.sawAuthError, c2.parser.errorText, "", "exit status 1", false, authSubscription)
	if fin.Type != "error" || fin.Code != "failed" || !strings.Contains(fin.Message, "No conversation found") {
		t.Errorf("bad resume finish = %+v", fin)
	}
}

func TestClaudeFinishBillingError(t *testing.T) {
	c := newClaudeCollect(false)
	c.feed(t, "billing.jsonl", nil)
	// The synthetic billing text is an error, not an answer to show.
	for _, ev := range c.events {
		if ev.Type == "text" {
			t.Errorf("synthetic billing text leaked as a text event: %+v", ev)
		}
	}
	if c.parser.sawAuthError {
		t.Error("billing_error must not count as a sign-in failure")
	}
	for _, auth := range []string{authSubscription, authAPI} {
		fin := claudeFinishEvent(c.parser.result, c.parser.sawAuthError, c.parser.errorText, "", "", false, auth)
		if fin.Type != "error" || fin.Code != "failed" || !strings.Contains(fin.Message, "Credit balance is too low") ||
			strings.Contains(fin.Message, "claude auth login") {
			t.Errorf("billing finish (%s) = %+v, want failed with Claude's own words and no sign-in hint", auth, fin)
		}
	}
}

func TestClaudeFinishAPIAuth401(t *testing.T) {
	res := &claudeResultInfo{Subtype: "success", IsError: true, Result: "401 Unauthorized: invalid token",
		APIErrorStatus: 401, APIErrorType: "authentication_error"}
	fin := claudeFinishEvent(res, true, "", "", "", false, authAPI)
	if fin.Code != "failed" || !strings.Contains(fin.Message, "access") || strings.Contains(fin.Message, "claude auth login") {
		t.Errorf("api 401 finish = %+v, want a failed access-ended message with no sign-in hint", fin)
	}
	fin = claudeFinishEvent(res, true, "", "", "", false, authSubscription)
	if fin.Code != "not_logged_in" {
		t.Errorf("subscription 401 finish = %+v, want not_logged_in", fin)
	}
}

func TestClaudeFinishFallbacks(t *testing.T) {
	fin := claudeFinishEvent(nil, false, "", "first line\nboom happened\n", "", false, authSubscription)
	if fin.Code != "failed" || fin.Message != "boom happened" {
		t.Errorf("stderr fallback = %+v, want last line", fin)
	}
	success := &claudeResultInfo{Subtype: "success", Result: "ok"}
	fin = claudeFinishEvent(success, false, "", "", "", true, authSubscription)
	if fin.Code != "cancelled" {
		t.Errorf("cancelled finish = %+v, want cancelled to win", fin)
	}
}

func TestClaudeArgs(t *testing.T) {
	ask := claudeArgs(agentTurn{Program: "claude-code", Ask: true, Session: "sess-1"})
	joined := strings.Join(ask, " ")
	for _, want := range []string{"--permission-mode default --settings " + claudeAskSettings, "--resume sess-1", "--permission-prompt-tool stdio", "--input-format stream-json", "--output-format stream-json"} {
		if !strings.Contains(joined, want) {
			t.Errorf("ask args %q missing %q", joined, want)
		}
	}
	direct := strings.Join(claudeArgs(agentTurn{Program: "claude-code"}), " ")
	if !strings.Contains(direct, "--permission-mode bypassPermissions") || strings.Contains(direct, "--resume") {
		t.Errorf("direct args = %q", direct)
	}
}

func envMap(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out
}

func TestClaudeEnvBothModes(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "drop-me")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "drop-me")
	t.Setenv("OPENAI_API_KEY", "drop-me")
	t.Setenv("ANTHROPIC_BASE_URL", "https://drop.example.com")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	oldServerURL := serverURL
	serverURL = "https://nuevos.example.com"
	t.Cleanup(func() { serverURL = oldServerURL })

	sub := envMap(mustClaudeEnv(t, agentTurn{Auth: "subscription"}))
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_BASE_URL"} {
		if _, ok := sub[k]; ok {
			t.Errorf("subscription env still has %s", k)
		}
	}

	relay := &agentRelay{BaseURL: "/v1/runs/relay/anthropic", Token: "tok123", Model: "relay-model"}
	api := envMap(mustClaudeEnv(t, agentTurn{Auth: "api", Relay: relay}))
	if api["ANTHROPIC_BASE_URL"] != "https://nuevos.example.com/v1/runs/relay/anthropic" ||
		api["ANTHROPIC_AUTH_TOKEN"] != "tok123" ||
		api["ANTHROPIC_MODEL"] != "relay-model" ||
		api["ANTHROPIC_SMALL_FAST_MODEL"] != "relay-model" {
		t.Errorf("api env = base %q token %q model %q small %q",
			api["ANTHROPIC_BASE_URL"], api["ANTHROPIC_AUTH_TOKEN"], api["ANTHROPIC_MODEL"], api["ANTHROPIC_SMALL_FAST_MODEL"])
	}
	if !strings.HasSuffix(api["CLAUDE_CONFIG_DIR"], filepath.Join("programs", "claude-code", "api")) {
		t.Errorf("api CLAUDE_CONFIG_DIR = %q", api["CLAUDE_CONFIG_DIR"])
	}
	if _, ok := api["ANTHROPIC_API_KEY"]; ok {
		t.Errorf("api env must not carry an inherited ANTHROPIC_API_KEY")
	}

	if _, err := claudeEnv(agentTurn{Auth: "api"}); err == nil {
		t.Errorf("api mode without relay: want an error, not a silent subscription env")
	}
}

func mustClaudeEnv(t *testing.T, turn agentTurn) []string {
	t.Helper()
	env, err := claudeEnv(turn)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestClaudeCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var events []agentEvent
	claudeProgram{}.run(ctx, agentTurn{Program: "claude-code", Dir: t.TempDir(), Auth: "subscription"}, t.TempDir(),
		func(ev agentEvent) { events = append(events, ev) }, make(chan agentDecision))
	if len(events) != 1 || events[0].Code != "cancelled" {
		t.Fatalf("events = %+v, want one cancelled error and no started program", events)
	}
}

func TestClaudeNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var events []agentEvent
	claudeProgram{}.run(context.Background(), agentTurn{Program: "claude-code", Dir: t.TempDir(), Auth: "subscription"}, t.TempDir(),
		func(ev agentEvent) { events = append(events, ev) }, make(chan agentDecision))
	if len(events) != 1 || events[0].Code != "not_installed" || !strings.Contains(events[0].Message, claudeInstallHint) {
		t.Fatalf("events = %+v, want one not_installed with the install command", events)
	}
}

// runClaudeReal drives one real turn through the adapter. decideFor answers
// permission events emitted along the way (nil means never answer).
func runClaudeReal(t *testing.T, turn agentTurn, dir string, decideFor func(ev agentEvent) *agentDecision) []agentEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	decide := make(chan agentDecision, 16)
	var mu sync.Mutex
	var events []agentEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		claudeProgram{}.run(ctx, turn, dir, func(ev agentEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "permission" && decideFor != nil {
				if d := decideFor(ev); d != nil {
					select {
					case decide <- *d:
					default:
					}
				}
			}
		}, decide)
	}()
	select {
	case <-done:
	case <-time.After(200 * time.Second):
		t.Fatal("real claude turn timed out")
	}
	mu.Lock()
	defer mu.Unlock()
	return append([]agentEvent(nil), events...)
}

// requireNoSleepProcess fails while a `sleep <seconds>` process is still
// running: a cancelled turn must not leave its command behind. It matches
// the sleep process itself by name and exact argument, so a shell whose
// command line merely mentions it does not count.
func requireNoSleepProcess(t *testing.T, seconds string) {
	t.Helper()
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("pgrep is not available to check for leftover processes")
	}
	want := "sleep " + seconds
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, _ := exec.Command("pgrep", "-a", "-x", "sleep").Output()
		var leftovers []string
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			_, rest, found := strings.Cut(line, " ")
			if found && strings.TrimSpace(rest) == want {
				leftovers = append(leftovers, strings.TrimSpace(line))
			}
		}
		if len(leftovers) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a %q process is still running after the turn ended: %s", want, strings.Join(leftovers, "; "))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func requireRealClaude(t *testing.T) {
	t.Helper()
	if os.Getenv("NUEVOS_DEVICE_REAL_CLAUDE") != "1" {
		t.Skip("set NUEVOS_DEVICE_REAL_CLAUDE=1 for real claude runs")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not installed")
	}
}

func TestClaudeRealDirectResumeAndCancel(t *testing.T) {
	requireRealClaude(t)
	dir := t.TempDir()
	evs := runClaudeReal(t, agentTurn{Program: "claude-code", Dir: dir, Auth: "subscription", Message: "Reply with the word ok"}, dir, nil)
	fin := evs[len(evs)-1]
	if fin.Type != "done" || !strings.Contains(strings.ToLower(fin.Text), "ok") {
		t.Fatalf("direct turn finish = %+v (events %+v)", fin, evs)
	}
	var session string
	for _, ev := range evs {
		if ev.Type == "session" {
			session = ev.Session
		}
	}
	if session == "" {
		t.Fatal("direct turn gave no session event")
	}
	evs = runClaudeReal(t, agentTurn{Program: "claude-code", Dir: dir, Auth: "subscription", Session: session, Message: "Reply with the word ok"}, dir, nil)
	fin = evs[len(evs)-1]
	if fin.Type != "done" {
		t.Fatalf("resumed turn finish = %+v (events %+v)", fin, evs)
	}
	found := false
	for _, ev := range evs {
		if ev.Type == "session" && ev.Session == session {
			found = true
		}
	}
	if !found {
		t.Errorf("resumed turn did not report the same session: %+v", evs)
	}

	// Cancel: a long-running shell command, cancelled while it runs.
	ctx, cancel := context.WithCancel(context.Background())
	decide := make(chan agentDecision, 4)
	var mu sync.Mutex
	var cEvs []agentEvent
	toolSeen := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		claudeProgram{}.run(ctx, agentTurn{Program: "claude-code", Dir: dir, Auth: "subscription",
			Message: "Use Bash to run this exact command and nothing else: sleep 45"}, dir, func(ev agentEvent) {
			mu.Lock()
			cEvs = append(cEvs, ev)
			mu.Unlock()
			if ev.Type == "tool" {
				select {
				case toolSeen <- struct{}{}:
				default:
				}
			}
		}, decide)
	}()
	select {
	case <-toolSeen:
	case <-time.After(90 * time.Second):
		t.Fatal("cancel turn never started its Bash command")
	}
	// Let Bash start the sleep in its own session before cancelling.
	time.Sleep(time.Second)
	started := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled turn did not end")
	}
	if elapsed := time.Since(started); elapsed > 15*time.Second {
		t.Errorf("cancel took %s, want the process tree stopped promptly", elapsed)
	}
	requireNoSleepProcess(t, "45")
	mu.Lock()
	defer mu.Unlock()
	if len(cEvs) == 0 || cEvs[len(cEvs)-1].Code != "cancelled" {
		t.Errorf("cancelled turn events = %+v, want a final cancelled error", cEvs)
	}
}

func TestClaudeRealAskAllowDeny(t *testing.T) {
	requireRealClaude(t)
	for _, c := range []struct {
		name  string
		allow bool
	}{{"allow", true}, {"deny", false}} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			decide := func(ev agentEvent) *agentDecision { return &agentDecision{Request: ev.Request, Allow: c.allow} }
			evs := runClaudeReal(t, agentTurn{Program: "claude-code", Dir: dir, Auth: "subscription", Ask: true,
				Message: "Create the file a.txt containing hi with the Write tool, then reply done."}, dir, decide)
			if fin := evs[len(evs)-1]; fin.Type != "done" {
				t.Fatalf("finish = %+v (events %+v)", fin, evs)
			}
			// The ask rules hold even when the person's own settings allow writes.
			if !slices.ContainsFunc(evs, func(ev agentEvent) bool { return ev.Type == "permission" }) {
				t.Errorf("no permission event: %s", strings.Join(eventTypes(evs), ","))
			}
			_, err := os.Stat(filepath.Join(dir, "a.txt"))
			if c.allow != (err == nil) {
				t.Errorf("a.txt exists = %v, want %v", err == nil, c.allow)
			}
		})
	}
}

// TestClaudeAPIRelayFakeServer runs claude against a fake relay and checks
// that it sends the run token and the relay model to the relay path. It
// needs the claude binary but no sign-in and no real model.
func TestClaudeAPIRelayFakeServer(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not installed")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var mu sync.Mutex
	var sawPath, sawAuth, sawModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		sawPath = r.URL.Path
		sawAuth = r.Header.Get("Authorization")
		if sawAuth == "" {
			sawAuth = r.Header.Get("X-Api-Key")
		}
		sawModel = req.Model
		mu.Unlock()
		events := []struct{ name, data string }{
			{"message_start", `{"type":"message_start","message":{"id":"msg_fake","type":"message","role":"assistant","model":"relay-model","content":[],"stop_reason":null,"usage":{"input_tokens":11,"cache_read_input_tokens":3,"cache_creation_input_tokens":0,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			io.WriteString(w, "event: "+e.name+"\ndata: "+e.data+"\n\n")
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer srv.Close()

	oldServerURL := serverURL
	serverURL = srv.URL
	t.Cleanup(func() { serverURL = oldServerURL })

	dir := t.TempDir()
	relay := &agentRelay{BaseURL: "/v1/runs/relay/anthropic", Token: "relay-token-123", Model: "relay-model"}
	evs := runClaudeReal(t, agentTurn{Program: "claude-code", Dir: dir, Auth: "api", Relay: relay,
		Message: "Reply with the word ok"}, dir, nil)
	fin := evs[len(evs)-1]
	if fin.Type != "done" || !strings.Contains(fin.Text, "ok") {
		t.Fatalf("api turn finish = %+v (events %+v)", fin, evs)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.HasPrefix(sawPath, "/v1/runs/relay/anthropic/v1/messages") {
		t.Errorf("relay path = %q, want it under /v1/runs/relay/anthropic/v1/messages", sawPath)
	}
	if sawAuth != "Bearer relay-token-123" {
		t.Errorf("relay authorization = %q, want the run token as Bearer", sawAuth)
	}
	if sawModel != "relay-model" {
		t.Errorf("relay model = %q, want relay-model", sawModel)
	}
}
