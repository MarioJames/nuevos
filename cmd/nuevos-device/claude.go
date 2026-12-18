package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Claude Code adapter. Verified against claude 2.1.348 with stream-json
// input and output (see testdata/claude):
//   - one stream-json user message on stdin carries the prompt;
//   - stdout lines are system/init (with session_id), assistant messages
//     (text and tool_use blocks), user messages (tool_result blocks),
//     control_request lines (can_use_tool, answered on stdin with
//     control_response), stream_event lines when partial messages are on,
//     and a final result line (result text, usage, errors).
//   - --permission-prompt-tool stdio is what makes can_use_tool requests
//     arrive on stdout; --permission-mode alone lets claude deny tools
//     itself instead. A not-signed-in run answers with api_error
//     "no_credential" and the text "Not logged in · Please run /login".

const claudeInstallHint = "npm install -g @anthropic-ai/claude-code"

type claudeProgram struct{}

func init() {
	agentPrograms["claude-code"] = claudeProgram{}
}

var _ agentProgram = claudeProgram{}

// claudeAskSettings makes claude ask before each tool that changes files or
// runs commands.
const claudeAskSettings = `{"permissions":{"ask":["Write","Edit","MultiEdit","NotebookEdit","Bash"]}}`

// claudeArgs builds the command line for one turn.
func claudeArgs(turn agentTurn) []string {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--include-partial-messages",
	}
	if turn.Ask {
		// Ask rules beat the allow rules a person may have in their own
		// settings, so every change waits for the conversation's decision.
		args = append(args, "--permission-mode", "default", "--settings", claudeAskSettings)
	} else {
		args = append(args, "--permission-mode", "bypassPermissions")
	}
	if turn.Session != "" {
		args = append(args, "--resume", turn.Session)
	}
	return args
}

// claudeEnv builds the environment for one turn. Subscription mode uses the
// program's own sign-in with inherited credentials removed. API mode puts
// the program's configuration in an isolated directory and points it at the
// nuevos relay with the run token; it never falls back to the subscription.
func claudeEnv(turn agentTurn) ([]string, error) {
	env := subscriptionEnv()
	if turn.Auth != authAPI {
		return env, nil
	}
	if turn.Relay == nil {
		return nil, errors.New("this turn has api auth but no relay address")
	}
	home, err := programHome("claude-code", "api")
	if err != nil {
		return nil, fmt.Errorf("cannot prepare the configuration directory: %w", err)
	}
	set := map[string]string{
		"CLAUDE_CONFIG_DIR":          home,
		"ANTHROPIC_BASE_URL":         serverURL + turn.Relay.BaseURL,
		"ANTHROPIC_AUTH_TOKEN":       turn.Relay.Token,
		"ANTHROPIC_MODEL":            turn.Relay.Model,
		"ANTHROPIC_SMALL_FAST_MODEL": turn.Relay.Model,
	}
	out := env[:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if _, replaced := set[k]; !replaced {
			out = append(out, kv)
		}
	}
	for k, v := range set {
		out = append(out, k+"="+v)
	}
	return out, nil
}

type claudeUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	CachedTokens int64 `json:"cache_read_input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

type claudeResultInfo struct {
	Subtype        string       `json:"subtype"`
	Result         string       `json:"result"`
	IsError        bool         `json:"is_error"`
	Error          string       `json:"error"`
	APIError       string       `json:"api_error"`
	APIErrorStatus int          `json:"api_error_status"`
	APIErrorType   string       `json:"api_error_type"`
	Errors         []string     `json:"errors"`
	Usage          *claudeUsage `json:"usage"`
	SessionID      string       `json:"session_id"`
	StopReason     string       `json:"stop_reason"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type claudeMessage struct {
	ID      string        `json:"id"`
	Model   string        `json:"model"`
	Content []claudeBlock `json:"content"`
}

type claudeDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type claudeStreamEvent struct {
	Type         string         `json:"type"`
	Index        *int           `json:"index"`
	ContentBlock *claudeBlock   `json:"content_block"`
	Delta        *claudeDelta   `json:"delta"`
	Message      *claudeMessage `json:"message"`
}

type claudeControlRequest struct {
	Subtype   string          `json:"subtype"`
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

type claudeLine struct {
	Type            string                `json:"type"`
	Subtype         string                `json:"subtype"`
	SessionID       string                `json:"session_id"`
	RequestID       string                `json:"request_id"`
	Request         *claudeControlRequest `json:"request"`
	Message         *claudeMessage        `json:"message"`
	Event           *claudeStreamEvent    `json:"event"`
	Error           string                `json:"error"`
	APIErrorStatus  int                   `json:"api_error_status"`
	APIErrorType    string                `json:"api_error_type"`
	APIMessageID    string                `json:"api_message_id"`
	ParentToolUseID *string               `json:"parent_tool_use_id"`
	claudeResultInfo
}

type claudePending struct {
	toolUseID string
	input     json.RawMessage
}

// claudeParser turns claude's stdout lines into agent events. handleLine is
// called from the one stdout-reading goroutine; answer may be called from
// the decision goroutine, so the pending map has its own lock.
type claudeParser struct {
	emit         func(agentEvent)
	writeControl func(v any) error
	ask          bool
	sessionSent  bool
	sawAuthError bool
	errorText    string // text of a synthetic API error that is not a sign-in failure, e.g. a billing error
	result       *claudeResultInfo
	partial      map[string]bool
	partialCount map[string]int
	suppressed   map[string]int
	mu           sync.Mutex
	pending      map[string]claudePending
}

func newClaudeParser(emit func(agentEvent), ask bool, writeControl func(v any) error) *claudeParser {
	return &claudeParser{
		emit:         emit,
		writeControl: writeControl,
		ask:          ask,
		partial:      map[string]bool{},
		partialCount: map[string]int{},
		suppressed:   map[string]int{},
		pending:      map[string]claudePending{},
	}
}

// handleLine maps one stdout line to events. It returns true on the result
// line, which ends the turn.
func (p *claudeParser) handleLine(raw []byte) bool {
	var line claudeLine
	if err := json.Unmarshal(raw, &line); err != nil {
		return false
	}
	switch line.Type {
	case "system":
		if line.Subtype == "init" {
			p.emitSession(line.SessionID)
		}
	case "assistant":
		// A synthetic assistant message reports an API error (a failed
		// sign-in, a billing error, ...) instead of an answer; the result
		// line carries the same fact, so do not show its text as one.
		// Only a real sign-in failure counts as one: other synthetic
		// messages keep their own words for the turn's error.
		if line.Error != "" || line.APIError != "" || line.APIErrorType != "" ||
			(line.Message != nil && line.Message.Model == "<synthetic>") {
			text := ""
			if line.Message != nil {
				text = messageText(line.Message)
			}
			if line.Error == "authentication_failed" || line.APIError == "no_credential" ||
				line.APIErrorType == "authentication_error" ||
				strings.Contains(text, "Not logged in") || strings.Contains(text, "Please run /login") {
				p.sawAuthError = true
			} else if text != "" && p.errorText == "" {
				p.errorText = text
			}
			return false
		}
		if line.ParentToolUseID != nil && *line.ParentToolUseID != "" {
			return false // A subagent's own messages stay inside claude.
		}
		if line.Message == nil {
			return false
		}
		for _, block := range line.Message.Content {
			switch block.Type {
			case "text":
				if block.Text == "" {
					continue
				}
				// Claude splits one API message into one assistant line per
				// block, so a block's index here need not match its stream
				// index. Suppress as many text blocks of this message as
				// have already streamed as partials.
				if p.suppressed[line.Message.ID] < p.partialCount[line.Message.ID] {
					p.suppressed[line.Message.ID]++
					continue
				}
				p.emit(agentEvent{Type: "text", Text: block.Text})
			case "tool_use":
				p.emit(agentEvent{Type: "tool", ID: block.ID, Name: block.Name, Input: compactJSON(block.Input)})
			}
		}
	case "stream_event":
		if line.Event == nil || line.Event.Delta == nil || line.Event.Index == nil {
			return false
		}
		if line.Event.Type != "content_block_delta" || line.Event.Delta.Type != "text_delta" || line.Event.Delta.Text == "" {
			return false
		}
		msgID := line.APIMessageID
		if msgID == "" && line.Event.Message != nil {
			msgID = line.Event.Message.ID
		}
		key := msgID + "#" + itoa(*line.Event.Index)
		if !p.partial[key] {
			p.partial[key] = true
			p.partialCount[msgID]++
		}
		p.emit(agentEvent{Type: "text", Text: line.Event.Delta.Text})
	case "user":
		if line.Message == nil {
			return false
		}
		if line.ParentToolUseID != nil && *line.ParentToolUseID != "" {
			return false // A subagent's own tool results stay inside claude.
		}
		for _, block := range line.Message.Content {
			if block.Type != "tool_result" {
				continue
			}
			p.emit(agentEvent{Type: "result", ID: block.ToolUseID,
				Output: truncateOutput(blockText(block.Content)), Failed: block.IsError})
		}
	case "control_request":
		p.handleControl(line)
	case "result":
		res := line.claudeResultInfo
		// The outer fields shadow the embedded result's at the same depth.
		res.Subtype = line.Subtype
		res.SessionID = line.SessionID
		res.Error = line.Error
		res.APIErrorStatus = line.APIErrorStatus
		res.APIErrorType = line.APIErrorType
		p.result = &res
		p.emitSession(line.SessionID)
		return true
	}
	return false
}

func (p *claudeParser) emitSession(id string) {
	if id == "" || p.sessionSent {
		return
	}
	p.sessionSent = true
	p.emit(agentEvent{Type: "session", Session: id})
}

func (p *claudeParser) handleControl(line claudeLine) {
	if line.Request == nil {
		return
	}
	req := line.Request
	switch req.Subtype {
	case "can_use_tool":
		input := req.Input
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		p.mu.Lock()
		p.pending[line.RequestID] = claudePending{toolUseID: req.ToolUseID, input: input}
		p.mu.Unlock()
		if !p.ask {
			// Direct runs should not ask, but never leave claude waiting.
			p.answer(agentDecision{Request: line.RequestID, Allow: true})
			return
		}
		p.emit(agentEvent{
			Type:    "permission",
			ID:      req.ToolUseID,
			Name:    req.ToolName,
			Input:   compactJSON(input),
			Request: line.RequestID,
		})
	case "initialize":
		p.writeResponse(line.RequestID, map[string]any{})
	}
}

// answer sends the person's decision for one pending permission request as a
// control response. Unknown or already answered requests are ignored.
func (p *claudeParser) answer(d agentDecision) {
	p.mu.Lock()
	pend, ok := p.pending[d.Request]
	if ok {
		delete(p.pending, d.Request)
	}
	p.mu.Unlock()
	if !ok {
		return
	}
	var resp any
	if d.Allow {
		resp = map[string]any{"behavior": "allow", "updatedInput": json.RawMessage(compactionOrEmpty(pend.input))}
	} else {
		resp = map[string]any{"behavior": "deny", "message": "The user denied this tool call."}
	}
	p.writeResponse(d.Request, resp)
}

func (p *claudeParser) writeResponse(requestID string, response any) {
	if p.writeControl == nil {
		return
	}
	_ = p.writeControl(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"request_id": requestID,
			"subtype":    "success",
			"response":   response,
		},
	})
}

