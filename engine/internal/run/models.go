package run

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
)

// Complete implements module.Models. It sends one system prompt and one user
// message to the small model, or to the default model when none is set, and
// returns the trimmed answer text. It sends no tools and no thinking, at most
// 512 output tokens, within a minute. A call is not a run: nothing is stored
// and it counts as no run.
func (e *Engine) Complete(ctx context.Context, system, user string) (string, error) {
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
	return strings.TrimSpace(reply.Content), nil
}
