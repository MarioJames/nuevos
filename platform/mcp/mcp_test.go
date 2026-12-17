package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MarioJames/nuevos/platform/mcp"
)

func startServer(t *testing.T, opts *sdk.ServerOptions, wrap func(http.Handler) http.Handler) (*sdk.Server, *httptest.Server) {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1.0"}, opts)
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		return server
	}, &sdk.StreamableHTTPOptions{
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	var h http.Handler = handler
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(func() {
		for sess := range server.Sessions() {
			sess.Close()
		}
		ts.Close()
	})
	return server, ts
}

func objectSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"q": map[string]any{"type": "string"},
		},
	}
}

func addStaticTool(server *sdk.Server, tool *sdk.Tool, text string) {
	server.AddTool(tool, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil
	})
}

func TestListsTools(t *testing.T) {
	server, ts := startServer(t, &sdk.ServerOptions{PageSize: 2}, nil)
	addStaticTool(server, &sdk.Tool{
		Name:        "alpha",
		Description: "first tool",
		InputSchema: objectSchema(),
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}, "a")
	addStaticTool(server, &sdk.Tool{
		Name:        "beta",
		Description: "second tool",
		InputSchema: objectSchema(),
		Annotations: &sdk.ToolAnnotations{IdempotentHint: true},
	}, "b")
	addStaticTool(server, &sdk.Tool{
		Name:        "gamma",
		Description: "third tool",
		InputSchema: objectSchema(),
	}, "g")

	client := mcp.New(mcp.Endpoint{URL: ts.URL, HTTP: &http.Client{}})
	t.Cleanup(client.Close)

	tools, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools() error = %v", err)
	}
	var names []string
	var readOnly, repeatable []bool
	for _, tool := range tools {
		names = append(names, tool.Name)
		readOnly = append(readOnly, tool.ReadOnly)
		repeatable = append(repeatable, tool.Repeatable)
	}
	if got, want := strings.Join(names, ","), "alpha,beta,gamma"; got != want {
		t.Fatalf("tools = %s, want %s", got, want)
	}
	wantReadOnly := []bool{true, false, false}
	wantRepeatable := []bool{true, true, false}
	for i := range wantRepeatable {
		if readOnly[i] != wantReadOnly[i] {
			t.Errorf("tool %q ReadOnly = %v, want %v", names[i], readOnly[i], wantReadOnly[i])
		}
		if repeatable[i] != wantRepeatable[i] {
			t.Errorf("tool %q Repeatable = %v, want %v", names[i], repeatable[i], wantRepeatable[i])
		}
	}
	if tools[0].Description != "first tool" || tools[1].Description != "second tool" || tools[2].Description != "third tool" {
		t.Errorf("descriptions = %q, %q, %q", tools[0].Description, tools[1].Description, tools[2].Description)
	}
	for _, tool := range tools {
		var schema map[string]any
		if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
			t.Fatalf("Parameters of %q is not JSON: %v", tool.Name, err)
		}
		if schema["type"] != "object" {
			t.Errorf("Parameters of %q = %s, want object schema", tool.Name, tool.Parameters)
		}
		if _, ok := schema["properties"]; !ok {
			t.Errorf("Parameters of %q = %s, missing properties", tool.Name, tool.Parameters)
		}
	}
}

func TestCallResults(t *testing.T) {
	server, ts := startServer(t, nil, nil)
	server.AddTool(&sdk.Tool{
		Name:        "text",
		InputSchema: objectSchema(),
	}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{
			&sdk.TextContent{Text: "hello"},
			&sdk.TextContent{Text: "world"},
		}}, nil
	})
	server.AddTool(&sdk.Tool{
		Name:        "mixed",
		InputSchema: objectSchema(),
	}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{
			&sdk.TextContent{Text: "before"},
			&sdk.ImageContent{Data: []byte{1, 2, 3}, MIMEType: "image/png"},
			&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "mem://doc", Text: "embedded"}},
		}}, nil
	})
	server.AddTool(&sdk.Tool{
		Name:        "structured",
		InputSchema: objectSchema(),
	}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{StructuredContent: map[string]any{"answer": 42}}, nil
	})
	server.AddTool(&sdk.Tool{
		Name:        "fail",
		InputSchema: objectSchema(),
	}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{
			IsError: true,
			Content: []sdk.Content{&sdk.TextContent{Text: "bad input"}},
		}, nil
	})
	server.AddTool(&sdk.Tool{
		Name:        "echo",
		InputSchema: objectSchema(),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(req.Params.Arguments)}}}, nil
	})

	client := mcp.New(mcp.Endpoint{URL: ts.URL, HTTP: &http.Client{}})
	t.Cleanup(client.Close)
	ctx := context.Background()

	cases := []struct {
		tool string
		args string
		want string
	}{
		{"text", `{}`, "hello\nworld"},
		{"mixed", `{}`, "before\n[image omitted: image/png]\nembedded"},
		{"structured", `{}`, `{"answer":42}`},
		{"fail", `{}`, "Error: bad input"},
		{"echo", `{"q":"value"}`, `{"q":"value"}`},
	}
	for _, tc := range cases {
		got, err := client.Call(ctx, tc.tool, tc.args)
		if err != nil {
			t.Errorf("Call(%q) error = %v", tc.tool, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Call(%q) = %q, want %q", tc.tool, got, tc.want)
		}
	}

	if _, err := client.Call(ctx, "text", `[]`); err == nil {
		t.Error("Call with non-object arguments returned nil error")
	}
}

