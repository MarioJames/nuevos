// Package anthropic knows the models of Anthropic and where its API differs
// from the Anthropic Messages format.
package anthropic

import (
	_ "embed"

	"github.com/MarioJames/nuevos/platform/llm"
	_ "github.com/MarioJames/nuevos/platform/llm/anthropic"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() { llm.RegisterCards(cards) }
