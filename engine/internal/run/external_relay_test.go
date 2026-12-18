package run

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func TestRelayForStoresHashAndKeepsCounters(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	engine := NewEngine(st, Options{Models: map[string]llm.Model{
		"claude": {Protocol: anthropic.Messages{}, BaseURL: "http://127.0.0.1:1", APIKey: "k", Name: "claude-upstream"},
		"gpt":    {Protocol: responses.Responses{}, BaseURL: "http://127.0.0.1:1", APIKey: "k", Name: "gpt-upstream"},
		"local":  {Protocol: llm.Chat{}, BaseURL: "http://127.0.0.1:1", APIKey: "k", Name: "local-upstream"},
	}})
	defer func() {
		cancelCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		engine.Close(cancelCtx)
	}()
	addRun := func(id, status string) {
		t.Helper()
		if _, err := st.Pool().Exec(ctx, `INSERT INTO runs.runs (id, tenant, subject, status, config) VALUES ($1, 'tenant-a', 'alice', $2, '{}')`, id, status); err != nil {
			t.Fatal(err)
		}
	}

	addRun("run_relay", string(Waiting))
	cfg := Config{
		By:       server.Identity{Tenant: "tenant-a", Subject: "alice"},
		Model:    "claude",
		External: &External{Program: module.ProgramClaudeCode, Auth: module.AuthAPI, Model: "claude"},
	}
	relay, err := engine.relayFor(ctx, "run_relay", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if relay.BaseURL != "/v1/runs/relay/anthropic" || relay.Model != "claude" || relay.Protocol != "anthropic" {
		t.Fatalf("relay = %+v", relay)
	}
	raw, err := base64.RawURLEncoding.DecodeString(relay.Token)
	if err != nil || len(raw) != 32 {
		t.Fatalf("token = %q, decoded %d bytes, err %v", relay.Token, len(raw), err)
	}
	var text string
	if err := st.Pool().QueryRow(ctx, `SELECT row_to_json(r)::text FROM runs.relays r WHERE run_id = $1`, "run_relay").Scan(&text); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, relay.Token) {
		t.Fatalf("relay row contains the token in plain text: %s", text)
	}
	var hash []byte
	var tenant, subject, model string
	var expires time.Time
	if err := st.Pool().QueryRow(ctx, `SELECT token_hash, tenant, subject, model, expires_at FROM runs.relays WHERE run_id = $1`, "run_relay").
		Scan(&hash, &tenant, &subject, &model, &expires); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256([]byte(relay.Token))
	if !bytes.Equal(hash, wantHash[:]) {
		t.Fatalf("stored hash = %x, want %x", hash, wantHash[:])
	}
	if tenant != "tenant-a" || subject != "alice" || model != "claude" {
		t.Fatalf("stored tenant/subject/model = %q/%q/%q", tenant, subject, model)
	}
	if d := time.Until(expires); d < 23*time.Hour || d > 25*time.Hour {
		t.Fatalf("expires in %v, want about 24h", d)
	}

	if err := st.AddRelayUsage(ctx, "run_relay", store.Usage{InputTokens: 10, CachedTokens: 2, OutputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	usage, err := engine.relayUsage(ctx, "run_relay")
	if err != nil || usage != (store.Usage{InputTokens: 10, CachedTokens: 2, OutputTokens: 5}) {
		t.Fatalf("usage = %+v, err %v", usage, err)
	}
	second, err := engine.relayFor(ctx, "run_relay", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if second.Token == relay.Token {
		t.Fatal("a second relayFor reused the token")
	}
	usage, err = engine.relayUsage(ctx, "run_relay")
	if err != nil || usage != (store.Usage{InputTokens: 10, CachedTokens: 2, OutputTokens: 5}) {
		t.Fatalf("usage after second relayFor = %+v, err %v", usage, err)
	}
	if _, err := st.RelayByToken(ctx, wantHash[:]); err == nil {
		t.Fatal("the old token still works after relayFor issued a new one")
	}
	newHash := sha256.Sum256([]byte(second.Token))
	row, err := st.RelayByToken(ctx, newHash[:])
	if err != nil || row.RunID != "run_relay" || row.Usage != (store.Usage{InputTokens: 10, CachedTokens: 2, OutputTokens: 5}) {
		t.Fatalf("row for new token = %+v, err %v", row, err)
	}

	tests := []struct {
		model, base, protocol string
	}{
		{"claude", "/v1/runs/relay/anthropic", "anthropic"},
		{"gpt", "/v1/runs/relay/openai", "responses"},
		{"local", "/v1/runs/relay/openai", "chat"},
	}
	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			id := "run_" + tc.model
			addRun(id, string(Waiting))
			got, err := engine.relayFor(ctx, id, Config{
				By:       cfg.By,
				Model:    tc.model,
				External: &External{Program: module.ProgramClaudeCode, Auth: module.AuthAPI, Model: tc.model},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.BaseURL != tc.base || got.Protocol != tc.protocol || got.Model != tc.model {
				t.Fatalf("relay = %+v, want base %s protocol %s model %s", got, tc.base, tc.protocol, tc.model)
			}
		})
	}

	usage, err = engine.relayUsage(ctx, "run_missing")
	if err != nil || usage != (store.Usage{}) {
		t.Fatalf("usage without a row = %+v, err %v", usage, err)
	}
}
