package devices

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/MarioJames/nuevos/module"
)

func TestExternalPrograms(t *testing.T) {
	var s Service
	got := s.Programs()
	want := []module.ExternalProgram{
		{
			Name:      "claude-code",
			Title:     "Claude Code",
			Auth:      []string{module.AuthSubscription, module.AuthAPI},
			Protocols: []string{"anthropic"},
			Asks:      true,
		},
		{
			Name:      "codex",
			Title:     "Codex",
			Auth:      []string{module.AuthSubscription, module.AuthAPI},
			Protocols: []string{"responses"},
			Asks:      true,
		},
		{
			Name:      "opencode",
			Title:     "OpenCode",
			Auth:      []string{module.AuthSubscription, module.AuthAPI},
			Protocols: []string{"anthropic", "chat", "responses"},
			Asks:      true,
		},
		{
			Name:      "antigravity",
			Title:     "Antigravity",
			Auth:      []string{module.AuthSubscription},
			Protocols: []string{},
			Asks:      false,
		},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d programs, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Name != want[i].Name ||
			got[i].Title != want[i].Title ||
			!slices.Equal(got[i].Auth, want[i].Auth) ||
			!slices.Equal(got[i].Protocols, want[i].Protocols) ||
			got[i].Asks != want[i].Asks {
			t.Errorf("program[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	raw, err := json.Marshal(got[3])
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"name":"antigravity","title":"Antigravity","auth":["subscription"],"protocols":[],"asks":false}` {
		t.Errorf("antigravity JSON = %s", raw)
	}

	// Mutating the returned slice and nested slices must not affect later calls.
	got[0].Name = "mutated"
	got[0].Auth[0] = "mutated"
	got[0].Protocols[0] = "mutated"
	again := s.Programs()
	if again[0].Name != "claude-code" || again[0].Auth[0] != module.AuthSubscription || again[0].Protocols[0] != "anthropic" {
		t.Fatalf("Programs() returned shared state: %+v", again[0])
	}
}
