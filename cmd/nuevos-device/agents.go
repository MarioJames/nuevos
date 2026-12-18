package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// This file is the contract between the turn plumbing (agentTurns, in
// turns.go) and the programs it drives (claude.go, codex.go, acp.go). The
// types mirror module.ExternalTurn and module.ExternalEvent; the client does
// not import the server's packages.

type agentTurn struct {
	Program string      `json:"program"`
	Device  string      `json:"device"`
	Dir     string      `json:"dir"`
	Session string      `json:"session,omitempty"`
	Message string      `json:"message"`
	Ask     bool        `json:"ask"`
	Auth    string      `json:"auth"`
	Relay   *agentRelay `json:"relay,omitempty"`
}

type agentRelay struct {
	BaseURL  string `json:"base_url"` // a path; put the address of the server in front of it
	Token    string `json:"token"`
	Model    string `json:"model"`
	Protocol string `json:"protocol"`
}

type agentEvent struct {
	Seq          int64  `json:"seq"`
	Type         string `json:"type"`
	Text         string `json:"text,omitempty"`
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	Input        string `json:"input,omitempty"`
	Output       string `json:"output,omitempty"`
	Failed       bool   `json:"failed,omitempty"`
	Request      string `json:"request,omitempty"`
	Session      string `json:"session,omitempty"`
	Code         string `json:"code,omitempty"`
	Message      string `json:"message,omitempty"`
	InputTokens  int64  `json:"input_tokens,omitempty"`
	CachedTokens int64  `json:"cached_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
}

const (
	authSubscription = "subscription"
	authAPI          = "api"
)

// agentProgram runs one turn of a coding program.
//
// emit sends events in order; it sets Seq itself, so the program leaves it 0.
// It may block for a short time and never fails: the plumbing retries the
// upload. decide receives the person's answers to the permission events the
// program emitted (repeats are possible; ignore an unknown or answered
// request). run returns when the turn is over or ctx ends (cancel); before
// it returns it has stopped every process it started and emitted exactly one
// last event of type "done" or "error" (on cancel: error, code "cancelled").
// dir is turn.Dir already resolved and checked to be a directory.
type agentProgram interface {
	run(ctx context.Context, turn agentTurn, dir string, emit func(agentEvent), decide <-chan agentDecision)
}

type agentDecision struct {
	Request string `json:"request"`
	Allow   bool   `json:"allow"`
}

// serverURL is the address of the server this client is connected to, without
// a trailing slash, set by the turn plumbing before any program runs. A program
// in API mode reaches the relay at serverURL + agentRelay.BaseURL.
var serverURL string

// agentPrograms is filled by the init functions of claude.go, codex.go and
// acp.go with the names of module.Program….
var agentPrograms = map[string]agentProgram{}

// subscriptionEnv is the environment for a program that uses its own sign-in
// on this computer: the client's environment without the credentials that
// would take its place.
func subscriptionEnv() []string {
	drop := map[string]bool{
		"ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "ANTHROPIC_BASE_URL": true,
		"ANTHROPIC_MODEL": true, "ANTHROPIC_SMALL_FAST_MODEL": true,
		"CLAUDE_CODE_USE_BEDROCK": true, "CLAUDE_CODE_USE_VERTEX": true,
		"OPENAI_API_KEY": true, "OPENAI_BASE_URL": true, "CODEX_API_KEY": true,
		"OPENCODE_CONFIG_CONTENT": true,
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			env = append(env, kv)
		}
	}
	return env
}

// programHome is a private directory of the client for one program's
// configuration in API mode, e.g. programHome("codex", "api"). It exists
// with mode 0700 when programHome returns.
func programHome(parts ...string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(append([]string{base, "nuevos-device", "programs"}, parts...)...)
	return dir, os.MkdirAll(dir, 0o700)
}
