package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	codexInstallHint = "npm install -g @openai/codex"
	codexLoginHint   = "codex login"
)

func init() {
	agentPrograms["codex"] = codexProgram{}
}

// codexProgram drives `codex app-server` over JSON-RPC on stdio.
type codexProgram struct{}

func (codexProgram) run(ctx context.Context, turn agentTurn, dir string, emit func(agentEvent), decide <-chan agentDecision) {
	finish := func(ev agentEvent) { emit(ev) }
	if ctx.Err() != nil {
		finish(codexCancelled())
		return
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		finish(agentEvent{Type: "error", Code: "bad_dir", Message: fmt.Sprintf("The working directory does not exist or is not a directory: %s", dir)})
		return
	}
	path, err := exec.LookPath("codex")
	if err != nil {
		finish(agentEvent{Type: "error", Code: "not_installed", Message: "Codex is not installed or not on PATH. Install it with: " + codexInstallHint})
		return
	}
	env, err := codexEnv(turn)
	if err != nil {
		finish(agentEvent{Type: "error", Code: "failed", Message: err.Error()})
		return
	}
	if turn.Auth != authAPI {
		if msg, ok := codexCheckLogin(ctx, path, dir, env); !ok {
			if ctx.Err() != nil {
				finish(codexCancelled())
			} else {
				finish(agentEvent{Type: "error", Code: "not_logged_in", Message: msg})
			}
			return
		}
	}

	cmd := exec.Command(path, "app-server")
	cmd.Dir = dir
	cmd.Env = env
	setProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		finish(agentEvent{Type: "error", Code: "failed", Message: "Could not open Codex input: " + err.Error()})
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		finish(agentEvent{Type: "error", Code: "failed", Message: "Could not open Codex output: " + err.Error()})
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		finish(agentEvent{Type: "error", Code: "failed", Message: "Could not read Codex errors: " + err.Error()})
		return
	}
	if ctx.Err() != nil {
		finish(codexCancelled())
		return
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			finish(codexCancelled())
		} else {
			finish(agentEvent{Type: "error", Code: "failed", Message: "Could not start Codex: " + err.Error()})
		}
		return
	}

	var errTail codexTail
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(&errTail, stderr)
	}()
	lines := make(chan []byte, 16)
	go readCodexLines(stdout, lines)

	sess := newCodexSession(turn, dir, emit, func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		_, err = stdin.Write(b)
		return err
	})
	// savedDescendants is taken before turn/interrupt below, while Codex
	// is still the ancestor of a command in its own session; after it
	// exits those processes are re-parented beyond reach.
	var savedDescendants []int
	stop := func() {
		killProcessTreeSaved(cmd, savedDescendants)
		_ = stdin.Close()
		_ = cmd.Wait()
		// Drain leftover output so the reader goroutine can finish.
		go func() {
			for range lines {
			}
		}()
	}
	if err := sess.start(); err != nil {
		stop()
		finish(agentEvent{Type: "error", Code: "failed", Message: "Could not talk to Codex: " + err.Error()})
		return
	}

	doneCh := ctx.Done()
	var cancelTimer <-chan time.Time
	cancelling := false
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				waitErr := cmd.Wait()
				if cancelling || ctx.Err() != nil {
					killProcessTreeSaved(cmd, savedDescendants)
					finish(codexCancelled())
					return
				}
				select {
				case <-stderrDone:
				case <-time.After(200 * time.Millisecond):
				}
				finish(*sess.failureEvent(sess.unexpectedExitMessage(errTail.String(), waitErr)))
				return
			}
			if cancelling {
				continue
			}
			if final := sess.handleLine(line); final != nil {
				stop()
				finish(*final)
				return
			}
		case dec, ok := <-decide:
			if !ok {
				decide = nil
				continue
			}
			if !cancelling {
				sess.answer(dec)
			}
		case <-doneCh:
			doneCh = nil
			cancelling = true
			savedDescendants = snapshotProcessTree(cmd)
			_ = sess.interrupt()
			cancelTimer = time.After(time.Second)
		case <-cancelTimer:
			stop()
			finish(codexCancelled())
			return
		}
	}
}

