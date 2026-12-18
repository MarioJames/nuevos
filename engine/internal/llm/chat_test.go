package llm_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
)

func TestChatBuildEffort(t *testing.T) {
	protocol := llm.Chat{}
	history := []llm.Encoded{protocol.Encode(llm.Message{Role: "user", Content: "hi"})}
	tools := protocol.EncodeTools([]llm.Tool{{Name: "lookup"}})
	tests := []struct {
		name       string
		effort     string
		wantEffort string
	}{
		{name: "empty"},
		{name: "medium", effort: "medium", wantEffort: "medium"},
		{name: "low", effort: "low", wantEffort: "low"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := protocol.Build(
				llm.Model{Name: "gpt", Effort: tc.effort},
				llm.Request{Messages: history, Tools: tools})
			raw := bytes.Join(out.Body, nil)
			if !json.Valid(raw) {
				t.Fatalf("body is not valid JSON: %s", raw)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("decode body %s: %v", raw, err)
			}
			effortRaw, hasEffort := body["reasoning_effort"]
			if tc.wantEffort == "" {
				if hasEffort {
					t.Errorf("reasoning_effort = %s, want absent", effortRaw)
				}
				return
			}
			if !hasEffort {
				t.Fatalf("reasoning_effort absent, want %q: %s", tc.wantEffort, raw)
			}
			var effort string
			if err := json.Unmarshal(effortRaw, &effort); err != nil {
				t.Fatalf("decode reasoning_effort %s: %v", effortRaw, err)
			}
			if effort != tc.wantEffort {
				t.Errorf("reasoning_effort = %q, want %q", effort, tc.wantEffort)
			}
			if e, ti := strings.Index(string(raw), `"reasoning_effort"`), strings.Index(string(raw), `"tools"`); e < 0 || ti < 0 || e > ti {
				t.Errorf("reasoning_effort must come before tools: %s", raw)
			}
		})
	}
}
