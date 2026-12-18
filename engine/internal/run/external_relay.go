package run

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
)

const relayTokenTTL = 24 * time.Hour

// relayFor gives the program of an external run with module.AuthAPI its way
// to cfg.External.Model: the relay's path for the model's protocol and a token
// that works until the run settles.
func (e *Engine) relayFor(ctx context.Context, runID string, cfg Config) (*module.ExternalRelay, error) {
	if cfg.External == nil || cfg.External.Auth != module.AuthAPI {
		return nil, errors.New("the run does not use a model through the relay")
	}
	name := cfg.External.Model
	model, ok := e.Models[name]
	if !ok {
		return nil, fmt.Errorf("model %q is not configured", name)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	hash := sha256.Sum256([]byte(token))
	if err := e.store.PutRelay(ctx, store.Relay{
		RunID: runID, Tenant: cfg.By.Tenant, Subject: cfg.By.Subject, Model: name,
		ExpiresAt: time.Now().Add(relayTokenTTL),
	}, hash[:]); err != nil {
		return nil, err
	}
	protocol := ProtocolName(model.Protocol)
	base := "/v1/runs/relay/openai"
	if protocol == "anthropic" {
		base = "/v1/runs/relay/anthropic"
	}
	return &module.ExternalRelay{BaseURL: base, Token: token, Model: name, Protocol: protocol}, nil
}

// relayUsage is what the relay counted for runID so far: the tokens of every
// model call a program made through it.
func (e *Engine) relayUsage(ctx context.Context, runID string) (store.Usage, error) {
	return e.store.RelayUsage(ctx, runID)
}