func codexCancelled() agentEvent {
	return agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."}
}

// codexCheckLogin asks the CLI whether its own sign-in is usable, before
// starting a turn that would otherwise retry model requests without one.
func codexCheckLogin(ctx context.Context, path, dir string, env []string) (string, bool) {
	cmd := exec.CommandContext(ctx, path, "login", "status")
	cmd.Dir = dir
	cmd.Env = env
	if _, err := cmd.CombinedOutput(); err == nil {
		return "", true
	}
	if ctx.Err() != nil {
		return "", false
	}
	return "Codex is not signed in. Sign in with: " + codexLoginHint, false
}

// codexEnv builds the program's environment: the client's own login for a
// subscription, or an isolated home pointing at the relay for API mode.
func codexEnv(turn agentTurn) ([]string, error) {
	env := subscriptionEnv()
	if turn.Auth != authAPI {
		return env, nil
	}
	if turn.Relay == nil {
		return nil, errors.New("Codex API mode needs a relay")
	}
	home, err := programHome("codex", "api")
	if err != nil {
		return nil, fmt.Errorf("could not prepare the Codex configuration folder: %w", err)
	}
	config := filepath.Join(home, "config.toml")
	if err := os.WriteFile(config, []byte(codexConfigToml(turn.Relay)), 0o600); err != nil {
		return nil, fmt.Errorf("could not write the Codex configuration: %w", err)
	}
	env = setEnvVar(env, "CODEX_HOME", home)
	env = setEnvVar(env, "NUEVOS_RELAY_TOKEN", turn.Relay.Token)
	return env, nil
}

func setEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+value)
}

func codexConfigToml(relay *agentRelay) string {
	baseURL := strings.TrimRight(serverURL, "/") + relay.BaseURL + "/v1"
	// The model goes with each thread, so turns of different agents can share
	// this file at the same time.
	return "model_provider = \"nuevos\"\n\n" +
		"[model_providers.nuevos]\n" +
		"name = \"nuevos\"\n" +
		"base_url = " + strconv.Quote(baseURL) + "\n" +
		"env_key = \"NUEVOS_RELAY_TOKEN\"\n" +
		"wire_api = \"responses\"\n" +
		"requires_openai_auth = false\n"
}

// codexTail keeps the last bytes a program wrote to stderr.
type codexTail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *codexTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 8192 {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-8192:]...)
	}
	return len(p), nil
}

func (t *codexTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func readCodexLines(r io.Reader, out chan<- []byte) {
	defer close(out)
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			out <- line
		}
		if err != nil {
			return
		}
	}
}

type codexMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *codexRPCError  `json:"error,omitempty"`
}

type codexRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type codexUsage struct {
	input  int64
	cached int64
	output int64
}

// codexSession holds one turn's JSON-RPC state, separate from the process so
// recorded sessions can be replayed in tests.
type codexSession struct {
	turn   agentTurn
	dir    string
	emit   func(agentEvent)
	send   func(any) error
	thread string
	turnID string
	// pending maps a permission request to the JSON-RPC id to answer.
	pending map[string]json.RawMessage
	// inputs remembers each tool call's arguments for its approval request.
	inputs       map[string]string
	finalMessage string
	anyMessage   string
	usage        codexUsage
	lastError    string
}

func newCodexSession(turn agentTurn, dir string, emit func(agentEvent), send func(any) error) *codexSession {
	return &codexSession{
		turn:    turn,
		dir:     dir,
		emit:    emit,
		send:    send,
		pending: map[string]json.RawMessage{},
		inputs:  map[string]string{},
	}
}

func (s *codexSession) start() error {
	return s.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"clientInfo": map[string]string{"name": "nuevos-device", "version": "0.1.0"},
		},
	})
}

func (s *codexSession) handleLine(line []byte) *agentEvent {
	var msg codexMessage
	if json.Unmarshal(line, &msg) != nil {
		return nil
	}
	hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
	if msg.Method == "" {
		if !hasID {
			return nil
		}
		var id int
		if json.Unmarshal(msg.ID, &id) != nil {
			return nil
		}
		return s.handleResponse(id, msg)
	}
	if hasID {
		s.handleRequest(msg)
		return nil
	}
	return s.handleNotification(msg)
}

