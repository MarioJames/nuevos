package api_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type relayServer struct {
	t       *testing.T
	url     string
	handler http.Handler
	st      *store.Store
	engine  *run.Engine
}

func newRelayServer(t *testing.T, models map[string]llm.Model) *relayServer {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	who := server.New("test", server.Backend(key))
	engine := run.NewEngine(st, run.Options{Models: models})
	handler := api.New(st, engine, who, &module.Offers{})
	srv := httptest.NewServer(handler)
	t.Cleanup(func() {
		srv.Close()
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		engine.Close(closeCtx)
		st.Close()
	})
	return &relayServer{t: t, url: srv.URL, handler: handler, st: st, engine: engine}
}

func (s *relayServer) addRelay(runID, status, model, token string, expires time.Time) {
	s.t.Helper()
	ctx := context.Background()
	if _, err := s.st.Pool().Exec(ctx, `INSERT INTO runs.runs (id, tenant, subject, status, config) VALUES ($1, 'tenant-a', 'alice', $2, '{}')`, runID, status); err != nil {
		s.t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(token))
	if err := s.st.PutRelay(ctx, store.Relay{RunID: runID, Tenant: "tenant-a", Subject: "alice", Model: model, ExpiresAt: expires}, hash[:]); err != nil {
		s.t.Fatal(err)
	}
}

func setRelayToken(r *http.Request, header, token string) {
	if token == "" {
		return
	}
	if header == "x-api-key" {
		r.Header.Set("x-api-key", token)
	} else {
		r.Header.Set("Authorization", "Bearer "+token)
	}
}

