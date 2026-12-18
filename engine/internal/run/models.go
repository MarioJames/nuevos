package run

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// Complete implements module.Models. It sends one system prompt and one user
// message to the small model, or to the default model when none is set, and
// returns the trimmed answer text. It sends no tools and no thinking, at most
// 512 output tokens, within a minute. A call is not a run: no run is stored,
// but its tokens count in usage under the model that answered.
func (e *Engine) Complete(ctx context.Context, by server.Identity, system, user string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	name := e.Small
	if name == "" {
		name = e.Default
	}
	model, ok := e.Models[name]
	if !ok {
		return "", fmt.Errorf("model %q is not configured", name)
	}
	// Thinking off and no effort of the model's own: an answer to a short
	// request has no use for either.
	model.Effort = ""
	model.Thinking = "off"
	reply, err := e.callModel(ctx, name, model, llm.Request{
		System:          system,
		Messages:        []llm.Encoded{model.Protocol.Encode(llm.Message{Role: "user", Content: user})},
		MaxOutputTokens: 512,
	}, func(string) {}, nil)
	if err != nil {
		return "", err
	}
	if e.Publish != nil && reply.Usage != (llm.Usage{}) {
		fact := module.ModelUsage{
			Subject:      by.Subject,
			Model:        name,
			InputTokens:  reply.Usage.Input,
			CachedTokens: reply.Usage.Cached,
			OutputTokens: reply.Usage.Output,
		}
		wctx, stop := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
		defer stop()
		if err := pgx.BeginFunc(wctx, e.store.Pool(), func(tx pgx.Tx) error {
			return e.Publish(wctx, tx, "runs.usage", by.Tenant, fact)
		}); err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(reply.Content), nil
}
