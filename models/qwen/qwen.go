// Package qwen knows the models of Qwen (Alibaba Cloud Model Studio) and where its API differs
// from the OpenAI chat format.
package qwen

import (
	_ "embed"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() { llm.RegisterCards(cards) }
