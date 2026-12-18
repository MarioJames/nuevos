package run

import (
	"context"
	"log/slog"

	"github.com/MarioJames/nuevos/engine/internal/llm"
)

const (
	summaryIntro = "Summary of the conversation so far. The original messages were removed to save space.\n\n"

	summaryPrompt = "Summarize the conversation above so that you can continue it without the original messages. " +
		"Keep the user's goals and instructions, decisions and their reasons, facts, names, numbers, identifiers and file paths, " +
		"results of tool calls that still matter, and open work. " +
		"The user's most recent instruction is the one in force: state it exactly, and where it contradicts earlier ones, " +
		"say that it replaced them. Open work is only what the user still wants and is not finished: " +
		"never list a finished, abandoned or replaced task as open. " +
		"Preserve the active goal (if any) and every exact acceptance or formatting constraint, including filenames, headers, schemas, units and limits. " +
		"Record which files were created or modified in /work and whether each has been exported to the person yet. " +
		"Write only the summary, in the language of the conversation."
)

// compact shrinks the history before it outgrows the model's context window.
// It replaces the oldest messages with a summary and keeps the recent ones.
func (e *Engine) compact(ctx context.Context, s *session) error {
	model := e.Models[s.cfg.Model]
	window := model.ContextWindow
	limit := model.CompactAt
	if limit == 0 {
		limit = window * 8 / 10
	}
	for window > 0 && s.tokens > limit {
		n := s.compactable(window, limit)
		if n == 0 {
			// Nothing can be removed. The provider counts exactly and decides.
			slog.Warn("history is near the context window but cannot be shortened", "run", s.id, "tokens", s.tokens)
			return nil
		}
		reply, err := e.summarise(ctx, s, n)
		if err != nil {
			return err
		}
		if reply.Content == "" {
			return &failure{Error{"compaction_failed", "the model returned an empty summary"}}
		}
		used := usage(reply)
		before := s.tokens
		d := compactData{Summary: reply.Content, Messages: n, Usage: used}
		if err := e.advance(ctx, s, step{drafts: []draft{{compactEvent, d}}, status: Running, used: used}); err != nil {
			return err
		}
		slog.Info("history compacted", "run", s.id, "messages", n, "tokens_before", before, "tokens_after", s.tokens)
		if s.tokens >= before {
			return nil
		}
	}
	return nil
}

// summarise asks for the summary of the first n messages. The small model
// writes it when one is set, with the history encoded for its protocol; the
// run's own model writes it otherwise, as before.
func (e *Engine) summarise(ctx context.Context, s *session, n int) (llm.Reply, error) {
	prompt := summaryPrompt
	if s.cfg.Goal != "" {
		prompt += "\n\nThe active goal for this run, which the summary must keep:\n" + s.cfg.Goal
	}
	if e.Small == "" {
		ask := s.proto.Encode(llm.Message{Role: userEvent, Content: prompt})
		return e.call(ctx, s, llm.Request{
			System: s.cfg.System, Messages: append(s.messages(n), ask), Tools: s.tools, NoTools: true,
		}, func(string) {})
	}
	model, ok := e.Models[e.Small]
	if !ok {
		return llm.Reply{}, &failure{Error{"compaction_failed", "the small model is not configured"}}
	}
	ask := model.Protocol.Encode(llm.Message{Role: userEvent, Content: prompt})
	return e.callModel(ctx, e.Small, model, llm.Request{
		System:   s.cfg.System,
		Messages: append(s.messagesFor(n, model.Protocol), ask),
		Tools:    model.Protocol.EncodeTools(s.cfg.allTools()), NoTools: true,
	}, func(string) {}, func(attempt int) {
		e.publishRetry(s, attempt+1)
	})
}

// compactable returns how many leading messages to summarize: as many as fit
// into one request, leaving about a quarter of the limit as recent messages. A
// cut never separates a tool call from its results, and the last exchange stays.
func (s *session) compactable(window, limit int64) int {
	var total int64
	for _, h := range s.history {
		total += h.tokens()
	}
	cut, head := 0, int64(0)
	for i, h := range s.history {
		if i > 0 && h.role != toolEvent && (i > 1 || s.history[0].role != userEvent || head > limit/8) {
			if head+s.base > window*7/10 {
				break
			}
			cut = i
			if total-head <= limit/4 {
				break
			}
		}
		head += h.tokens()
	}
	return cut
}
