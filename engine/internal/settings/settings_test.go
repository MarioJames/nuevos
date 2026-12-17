package settings

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
)

// The example documents every setting, so it has to load.
func TestExampleLoads(t *testing.T) {
	for _, env := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "LOCAL_MODEL_API_KEY"} {
		t.Setenv(env, "value of "+env)
	}
	b, err := os.ReadFile("../../../nuevos.example.json")
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file["runs"])
	if err != nil {
		t.Fatal(err)
	}
	claude := c.Models["claude-sonnet-5-5"]
	if claude.Protocol != (anthropic.Messages{}) || claude.Name != "claude-sonnet-5-5" || claude.ContextWindow == 0 {
		t.Errorf("model: %+v", claude)
	}
}

func TestMistakesAreReportedTogether(t *testing.T) {
	_, err := Load(json.RawMessage(`{"models":{"a":{"base_url":"ftp://x","api_key_env":"NOT_SET_A"},"b":{"protocol":"soap","base_url":"http://x","api_key_env":"NOT_SET_B"}}}`))
	for _, want := range []string{"ftp://x", "NOT_SET_A", "NOT_SET_B", "soap"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
	if _, err := Load(json.RawMessage(`{"modles":{}}`)); err == nil || !strings.Contains(err.Error(), "modles") {
		t.Errorf("typo: %v", err)
	}
}