func sendRelay(t *testing.T, method, url, path, header, token, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	setRelayToken(req, header, token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, b
}

type relayErrorBody struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type relayCaptured struct {
	path, auth, apiKey, version string
	body                        map[string]json.RawMessage
	raw                         string
}

func TestRelayForwardsStreamsAndCountsUsage(t *testing.T) {
	const (
		anthropicFirst = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":3,\"cache_creation_input_tokens\":2,\"output_tokens\":1}}}\n\n"
		anthropicRest  = "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		responsesFirst = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"
		responsesRest  = "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":20,\"input_tokens_details\":{\"cached_tokens\":5},\"output_tokens\":8}}}\n\n"
		chatFirst      = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"
		chatRest       = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":9,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n\ndata: [DONE]\n\n"
	)
	tests := []struct {
		name, modelName, protocolName, route, upstream, key, tokenHeader, providerPath string
		protocol                                                                       llm.Protocol
		requestBody, first, rest, marker                                               string
		checkBody                                                                      func(t *testing.T, body map[string]json.RawMessage)
		checkRequest                                                                   func(t *testing.T, c relayCaptured)
		want                                                                           store.Usage
	}{
		{
			name: "anthropic", modelName: "claude", protocol: anthropic.Messages{}, protocolName: "anthropic",
			route: "/v1/runs/relay/anthropic/v1/messages", upstream: "claude-upstream", key: "key-anthropic",
			tokenHeader: "x-api-key", providerPath: "/v1/messages",
			requestBody: `{"model":"claude","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"keep":{"x":true}}`,
			first:       anthropicFirst, rest: anthropicRest, marker: "event: message_start",
			checkBody: func(t *testing.T, body map[string]json.RawMessage) {
				if string(body["max_tokens"]) != "64" || string(body["keep"]) != `{"x":true}` {
					t.Errorf("forwarded body = %s", body)
				}
				if string(body["messages"]) != `[{"role":"user","content":"hi"}]` {
					t.Errorf("messages = %s", body["messages"])
				}
			},
			checkRequest: func(t *testing.T, c relayCaptured) {
				if c.apiKey != "key-anthropic" || c.version != "2023-06-01" || c.auth != "" {
					t.Errorf("provider auth headers = apiKey %q version %q authorization %q", c.apiKey, c.version, c.auth)
				}
			},
			want: store.Usage{InputTokens: 15, CachedTokens: 3, OutputTokens: 7},
		},
		{
			name: "responses", modelName: "gpt", protocol: responses.Responses{}, protocolName: "responses",
			route: "/v1/runs/relay/openai/v1/responses", upstream: "gpt-upstream", key: "key-responses",
			tokenHeader: "Authorization", providerPath: "/responses",
			requestBody: `{"model":"gpt","input":"hi","stream":true,"store":false,"custom":"keep"}`,
			first:       responsesFirst, rest: responsesRest, marker: "response.output_text.delta",
			checkBody: func(t *testing.T, body map[string]json.RawMessage) {
				if string(body["custom"]) != `"keep"` || string(body["store"]) != "false" || string(body["input"]) != `"hi"` {
					t.Errorf("forwarded body = %s", body)
				}
			},
			checkRequest: func(t *testing.T, c relayCaptured) {
				if c.auth != "Bearer key-responses" || c.apiKey != "" {
					t.Errorf("provider auth headers = authorization %q apiKey %q", c.auth, c.apiKey)
				}
			},
			want: store.Usage{InputTokens: 20, CachedTokens: 5, OutputTokens: 8},
		},
		{
			name: "chat", modelName: "chat", protocol: llm.Chat{}, protocolName: "chat",
			route: "/v1/runs/relay/openai/v1/chat/completions", upstream: "chat-upstream", key: "key-chat",
			tokenHeader: "x-api-key", providerPath: "/chat/completions",
			requestBody: `{"model":"chat","stream":true,"temperature":0.2,"messages":[{"role":"user","content":"hi"}]}`,
			first:       chatFirst, rest: chatRest, marker: `"content":"hi"`,
			checkBody: func(t *testing.T, body map[string]json.RawMessage) {
				if string(body["temperature"]) != "0.2" {
					t.Errorf("temperature = %s", body["temperature"])
				}
				var opts struct {
					IncludeUsage bool `json:"include_usage"`
				}
				if err := json.Unmarshal(body["stream_options"], &opts); err != nil || !opts.IncludeUsage {
					t.Errorf("stream_options = %s, err %v, want include_usage true", body["stream_options"], err)
				}
			},
			checkRequest: func(t *testing.T, c relayCaptured) {
				if c.auth != "Bearer key-chat" || c.apiKey != "" {
					t.Errorf("provider auth headers = authorization %q apiKey %q", c.auth, c.apiKey)
				}
			},
			want: store.Usage{InputTokens: 30, CachedTokens: 4, OutputTokens: 9},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			var calls atomic.Int32
			captured := make(chan relayCaptured, 1)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, _ := io.ReadAll(r.Body)
				var body map[string]json.RawMessage
				_ = json.Unmarshal(raw, &body)
				captured <- relayCaptured{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"), body, string(raw)}
				w.Header().Set("Content-Type", "text/event-stream")
				controller := http.NewResponseController(w)
				_, _ = io.WriteString(w, tc.first)
				_ = controller.Flush()
				<-release
				_, _ = io.WriteString(w, tc.rest)
				_ = controller.Flush()
			}))
			t.Cleanup(func() {
				unblock()
				provider.Close()
			})
			srv := newRelayServer(t, map[string]llm.Model{
				tc.modelName: {Protocol: tc.protocol, BaseURL: provider.URL, APIKey: tc.key, Name: tc.upstream},
			})
			token := "tok-" + tc.name
			runID := "run_" + tc.name
			srv.addRelay(runID, "waiting", tc.modelName, token, time.Now().Add(time.Hour))

			reqCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.url+tc.route, strings.NewReader(tc.requestBody))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			setRelayToken(req, tc.tokenHeader, token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				b, _ := io.ReadAll(res.Body)
				t.Fatalf("relay status %d: %s", res.StatusCode, b)
			}
			reader := bufio.NewReader(res.Body)
			var streamed strings.Builder
			for !strings.Contains(streamed.String(), tc.marker) {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatalf("stream did not arrive before the provider finished: %v (got %q)", err, streamed.String())
				}
				streamed.WriteString(line)
			}
			unblock()
			rest, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			streamed.WriteString(string(rest))
			if streamed.String() != tc.first+tc.rest {
				t.Errorf("streamed body = %q, want %q", streamed.String(), tc.first+tc.rest)
			}

			if calls.Load() != 1 {
				t.Fatalf("provider called %d times, want 1", calls.Load())
			}
			c := <-captured
			if c.path != tc.providerPath {
				t.Errorf("provider path = %q, want %q", c.path, tc.providerPath)
			}
			var model string
			if err := json.Unmarshal(c.body["model"], &model); err != nil || model != tc.upstream {
				t.Errorf("upstream model = %q (raw %s), want %q", model, c.body["model"], tc.upstream)
			}
			tc.checkBody(t, c.body)
			tc.checkRequest(t, c)
			usage, err := srv.st.RelayUsage(context.Background(), runID)
			if err != nil {
				t.Fatal(err)
			}
			if usage != tc.want {
				t.Errorf("usage = %+v, want %+v", usage, tc.want)
			}
		})
	}
}