func (s *codexSession) handleResponse(id int, msg codexMessage) *agentEvent {
	if msg.Error != nil {
		return s.failureEvent(msg.Error.Message)
	}
	switch id {
	case 1:
		_ = s.send(map[string]any{"jsonrpc": "2.0", "method": "initialized"})
		params := map[string]any{
			"cwd":            s.dir,
			"approvalPolicy": codexApprovalPolicy(s.turn.Ask),
			"sandbox":        "workspace-write",
		}
		if s.turn.Auth == authAPI && s.turn.Relay != nil {
			params["model"] = s.turn.Relay.Model
		}
		method := "thread/start"
		if s.turn.Session != "" {
			method = "thread/resume"
			params["threadId"] = s.turn.Session
		}
		if err := s.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": method, "params": params}); err != nil {
			return s.failureEvent("Could not start the Codex thread: " + err.Error())
		}
	case 2:
		var res struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		if err := json.Unmarshal(msg.Result, &res); err != nil || res.Thread.ID == "" {
			return s.failureEvent("Codex did not return a thread id.")
		}
		s.thread = res.Thread.ID
		s.emit(agentEvent{Type: "session", Session: s.thread})
		if err := s.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "turn/start",
			"params": map[string]any{
				"threadId": s.thread,
				"input":    []map[string]string{{"type": "text", "text": s.turn.Message}},
			},
		}); err != nil {
			return s.failureEvent("Could not start the Codex turn: " + err.Error())
		}
	case 3:
		var res struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Result, &res) == nil && res.Turn.ID != "" {
			s.turnID = res.Turn.ID
		}
	}
	return nil
}

func codexApprovalPolicy(ask bool) string {
	if ask {
		return "untrusted"
	}
	return "never"
}

func (s *codexSession) handleRequest(msg codexMessage) {
	key := codexRequestKey(msg.ID)
	switch msg.Method {
	case "item/commandExecution/requestApproval":
		var p struct {
			ItemID  string `json:"itemId"`
			Command string `json:"command"`
			Cwd     string `json:"cwd"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			s.replyError(msg.ID, -32602, "invalid params")
			return
		}
		input := s.inputs[p.ItemID]
		if input == "" {
			input = codexJSONText(codexCommandInput{Command: p.Command, Cwd: p.Cwd})
		}
		s.permission(msg, key, p.ItemID, "shell", input)
	case "item/fileChange/requestApproval":
		var p struct {
			ItemID string `json:"itemId"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			s.replyError(msg.ID, -32602, "invalid params")
			return
		}
		input := s.inputs[p.ItemID]
		if input == "" {
			input = "{}"
		}
		s.permission(msg, key, p.ItemID, "apply_patch", input)
	default:
		s.replyError(msg.ID, -32601, "method not supported")
	}
}

func (s *codexSession) permission(msg codexMessage, key, id, name, input string) {
	if !s.turn.Ask {
		s.replyResult(msg.ID, map[string]string{"decision": "accept"})
		return
	}
	s.pending[key] = append(json.RawMessage(nil), msg.ID...)
	s.emit(agentEvent{Type: "permission", ID: id, Name: name, Input: input, Request: key})
}

func (s *codexSession) answer(dec agentDecision) {
	id, ok := s.pending[dec.Request]
	if !ok {
		return
	}
	delete(s.pending, dec.Request)
	decision := "decline"
	if dec.Allow {
		decision = "accept"
	}
	s.replyResult(id, map[string]string{"decision": decision})
}

func (s *codexSession) interrupt() error {
	if s.thread == "" || s.turnID == "" {
		return nil
	}
	return s.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "turn/interrupt",
		"params": map[string]string{
			"threadId": s.thread,
			"turnId":   s.turnID,
		},
	})
}

func (s *codexSession) replyResult(id json.RawMessage, result any) {
	_ = s.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(append([]byte(nil), id...)),
		"result":  result,
	})
}

