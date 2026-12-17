// Package mcp talks to one remote server that speaks the Model Context Protocol.
// It decides nothing: which servers there are, and who may use them, is up to
// the caller.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	setupTimeout = 30 * time.Second // connecting, and listing tools
	callTimeout  = 5 * time.Minute
)

// Endpoint is where a server is. HTTP adds what the server asks for, such as a
// token, and decides which networks and redirects are allowed.
type Endpoint struct {
	URL  string
	SSE  bool // the older transport with a separate event stream
	HTTP *http.Client
}

type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	ReadOnly    bool            `json:"read_only"`
	// Repeatable tools may run again after a crash: the server marked them
	// read-only or idempotent.
	Repeatable bool `json:"repeatable"`
}

// Session is the connection to one server. It opens when it is first used, and
// again when the server has forgotten it.
type Session struct {
	to     Endpoint
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	sess    *sdk.ClientSession
	opening *openCall
	closed  bool
}

type openCall struct {
	done chan struct{}
	err  error
}

var errClosed = errors.New("the connection is closed")

func New(to Endpoint) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{to: to, ctx: ctx, cancel: cancel}
}

func (s *Session) session(ctx context.Context) (*sdk.ClientSession, error) {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, errClosed
		}
		if s.sess != nil {
			defer s.mu.Unlock()
			return s.sess, nil
		}
		open := s.opening
		if open == nil {
			open = &openCall{done: make(chan struct{})}
			s.opening = open
			go s.open(open)
		}
		s.mu.Unlock()
		select {
		case <-open.done:
			if open.err != nil {
				return nil, open.err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// open does not depend on the caller that came first: others wait for it too.
func (s *Session) open(call *openCall) {
	ctx, cancel := context.WithTimeout(s.ctx, setupTimeout)
	defer cancel() // the session outlives it
	var transport sdk.Transport = &sdk.StreamableClientTransport{Endpoint: s.to.URL, HTTPClient: s.to.HTTP, DisableStandaloneSSE: true}
	if s.to.SSE {
		transport = &sdk.SSEClientTransport{Endpoint: s.to.URL, HTTPClient: s.to.HTTP}
		ctx = s.ctx // its event stream lives as long as the context
	}
	sess, err := sdk.NewClient(&sdk.Implementation{Name: "nuevos", Version: "1.0"}, nil).Connect(ctx, transport, nil)
	s.mu.Lock()
	s.opening = nil
	if err == nil && s.closed {
		_ = sess.Close()
		err = errClosed
	}
	if err == nil {
		s.sess = sess
	}
	s.mu.Unlock()
	call.err = err
	close(call.done)
}

func (s *Session) drop(sess *sdk.ClientSession) {
	s.mu.Lock()
	if s.sess == sess {
		s.sess = nil
	}
	s.mu.Unlock()
	_ = sess.Close()
	s.to.HTTP.CloseIdleConnections()
}

func (s *Session) Close() {
	s.cancel()
	s.mu.Lock()
	s.closed = true
	sess, opening := s.sess, s.opening
	s.sess = nil
	s.mu.Unlock()
	if opening != nil {
		<-opening.done
	}
	if sess != nil {
		_ = sess.Close()
	}
}

// Tools asks the server for its tools. The caller keeps them for a while.
func (s *Session) Tools(ctx context.Context) ([]Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	for again := true; ; again = false {
		sess, err := s.session(ctx)
		if err != nil {
			return nil, err
		}
		tools, err := list(ctx, sess)
		if !isConnGone(err) {
			return tools, err
		}
		s.drop(sess)
		if !again || ctx.Err() != nil {
			return nil, err
		}
	}
}

func list(ctx context.Context, sess *sdk.ClientSession) ([]Tool, error) {
	var out []Tool
	for t, err := range sess.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		if t == nil {
			continue
		}
		var parameters json.RawMessage
		if t.InputSchema != nil {
			if parameters, err = json.Marshal(t.InputSchema); err != nil {
				return nil, fmt.Errorf("the input of the tool %q: %w", t.Name, err)
			}
		}
		hints := t.Annotations
		if hints == nil {
			hints = &sdk.ToolAnnotations{}
		}
		out = append(out, Tool{Name: t.Name, Title: t.Title, Description: t.Description, Parameters: parameters,
			ReadOnly: hints.ReadOnlyHint, Repeatable: hints.ReadOnlyHint || hints.IdempotentHint})
	}
	return out, nil
}

// Call runs one tool. An error that the tool itself reports is returned as
// content for the model; err is for transport and protocol failures. A failed
// call is not sent again, because it may have taken effect.
func (s *Session) Call(ctx context.Context, tool, arguments string) (string, error) {
	if err := checkArguments(arguments); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	sess, err := s.session(ctx)
	if err != nil {
		return "", err
	}
	result, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: json.RawMessage(arguments)})
	if err != nil {
		if isConnGone(err) {
			s.drop(sess)
		}
		return "", err
	}
	return formatResult(result)
}

func checkArguments(arguments string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &object); err != nil {
		return fmt.Errorf("MCP tool arguments must be a JSON object: %w", err)
	}
	if object == nil {
		return errors.New("MCP tool arguments must be a JSON object")
	}
	return nil
}

func formatResult(result *sdk.CallToolResult) (string, error) {
	if result == nil {
		return "", errors.New("empty MCP tool result")
	}
	parts := make([]string, 0, len(result.Content))
	for _, content := range result.Content {
		parts = append(parts, formatContent(content))
	}
	text := strings.Join(parts, "\n")
	if len(parts) == 0 && result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return "", fmt.Errorf("encode structured content: %w", err)
		}
		text = string(data)
	}
	if result.IsError {
		return "Error: " + text, nil
	}
	return text, nil
}

func formatContent(content sdk.Content) string {
	switch content := content.(type) {
	case *sdk.TextContent:
		return content.Text
	case *sdk.ImageContent:
		return omitted("image", content.MIMEType)
	case *sdk.AudioContent:
		return omitted("audio", content.MIMEType)
	case *sdk.EmbeddedResource:
		if content.Resource == nil {
			return "[resource omitted]"
		}
		if content.Resource.Blob != nil {
			return omitted("resource", content.Resource.MIMEType)
		}
		return content.Resource.Text
	case *sdk.ResourceLink:
		return "[resource link: " + content.URI + "]"
	case *sdk.ToolResultContent:
		return "[tool result omitted]"
	case *sdk.ToolUseContent:
		return "[tool use omitted]"
	default:
		return "[content omitted]"
	}
}

func omitted(kind, mimeType string) string {
	if mimeType == "" {
		return "[" + kind + " omitted]"
	}
	return "[" + kind + " omitted: " + mimeType + "]"
}

func isConnGone(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sdk.ErrSessionMissing) || errors.Is(err, sdk.ErrConnectionClosed) {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}
