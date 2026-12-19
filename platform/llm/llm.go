// Package llm defines what the runtime needs from a model provider and streams
// requests over HTTP. Wire formats live behind Protocol: OpenAI chat is here,
// the others are in subpackages. Providers that differ from a wire format
// embed its protocol, change what differs and register under their own name;
// see registry.go and the packages under models/.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// idleTimeout bounds silence on the connection, not the length of the answer.
	idleTimeout = 5 * time.Minute
	maxLine     = 16 << 20
)

type Model struct {
	Protocol Protocol
	BaseURL  string
	APIKey   string
	Name     string
	// ContextWindow is the model's input limit in tokens. 0 disables compaction.
	ContextWindow int64
	// CompactAt is the estimated prompt size in tokens above which the history
	// is summarised. 0 means 80% of ContextWindow.
	CompactAt int64
	// MaxOutputTokens is sent to protocols that require it.
	MaxOutputTokens int64
	// Images says that the model understands pictures.
	Images bool
	// Effort says how hard the model should think. "" sends nothing.
	Effort string
	// Thinking controls thinking. "" sends nothing; only the Anthropic protocol reads it.
	Thinking string
	// MaxConcurrent limits the requests in flight to this model in one
	// process; further calls wait. 0 means no limit.
	MaxConcurrent int
	// Extra is appended to the body of every request: members of a JSON object
	// without its braces, each with a comma in front, as Field renders them.
	// It holds what the settings add for a provider that no field here covers.
	Extra []byte
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"` // JSON Schema object
}

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON text as the model produced it, "{}" when empty
}

type Message struct {
	Role       string     `json:"-"` // user, assistant or tool
	Content    string     `json:"content"`
	Images     []Image    `json:"-"` // only from users
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Replay holds provider output that must be sent back unchanged, such as
	// signed thinking blocks. Only the protocol that produced it reads it.
	Replay json.RawMessage `json:"replay,omitempty"`
}

// Image is a png, jpeg, gif or webp picture.
type Image struct {
	Type string
	Data []byte
}

// URL holds the whole picture, the way the OpenAI formats want it.
func (i Image) URL() string {
	return "data:" + i.Type + ";base64," + base64.StdEncoding.EncodeToString(i.Data)
}

// Encoded is a message rendered once and reused for every later request, which
// also keeps the prompt prefix byte-stable for provider caching.
type Encoded struct {
	// Role lets a protocol join neighbours that it must send as one message.
	// Protocols without that rule leave it empty.
	Role string
	Body []byte
}

type Request struct {
	System   string
	Messages []Encoded
	Tools    []byte // from Protocol.EncodeTools, nil without tools
	// NoTools keeps the tool definitions in the prompt but forbids calling them.
	NoTools bool
	// MaxOutputTokens caps this one request. 0 uses the model's own cap.
	MaxOutputTokens int64
}

type Usage struct {
	Input  int64 // all prompt tokens, including cached ones
	Cached int64 // prompt tokens read from the provider cache
	Output int64 // includes reasoning tokens
}

type Reply struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string // stop, length, tool_calls, or the provider's own word
	Usage        Usage
	Replay       json.RawMessage
}

// HTTPRequest is what a protocol wants sent. Body parts are written in order
// without being joined, so a long history is not copied on every turn.
type HTTPRequest struct {
	Path   string // appended to Model.BaseURL, such as "/chat/completions"
	Header map[string]string
	Body   [][]byte
}

// Wire formats. Every protocol speaks one of them, also when a provider
// changed details of it.
const (
	WireChat      = "chat"
	WireResponses = "responses"
	WireAnthropic = "anthropic"
)

// Efforts are the values of Model.Effort besides "". A protocol sends the
// nearest one its provider knows and never fails over one of them.
var Efforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// Protocol translates between the runtime and one provider wire format.
// Implementations are stateless and safe for concurrent use.
type Protocol interface {
	// Wire names the wire format: WireChat, WireResponses or WireAnthropic.
	// Programs that bring their own client reach the model in this format.
	Wire() string
	// Check reports what in the settings of m this protocol cannot honour,
	// such as a way of thinking the provider does not have. It runs when the
	// settings are read, never during a run.
	Check(m Model) error
	Encode(m Message) Encoded
	EncodeTools(tools []Tool) []byte
	Build(m Model, r Request) HTTPRequest
	// ReplayBoundToHistory reports whether Replay is bound to the whole
	// conversation before the message. When older messages are replaced by a
	// summary, such Replay no longer verifies and must be dropped, so the
	// message is encoded again from its text and tool calls.
	ReplayBoundToHistory() bool
	// Parse reads the whole stream. It calls onText for visible answer text only
	// and must return an error when the stream ends before the answer is complete.
	Parse(events *Events, onText func(string)) (Reply, error)
}