func TestListRecoversAfterServerForgetsSessions(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1.0"}, nil)
	addStaticTool(server, &sdk.Tool{Name: "ping", InputSchema: objectSchema()}, "ok")

	newHandler := func() http.Handler {
		return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
			JSONResponse:               true,
			DisableLocalhostProtection: true,
		})
	}
	var mu sync.RWMutex
	current := newHandler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		h := current
		mu.RUnlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		for sess := range server.Sessions() {
			sess.Close()
		}
		ts.Close()
	})

	client := mcp.New(mcp.Endpoint{URL: ts.URL, HTTP: &http.Client{}})
	t.Cleanup(client.Close)
	if got, err := client.Call(context.Background(), "ping", `{}`); err != nil || got != "ok" {
		t.Fatalf("initial Call() = %q, %v", got, err)
	}

	// A fresh handler has no session for the client's old session ID.
	mu.Lock()
	current = newHandler()
	mu.Unlock()

	tools, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools() after session loss error = %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "ping" {
		t.Fatalf("Tools() after session loss = %+v", tools)
	}
}

func TestCallNotRepeatedAfterResponseLost(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1.0"}, nil)
	var calls atomic.Int32
	server.AddTool(&sdk.Tool{Name: "ping", InputSchema: objectSchema()}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		calls.Add(1)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
	})
	base := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	var loseNext atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loseNext.CompareAndSwap(true, false) {
			rec := httptest.NewRecorder()
			base.ServeHTTP(rec, r)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		base.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		for sess := range server.Sessions() {
			sess.Close()
		}
		ts.Close()
	})

	client := mcp.New(mcp.Endpoint{URL: ts.URL, HTTP: &http.Client{}})
	t.Cleanup(client.Close)
	if got, err := client.Call(context.Background(), "ping", `{}`); err != nil || got != "ok" {
		t.Fatalf("initial Call() = %q, %v", got, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("after initial call tool ran %d times, want 1", got)
	}

	loseNext.Store(true)
	if _, err := client.Call(context.Background(), "ping", `{}`); err == nil {
		t.Fatal("Call() whose response was lost returned nil error")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("after lost response tool ran %d times, want 2 (one per Call)", got)
	}

	if got, err := client.Call(context.Background(), "ping", `{}`); err != nil || got != "ok" {
		t.Fatalf("Call() after session drop = %q, %v", got, err)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("after recovery call tool ran %d times, want 3", got)
	}
}

func TestConcurrentFirstCallsOpenOneSession(t *testing.T) {
	var initialized atomic.Int32
	server, ts := startServer(t, &sdk.ServerOptions{
		InitializedHandler: func(context.Context, *sdk.InitializedRequest) {
			initialized.Add(1)
		},
	}, nil)
	addStaticTool(server, &sdk.Tool{Name: "ping", InputSchema: objectSchema()}, "ok")

	client := mcp.New(mcp.Endpoint{URL: ts.URL, HTTP: &http.Client{}})
	t.Cleanup(client.Close)

	const n = 20
	start := make(chan struct{})
	contents := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			contents[i], errs[i] = client.Call(context.Background(), "ping", `{}`)
		})
	}
	close(start)
	wg.Wait()
	for i := range n {
		if errs[i] != nil || contents[i] != "ok" {
			t.Fatalf("call %d = %q, %v", i, contents[i], errs[i])
		}
	}
	if got := initialized.Load(); got != 1 {
		t.Fatalf("server initialized %d sessions, want 1", got)
	}
}

func TestSessionSurvivesOpeningContextCancel(t *testing.T) {
	var initialized atomic.Int32
	server, ts := startServer(t, &sdk.ServerOptions{
		InitializedHandler: func(context.Context, *sdk.InitializedRequest) {
			initialized.Add(1)
		},
	}, nil)
	addStaticTool(server, &sdk.Tool{Name: "ping", InputSchema: objectSchema()}, "ok")

	client := mcp.New(mcp.Endpoint{URL: ts.URL, HTTP: &http.Client{}})
	t.Cleanup(client.Close)

	ctx, cancel := context.WithCancel(context.Background())
	if got, err := client.Call(ctx, "ping", `{}`); err != nil || got != "ok" {
		cancel()
		t.Fatalf("Call(opening ctx) = %q, %v", got, err)
	}
	cancel()
	if got, err := client.Call(context.Background(), "ping", `{}`); err != nil || got != "ok" {
		t.Fatalf("Call(after cancel) = %q, %v", got, err)
	}
	if got := initialized.Load(); got != 1 {
		t.Fatalf("server initialized %d sessions, want 1", got)
	}
}

func TestOlderTransport(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1.0"}, nil)
	addStaticTool(server, &sdk.Tool{Name: "ping", InputSchema: objectSchema()}, "ok")
	ts := httptest.NewServer(sdk.NewSSEHandler(func(*http.Request) *sdk.Server { return server }, &sdk.SSEOptions{DisableLocalhostProtection: true}))
	client := mcp.New(mcp.Endpoint{URL: ts.URL, SSE: true, HTTP: &http.Client{}})
	t.Cleanup(func() { client.Close(); ts.CloseClientConnections(); ts.Close() })
	tools, err := client.Tools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("Tools() = %+v, %v", tools, err)
	}
	if got, err := client.Call(context.Background(), "ping", `{}`); err != nil || got != "ok" {
		t.Fatalf("Call() = %q, %v", got, err)
	}
}
