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

// own lets an agent ask the person (`runs__ask`). The events are the result:
// whoever shows the run reads the arguments of the calls.
type own struct{}

func (own) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{
		Name: "ask", Needs: "write", Owned: true, Repeatable: true,
		Description: "Ask the person when you cannot go on without a decision or a fact that only they know. You continue when they have answered. Put all questions into one call.",
		Parameters: json.RawMessage(`{"type":"object","required":["questions"],"properties":{"questions":{"type":"array","minItems":1,"items":{"type":"object","required":["question"],"properties":{` +
			`"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"},"description":"Likely answers. The person can always write another one."}}}}}}`),
	}}, nil
}

func (own) Call(_ context.Context, _ module.Scope, name, arguments string) (string, error) {
	if name != "ask" {
		return "", fmt.Errorf("there is no tool %q", name)
	}
	var in struct {
		Questions []struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(arguments), &in); err != nil {
		return "", err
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
