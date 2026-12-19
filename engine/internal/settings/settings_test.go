package settings

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/llm"
	"github.com/MarioJames/nuevos/platform/llm/anthropic"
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
	if c.Small != "gpt-4.1-mini" {
		t.Errorf("Small = %q, want gpt-4.1-mini from the example", c.Small)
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

func TestEffortAndThinking(t *testing.T) {
	tests := []struct {
		name         string
		model        string
		wantErr      string
		wantEffort   string
		wantThinking string
	}{
		{
			name:       "valid effort",
			model:      `{"protocol":"openai-chat","base_url":"http://x","api_key_secret":"k","effort":"high"}`,
			wantEffort: "high",
		},
		{
			name:    "invalid effort",
			model:   `{"protocol":"openai-chat","base_url":"http://x","api_key_secret":"k","effort":"extreme"}`,
			wantErr: "extreme",
		},
		{
			name:    "thinking on a non-anthropic protocol",
			model:   `{"protocol":"openai-responses","base_url":"http://x","api_key_secret":"k","thinking":"adaptive"}`,
			wantErr: "thinking",
		},
		{
			name:         "thinking off on anthropic",
			model:        `{"protocol":"anthropic","base_url":"http://x","api_key_secret":"k","thinking":"off"}`,
			wantThinking: "off",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			section := json.RawMessage(`{"models":{"a":` + tc.model + `}}`)
			c, err := Load(context.Background(), section, secrets{"k": "v"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want mention of %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			got := c.Models["a"]
			if got.Effort != tc.wantEffort || got.Thinking != tc.wantThinking {
				t.Errorf("model effort/thinking = %q/%q, want %q/%q", got.Effort, got.Thinking, tc.wantEffort, tc.wantThinking)
			}
		})
	}
}

func TestCompactAt(t *testing.T) {
	tests := []struct {
		name    string
		model   string
		wantErr string
		want    int64
	}{
		{"unset", `{"base_url":"http://x","api_key_secret":"k","context_window":1000}`, "", 0},
		{"below the window", `{"base_url":"http://x","api_key_secret":"k","context_window":1000,"compact_at":900}`, "", 900},
		{"negative", `{"base_url":"http://x","api_key_secret":"k","context_window":1000,"compact_at":-1}`, "compact_at", 0},
		{"without a window", `{"base_url":"http://x","api_key_secret":"k","compact_at":900}`, "compact_at", 0},
		{"equal to the window", `{"base_url":"http://x","api_key_secret":"k","context_window":1000,"compact_at":1000}`, "compact_at", 0},
		{"above the window", `{"base_url":"http://x","api_key_secret":"k","context_window":1000,"compact_at":1001}`, "compact_at", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			section := json.RawMessage(`{"models":{"a":` + tc.model + `}}`)
			c, err := Load(context.Background(), section, secrets{"k": "v"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want mention of %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := c.Models["a"].CompactAt; got != tc.want {
				t.Errorf("CompactAt = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMaxConcurrent(t *testing.T) {
	section := json.RawMessage(`{"models":{"a":{"base_url":"http://x","api_key_secret":"k","max_concurrent":7}}}`)
	c, err := Load(context.Background(), section, secrets{"k": "v"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := c.Models["a"].MaxConcurrent; got != 7 {
		t.Errorf("max_concurrent = %d, want 7", got)
	}
	section = json.RawMessage(`{"models":{"a":{"base_url":"http://x","api_key_secret":"k","max_concurrent":-1}}}`)
	if _, err := Load(context.Background(), section, secrets{"k": "v"}); err == nil || !strings.Contains(err.Error(), "max_concurrent") {
		t.Errorf("negative max_concurrent: err = %v, want a mention of max_concurrent", err)
	}
	section = json.RawMessage(`{"models":{"a":{"base_url":"http://x","api_key_secret":"k"}}}`)
	c, err = Load(context.Background(), section, secrets{"k": "v"})
	if err != nil {
		t.Fatalf("Load without max_concurrent: %v", err)
	}
	if got := c.Models["a"].MaxConcurrent; got != 0 {
		t.Errorf("max_concurrent without the setting = %d, want 0", got)
	}
}

func TestGoalCheck(t *testing.T) {
	models := `"models":{"a":{"base_url":"http://x","api_key_secret":"k"}}`
	for _, want := range []string{"", "auto", "always", "off"} {
		t.Run("valid "+want, func(t *testing.T) {
			section := json.RawMessage(`{"goal_check":"` + want + `",` + models + `}`)
			c, err := Load(context.Background(), section, secrets{"k": "v"})
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if c.GoalCheck != want {
				t.Errorf("GoalCheck = %q, want %q", c.GoalCheck, want)
			}
		})
	}
	c, err := Load(context.Background(), json.RawMessage(`{`+models+`}`), secrets{"k": "v"})
	if err != nil {
		t.Fatalf("Load without goal_check: %v", err)
	}
	if c.GoalCheck != "" {
		t.Errorf("GoalCheck without the setting = %q, want empty", c.GoalCheck)
	}
	section := json.RawMessage(`{"goal_check":"sometimes",` + models + `}`)
	if _, err := Load(context.Background(), section, secrets{"k": "v"}); err == nil || !strings.Contains(err.Error(), "goal_check") || !strings.Contains(err.Error(), "sometimes") {
		t.Errorf("invalid goal_check: err = %v, want a mention of goal_check and sometimes", err)
	}
}

func TestSmallModel(t *testing.T) {
	models := `"models":{"big":{"base_url":"http://x","api_key_secret":"k"},"tiny":{"base_url":"http://x","api_key_secret":"k"}}`
	c, err := Load(context.Background(), json.RawMessage(`{"small_model":"tiny",`+models+`}`), secrets{"k": "v"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Small != "tiny" {
		t.Errorf("Small = %q, want tiny", c.Small)
	}
	c, err = Load(context.Background(), json.RawMessage(`{`+models+`}`), secrets{"k": "v"})
	if err != nil {
		t.Fatalf("Load without small_model: %v", err)
	}
	if c.Small != "" {
		t.Errorf("Small without the setting = %q, want empty", c.Small)
	}
	if _, err := Load(context.Background(), json.RawMessage(`{"small_model":"nope",`+models+`}`), secrets{"k": "v"}); err == nil || !strings.Contains(err.Error(), "small_model") || !strings.Contains(err.Error(), "nope") {
		t.Errorf("unknown small_model: err = %v, want a mention of small_model and nope", err)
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

func init() {
	llm.RegisterCards([]byte(`{"protocol":"anthropic","base_url":"https://cards.example","models":[
		{"id":"card-model","released":"2026-01-01","context_window":1000,"max_output_tokens":100,"images":true,"thinking":"adaptive"}]}`))
}

// A model with a card needs only its key; what the settings say wins.
func TestModelCard(t *testing.T) {
	load := func(models string) (Runtime, error) {
		return Load(context.Background(), json.RawMessage(`{"models":`+models+`}`), secrets{"k": "v"})
	}
	c, err := load(`{"card-model":{"api_key_secret":"k"},"mine":{"model":"card-model","api_key_secret":"k","base_url":"http://gateway","context_window":500,"images":false,"thinking":"off"}}`)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Models["card-model"]
	if got.Protocol.Wire() != llm.WireAnthropic || got.BaseURL != "https://cards.example" || got.ContextWindow != 1000 || got.MaxOutputTokens != 100 || !got.Images || got.Thinking != "adaptive" {
		t.Errorf("from the card: %+v", got)
	}
	mine := c.Models["mine"]
	if mine.Name != "card-model" || mine.BaseURL != "http://gateway" || mine.ContextWindow != 500 || mine.MaxOutputTokens != 100 || mine.Images || mine.Thinking != "off" {
		t.Errorf("settings over the card: %+v", mine)
	}
	if _, err := load(`{"nobody-knows":{"api_key_secret":"k"}}`); err == nil || !strings.Contains(err.Error(), "base_url is required") || strings.Count(err.Error(), "\n") > 0 {
		t.Errorf("a model without a card and without base_url: %v", err)
	}
}

func TestExtra(t *testing.T) {
	load := func(extra string) (Runtime, error) {
		return Load(context.Background(), json.RawMessage(`{"models":{"a":{"base_url":"http://x","api_key_secret":"k","extra":`+extra+`}}}`), secrets{"k": "v"})
	}
	c, err := load(`{"enable_thinking":false,"a":{"b":1}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(c.Models["a"].Extra), `,"a":{"b":1},"enable_thinking":false`; got != want {
		t.Errorf("Extra = %s, want %s", got, want)
	}
	for _, taken := range []string{"messages", "model", "reasoning_effort", "tools", "max_completion_tokens"} {
		if _, err := load(`{"` + taken + `":1}`); err == nil || !strings.Contains(err.Error(), taken) {
			t.Errorf("extra %q: %v", taken, err)
		}
	}
}