// StatusError is a non-200 answer from the provider.
type StatusError struct {
	Code       int
	Body       string
	RetryAfter string // raw header value, may be empty
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("model returned HTTP %d: %s", e.Code, e.Body)
}

// StreamError is an error the provider reported inside a 200 stream.
type StreamError struct{ Body string }

func (e *StreamError) Error() string { return "model stream error: " + e.Body }

// ErrIdle means the provider kept the connection open without sending data.
var ErrIdle = errors.New("model sent no data for 5 minutes")

// Field renders one more member for a request body: ,"name":value.
func Field(name string, value any) []byte {
	return slices.Concat([]byte{','}, MustJSON(name), []byte{':'}, MustJSON(value))
}

// Add puts members, as Field renders them, at the end of the body object. A
// protocol that embeds another one adds what its provider wants this way.
func (r *HTTPRequest) Add(members ...[]byte) {
	n := len(r.Body) - 1
	if n < 0 || len(r.Body[n]) == 0 {
		return
	}
	// The stored parts may be shared, so the brace is cut off, not overwritten.
	r.Body = append(slices.Clone(r.Body[:n]), r.Body[n][:len(r.Body[n])-1])
	r.Body = append(append(r.Body, members...), []byte{'}'})
}

// MustJSON encodes values whose types cannot fail to marshal.
func MustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// JoinBodies appends message bodies separated by commas.
func JoinBodies(parts [][]byte, messages []Encoded) [][]byte {
	for i, m := range messages {
		if i > 0 {
			parts = append(parts, []byte{','})
		}
		parts = append(parts, m.Body)
	}
	return parts
}

// Events iterates over the data fields of a server-sent event stream.
type Events struct {
	sc     *bufio.Scanner
	onRead func()
}

func NewEvents(r io.Reader) *Events {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	return &Events{sc: sc, onRead: func() {}}
}

// Next returns the next non-empty payload other than [DONE]. The slice is valid
// until the following call. It returns io.EOF at the end of the stream.
func (e *Events) Next() ([]byte, error) {
	for e.sc.Scan() {
		e.onRead()
		data, ok := bytes.CutPrefix(e.sc.Bytes(), []byte("data:"))
		if data = bytes.TrimSpace(data); !ok || len(data) == 0 || string(data) == "[DONE]" {
			continue
		}
		return data, nil
	}
	if err := e.sc.Err(); err != nil {
		return nil, fmt.Errorf("read model stream: %w", err)
	}
	return nil, io.EOF
}

type Client struct{ http *http.Client }

func NewClient() *Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 0
	t.MaxIdleConnsPerHost = 1024
	return &Client{&http.Client{Transport: t}}
}

// Stream sends one request and calls onText for each text fragment.
func (c *Client) Stream(ctx context.Context, m Model, r Request, onText func(string)) (Reply, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(idleTimeout, func() { cancel(ErrIdle) })
	defer idle.Stop()

	reply, err := c.stream(ctx, m, r, idle, onText)
	if err != nil && errors.Is(context.Cause(ctx), ErrIdle) {
		return Reply{}, ErrIdle
	}
	return reply, err
}

func (c *Client) stream(ctx context.Context, m Model, r Request, idle *time.Timer, onText func(string)) (Reply, error) {
	out := m.Protocol.Build(m, r)
	if len(m.Extra) > 0 {
		out.Add(m.Extra)
	}
	newBody := func() (io.ReadCloser, error) {
		readers := make([]io.Reader, len(out.Body))
		for i, p := range out.Body {
			readers[i] = bytes.NewReader(p)
		}
		return io.NopCloser(io.MultiReader(readers...)), nil
	}
	body, _ := newBody()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.BaseURL, "/")+out.Path, body)
	if err != nil {
		return Reply{}, err
	}
	// Lets net/http resend when a pooled connection turns out to be closed.
	req.GetBody = newBody
	for _, p := range out.Body {
		req.ContentLength += int64(len(p))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range out.Header {
		req.Header.Set(k, v)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return Reply{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return Reply{}, &StatusError{res.StatusCode, strings.TrimSpace(string(b)), res.Header.Get("Retry-After")}
	}
	events := NewEvents(res.Body)
	events.onRead = func() { idle.Reset(idleTimeout) }
	return m.Protocol.Parse(events, onText)
}