func TestRelayCountsUsageFromJSONBody(t *testing.T) {
	tests := []struct {
		name, modelName, protocolName, route, upstream, key, requestBody, responseBody string
		protocol                                                                       llm.Protocol
		want                                                                           store.Usage
		wantNoStreamOptions                                                            bool
	}{
		{
			name: "anthropic", modelName: "claude", protocol: anthropic.Messages{}, protocolName: "anthropic",
			route: "/v1/runs/relay/anthropic/v1/messages", upstream: "claude-upstream", key: "key-anthropic",
			requestBody:  `{"model":"claude","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`,
			responseBody: `{"id":"msg_1","type":"message","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":12,"cache_read_input_tokens":3,"cache_creation_input_tokens":1,"output_tokens":4}}`,
			want:         store.Usage{InputTokens: 16, CachedTokens: 3, OutputTokens: 4},
		},
		{
			name: "responses", modelName: "gpt", protocol: responses.Responses{}, protocolName: "responses",
			route: "/v1/runs/relay/openai/v1/responses", upstream: "gpt-upstream", key: "key-responses",
			requestBody:  `{"model":"gpt","input":"hi"}`,
			responseBody: `{"id":"resp_1","usage":{"input_tokens":22,"input_tokens_details":{"cached_tokens":6},"output_tokens":10}}`,
			want:         store.Usage{InputTokens: 22, CachedTokens: 6, OutputTokens: 10},
		},
		{
			name: "chat", modelName: "chat", protocol: llm.Chat{}, protocolName: "chat",
			route: "/v1/runs/relay/openai/v1/chat/completions", upstream: "chat-upstream", key: "key-chat",
			requestBody:         `{"model":"chat","messages":[{"role":"user","content":"hi"}]}`,
			responseBody:        `{"id":"chat_1","choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":32,"completion_tokens":11,"prompt_tokens_details":{"cached_tokens":7}}}`,
			want:                store.Usage{InputTokens: 32, CachedTokens: 7, OutputTokens: 11},
			wantNoStreamOptions: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan relayCaptured, 1)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var body map[string]json.RawMessage
				_ = json.Unmarshal(raw, &body)
				captured <- relayCaptured{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"), body, string(raw)}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.responseBody)
			}))
			defer provider.Close()
			srv := newRelayServer(t, map[string]llm.Model{
				tc.modelName: {Protocol: tc.protocol, BaseURL: provider.URL, APIKey: tc.key, Name: tc.upstream},
			})
			token := "tok-json-" + tc.name
			runID := "run_json_" + tc.name
			srv.addRelay(runID, "waiting", tc.modelName, token, time.Now().Add(time.Hour))
			res, body := sendRelay(t, http.MethodPost, srv.url, tc.route, "x-api-key", token, tc.requestBody)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status %d: %s", res.StatusCode, body)
			}
			if string(body) != tc.responseBody {
				t.Errorf("body = %q, want %q", body, tc.responseBody)
			}
			if ct := res.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			c := <-captured
			var model string
			if err := json.Unmarshal(c.body["model"], &model); err != nil || model != tc.upstream {
				t.Errorf("upstream model = %q, want %q", model, tc.upstream)
			}
			if c.auth != "Bearer "+tc.key && c.apiKey != tc.key {
				t.Errorf("provider auth headers = authorization %q apiKey %q, want key %q", c.auth, c.apiKey, tc.key)
			}
			if tc.wantNoStreamOptions {
				if _, ok := c.body["stream_options"]; ok {
					t.Errorf("non-stream request got stream_options: %s", c.raw)
				}
			}
			usage, err := srv.st.RelayUsage(context.Background(), runID)
			if err != nil {
				t.Fatal(err)
			}
			if usage != tc.want {
				t.Errorf("usage = %+v, want %+v", usage, tc.want)
			}
		})
	}
}

