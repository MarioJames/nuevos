package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

var relayClient = &http.Client{}

func (s *service) relayRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/runs/relay/anthropic/v1/messages", s.relay("anthropic"))
	mux.HandleFunc("POST /v1/runs/relay/openai/v1/responses", s.relay("responses"))
	mux.HandleFunc("POST /v1/runs/relay/openai/v1/chat/completions", s.relay("chat"))
	mux.HandleFunc("GET /v1/runs/relay/anthropic/v1/models", s.relayModels("anthropic"))
	mux.HandleFunc("GET /v1/runs/relay/openai/v1/models", s.relayModels("openai"))
}

func relayFamily(protocol string) string {
	if protocol == "anthropic" {
		return "anthropic"
	}
	return "openai"
}

func relayError(w http.ResponseWriter, family string, status int, kind, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	detail := map[string]string{"type": kind, "message": message}
	if code != "" {
		detail["code"] = code
	}
	body := any(map[string]any{"error": detail})
	if family == "anthropic" {
		body = map[string]any{"type": "error", "error": detail}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func relayTokenOf(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if scheme, token, ok := strings.Cut(auth, " "); ok && strings.EqualFold(scheme, "Bearer") {
			if token = strings.TrimSpace(token); token != "" {
				return token
			}
		}
	}
	return strings.TrimSpace(r.Header.Get("x-api-key"))
}

// relayAuthorize checks the run token and that the route's protocol fits the
// model. want is "anthropic", "responses", "chat" or "openai" for either
// OpenAI protocol.
func (s *service) relayAuthorize(w http.ResponseWriter, r *http.Request, family, want string) (store.Relay, llm.Model, bool) {
	token := relayTokenOf(r)
	if token == "" {
		relayError(w, family, http.StatusUnauthorized, "authentication_error", "", "missing relay token")
		return store.Relay{}, llm.Model{}, false
	}
	hash := sha256.Sum256([]byte(token))
	row, err := s.store.RelayByToken(r.Context(), hash[:])
	if errors.Is(err, store.ErrNotFound) {
		relayError(w, family, http.StatusUnauthorized, "authentication_error", "", "unknown relay token")
		return store.Relay{}, llm.Model{}, false
	}
	if err != nil {
		slog.Error("could not look up relay token", "error", err)
		relayError(w, family, http.StatusInternalServerError, "api_error", "internal", "internal error")
		return store.Relay{}, llm.Model{}, false
	}
	if time.Now().After(row.ExpiresAt) {
		relayError(w, family, http.StatusUnauthorized, "authentication_error", "", "relay token has expired")
		return store.Relay{}, llm.Model{}, false
	}
	if run.Status(row.Status).Settled() {
		relayError(w, family, http.StatusUnauthorized, "authentication_error", "", "relay token belongs to a finished run")
		return store.Relay{}, llm.Model{}, false
	}
	model, ok := s.engine.Models[row.Model]
	if !ok {
		relayError(w, family, http.StatusBadRequest, "invalid_request_error", "invalid_request", fmt.Sprintf("model %q is not configured", row.Model))
		return store.Relay{}, llm.Model{}, false
	}
	protocol := run.ProtocolName(model.Protocol)
	fits := protocol == want
	if want == "openai" {
		fits = protocol != "anthropic"
	}
	if !fits {
		relayError(w, family, http.StatusBadRequest, "invalid_request_error", "wrong_protocol", "the request protocol is not the model's protocol")
		return store.Relay{}, llm.Model{}, false
	}
	return row, model, true
}

func (s *service) relayModels(family string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		row, _, ok := s.relayAuthorize(w, r, family, family)
		if !ok {
			return
		}
		if family == "anthropic" {
			writeJSON(w, http.StatusOK, map[string]any{
				"data": []map[string]any{{
					"type": "model", "id": row.Model, "display_name": row.Model, "created_at": time.Now().UTC().Format(time.RFC3339),
				}},
				"has_more": false, "first_id": row.Model, "last_id": row.Model,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"object": "list",
			"data": []map[string]any{{
				"id": row.Model, "object": "model", "created": time.Now().Unix(), "owned_by": "nuevos",
			}},
		})
	}
}

func (s *service) relay(protocol string) http.HandlerFunc {
	family := relayFamily(protocol)
	return func(w http.ResponseWriter, r *http.Request) {
		row, model, ok := s.relayAuthorize(w, r, family, protocol)
		if !ok {
			return
		}
		if r.ContentLength > maxBody {
			relayError(w, family, http.StatusRequestEntityTooLarge, "request_too_large", "too_large", "the request body may have at most 32 MB")
			return
		}
		src := http.MaxBytesReader(w, r.Body, maxBody)
		body, err := io.ReadAll(src)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				relayError(w, family, http.StatusRequestEntityTooLarge, "request_too_large", "too_large", "the request body may have at most 32 MB")
			} else {
				relayError(w, family, http.StatusBadRequest, "invalid_request_error", "invalid_request", "could not read the request body")
			}
			return
		}
		rewritten, stream, err := rewriteRelayBody(body, protocol, model.Name)
		if err != nil {
			relayError(w, family, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			return
		}
		s.relayForward(w, r, family, protocol, row, model, rewritten, stream)
	}
}