func (s *codexSession) replyError(id json.RawMessage, code int, message string) {
	_ = s.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(append([]byte(nil), id...)),
		"error":   map[string]any{"code": code, "message": message},
	})
}

func codexRequestKey(id json.RawMessage) string {
	var str string
	if json.Unmarshal(id, &str) == nil {
		return str
	}
	return string(id)
}

func (s *codexSession) failureEvent(message string) *agentEvent {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Codex failed to complete the turn."
	}
	if s.turn.Auth == authAPI && (isCodexLoginError(message) || strings.Contains(message, "401")) {
		// A 401 here refuses the relay token, not a sign-in on this
		// computer; say the turn's access ended and keep Codex's words.
		ev := agentEvent{Type: "error", Code: "failed",
			Message: "Codex could not use the configured model for this turn because the relay refused its access. Start the turn again. (" + message + ")"}
		return &ev
	}
	if s.turn.Auth != authAPI && isCodexLoginError(message) {
		ev := agentEvent{Type: "error", Code: "not_logged_in", Message: message + ". Sign in with: " + codexLoginHint}
		return &ev
	}
	ev := agentEvent{Type: "error", Code: "failed", Message: message}
	return &ev
}

func isCodexLoginError(message string) bool {
	m := strings.ToLower(message)
	for _, needle := range []string{"not logged in", "missing bearer", "401 unauthorized", "login required", "not authenticated", "please log in"} {
		if strings.Contains(m, needle) {
			return true
		}
	}
	return false
}

func (s *codexSession) unexpectedExitMessage(stderr string, waitErr error) string {
	if s.lastError != "" {
		return s.lastError
	}
	if line := lastCodexLine(stderr); line != "" {
		return line
	}
	if waitErr != nil {
		return "Codex stopped unexpectedly: " + waitErr.Error()
	}
	return "Codex stopped before the turn finished."
}

func lastCodexLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(stripANSI(lines[i]))
		if line != "" {
			if len(line) > 500 {
				line = line[:500]
			}
			return line
		}
	}
	return ""
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
			if i < len(s) {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

type codexItem struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	Phase            string          `json:"phase"`
	Text             string          `json:"text"`
	Command          string          `json:"command"`
	Cwd              string          `json:"cwd"`
	Status           string          `json:"status"`
	ExitCode         *int            `json:"exitCode"`
	AggregatedOutput *string         `json:"aggregatedOutput"`
	Changes          json.RawMessage `json:"changes"`
	Arguments        json.RawMessage `json:"arguments"`
	Tool             string          `json:"tool"`
	Server           string          `json:"server"`
	Result           *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	ContentItems json.RawMessage `json:"contentItems"`
	Success      *bool           `json:"success"`
}

type codexCommandInput struct {
	Command string `json:"command"`
	Cwd     string `json:"cwd,omitempty"`
}

func codexJSONText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func codexPatchInput(changes json.RawMessage) string {
	if len(changes) == 0 {
		return "{}"
	}
	return codexJSONText(struct {
		Changes json.RawMessage `json:"changes"`
	}{Changes: changes})
}

func (s *codexSession) emitToolStart(it codexItem) {
	switch it.Type {
	case "commandExecution":
		input := codexJSONText(codexCommandInput{Command: it.Command, Cwd: it.Cwd})
		s.inputs[it.ID] = input
		s.emit(agentEvent{Type: "tool", ID: it.ID, Name: "shell", Input: input})
	case "fileChange":
		input := codexPatchInput(it.Changes)
		s.inputs[it.ID] = input
		s.emit(agentEvent{Type: "tool", ID: it.ID, Name: "apply_patch", Input: input})
	case "mcpToolCall", "dynamicToolCall":
		input := "{}"
		if len(it.Arguments) > 0 {
			input = string(it.Arguments)
		}
		s.inputs[it.ID] = input
		s.emit(agentEvent{Type: "tool", ID: it.ID, Name: it.Tool, Input: input})
	}
}

