// Package openai knows the models of OpenAI and where its API differs
// from the OpenAI Responses format.
package openai

import (
	_ "embed"

	"github.com/MarioJames/nuevos/platform/llm"
	_ "github.com/MarioJames/nuevos/platform/llm/responses"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() { llm.RegisterCards(cards) }
