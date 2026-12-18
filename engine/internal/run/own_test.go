package run

import (
	"context"
	"errors"
	"testing"

	"github.com/MarioJames/nuevos/module"
)

func TestOwnTools(t *testing.T) {
	tools, err := (own{}).Tools(context.Background(), module.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools = %v, want exactly one", tools)
	}
	for _, tool := range tools {
		if tool.Name == "plan" {
			t.Error("tools include the retired plan tool")
		}
	}
	if tools[0].Name != "ask" {
		t.Errorf("tools[0].Name = %q, want %q", tools[0].Name, "ask")
	}
}

func TestOwnCall(t *testing.T) {
	ctx := context.Background()
	if _, err := (own{}).Call(ctx, module.Scope{}, "plan", `{"steps":[{"title":"look","state":"doing"}]}`); err == nil || err.Error() != `there is no tool "plan"` {
		t.Errorf("Call(plan) error = %v, want %q", err, `there is no tool "plan"`)
	}
	if _, err := (own{}).Call(ctx, module.Scope{}, "ask", `{"questions":[]}`); err == nil {
		t.Error("Call(ask) with empty questions: want an error")
	}
	if _, err := (own{}).Call(ctx, module.Scope{}, "ask", `{"questions":[{"question":"Which city?"}]}`); !errors.Is(err, module.ErrLater) {
		t.Errorf("Call(ask) error = %v, want ErrLater", err)
	}
}