func (s *codexSession) emitToolResult(it codexItem) {
	var output string
	var failed bool
	switch it.Type {
	case "commandExecution":
		if it.AggregatedOutput != nil {
			output = *it.AggregatedOutput
		}
		failed = it.Status == "failed" || it.Status == "declined" || (it.ExitCode != nil && *it.ExitCode != 0)
	case "fileChange":
		failed = it.Status != "completed"
	case "mcpToolCall":
		output = codexMCPOutput(it)
		failed = it.Status == "failed" || it.Error != nil
	case "dynamicToolCall":
		if len(it.ContentItems) > 0 {
			output = string(it.ContentItems)
		}
		failed = it.Status == "failed" || (it.Success != nil && !*it.Success)
	default:
		return
	}
	s.emit(agentEvent{Type: "result", ID: it.ID, Output: truncateOutput(output), Failed: failed})
}

func codexMCPOutput(it codexItem) string {
	var parts []string
	if it.Result != nil {
		for _, c := range it.Result.Content {
			if c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) == 0 && len(it.Result.StructuredContent) > 0 {
			parts = append(parts, string(it.Result.StructuredContent))
		}
	}
	if it.Error != nil && it.Error.Message != "" {
		parts = append(parts, it.Error.Message)
	}
	return strings.Join(parts, "\n")
}

func (s *codexSession) handleNotification(msg codexMessage) *agentEvent {
	switch msg.Method {
	case "item/started":
		var p struct {
			Item codexItem `json:"item"`
		}
		if json.Unmarshal(msg.Params, &p) == nil {
			s.emitToolStart(p.Item)
		}
	case "item/completed":
		var p struct {
			Item codexItem `json:"item"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return nil
		}
		if p.Item.Type == "agentMessage" {
			if p.Item.Text != "" {
				s.anyMessage = p.Item.Text
				if p.Item.Phase == "" || p.Item.Phase == "final_answer" {
					s.finalMessage = p.Item.Text
				}
			}
			return nil
		}
		s.emitToolResult(p.Item)
	case "item/agentMessage/delta":
		var p struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.Delta != "" {
			s.emit(agentEvent{Type: "text", Text: p.Delta})
		}
	case "thread/tokenUsage/updated":
		var p struct {
			TurnID     string `json:"turnId"`
			TokenUsage struct {
				Last struct {
					InputTokens       int64 `json:"inputTokens"`
					CachedInputTokens int64 `json:"cachedInputTokens"`
					OutputTokens      int64 `json:"outputTokens"`
				} `json:"last"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && (s.turnID == "" || p.TurnID == "" || p.TurnID == s.turnID) {
			s.usage = codexUsage{
				input:  p.TokenUsage.Last.InputTokens,
				cached: p.TokenUsage.Last.CachedInputTokens,
				output: p.TokenUsage.Last.OutputTokens,
			}
		}
	case "turn/started":
		var p struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && s.turnID == "" && p.Turn.ID != "" {
			s.turnID = p.Turn.ID
		}
	case "turn/completed":
		var p struct {
			Turn struct {
				Status string `json:"status"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
				Items []codexItem `json:"items"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return nil
		}
		switch p.Turn.Status {
		case "completed":
			ev := agentEvent{
				Type:         "done",
				Text:         s.finalText(p.Turn.Items),
				InputTokens:  s.usage.input,
				CachedTokens: s.usage.cached,
				OutputTokens: s.usage.output,
			}
			return &ev
		case "failed":
			message := ""
			if p.Turn.Error != nil {
				message = p.Turn.Error.Message
			}
			if message == "" {
				message = s.lastError
			}
			if message == "" {
				message = "Codex turn failed."
			}
			return s.failureEvent(message)
		case "interrupted":
			ev := codexCancelled()
			return &ev
		}
	case "error":
		var p struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.Error.Message != "" {
			s.lastError = p.Error.Message
		}
	}
	return nil
}

func (s *codexSession) finalText(items []codexItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Type == "agentMessage" && it.Text != "" && (it.Phase == "" || it.Phase == "final_answer") {
			return it.Text
		}
	}
	if s.finalMessage != "" {
		return s.finalMessage
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Type == "agentMessage" && items[i].Text != "" {
			return items[i].Text
		}
	}
	return s.anyMessage
}
