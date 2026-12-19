// Package models compiles in the providers of this repository: each package
// below registers its models, and its protocol when its API differs from a
// wire format. Import this package for its effect.
package models

import (
	_ "github.com/MarioJames/nuevos/models/anthropic"
	_ "github.com/MarioJames/nuevos/models/deepseek"
	_ "github.com/MarioJames/nuevos/models/doubao"
	_ "github.com/MarioJames/nuevos/models/glm"
	_ "github.com/MarioJames/nuevos/models/kimi"
	_ "github.com/MarioJames/nuevos/models/minimax"
	_ "github.com/MarioJames/nuevos/models/openai"
	_ "github.com/MarioJames/nuevos/models/qwen"
)