func rewriteRelayBody(body []byte, protocol, upstreamModel string) ([]byte, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, false, errors.New("the request body must be a JSON object")
	}
	name, err := json.Marshal(upstreamModel)
	if err != nil {
		return nil, false, err
	}
	fields["model"] = name
	var stream bool
	if raw, ok := fields["stream"]; ok {
		_ = json.Unmarshal(raw, &stream)
	}
	if protocol == "chat" && stream {
		opts := map[string]json.RawMessage{}
		if raw, ok := fields["stream_options"]; ok && len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
			if err := json.Unmarshal(raw, &opts); err != nil {
				return nil, false, errors.New("stream_options must be a JSON object")
			}
			if opts == nil {
				opts = map[string]json.RawMessage{}
			}
		}
		opts["include_usage"] = json.RawMessage("true")
		raw, err := json.Marshal(opts)
		if err != nil {
			return nil, false, err
		}
		fields["stream_options"] = raw
	}
	out, err := json.Marshal(fields)
	return out, stream, err
}

// relayUpstreamLimit bounds one model call through the relay.
const relayUpstreamLimit = 30 * time.Minute

func (s *service) relayForward(w http.ResponseWriter, r *http.Request, family, protocol string, row store.Relay, model llm.Model, body []byte, stream bool) {
	// Keep reading the provider after the program disconnects so its usage is
	// counted, but not for ever when the provider never ends the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), relayUpstreamLimit)
	defer cancel()
	// The protocol gives the provider path and auth headers without a second model config.
	built := model.Protocol.Build(model, llm.Request{})
	target := strings.TrimRight(model.BaseURL, "/") + built.Path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		relayError(w, family, http.StatusInternalServerError, "api_error", "internal", "could not build the model request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range built.Header {
		req.Header.Set(k, v)
	}
	if protocol == "anthropic" {
		if beta := r.Header.Get("anthropic-beta"); beta != "" {
			req.Header.Set("anthropic-beta", beta)
		}
	}
	res, err := relayClient.Do(req)
	if err != nil {
		slog.Warn("relay could not reach model provider", "model", row.Model, "error", err)
		relayError(w, family, http.StatusBadGateway, "api_error", "model_unreachable", "could not reach the model provider")
		return
	}
	defer res.Body.Close()
	for k, values := range res.Header {
		switch strings.ToLower(k) {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
			continue
		}
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(res.StatusCode)

	tracker := &relayUsageTracker{protocol: protocol}
	contentType := strings.ToLower(res.Header.Get("Content-Type"))
	sse := strings.Contains(contentType, "text/event-stream") || (contentType == "" && stream && res.StatusCode == http.StatusOK)
	if sse {
		relayStream(w, res.Body, tracker)
	} else {
		relayCopyBody(w, res.Body, tracker)
	}
	if tracker.usage != (store.Usage{}) {
		wctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer stop()
		if err := s.store.AddRelayUsage(wctx, row.RunID, tracker.usage); err != nil {
			slog.Warn("could not record relay usage", "run", row.RunID, "error", err)
		}
	}
}

func relayStream(w http.ResponseWriter, body io.Reader, tracker *relayUsageTracker) {
	flusher, _ := w.(http.Flusher)
	rd := bufio.NewReader(body)
	write := true
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			if write {
				if _, werr := w.Write(line); werr != nil {
					write = false
				} else if flusher != nil {
					flusher.Flush()
				}
			}
			if data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
				data = bytes.TrimSpace(data)
				if len(data) > 0 && string(data) != "[DONE]" {
					tracker.event(data)
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Debug("relay stopped reading model stream", "error", err)
			}
			return
		}
	}
}

