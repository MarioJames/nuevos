package run

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

type Status string

const (
	Running   Status = "running"
	Waiting   Status = "waiting" // for tool results from the caller
	Completed Status = "completed"
	Failed    Status = "failed"
	Cancelled Status = "cancelled"
)

// Settled reports whether the run stays idle until it gets a new message.
func (s Status) Settled() bool { return s == Completed || s == Failed || s == Cancelled }

// Durable event types. Message events are named after the message role.
const (
	userEvent       = "user"
	assistantEvent  = "assistant"
	toolEvent       = "tool"
	approvalEvent   = "approval"
	laterEvent      = "later" // a server tool will deliver its result through Input
	compactEvent    = "compact"
	sessionEvent    = "session"    // the program session of an external run
	permissionEvent = "permission" // a program of an external run asks for a decision
	externalEvent   = "external"   // an external turn began; marks its progress
	goalCheckEvent  = "goal_check"
	StatusEvent     = "status"
)

// Live event types. They have no sequence number and are not stored.
const (
	deltaEvent = "delta" // streamed text
	retryEvent = "retry" // the text streamed since the last stored event is void
)

// Config is fixed when the run is created, so its prompt prefix never changes.
type Config struct {
	By          server.Identity            `json:"by"` // tools act with the rights of this person
	Agent       string                     `json:"agent,omitempty"`
	Model       string                     `json:"model"`
	Effort      string                     `json:"effort,omitempty"` // this run's effort, replacing the model's; "" keeps the model's
	System      string                     `json:"system,omitempty"`
	Tools       []llm.Tool                 `json:"tools,omitempty"`        // executed by the caller
	ServerTools []ServerTool               `json:"server_tools,omitempty"` // executed here
	Grants      map[string]json.RawMessage `json:"grants,omitempty"`       // per toolset
	MaxTurns    int                        `json:"max_turns"`
	Approve     string                     `json:"approve,omitempty"` // as asked for, the tools say which
	Goal        string                     `json:"goal,omitempty"`
	GoalCheck   string                     `json:"goal_check,omitempty"`
	// External: every message goes to a coding program on a device of By, and
	// Model is the program (subscription) or the nuevos model it reaches (api).
	External *External `json:"external,omitempty"`
}

// External is how an agent runs on a device instead of on a model of nuevos.
type External struct {
	Program string `json:"program"` // module.Program…
	Device  string `json:"device"`
	Dir     string `json:"dir"`
	Auth    string `json:"auth"`            // module.Auth…
	Model   string `json:"model,omitempty"` // a name in runs.models, with module.AuthAPI only
}

