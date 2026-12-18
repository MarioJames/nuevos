package run

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

const (
	maxGoalChecks    = 2
	goalEvalMinTurns = 3
	goalEvalTimeout  = 20 * time.Second

	goalCheckIntro = "Completion check: your previous answer did not yet satisfy the request. Continue and fix what is missing:\n\n"

	goalEvalSystem = `You check whether an assistant's answer fully satisfies the user's request.
Reply with ONLY a JSON object, without prose or code fences:
{"done":true} when the user's request, every explicit constraint (headers, names, formats, sub-questions), and tool outcomes are fully satisfied with no unresolved errors.
{"done":false,"missing":"..."} when anything required is missing, wrong, or unresolved; name precisely what is missing.
Be strict about explicit requirements, but do not invent requirements the user did not ask for.`
)

var (
	deliverableExt     = regexp.MustCompile(`(?i)\.(xlsx|xls|docx|doc|pptx|ppt|pdf|csv|png|jpg|jpeg|svg|zip|html)\b`)
	deliverableWord    = regexp.MustCompile(`(?i)\b(export(?:s|ed|ing)?|workbook|spreadsheet|powerpoint|slide\s+deck|word\s+document|excel|pptx|docx|xlsx)\b`)
	deliverablePhrases = []string{"导出", "交付文件", "保存为", "生成文件"}
)

// wantsDeliverable conservatively detects a request for an exported deliverable
// file, rather than a normal coding, shell or question-answering request.
func wantsDeliverable(text string) bool {
	if deliverableExt.MatchString(text) || deliverableWord.MatchString(text) {
		return true
	}
	for _, phrase := range deliverablePhrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// checkGoal runs the two-layer completion guard on a candidate final answer.
// Layer 1 is deterministic and free; layer 2 asks a small model to judge
// whether the answer satisfies the request. The evaluator fails open.
func (e *Engine) checkGoal(ctx context.Context, s *session, answer string) (feedback, source string, used store.Usage) {
	mode := cmp.Or(s.cfg.GoalCheck, e.GoalCheck, "auto")
	if mode == "off" || s.goalChecks >= maxGoalChecks {
		return "", "", store.Usage{}
	}
	if s.cfg.serverTool("sandbox__export") != nil && s.sandboxMutated && !s.sandboxExported && wantsDeliverable(s.lastUserText) {
		return "You created or modified files in the sandbox for a request that asks for a deliverable file, but you have not exported it yet. " +
			"Verify the file satisfies the request (for example recalculate formulas and check the exact requested headers), " +
			"then call sandbox__export now to give the file to the person.", "deliverable", store.Usage{}
	}
	evaluate := s.cfg.Goal != "" || mode == "always" ||
		mode == "auto" && e.Small != "" && s.turns+1 >= goalEvalMinTurns && s.turnToolCalls > 0
	if !evaluate {
		return "", "", store.Usage{}
	}
	evalName := cmp.Or(e.Small, s.cfg.Model)
	evalModel, ok := e.Models[evalName]
	if !ok {
		return "", "", store.Usage{}
	}
	req := llm.Request{
		System:   goalEvalSystem,
		Messages: []llm.Encoded{evalModel.Protocol.Encode(llm.Message{Role: userEvent, Content: goalEvalPrompt(s, answer)})},
		NoTools:  true,
	}
	evalCtx, cancel := context.WithTimeout(ctx, goalEvalTimeout)
	defer cancel()
	reply, err := e.callModel(evalCtx, evalName, evalModel, req, func(string) {}, nil)
	used = usage(reply)
	if err != nil {
		slog.Warn("goal check failed, continuing", "run", s.id, "error", err)
		return "", "", used
	}
	res, err := parseGoalEval(reply.Content)
	if err != nil {
		slog.Warn("goal check returned invalid JSON, continuing", "run", s.id, "error", err)
		return "", "", used
	}
	if !res.Done {
		if missing := strings.TrimSpace(res.Missing); missing != "" {
			return missing, "evaluator", used
		}
	}
	return "", "", used
}

func goalEvalPrompt(s *session, answer string) string {
	var b strings.Builder
	if s.cfg.Goal != "" {
		b.WriteString("Explicit goal for this run:\n")
		b.WriteString(s.cfg.Goal)
		b.WriteString("\n\n")
	}
	b.WriteString("User's latest message:\n")
	b.WriteString(s.lastUserText)
	b.WriteString("\n\nTools run since the user's message:\n")
	if len(s.cycleTools) == 0 {
		b.WriteString("- (none)\n")
	} else {
		for _, t := range s.cycleTools {
			status := "ok"
			if !t.OK {
				status = "failed"
			}
			name := cmp.Or(t.Name, "(unknown)")
			fmt.Fprintf(&b, "- %s: %s\n", name, status)
		}
	}
	b.WriteString("\nCandidate answer:\n")
	b.WriteString(truncateRunes(answer, 8000))
	return b.String()
}

func truncateRunes(text string, limit int) string {
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	return string(r[:limit]) + "\n[answer truncated]"
}

type goalEvalResult struct {
	Done    bool   `json:"done"`
	Missing string `json:"missing"`
}

func parseGoalEval(content string) (goalEvalResult, error) {
	text := strings.TrimSpace(content)
	if strings.HasPrefix(text, "```") {
		text = strings.TrimPrefix(text, "```")
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		} else {
			text = strings.TrimSpace(text)
			text = strings.TrimPrefix(text, "json")
		}
		text = strings.TrimSpace(text)
		text = strings.TrimSuffix(text, "```")
		text = strings.TrimSpace(text)
	}
	var res goalEvalResult
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		return goalEvalResult{}, err
	}
	return res, nil
}