func relayCopyBody(w http.ResponseWriter, body io.Reader, tracker *relayUsageTracker) {
	var buf bytes.Buffer
	write := true
	tmp := make([]byte, 32*1024)
	for {
		n, err := body.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
			if write {
				if _, werr := w.Write(tmp[:n]); werr != nil {
					write = false
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Debug("relay stopped reading model answer", "error", err)
			}
			break
		}
	}
	tracker.body(buf.Bytes())
}

type relayUsageTracker struct {
	protocol string
	usage    store.Usage
}

type wireAnthropicUsage struct {
	InputTokens              *int64 `json:"input_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
}

func (u *wireAnthropicUsage) applyInput(dst *store.Usage) {
	if u == nil || u.InputTokens == nil {
		return
	}
	total := *u.InputTokens
	if u.CacheReadInputTokens != nil {
		total += *u.CacheReadInputTokens
		dst.CachedTokens = *u.CacheReadInputTokens
	}
	if u.CacheCreationInputTokens != nil {
		total += *u.CacheCreationInputTokens
	}
	dst.InputTokens = total
}

type wireResponsesUsage struct {
	InputTokens        int64 `json:"input_tokens"`
	InputTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens int64 `json:"output_tokens"`
}

func (u *wireResponsesUsage) storeUsage() store.Usage {
	return store.Usage{InputTokens: u.InputTokens, CachedTokens: u.InputTokensDetails.CachedTokens, OutputTokens: u.OutputTokens}
}

type wireChatUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	PromptTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u *wireChatUsage) storeUsage() store.Usage {
	return store.Usage{InputTokens: u.PromptTokens, CachedTokens: u.PromptTokensDetails.CachedTokens, OutputTokens: u.CompletionTokens}
}

func (t *relayUsageTracker) event(data []byte) {
	switch t.protocol {
	case "anthropic":
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				Usage *wireAnthropicUsage `json:"usage"`
			} `json:"message"`
			Usage *wireAnthropicUsage `json:"usage"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		switch ev.Type {
		case "message_start":
			ev.Message.Usage.applyInput(&t.usage)
		case "message_delta":
			if ev.Usage != nil {
				if ev.Usage.OutputTokens != nil {
					t.usage.OutputTokens = *ev.Usage.OutputTokens
				}
				ev.Usage.applyInput(&t.usage)
			}
		}
	case "responses":
		var ev struct {
			Type     string `json:"type"`
			Response struct {
				Usage *wireResponsesUsage `json:"usage"`
			} `json:"response"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		if (ev.Type == "response.completed" || ev.Type == "response.incomplete") && ev.Response.Usage != nil {
			t.usage = ev.Response.Usage.storeUsage()
		}
	case "chat":
		var ev struct {
			Usage *wireChatUsage `json:"usage"`
		}
		if json.Unmarshal(data, &ev) != nil || ev.Usage == nil {
			return
		}
		t.usage = ev.Usage.storeUsage()
	}
}

func (t *relayUsageTracker) body(raw []byte) {
	switch t.protocol {
	case "anthropic":
		var b struct {
			Usage *wireAnthropicUsage `json:"usage"`
		}
		if json.Unmarshal(raw, &b) == nil && b.Usage != nil {
			b.Usage.applyInput(&t.usage)
			if b.Usage.OutputTokens != nil {
				t.usage.OutputTokens = *b.Usage.OutputTokens
			}
		}
	case "responses":
		var b struct {
			Usage *wireResponsesUsage `json:"usage"`
		}
		if json.Unmarshal(raw, &b) == nil && b.Usage != nil {
			t.usage = b.Usage.storeUsage()
		}
	case "chat":
		var b struct {
			Usage *wireChatUsage `json:"usage"`
		}
		if json.Unmarshal(raw, &b) == nil && b.Usage != nil {
			t.usage = b.Usage.storeUsage()
		}
	}
}