type ServerTool struct {
	llm.Tool
	Set        string `json:"set"`             // the toolset that runs it
	Needs      string `json:"needs,omitempty"` // checked again on every call
	Owned      bool   `json:"owned,omitempty"`
	Repeatable bool   `json:"repeatable"`
	Approve    bool   `json:"approve,omitempty"` // the caller decides on every call
	Changes    bool   `json:"changes,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type StatusData struct {
	Status Status `json:"status"`
	Error  *Error `json:"error,omitempty"`
}

// Approval is the caller's decision about one call of a server tool.
type Approval struct {
	CallID   string `json:"call_id"`
	Approved bool   `json:"approved"`
}

// userData is a message of the person.
type userData struct {
	Content string        `json:"content"`
	Files   []module.File `json:"files,omitempty"`
}

type laterData struct {
	CallID string `json:"call_id"`
}

type assistantData struct {
	llm.Message
	FinishReason string      `json:"finish_reason"`
	Usage        store.Usage `json:"usage"`
	DurationMS   int64       `json:"duration_ms"`
	// ExternalTurn and ExternalSeq mark how far an external turn was read
	// when this event was stored, so another instance resumes after it.
	ExternalTurn string `json:"external_turn,omitempty"`
	ExternalSeq  int64  `json:"external_seq,omitempty"`
}

// sessionData is the program session an external run continues with.
type sessionData struct {
	Session      string `json:"session"`
	ExternalTurn string `json:"external_turn,omitempty"`
	ExternalSeq  int64  `json:"external_seq,omitempty"`
}

// permissionData is a permission request of a program on a device.
type permissionData struct {
	CallID       string `json:"call_id"`
	Request      string `json:"request"`
	Name         string `json:"name,omitempty"`
	Arguments    string `json:"arguments,omitempty"`
	ExternalTurn string `json:"external_turn,omitempty"`
	ExternalSeq  int64  `json:"external_seq,omitempty"`
}

// externalData marks that a turn of an external run began on its device.
type externalData struct {
	Turn    string `json:"turn"`
	Seq     int64  `json:"seq"`
	UserSeq int64  `json:"user_seq,omitempty"`
	Session string `json:"session,omitempty"`
}

// externalPermit is a permission request that waits for the person.
type externalPermit struct {
	CallID    string
	Request   string
	Name      string
	Arguments string
	Turn      string
}

type compactData struct {
	Summary string `json:"summary"`
	// Messages is how many messages at the start of the history it replaces.
	Messages int         `json:"messages"`
	Usage    store.Usage `json:"usage"`
}

type goalCheckData struct {
	Feedback string      `json:"feedback"`
	Source   string      `json:"source,omitempty"`
	Usage    store.Usage `json:"usage,omitempty"`
}

type toolSummary struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
}

type entry struct {
	role   string
	enc    llm.Encoded
	images int         // pictures in enc
	pixels int         // bytes that they take there
	msg    llm.Message // the message behind enc, to encode it again for another model or after a compaction drops replay bound to the history
}

// tokens is a deliberately high estimate: three bytes per token. Providers count
// a picture by its dimensions and not by its bytes.
func (e entry) tokens() int64 {
	return int64(len(e.enc.Body)-e.pixels)/3 + int64(e.images)*1500
}

// session is the in-memory state of a run, always equal to the fold of its events.
// While the status is Running only the loop goroutine changes it.
type session struct {
	mu              sync.Mutex
	id              string
	tenant          string
	cfg             Config
	proto           llm.Protocol
	images          bool // the model understands pictures
	tools           []byte
	status          Status
	seq             int64
	turns           int // model calls since the last user message
	goalChecks      int // completion guard checks since the last user message
	lastUserText    string
	turnToolCalls   int               // tool calls since the last user message
	callNames       map[string]string // tool call ID to tool name
	sandboxMutated  bool              // a sandbox tool changed files this cycle
	sandboxExported bool              // sandbox__export succeeded this cycle
	cycleTools      []toolSummary     // tools run since the last user message
	history         []entry
	base            int64             // estimated tokens of the system prompt and tools
	tokens          int64             // estimated size of the next prompt
	pending         []llm.ToolCall    // calls without a result, in call order
	allowed         map[string]bool   // pending calls that the caller approved
	later           map[string]bool   // pending calls whose server tool answers through Input
	open            []llm.ToolCall    // deferred calls without an outcome, in the order they were deferred
	choices         map[string]bool   // decisions on open calls that are not carried out yet
	queued          int               // messages that waited in the inbox at the last step
	files           map[string][]byte // contents for the events that are being applied
	evict           *time.Timer
	relayMu         sync.Mutex // serializes the relay publishes of this run
	relayText       string     // delta text that has not gone to the relay yet
	relayLast       time.Time  // when delta text was last sent to the relay

	// External turn state, folded from the stored events of an external run.
	extSession  string                    // program session to continue, from session events
	extTurn     string                    // id of the turn that is running or ran last
	extActive   bool                      // extTurn began and has not settled yet
	extSeq      int64                     // last external event seq stored with a run event
	extPending  map[string]externalPermit // permission requests that wait for a decision
	extSeen     map[string]bool           // tool call ids already stored in extTurn
	extUserSeq  int64                     // seq of the user message that waits for its turn
	extUserText string                    // text of that message
	extUserFile bool                      // that message named files
	extRelay    store.Usage               // relay usage already recorded for this run
}

// allTools is every tool the model sees, the caller's and the server's.
func (c *Config) allTools() []llm.Tool {
	all := slices.Clone(c.Tools)
	for _, t := range c.ServerTools {
		all = append(all, t.Tool)
	}
	return all
}

func newSession(id, tenant string, cfg Config, model llm.Model) *session {
	proto := model.Protocol
	if proto == nil {
		proto = llm.Chat{} // an external run with a subscription has no nuevos model
	}
	s := &session{id: id, tenant: tenant, cfg: cfg, proto: proto, images: model.Images, tools: proto.EncodeTools(cfg.allTools()), choices: map[string]bool{}, extPending: map[string]externalPermit{}, extSeen: map[string]bool{}, callNames: map[string]string{}}
	s.base = int64(len(cfg.System)+len(s.tools)) / 3
	s.tokens = s.base
	return s
}

// foldExternal records how far the turn turn was read at a stored event.
func (s *session) foldExternal(turn string, seq int64) {
	if turn == "" {
		return
	}
	if s.extTurn != turn {
		s.extTurn, s.extSeen = turn, map[string]bool{}
	}
	s.extActive = true
	if seq > s.extSeq {
		s.extSeq = seq
	}
}

// apply folds one event. Live commits and reloads both go through here.
func (s *session) apply(e store.Event) error {
	if err := s.fold(e); err != nil {
		return fmt.Errorf("event %d: %w", e.Seq, err)
	}
	s.seq = e.Seq
	return nil
}

func (s *session) fold(e store.Event) error {
	switch e.Type {
	case StatusEvent:
		var d StatusData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		s.status = d.Status
		if d.Status.Settled() {
			s.extActive = false
		}
	case sessionEvent:
		var d sessionData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		s.extSession = d.Session
		s.foldExternal(d.ExternalTurn, d.ExternalSeq)
	case permissionEvent:
		var d permissionData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		if s.extPending == nil {
			s.extPending = map[string]externalPermit{}
		}
		s.extPending[d.CallID] = externalPermit{CallID: d.CallID, Request: d.Request, Name: d.Name, Arguments: d.Arguments, Turn: d.ExternalTurn}
		s.foldExternal(d.ExternalTurn, d.ExternalSeq)
	case externalEvent:
		var d externalData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		s.extTurn, s.extSeq, s.extActive = d.Turn, d.Seq, true
		s.extPending, s.extSeen = map[string]externalPermit{}, map[string]bool{}
		s.extUserSeq, s.extUserText, s.extUserFile = 0, "", false
		if d.Session != "" {
			s.extSession = d.Session
		}
	case approvalEvent:
		var d Approval
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		delete(s.extPending, d.CallID)
		if _, open := s.openCall(d.CallID); open {
			s.choices[d.CallID] = d.Approved
		} else {
			s.allowed[d.CallID] = d.Approved
		}
	case deferredEvent:
		var d deferredData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		s.foldDeferred(d)
	case noticeEvent:
		var d noticeData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		s.foldNotice(d)
	case laterEvent:
		var d laterData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		s.later[d.CallID] = true
	case compactEvent:
		var d compactData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		if d.Messages > len(s.history) {
			return fmt.Errorf("compacts %d of %d messages", d.Messages, len(s.history))
		}
		kept := s.history[d.Messages:]
		if s.proto.ReplayBoundToHistory() {
			// The thinking of a kept turn is bound to the history that the
			// summary replaces, so it no longer verifies. Encode the kept
			// assistant turns again from their text and tool calls.
			for i := range kept {
				if len(kept[i].msg.Replay) == 0 {
					continue
				}
				m := kept[i].msg
				m.Replay = nil
				kept[i].msg = m
				kept[i].enc = s.proto.Encode(m)
			}
		}
		headMsg := llm.Message{Role: userEvent, Content: summaryIntro + d.Summary + s.openList()}
		head := entry{role: userEvent, enc: s.proto.Encode(headMsg), msg: headMsg}
		s.history = append([]entry{head}, kept...)
		s.tokens = s.base
		for _, h := range s.history {
			s.tokens += h.tokens()
		}
	case userEvent:
		var d userData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		h := s.userEntry(d)
		s.history = append(s.history, h)
		s.tokens += h.tokens()
		s.turns = 0
		s.extUserSeq, s.extUserText, s.extUserFile = e.Seq, d.Content, len(d.Files) > 0
		s.goalChecks = 0
		s.lastUserText = d.Content
		s.turnToolCalls = 0
		s.sandboxMutated = false
		s.sandboxExported = false
		s.cycleTools = nil
	case goalCheckEvent:
		var d goalCheckData
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		msg := llm.Message{Role: userEvent, Content: goalCheckIntro + d.Feedback}
		h := entry{role: userEvent, enc: s.proto.Encode(msg), msg: msg}
		s.history = append(s.history, h)
		s.tokens += h.tokens()
		s.goalChecks++
	case assistantEvent, toolEvent:
		var d assistantData // a superset of both
		if err := json.Unmarshal(e.Data, &d); err != nil {
			return err
		}
		d.Role = e.Type
		h := entry{role: e.Type, enc: s.proto.Encode(d.Message), msg: d.Message}
		s.history = append(s.history, h)
		s.tokens += h.tokens()
		s.foldExternal(d.ExternalTurn, d.ExternalSeq)
		switch e.Type {
		case assistantEvent:
			s.turns++
			if d.FinishReason == "stop" && d.ExternalTurn != "" {
				s.extActive = false // the final answer of an external turn
			}
			if s.callNames == nil {
				s.callNames = map[string]string{}
			}
			for _, c := range d.ToolCalls {
				s.callNames[c.ID] = c.Name
			}
			s.allowed, s.later = map[string]bool{}, map[string]bool{}
			s.pending = append(s.pending, d.ToolCalls...)
			if s.cfg.External != nil {
				if s.extSeen == nil {
					s.extSeen = map[string]bool{}
				}
				for _, c := range d.ToolCalls {
					s.extSeen[c.ID] = true
				}
				if s.cfg.External.Auth == "api" {
					s.extRelay.InputTokens += d.Usage.InputTokens
					s.extRelay.CachedTokens += d.Usage.CachedTokens
					s.extRelay.OutputTokens += d.Usage.OutputTokens
				}
			}
			if d.Usage.InputTokens > 0 { // the provider's count beats the estimate
				s.tokens = d.Usage.InputTokens + d.Usage.OutputTokens
			}
		case toolEvent:
			s.pending = slices.DeleteFunc(s.pending, func(c llm.ToolCall) bool { return c.ID == d.ToolCallID })
			delete(s.extPending, d.ToolCallID)
			name := s.callNames[d.ToolCallID]
			ok := !strings.HasPrefix(d.Content, "Error: ")
			s.turnToolCalls++
			s.cycleTools = append(s.cycleTools, toolSummary{Name: name, OK: ok})
			switch name {
			case "sandbox__run", "sandbox__write", "sandbox__edit":
				if ok {
					s.sandboxMutated = true
				}
				if ok && (name == "sandbox__write" || name == "sandbox__edit") {
					s.sandboxExported = false
				}
			case "sandbox__export":
				if ok {
					s.sandboxExported = true
				}
			}
		}
	default:
		return fmt.Errorf("unknown type %q", e.Type)
	}
	return nil
}

// need says what the caller has to send before a pending call can finish.
type need int

const (
	nothing need = iota
	result
	approval
)

func (c *Config) need(call llm.ToolCall) need {
	t := c.serverTool(call.Name)
	switch {
	case t == nil:
		return result
	case t.Approve:
		return approval
	}
	return nothing
}

// awaits reports whether the caller owes exactly this for the call.
func (s *session) awaits(callID string, what need) bool {
	return slices.ContainsFunc(s.pending, func(c llm.ToolCall) bool {
		if s.later[c.ID] {
			return c.ID == callID && what == result
		}
		return c.ID == callID && s.cfg.need(c) == what && !s.allowed[c.ID]
	})
}

func (c *Config) serverTool(name string) *ServerTool {
	for i := range c.ServerTools {
		if c.ServerTools[i].Name == name {
			return &c.ServerTools[i]
		}
	}
	return nil
}

func (s *session) messages(n int) []llm.Encoded {
	out := make([]llm.Encoded, n)
	for i := range out {
		out[i] = s.history[i].enc
	}
	return out
}

// messagesFor encodes the first n entries for another protocol, such as the
// small model that writes a summary. Replay belongs to the protocol that
// produced it, so another protocol gets the message without it. An entry
// whose message was not kept falls back to its stored encoding.
func (s *session) messagesFor(n int, proto llm.Protocol) []llm.Encoded {
	out := make([]llm.Encoded, n)
	same := reflect.TypeOf(proto) == reflect.TypeOf(s.proto)
	for i := range out {
		h := s.history[i]
		if h.msg.Role == "" {
			out[i] = h.enc
			continue
		}
		m := h.msg
		if !same {
			m.Replay = nil
		}
		out[i] = proto.Encode(m)
	}
	return out
}

// draft is an event without a sequence number.
type draft struct {
	typ  string
	data any
}

func toolResult(callID, content string) draft {
	return draft{toolEvent, llm.Message{Content: content, ToolCallID: callID}}
}

func (s *session) events(drafts []draft) ([]store.Event, error) {
	out := make([]store.Event, len(drafts))
	for i, d := range drafts {
		b, err := json.Marshal(d.data)
		if err != nil {
			return nil, err
		}
		out[i] = store.Event{Seq: s.seq + int64(i) + 1, Type: d.typ, Data: b}
	}
	return out, nil
}

// rejectCall explains why a call cannot run, or returns "".
func (s *session) rejectCall(c llm.ToolCall) string {
	known := s.cfg.serverTool(c.Name) != nil ||
		slices.ContainsFunc(s.cfg.Tools, func(t llm.Tool) bool { return t.Name == c.Name })
	if !known {
		return fmt.Sprintf("Error: there is no tool named %q.", c.Name)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(c.Arguments), &args); err != nil {
		return "Error: the tool call arguments are not a valid JSON object, so the tool did not run. " +
			"They may have been cut off. Send the call again with complete arguments."
	}
	return ""
}
