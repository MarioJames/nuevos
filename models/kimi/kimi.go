// Package kimi knows the models of Kimi (Moonshot) and where its API differs
// from the OpenAI chat format.
package kimi

import (
	_ "embed"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() { llm.RegisterCards(cards) }
