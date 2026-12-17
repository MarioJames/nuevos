package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/MarioJames/nuevos/module"
)

// Own is the name of the toolset that the engine itself offers.
const Own = "runs"

// own lets an agent show its plan and ask the person. The events are the result:
// whoever shows the run reads the arguments of the calls.
type own struct{}

func (own) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{
		Name: "plan", Needs: "write", Owned: true, Repeatable: true,
		Description: "Show the person your plan for a task with several steps, and how far you are. Every call replaces the whole plan. Skip it for simple tasks.",
		Parameters: json.RawMessage(`{"type":"object","required":["steps"],"properties":{"steps":{"type":"array","items":{"type":"object","required":["title","state"],"properties":{` +
			`"title":{"type":"string","description":"A few words"},"state":{"type":"string","enum":["todo","doing","done"]}}}}}}`),
	}, {
		Name: "ask", Needs: "write", Owned: true, Repeatable: true,
		Description: "Ask the person when you cannot go on without a decision or a fact that only they know. You continue when they have answered. Put all questions into one call.",
		Parameters: json.RawMessage(`{"type":"object","required":["questions"],"properties":{"questions":{"type":"array","minItems":1,"items":{"type":"object","required":["question"],"properties":{` +
			`"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"},"description":"Likely answers. The person can always write another one."}}}}}}`),
	}}, nil
}

func (own) Call(_ context.Context, _ module.Scope, name, arguments string) (string, error) {
	var in struct {
		Steps []struct {
			Title string `json:"title"`
			State string `json:"state"`
		} `json:"steps"`
		Questions []struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(arguments), &in); err != nil {
		return "", err
	}
	if name == "plan" {
		for i, s := range in.Steps {
			if s.Title == "" || s.State != "todo" && s.State != "doing" && s.State != "done" {
				return "", fmt.Errorf("steps[%d] needs a title and the state todo, doing or done", i)
			}
		}
		return "The person sees the plan.", nil
	}
	if len(in.Questions) == 0 {
		return "", errors.New("questions is empty")
	}
	for i, q := range in.Questions {
		if q.Question == "" {
			return "", fmt.Errorf("questions[%d].question is empty", i)
		}
	}
	return "", module.ErrLater
}
