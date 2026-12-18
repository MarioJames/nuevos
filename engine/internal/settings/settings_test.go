package settings

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// The example documents every setting, so it has to load.
func TestExampleLoads(t *testing.T) {
	b, err := os.ReadFile("../../../settings.example.json")
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	c, err := Load(context.Background(), file["runs"], secrets{"openai": "o", "anthropic": "a", "local": "l"})
	if err != nil {
		t.Fatal(err)
	}
	claude := c.Models["claude-sonnet-5-5"]
	if claude.Protocol != (anthropic.Messages{}) || claude.Name != "claude-sonnet-5-5" || claude.ContextWindow == 0 {
		t.Errorf("model: %+v", claude)
	}
}

func TestMistakesAreReportedTogether(t *testing.T) {
	_, err := Load(context.Background(), json.RawMessage(`{"models":{"a":{"base_url":"ftp://x","api_key_secret":"not-set-a"},"b":{"protocol":"soap","base_url":"http://x","api_key_secret":"not-set-b"}}}`), secrets{})
	for _, want := range []string{"ftp://x", "not-set-a", "not-set-b", "soap"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
	if _, err := Load(context.Background(), json.RawMessage(`{"modles":{}}`), secrets{}); err == nil || !strings.Contains(err.Error(), "modles") {
		t.Errorf("typo: %v", err)
	}
}

type secrets map[string]string

func (s secrets) Get(_ context.Context, _, name string) (server.Secret, error) {
	if v, ok := s[name]; ok {
		return server.NewSecret(v), nil
	}
	return server.Secret{}, module.ErrNoSecret
}
func (secrets) Put(context.Context, pgx.Tx, string, string, server.Secret) error { return nil }
func (secrets) Delete(context.Context, pgx.Tx, string, string) error             { return nil }