func TestRelayRejectsBadTokensAndWrongProtocol(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the provider must not be called", http.StatusInternalServerError)
	}))
	defer provider.Close()
	srv := newRelayServer(t, map[string]llm.Model{
		"claude": {Protocol: anthropic.Messages{}, BaseURL: provider.URL, APIKey: "k", Name: "up-claude"},
		"chat":   {Protocol: llm.Chat{}, BaseURL: provider.URL, APIKey: "k", Name: "up-chat"},
		"gpt":    {Protocol: responses.Responses{}, BaseURL: provider.URL, APIKey: "k", Name: "up-gpt"},
	})
	now := time.Now()
	give := func(id, status, model, token string, expires time.Time) {
		srv.addRelay(id, status, model, token, expires)
	}
	give("run_claude", "waiting", "claude", "tok-claude", now.Add(time.Hour))
	give("run_chat", "waiting", "chat", "tok-chat", now.Add(time.Hour))
	give("run_gpt", "waiting", "gpt", "tok-gpt", now.Add(time.Hour))
	give("run_expired", "waiting", "claude", "tok-expired", now.Add(-time.Minute))
	give("run_completed", "completed", "claude", "tok-completed", now.Add(time.Hour))
	give("run_failed", "failed", "claude", "tok-failed", now.Add(time.Hour))
	give("run_cancelled", "cancelled", "claude", "tok-cancelled", now.Add(time.Hour))

	anthropicBody := `{"model":"claude","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	openaiBody := `{"model":"chat","input":"hi","messages":[{"role":"user","content":"hi"}]}`
	tests := []struct {
		name, method, path, header, token, body, family string
		wantStatus                                      int
		wantCode                                        string
	}{
		{"missing anthropic", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "", "", anthropicBody, "anthropic", 401, ""},
		{"unknown anthropic", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "Authorization", "nope", anthropicBody, "anthropic", 401, ""},
		{"missing openai", http.MethodPost, "/v1/runs/relay/openai/v1/responses", "", "", openaiBody, "openai", 401, ""},
		{"unknown openai", http.MethodPost, "/v1/runs/relay/openai/v1/chat/completions", "x-api-key", "nope", openaiBody, "openai", 401, ""},
		{"expired", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "x-api-key", "tok-expired", anthropicBody, "anthropic", 401, ""},
		{"completed", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "x-api-key", "tok-completed", anthropicBody, "anthropic", 401, ""},
		{"failed", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "x-api-key", "tok-failed", anthropicBody, "anthropic", 401, ""},
		{"cancelled", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "x-api-key", "tok-cancelled", anthropicBody, "anthropic", 401, ""},
		{"settled models", http.MethodGet, "/v1/runs/relay/anthropic/v1/models", "x-api-key", "tok-completed", "", "anthropic", 401, ""},
		{"anthropic token on responses", http.MethodPost, "/v1/runs/relay/openai/v1/responses", "x-api-key", "tok-claude", openaiBody, "openai", 400, "wrong_protocol"},
		{"anthropic token on chat", http.MethodPost, "/v1/runs/relay/openai/v1/chat/completions", "Authorization", "tok-claude", openaiBody, "openai", 400, "wrong_protocol"},
		{"chat token on anthropic", http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", "x-api-key", "tok-chat", anthropicBody, "anthropic", 400, "wrong_protocol"},
		{"responses token on chat", http.MethodPost, "/v1/runs/relay/openai/v1/chat/completions", "x-api-key", "tok-gpt", openaiBody, "openai", 400, "wrong_protocol"},
		{"anthropic token on openai models", http.MethodGet, "/v1/runs/relay/openai/v1/models", "x-api-key", "tok-claude", "", "openai", 400, "wrong_protocol"},
		{"chat token on anthropic models", http.MethodGet, "/v1/runs/relay/anthropic/v1/models", "x-api-key", "tok-chat", "", "anthropic", 400, "wrong_protocol"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, body := sendRelay(t, tc.method, srv.url, tc.path, tc.header, tc.token, tc.body)
			if res.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", res.StatusCode, tc.wantStatus, body)
			}
			var e relayErrorBody
			if err := json.Unmarshal(body, &e); err != nil {
				t.Fatalf("decode error %q: %v", body, err)
			}
			if tc.family == "anthropic" && e.Type != "error" {
				t.Errorf("anthropic error body = %s, want type error", body)
			}
			if tc.family == "openai" && e.Type != "" {
				t.Errorf("openai error body = %s, want top-level error only", body)
			}
			if tc.wantStatus == 401 && e.Error.Type != "authentication_error" {
				t.Errorf("401 error type = %q, body %s", e.Error.Type, body)
			}
			if e.Error.Code != tc.wantCode {
				t.Errorf("error code = %q, want %q: %s", e.Error.Code, tc.wantCode, body)
			}
		})
	}
}

func TestRelayModels(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "models does not call the provider", http.StatusInternalServerError)
	}))
	defer provider.Close()
	srv := newRelayServer(t, map[string]llm.Model{
		"claude": {Protocol: anthropic.Messages{}, BaseURL: provider.URL, APIKey: "k", Name: "up-claude"},
		"chat":   {Protocol: llm.Chat{}, BaseURL: provider.URL, APIKey: "k", Name: "up-chat"},
		"gpt":    {Protocol: responses.Responses{}, BaseURL: provider.URL, APIKey: "k", Name: "up-gpt"},
	})
	now := time.Now()
	srv.addRelay("run_claude", "waiting", "claude", "tok-claude", now.Add(time.Hour))
	srv.addRelay("run_chat", "waiting", "chat", "tok-chat", now.Add(time.Hour))
	srv.addRelay("run_gpt", "waiting", "gpt", "tok-gpt", now.Add(time.Hour))
	tests := []struct {
		name, path, header, token, wantModel, wantObject string
	}{
		{"anthropic", "/v1/runs/relay/anthropic/v1/models", "x-api-key", "tok-claude", "claude", ""},
		{"chat", "/v1/runs/relay/openai/v1/models", "Authorization", "tok-chat", "chat", "list"},
		{"responses", "/v1/runs/relay/openai/v1/models", "x-api-key", "tok-gpt", "gpt", "list"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, body := sendRelay(t, http.MethodGet, srv.url, tc.path, tc.header, tc.token, "")
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d: %s", res.StatusCode, body)
			}
			var got struct {
				Object string `json:"object"`
				Data   []struct {
					ID   string `json:"id"`
					Type string `json:"type"`
				} `json:"data"`
			}
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Data) != 1 || got.Data[0].ID != tc.wantModel {
				t.Fatalf("models = %s, want one model %q", body, tc.wantModel)
			}
			if got.Object != tc.wantObject {
				t.Errorf("object = %q, want %q", got.Object, tc.wantObject)
			}
		})
	}
}

func TestRelayCountsUsageWhenClientGoesAway(t *testing.T) {
	goOn := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(goOn) }) }
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		controller := http.NewResponseController(w)
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":9,\"cache_read_input_tokens\":1}}}\n\n")
		_ = controller.Flush()
		<-goOn
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":6}}\n\n")
		_ = controller.Flush()
	}))
	t.Cleanup(func() {
		release()
		provider.Close()
	})
	srv := newRelayServer(t, map[string]llm.Model{
		"claude": {Protocol: anthropic.Messages{}, BaseURL: provider.URL, APIKey: "k", Name: "up-claude"},
	})
	const runID, token = "run_away", "tok-away"
	srv.addRelay(runID, "waiting", "claude", token, time.Now().Add(time.Hour))

	reqCtx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.url+"/v1/runs/relay/anthropic/v1/messages",
		strings.NewReader(`{"model":"claude","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(res.Body)
	var seen strings.Builder
	for !strings.Contains(seen.String(), "message_start") {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read first event: %v", err)
		}
		seen.WriteString(line)
	}
	cancel()
	res.Body.Close()
	release()

	want := store.Usage{InputTokens: 10, CachedTokens: 1, OutputTokens: 6}
	deadline := time.Now().Add(5 * time.Second)
	for {
		usage, err := srv.st.RelayUsage(context.Background(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if usage == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("usage = %+v, want %+v after the client went away", usage, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRelayKeepsProviderError(t *testing.T) {
	const providerBody = `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, providerBody)
	}))
	defer provider.Close()
	srv := newRelayServer(t, map[string]llm.Model{
		"claude": {Protocol: anthropic.Messages{}, BaseURL: provider.URL, APIKey: "k", Name: "up-claude"},
	})
	const runID = "run_error"
	srv.addRelay(runID, "waiting", "claude", "tok-error", time.Now().Add(time.Hour))
	res, body := sendRelay(t, http.MethodPost, srv.url, "/v1/runs/relay/anthropic/v1/messages", "x-api-key", "tok-error",
		`{"model":"claude","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", res.StatusCode, body)
	}
	if string(body) != providerBody {
		t.Errorf("error body = %q, want %q", body, providerBody)
	}
	if got := res.Header.Get("Retry-After"); got != "7" {
		t.Errorf("Retry-After = %q, want 7", got)
	}
	usage, err := srv.st.RelayUsage(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	if usage != (store.Usage{}) {
		t.Errorf("usage from an error body = %+v, want zero", usage)
	}
}

func TestRelayLimitsBody(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the provider must not be called", http.StatusInternalServerError)
	}))
	defer provider.Close()
	srv := newRelayServer(t, map[string]llm.Model{
		"claude": {Protocol: anthropic.Messages{}, BaseURL: provider.URL, APIKey: "k", Name: "up-claude"},
	})
	srv.addRelay("run_large", "waiting", "claude", "tok-large", time.Now().Add(time.Hour))
	req := httptest.NewRequest(http.MethodPost, "/v1/runs/relay/anthropic/v1/messages", strings.NewReader(`{"model":"claude"}`))
	req.ContentLength = 32<<20 + 1
	req.Header.Set("x-api-key", "tok-large")
	rec := httptest.NewRecorder()
	srv.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	var e relayErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Error.Code != "too_large" || e.Type != "error" {
		t.Errorf("error body = %s", rec.Body.String())
	}
}
