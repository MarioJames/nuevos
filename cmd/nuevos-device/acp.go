package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// acpProgram drives a coding program through the Agent Client Protocol
// over its stdio: initialize, session/new or session/load, then
// session/prompt. OpenCode and Antigravity both speak it the same way;
// they differ in the binary, the API-mode configuration and (for
// Antigravity) the direct-mode flag.
type acpProgram struct {
	display  string // name shown to the person, e.g. "OpenCode"
	bin      string // executable on PATH
	prefix   []string
	install  string // how to install the program
	login    string // how to sign in to it
	opencode bool
}

func init() {
	agentPrograms["opencode"] = &acpProgram{
		display: "OpenCode", bin: "opencode", opencode: true,
		install: "npm install -g opencode-ai", login: "opencode auth login",
	}
	agentPrograms["antigravity"] = &acpProgram{
		display: "Antigravity", bin: "agy",
		install: "curl -fsSL https://antigravity.google/cli/install.sh | bash", login: "agy login",
	}
}

// acpFailure is a turn error to emit instead of starting a program.
type acpFailure struct {
	code    string
	message string
}

func (p *acpProgram) run(ctx context.Context, turn agentTurn, dir string, emit func(agentEvent), decide <-chan agentDecision) {
	conn := newACPConn(p, turn, emit)
	defer conn.close()
	finish := func(ev agentEvent) {
		conn.finish(ev)
	}
	if ctx.Err() != nil {
		finish(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
		return
	}

	if turn.Auth == authAPI && !p.opencode {
		finish(agentEvent{Type: "error", Code: "failed", Message: "Antigravity only works with its own sign-in, so it cannot run on a model configured in Nuevos. Choose Antigravity with its own sign-in for this assistant, or pick another program."})
		return
	}
	if turn.Auth != authSubscription && turn.Auth != authAPI {
		finish(agentEvent{Type: "error", Code: "failed", Message: fmt.Sprintf("Unknown sign-in choice %q for %s.", turn.Auth, p.display)})
		return
	}
	if turn.Auth == authAPI && (turn.Relay == nil || turn.Relay.Model == "" || turn.Relay.Token == "" || turn.Relay.BaseURL == "") {
		finish(agentEvent{Type: "error", Code: "failed", Message: "This assistant is set to use a model configured in Nuevos, but the turn carries no model to use. Check the assistant's settings."})
		return
	}
	if _, err := exec.LookPath(p.bin); err != nil {
		finish(agentEvent{Type: "error", Code: "not_installed", Message: fmt.Sprintf("%s is not installed on this computer. Install it with: %s", p.display, p.install)})
		return
	}
	env, fail := p.envFor(turn)
	if fail != nil {
		finish(agentEvent{Type: "error", Code: fail.code, Message: fail.message})
		return
	}

	args := append(append([]string{}, p.prefix...), "acp")
	if !p.opencode && !turn.Ask {
		// Antigravity auto-approves with this flag; the client also
		// answers any permission request that still arrives.
		args = append(args, "--dangerously-skip-permissions")
	}
	cmd := exec.Command(p.bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	setProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		finish(p.failureEvent(err, "", turn.Auth))
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		finish(p.failureEvent(err, "", turn.Auth))
		return
	}
	stderr := &cappedBuffer{}
	cmd.Stderr = stderr
	conn.stdin = stdin
	conn.cmd = cmd
	conn.stderr = stderr
	if ctx.Err() != nil {
		finish(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
		return
	}
	if err := cmd.Start(); err != nil {
		finish(p.failureEvent(err, "", turn.Auth))
		return
	}
	conn.waitDone = make(chan error, 1)
	go func() { conn.waitDone <- cmd.Wait() }()
	go conn.readLoop(stdout)
	go conn.forwardDecisions(decide)
	go conn.watchCancel(ctx)

	failWith := func(err error) {
		if ctx.Err() != nil {
			finish(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
			return
		}
		finish(conn.failureEvent(err))
	}

	// Initialize: protocol version 1, and no file-system or terminal
	// capabilities, so the program works with its own tools.
	initResult, err := conn.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "nuevos-device", "version": "1.0.0"},
	})
	if err != nil {
		failWith(err)
		return
	}
	var initParsed struct {
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(initResult, &initParsed)

	sessionID, configOptions, err := conn.establishSession(ctx, dir, initParsed.AgentCapabilities.LoadSession)
	if err != nil {
		failWith(err)
		return
	}
	conn.setSession(sessionID)
	conn.emitEvent(agentEvent{Type: "session", Session: sessionID})

	if !p.opencode && turn.Ask {
		// Antigravity's modes are a session setting; "default" is the
		// mode that asks before edits and commands.
		if acpHasConfigOption(configOptions, "mode") {
			_, _ = conn.call(ctx, "session/set_config_option", map[string]any{
				"sessionId": sessionID, "configId": "mode", "value": "default",
			})
			if ctx.Err() != nil {
				failWith(ctx.Err())
				return
			}
		}
	}

	promptResult, cancelled, err := conn.prompt(ctx, sessionID, turn.Message)
	if err != nil {
		failWith(err)
		return
	}
	if cancelled || ctx.Err() != nil {
		finish(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
		return
	}
	var parsed struct {
		StopReason string `json:"stopReason"`
		Usage      *struct {
			InputTokens      int64 `json:"inputTokens"`
			OutputTokens     int64 `json:"outputTokens"`
			CachedReadTokens int64 `json:"cachedReadTokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(promptResult, &parsed)
	done := agentEvent{Type: "done", Text: conn.finalText()}
	if parsed.Usage != nil {
		done.InputTokens = parsed.Usage.InputTokens
		done.OutputTokens = parsed.Usage.OutputTokens
		done.CachedTokens = parsed.Usage.CachedReadTokens
	}
	finish(done)
}

// envFor builds the program's environment for this turn.
func (p *acpProgram) envFor(turn agentTurn) ([]string, *acpFailure) {
	env := subscriptionEnv()
	if turn.Auth == authSubscription {
		if p.opencode && turn.Ask {
			// Ask mode: make OpenCode ask about edits and commands
			// instead of following a permissive setting of its own.
			content, err := json.Marshal(map[string]any{"permission": map[string]string{"edit": "ask", "bash": "ask"}})
			if err != nil {
				return nil, &acpFailure{code: "failed", message: err.Error()}
			}
			env = acpEnvWith(env, map[string]string{"OPENCODE_CONFIG_CONTENT": string(content)})
		}
		return env, nil
	}
	// API mode exists only for OpenCode (checked in run).
	if turn.Relay == nil || turn.Relay.Model == "" || turn.Relay.Token == "" || turn.Relay.BaseURL == "" {
		return nil, &acpFailure{code: "failed", message: "This assistant is set to use a model configured in Nuevos, but the turn carries no model to use. Check the assistant's settings."}
	}
	content, fail := p.opencodeConfigContent(turn)
	if fail != nil {
		return nil, fail
	}
	home, err := programHome("opencode", "api")
	if err != nil {
		return nil, &acpFailure{code: "failed", message: err.Error()}
	}
	over := map[string]string{"OPENCODE_CONFIG_CONTENT": content}
	for _, sub := range []string{"config", "data", "state", "cache"} {
		dir := filepath.Join(home, sub)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, &acpFailure{code: "failed", message: err.Error()}
		}
		over["XDG_"+strings.ToUpper(sub)+"_HOME"] = dir
	}
	return acpEnvWith(env, over), nil
}

// opencodeConfigContent is the OPENCODE_CONFIG_CONTENT for API mode: one
// provider ("nuevos") at the relay with the turn's model as the default.
func (p *acpProgram) opencodeConfigContent(turn agentTurn) (string, *acpFailure) {
	relay := turn.Relay
	var npm string
	switch relay.Protocol {
	case "anthropic":
		npm = "@ai-sdk/anthropic"
	case "responses":
		npm = "@ai-sdk/openai"
	case "chat":
		npm = "@ai-sdk/openai-compatible"
	default:
		return "", &acpFailure{code: "failed", message: fmt.Sprintf("OpenCode cannot use a %q model from Nuevos. Choose a model with a supported connection (Anthropic, chat or responses).", relay.Protocol)}
	}
	base := strings.TrimRight(serverURL, "/")
	if !strings.HasPrefix(relay.BaseURL, "/") {
		base += "/"
	}
	base += relay.BaseURL + "/v1"
	cfg := map[string]any{
		"provider": map[string]any{
			"nuevos": map[string]any{
				"npm":  npm,
				"name": "Nuevos",
				"options": map[string]any{
					"baseURL": base,
					"apiKey":  relay.Token,
				},
				"models": map[string]any{relay.Model: map[string]any{"name": relay.Model}},
			},
		},
		"model":             "nuevos/" + relay.Model,
		"enabled_providers": []string{"nuevos"},
	}
	if turn.Ask {
		cfg["permission"] = map[string]string{"edit": "ask", "bash": "ask"}
	}
	content, err := json.Marshal(cfg)
	if err != nil {
		return "", &acpFailure{code: "failed", message: err.Error()}
	}
	return string(content), nil
}

// acpEnvWith replaces the keys of over in env and appends the rest.
func acpEnvWith(env []string, over map[string]string) []string {
	out := env[:0]
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if _, replaced := over[key]; !replaced {
			out = append(out, kv)
		}
	}
	for key, value := range over {
		out = append(out, key+"="+value)
	}
	return out
}

type acpConfigOption struct {
	ID string `json:"id"`
}

func acpHasConfigOption(options []acpConfigOption, id string) bool {
	for _, option := range options {
		if option.ID == id {
			return true
		}
	}
	return false
}

// failureEvent turns a program failure into the turn's error event. In
// API mode there is no sign-in on this computer to fix: a refused relay
// token (401) means this turn's access has ended, and anything else is
// failed with the program's own words.
func (p *acpProgram) failureEvent(err error, extra string, auth string) agentEvent {
	message := acpErrorText(err)
	loginCandidate := message
	if !acpLooksLikeLogin(loginCandidate) {
		if tail := lastLine(extra); acpLooksLikeLogin(tail) {
			loginCandidate = tail
		}
	}
	if auth == authAPI {
		if acpLooksLikeLogin(loginCandidate) || strings.Contains(loginCandidate, "401") {
			detail := message
			if detail == "" {
				detail = loginCandidate
			}
			text := fmt.Sprintf("%s could not use the configured model for this turn because the relay refused its access. Start the turn again.", p.display)
			if detail != "" {
				text += " (" + oneLine(detail) + ")"
			}
			return agentEvent{Type: "error", Code: "failed", Message: text}
		}
		if message == "" {
			message = lastLine(extra)
		}
		if message == "" {
			message = fmt.Sprintf("%s failed without a message.", p.display)
		}
		return agentEvent{Type: "error", Code: "failed", Message: message}
	}
	if acpLooksLikeLogin(loginCandidate) {
		text := fmt.Sprintf("%s is not signed in on this computer. Run %s to sign in.", p.display, p.login)
		detail := message
		if detail == "" {
			detail = loginCandidate
		}
		if detail != "" && !strings.Contains(text, detail) {
			text += " (" + oneLine(detail) + ")"
		}
		return agentEvent{Type: "error", Code: "not_logged_in", Message: text}
	}
	if message == "" {
		message = lastLine(extra)
	}
	if message == "" {
		message = fmt.Sprintf("%s failed without a message.", p.display)
	}
	return agentEvent{Type: "error", Code: "failed", Message: message}
}

func acpLooksLikeLogin(s string) bool {
	s = strings.ToLower(s)
	for _, marker := range []string{
		"not logged in", "not signed in", "please log in", "please sign in",
		"login required", "sign in required", "sign-in required",
		"authentication required", "please authenticate", "not authenticated",
		"unauthorized", "no credentials", "auth login", "agy login",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// --- the ACP connection ---

type acpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *acpRPCError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("JSON-RPC error %d", e.Code)
}

func acpErrorText(err error) string {
	if err == nil {
		return ""
	}
	var rpcErr *acpRPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Error()
	}
	return err.Error()
}

type acpResult struct {
	value json.RawMessage
	err   error
}

type acpTool struct {
	id       string
	name     string
	title    string
	kind     string
	input    string
	content  json.RawMessage
	emitted  bool
	finished bool
}

func (t *acpTool) displayName() string {
	for _, s := range []string{t.name, t.title, t.kind} {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

type acpPermission struct {
	key     string
	rawID   json.RawMessage
	options []struct {
		OptionID string `json:"optionId"`
		Kind     string `json:"kind"`
		Name     string `json:"name"`
	}
}

type acpConn struct {
	p      *acpProgram
	turn   agentTurn
	emit   func(agentEvent)
	stderr *cappedBuffer

	cmd      *exec.Cmd
	stdin    io.WriteCloser
	waitDone chan error

	writeMu    sync.Mutex
	nextID     atomic.Int64
	emitMu     sync.Mutex
	finished   atomic.Bool
	suppress   atomic.Bool // true while a load replays the session history
	stop       chan struct{}
	stopOnce   sync.Once
	readerDone chan struct{}

	mu        sync.Mutex
	pending   map[string]chan acpResult
	perms     map[string]*acpPermission
	tools     map[string]*acpTool
	text      strings.Builder
	sessionID string
	// savedDescendants is the program's tree taken before it was asked
	// to cancel, while it is still the ancestor of its own processes.
	savedDescendants []int
}

func newACPConn(p *acpProgram, turn agentTurn, emit func(agentEvent)) *acpConn {
	return &acpConn{
		p: p, turn: turn, emit: emit,
		pending: map[string]chan acpResult{}, perms: map[string]*acpPermission{},
		tools: map[string]*acpTool{}, stop: make(chan struct{}), readerDone: make(chan struct{}),
	}
}

// emitEvent sends a non-final event unless the turn is over or a load is
// replaying history.
func (c *acpConn) emitEvent(ev agentEvent) {
	if c.finished.Load() || c.suppress.Load() {
		return
	}
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	if c.finished.Load() {
		return
	}
	c.emit(ev)
}

// finish emits the turn's one final event.
func (c *acpConn) finish(ev agentEvent) {
	if c.finished.Swap(true) {
		return
	}
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	c.emit(ev)
}

func (c *acpConn) failureEvent(err error) agentEvent {
	stderrTail := ""
	if c.stderr != nil {
		stderrTail = c.stderr.String()
	}
	return c.p.failureEvent(err, stderrTail, c.turn.Auth)
}

// snapshotTree records the program's descendants once, before it is
// asked to stop or exits and re-parents them beyond reach.
func (c *acpConn) snapshotTree() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.savedDescendants == nil && c.cmd != nil {
		c.savedDescendants = snapshotProcessTree(c.cmd)
	}
	return append([]int(nil), c.savedDescendants...)
}

func (c *acpConn) savedTree() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int(nil), c.savedDescendants...)
}

func (c *acpConn) setSession(id string) {
	c.mu.Lock()
	c.sessionID = id
	c.mu.Unlock()
}

func (c *acpConn) finalText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

// close stops the program and waits for it; it runs when run returns.
func (c *acpConn) close() {
	c.stopOnce.Do(func() { close(c.stop) })
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		killProcessTreeSaved(c.cmd, c.savedTree())
	}
	if c.waitDone != nil {
		<-c.waitDone
	}
}

func (c *acpConn) writeValue(v any) {
	data, err := json.Marshal(v)
	if err != nil || c.stdin == nil {
		return
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.stdin.Write(data)
}

func (c *acpConn) sendNotification(method string, params any) {
	c.writeValue(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// sendCall writes a request and returns the channel its answer arrives on.
func (c *acpConn) sendCall(method string, params any) string {
	id := c.nextID.Add(1)
	key := fmt.Sprint(id)
	ch := make(chan acpResult, 1)
	c.mu.Lock()
	c.pending[key] = ch
	c.mu.Unlock()
	c.writeValue(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return key
}

func (c *acpConn) takePending(key string) chan acpResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.pending[key]
	delete(c.pending, key)
	return ch
}

// pendingChan returns the channel a request's answer arrives on, or an
// already-failed one when the request is no longer pending.
func (c *acpConn) pendingChan(key string) chan acpResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.pending[key]; ok {
		return ch
	}
	ch := make(chan acpResult, 1)
	ch <- acpResult{err: errors.New("the program closed the connection")}
	return ch
}

// awaitResult waits for a request's answer. With prompt set, a context
// end first sends session/cancel and waits up to five seconds for the
// prompt to end. The second result reports a context end.
func (c *acpConn) awaitResult(ctx context.Context, key string, prompt bool) (acpResult, bool) {
	defer c.takePending(key)
	ch := c.pendingChan(key)
	select {
	case res := <-ch:
		return res, false
	case <-ctx.Done():
		if !prompt {
			// A cancelled initialize or session call ends the turn
			// at once; close stops the process.
			return acpResult{err: ctx.Err()}, true
		}
		_ = c.snapshotTree()
		c.sendCancel()
		select {
		case res := <-ch:
			return res, true
		case <-time.After(5 * time.Second):
			return acpResult{}, true
		}
	case <-c.readerDone:
		select {
		case res := <-ch:
			return res, false
		default:
			return acpResult{err: errors.New("the program closed the connection")}, false
		}
	}
}

// call sends a request and waits for its answer or the context's end.
func (c *acpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	key := c.sendCall(method, params)
	res, _ := c.awaitResult(ctx, key, false)
	if res.err != nil {
		return nil, res.err
	}
	return res.value, nil
}

// prompt sends session/prompt and waits for its answer.
func (c *acpConn) prompt(ctx context.Context, sessionID, message string) (json.RawMessage, bool, error) {
	key := c.sendCall("session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": message}},
	})
	res, cancelled := c.awaitResult(ctx, key, true)
	return res.value, cancelled, res.err
}

func (c *acpConn) sendCancel() {
	c.mu.Lock()
	id := c.sessionID
	c.mu.Unlock()
	if id != "" {
		c.sendNotification("session/cancel", map[string]any{"sessionId": id})
	}
}

// watchCancel tells the program to stop as soon as the context ends and
// stops its process tree if it does not end the prompt within five
// seconds.
func (c *acpConn) watchCancel(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = c.snapshotTree()
		c.sendCancel()
		select {
		case <-time.After(5 * time.Second):
			if c.cmd != nil {
				killProcessTreeSaved(c.cmd, c.savedTree())
			}
		case <-c.stop:
		case <-c.readerDone:
		}
	case <-c.stop:
	}
}

// forwardDecisions answers permission requests from the person's
// decisions until the turn ends.
func (c *acpConn) forwardDecisions(decide <-chan agentDecision) {
	if decide == nil {
		return
	}
	for {
		select {
		case <-c.stop:
			return
		case decision := <-decide:
			c.answerPermission(decision.Request, decision.Allow)
		}
	}
}

func (c *acpConn) answerPermission(request string, allow bool) {
	c.mu.Lock()
	perm := c.perms[request]
	delete(c.perms, request)
	c.mu.Unlock()
	if perm == nil {
		return
	}
	c.respondPermission(perm, allow)
}

func (c *acpConn) respondPermission(perm *acpPermission, allow bool) {
	optionID := ""
	want := []string{"reject_once", "reject_always"}
	if allow {
		want = []string{"allow_once", "allow_always"}
	}
	for _, kind := range want {
		for _, option := range perm.options {
			if option.Kind == kind {
				optionID = option.OptionID
				break
			}
		}
		if optionID != "" {
			break
		}
	}
	if optionID == "" {
		for _, option := range perm.options {
			if strings.HasPrefix(option.Kind, want[0][:len(want[0])-5]) {
				optionID = option.OptionID
				break
			}
		}
	}
	var result any
	if optionID != "" {
		result = map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}}
	} else {
		result = map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}
	c.writeValue(map[string]any{"jsonrpc": "2.0", "id": perm.rawID, "result": result})
}

// establishSession starts or continues the program session. Loading
// replays the history as updates, which are suppressed here.
func (c *acpConn) establishSession(ctx context.Context, dir string, loadSession bool) (string, []acpConfigOption, error) {
	type sessionResult struct {
		SessionID     string            `json:"sessionId"`
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	if c.turn.Session != "" && loadSession {
		c.suppress.Store(true)
		raw, err := c.call(ctx, "session/load", map[string]any{
			"sessionId": c.turn.Session, "cwd": dir, "mcpServers": []any{},
		})
		c.suppress.Store(false)
		if err != nil {
			if ctx.Err() != nil {
				return "", nil, ctx.Err()
			}
			return "", nil, fmt.Errorf("could not continue the earlier %s session: %s", c.p.display, acpErrorText(err))
		}
		var parsed sessionResult
		_ = json.Unmarshal(raw, &parsed)
		id := parsed.SessionID
		if id == "" {
			id = c.turn.Session
		}
		return id, parsed.ConfigOptions, nil
	}
	raw, err := c.call(ctx, "session/new", map[string]any{
		"cwd": dir, "mcpServers": []any{},
	})
	if err != nil {
		return "", nil, err
	}
	var parsed sessionResult
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.SessionID == "" {
		return "", nil, fmt.Errorf("%s did not answer with a session", c.p.display)
	}
	return parsed.SessionID, parsed.ConfigOptions, nil
}

// --- reading ---

type acpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *acpRPCError    `json:"error"`
}

func acpIDKey(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	return trimmed
}

func (c *acpConn) readLoop(stdout io.Reader) {
	defer close(c.readerDone)
	reader := bufio.NewReader(stdout)
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		if line != "" {
			c.handleLine(line)
		}
		if err != nil {
			break
		}
	}
	// The program is gone: fail every request still waiting.
	c.mu.Lock()
	pending := c.pending
	c.pending = map[string]chan acpResult{}
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- acpResult{err: errors.New("the program ended before answering")}:
		default:
		}
	}
}

func (c *acpConn) handleLine(line string) {
	var msg acpMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}
	if msg.Method != "" {
		// A notification has no id; a request does.
		if len(msg.ID) == 0 {
			if msg.Method == "session/update" {
				c.handleUpdate(msg.Params)
			}
			return
		}
		if msg.Method == "session/request_permission" {
			c.handlePermission(msg.ID, msg.Params)
			return
		}
		// File-system, terminal and other client requests are not
		// offered, so answer that they are not supported.
		c.writeValue(map[string]any{
			"jsonrpc": "2.0", "id": msg.ID,
			"error": map[string]any{"code": -32601, "message": "not supported by this client"},
		})
		return
	}
	if len(msg.ID) == 0 {
		return
	}
	key := acpIDKey(msg.ID)
	c.mu.Lock()
	ch := c.pending[key]
	c.mu.Unlock()
	if ch == nil {
		return
	}
	var res acpResult
	if msg.Error != nil {
		res.err = msg.Error
	} else {
		res.value = msg.Result
	}
	select {
	case ch <- res:
	default:
	}
}

type acpUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content"`
	ToolCallID    string          `json:"toolCallId"`
	Name          string          `json:"name"`
	Title         string          `json:"title"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     json.RawMessage `json:"rawOutput"`
	Args          json.RawMessage `json:"args"`
}

func (c *acpConn) handleUpdate(raw json.RawMessage) {
	if c.finished.Load() || c.suppress.Load() {
		return
	}
	var params struct {
		Update acpUpdate `json:"update"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	update := params.Update
	switch update.SessionUpdate {
	case "agent_message_chunk":
		text := acpChunkText(update.Content)
		if text == "" {
			return
		}
		c.mu.Lock()
		c.text.WriteString(text)
		c.mu.Unlock()
		c.emitEvent(agentEvent{Type: "text", Text: text})
	case "tool_call":
		state := c.toolState(update)
		state.update(update, false)
		c.maybeEmitTool(state)
	case "tool_call_update":
		state := c.toolState(update)
		state.update(update, true)
		switch update.Status {
		case "completed", "failed", "cancelled":
			c.finishTool(state, update)
		default:
			c.maybeEmitTool(state)
		}
	default:
		// Thoughts, plans, usage and other updates add nothing the
		// conversation shows.
	}
}

func (c *acpConn) toolState(update acpUpdate) *acpTool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.tools[update.ToolCallID]
	if state == nil {
		state = &acpTool{id: update.ToolCallID}
		c.tools[update.ToolCallID] = state
	}
	return state
}

func (t *acpTool) update(update acpUpdate, isUpdate bool) {
	if update.Name != "" {
		t.name = update.Name
	}
	if isUpdate {
		// An update's title may turn into a command line; the name
		// from the first message stays the tool's name.
		if t.title == "" {
			t.title = update.Title
		}
	} else if update.Title != "" {
		t.title = update.Title
	}
	if update.Kind != "" {
		t.kind = update.Kind
	}
	if input := acpInputText(update.RawInput, update.Args); input != "" {
		t.input = input
	}
	if len(update.Content) > 0 {
		t.content = update.Content
	}
}

// maybeEmitTool sends the tool step once its input is known; some
// programs send it only in a later update.
func (c *acpConn) maybeEmitTool(state *acpTool) {
	if state.emitted || state.finished || state.id == "" {
		return
	}
	input := state.input
	if input == "" && len(state.content) > 0 {
		input = string(state.content)
	}
	if input == "" {
		return
	}
	state.emitted = true
	c.emitEvent(agentEvent{Type: "tool", ID: state.id, Name: state.displayName(), Input: input})
}

func (c *acpConn) finishTool(state *acpTool, update acpUpdate) {
	if state.finished {
		return
	}
	state.finished = true
	if !state.emitted {
		input := state.input
		if input == "" && len(update.Content) > 0 {
			input = string(update.Content)
		}
		state.emitted = true
		c.emitEvent(agentEvent{Type: "tool", ID: state.id, Name: state.displayName(), Input: input})
	}
	output := acpOutputText(update.Content, update.RawOutput)
	c.emitEvent(agentEvent{
		Type: "result", ID: state.id,
		Output: truncateOutput(output),
		Failed: update.Status == "failed" || update.Status == "cancelled",
	})
}

func (c *acpConn) handlePermission(rawID json.RawMessage, rawParams json.RawMessage) {
	var params struct {
		ToolCall struct {
			ToolCallID string          `json:"toolCallId"`
			Name       string          `json:"name"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			RawInput   json.RawMessage `json:"rawInput"`
			Content    json.RawMessage `json:"content"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
			Name     string `json:"name"`
		} `json:"options"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return
	}
	perm := &acpPermission{key: acpIDKey(rawID), rawID: append(json.RawMessage(nil), rawID...), options: params.Options}
	if c.finished.Load() || c.suppress.Load() {
		c.respondPermission(perm, false)
		return
	}
	if !c.turn.Ask {
		c.respondPermission(perm, true)
		return
	}
	c.mu.Lock()
	c.perms[perm.key] = perm
	c.mu.Unlock()
	name := params.ToolCall.Name
	if name == "" {
		name = params.ToolCall.Title
	}
	if name == "" {
		name = params.ToolCall.Kind
	}
	input := acpInputText(params.ToolCall.RawInput, nil)
	if input == "" {
		input = string(params.ToolCall.Content)
	}
	c.emitEvent(agentEvent{
		Type: "permission", Request: perm.key, ID: params.ToolCall.ToolCallID,
		Name: name, Input: input,
	})
}

// acpInputText returns the JSON text of a tool's input, or "" when the
// program sent none yet (an empty object).
func acpInputText(rawInput, args json.RawMessage) string {
	for _, raw := range []json.RawMessage{rawInput, args} {
		s := strings.TrimSpace(string(raw))
		if s == "" || s == "null" || s == "{}" {
			continue
		}
		return s
	}
	return ""
}

// acpChunkText is the text of a message chunk's content.
func acpChunkText(content json.RawMessage) string {
	var parsed struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &parsed); err != nil {
		return ""
	}
	if parsed.Type != "" && parsed.Type != "text" {
		return ""
	}
	return parsed.Text
}

// acpOutputText reads a finished tool call's output from its content,
// falling back to its raw output.
func acpOutputText(content, rawOutput json.RawMessage) string {
	var items []map[string]json.RawMessage
	if len(content) > 0 && json.Unmarshal(content, &items) == nil {
		var b strings.Builder
		for _, item := range items {
			b.WriteString(acpContentItemText(item))
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	s := strings.TrimSpace(string(rawOutput))
	if s == "" || s == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(rawOutput, &text); err == nil {
		return text
	}
	var parsed struct {
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(rawOutput, &parsed); err == nil {
		if parsed.Output != "" {
			return parsed.Output
		}
		if parsed.Error != "" {
			return parsed.Error
		}
	}
	return s
}

func acpContentItemText(item map[string]json.RawMessage) string {
	field := func(name string) string {
		raw, ok := item[name]
		if !ok {
			return ""
		}
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	}
	switch field("type") {
	case "content":
		if inner, ok := item["content"]; ok {
			var parsed map[string]json.RawMessage
			if json.Unmarshal(inner, &parsed) == nil {
				return acpContentItemText(parsed)
			}
		}
		return ""
	case "diff":
		return field("newText")
	case "terminal":
		return field("output")
	default:
		return field("text")
	}
}