func compactionOrEmpty(raw json.RawMessage) string {
	s := compactJSON(raw)
	if s == "" {
		return "{}"
	}
	return s
}

// messageText joins the text blocks of one message.
func messageText(message *claudeMessage) string {
	var b strings.Builder
	for _, block := range message.Content {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

// blockText reads a tool_result content: a plain string, or text blocks.
func blockText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(raw)
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

func itoa(i int) string {
	return fmt.Sprintf("%d", i)
}

// claudeFinishEvent decides the one final event of a turn. A real
// sign-in failure is not_logged_in in subscription mode. In API mode
// there is no subscription sign-in to fix: a refused relay token (401)
// means this turn's access has ended, and any other API error (a billing
// error, say) is failed with the program's own words.
func claudeFinishEvent(res *claudeResultInfo, sawAuthError bool, errorText, stderr, waitErr string, cancelled bool, auth string) agentEvent {
	if cancelled {
		return agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."}
	}
	resultText := ""
	apiStatus := 0
	apiType, apiErr, resErr := "", "", ""
	if res != nil {
		resultText = res.Result
		apiStatus = res.APIErrorStatus
		apiType = res.APIErrorType
		apiErr = res.APIError
		resErr = res.Error
	}
	authFailed := sawAuthError || apiErr == "no_credential" || apiErr == "authentication_failed" ||
		resErr == "authentication_failed" || apiType == "authentication_error" || apiStatus == 401 ||
		strings.Contains(resultText, "Not logged in") || strings.Contains(resultText, "Please run /login") ||
		strings.Contains(errorText, "Not logged in") || strings.Contains(stderr, "Not logged in")
	if auth == authAPI && (strings.Contains(resultText, "401") || strings.Contains(errorText, "401")) {
		authFailed = true
	}
	// A successful result is an answer, whatever it mentions.
	if res != nil && !res.IsError && res.Subtype == "success" {
		authFailed = false
	}
	if authFailed {
		if auth == authAPI {
			msg := "This turn's access to the configured model has ended, so Claude Code could not continue. Start the assistant again for a new turn."
			detail := errorText
			if detail == "" {
				detail = resultText
			}
			if detail != "" && !strings.Contains(detail, "Not logged in") && !strings.Contains(detail, "Please run /login") {
				msg += " (" + oneLine(detail) + ")"
			}
			return agentEvent{Type: "error", Code: "failed", Message: msg}
		}
		return agentEvent{Type: "error", Code: "not_logged_in",
			Message: "Claude Code is not signed in on this computer. Sign in with: claude auth login"}
	}
	if res != nil && !res.IsError && res.Subtype == "success" {
		ev := agentEvent{Type: "done", Text: resultText}
		if res.Usage != nil {
			ev.InputTokens = res.Usage.InputTokens
			ev.CachedTokens = res.Usage.CachedTokens
			ev.OutputTokens = res.Usage.OutputTokens
		}
		return ev
	}
	msg := ""
	if res != nil && len(res.Errors) > 0 && res.Errors[0] != "" {
		msg = res.Errors[0]
	} else if errorText != "" {
		msg = errorText
	} else if resultText != "" {
		msg = resultText
	} else if line := lastLine(stderr); line != "" {
		msg = line
	} else if waitErr != "" {
		msg = waitErr
	} else {
		msg = "Claude Code ended without a result."
	}
	return agentEvent{Type: "error", Code: "failed", Message: oneLine(msg)}
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n\r ")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return strings.TrimSpace(s)
}

// run drives one turn of Claude Code.
func (claudeProgram) run(ctx context.Context, turn agentTurn, dir string, emit func(agentEvent), decide <-chan agentDecision) {
	if ctx.Err() != nil {
		emit(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
		return
	}
	path, err := exec.LookPath("claude")
	if err != nil {
		emit(agentEvent{Type: "error", Code: "not_installed",
			Message: fmt.Sprintf("Claude Code is not installed on this computer. Install it with: %s", claudeInstallHint)})
		return
	}
	env, err := claudeEnv(turn)
	if err != nil {
		emit(agentEvent{Type: "error", Code: "failed", Message: err.Error()})
		return
	}
	cmd := exec.Command(path, claudeArgs(turn)...)
	cmd.Dir = dir
	cmd.Env = env
	setProcessGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		emit(agentEvent{Type: "error", Code: "failed", Message: err.Error()})
		return
	}
	var stdinMu sync.Mutex
	stdinClosed := false
	writeLine := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if stdinClosed {
			return io.ErrClosedPipe
		}
		_, err = stdin.Write(append(b, '\n'))
		return err
	}
	closeStdin := func() {
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if !stdinClosed {
			stdinClosed = true
			_ = stdin.Close()
		}
	}

	parser := newClaudeParser(emit, turn.Ask, writeLine)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		emit(agentEvent{Type: "error", Code: "failed", Message: err.Error()})
		return
	}
	stderr := &cappedBuffer{}
	cmd.Stderr = stderr
	if ctx.Err() != nil {
		emit(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
		return
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			emit(agentEvent{Type: "error", Code: "not_installed",
				Message: fmt.Sprintf("Claude Code is not installed on this computer. Install it with: %s", claudeInstallHint)})
			return
		}
		emit(agentEvent{Type: "error", Code: "failed", Message: err.Error()})
		return
	}

	procDone := make(chan struct{})
	waitErrCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		close(procDone)
		waitErrCh <- err
	}()
	// Stopping needs a snapshot of the tree taken before the program is
	// signalled or exits: Claude starts shell commands in their own
	// session, and once Claude is gone they are re-parented beyond reach.
	// ensureStopped runs the kill once and every caller that needs the
	// tree gone waits for it, so no process outlives the turn.
	var treeMu sync.Mutex
	var savedDescendants []int
	snapshotTree := func() []int {
		treeMu.Lock()
		defer treeMu.Unlock()
		if savedDescendants == nil {
			savedDescendants = snapshotProcessTree(cmd)
		}
		return append([]int(nil), savedDescendants...)
	}
	stopDone := make(chan struct{})
	var stopOnce sync.Once
	ensureStopped := func() {
		stopOnce.Do(func() {
			defer close(stopDone)
			killProcessTreeSaved(cmd, snapshotTree())
		})
	}
	// Cancelling asks Claude to stop its tools with SIGINT, gives it a
	// short grace, then stops the whole tree.
	go func() {
		select {
		case <-ctx.Done():
			_ = snapshotTree()
			interruptProcess(cmd)
			select {
			case <-procDone:
			case <-time.After(2 * time.Second):
			}
			ensureStopped()
		case <-procDone:
		}
	}()
	// Decisions only write to stdin; they never touch the reading loop.
	go func() {
		for {
			select {
			case d := <-decide:
				parser.answer(d)
			case <-ctx.Done():
				return
			case <-procDone:
				return
			}
		}
	}()

	// The prompt goes first, as one stream-json user message.
	_ = writeLine(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": turn.Message},
	})

	reader := bufio.NewReader(stdout)
	for {
		raw, readErr := reader.ReadBytes('\n')
		if len(raw) > 0 {
			if parser.handleLine(bytes.TrimRight(raw, "\r\n")) {
				break
			}
		}
		if readErr != nil {
			break
		}
	}
	// Record the tree now, while the program is still the ancestor of
	// everything it started; waiting for it to exit would lose that.
	_ = snapshotTree()
	closeStdin()

	var waitErr error
	select {
	case waitErr = <-waitErrCh:
	case <-time.After(10 * time.Second):
		ensureStopped()
		waitErr = <-waitErrCh
	case <-ctx.Done():
		// The watcher above gives Claude a grace to stop its tools.
		select {
		case waitErr = <-waitErrCh:
		case <-stopDone:
			waitErr = <-waitErrCh
		case <-time.After(2 * time.Second):
			ensureStopped()
			waitErr = <-waitErrCh
		}
	}
	// The end of the turn, cancelled or not, leaves nothing running.
	ensureStopped()

	waitErrText := ""
	if waitErr != nil {
		waitErrText = waitErr.Error()
	}
	emit(claudeFinishEvent(parser.result, parser.sawAuthError, parser.errorText, stderr.String(), waitErrText, ctx.Err() != nil, turn.Auth))
}
