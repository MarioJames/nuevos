# Models and providers

A model in the settings is one entry under `runs.models`: a name of your
choice and the settings to reach it. The model layer is `platform/llm`: the
`Protocol` contract, the registry of protocols and model cards, and the three
wire formats `openai-chat`, `openai-responses` and `anthropic`. The providers
that come with the program are packages under `models/`, compiled in by
`models/models.go`, which `cmd/nuevos` imports:

```go
import (
	_ "github.com/MarioJames/nuevos/models"
)
```

## 1. Models in the settings

When the model is known, a model card fills in what the entry leaves out: the
protocol, the base URL, the context window, the output cap, whether the model
understands pictures, and sometimes an effort or a thinking mode. The card is
found by the `model` setting, or by the name of the entry when `model` is not
set.

A known model needs only its key:

```json
"runs": {
  "models": {
    "claude-sonnet-5-5": {"api_key_secret": "anthropic"}
  }
}
```

Save the key with `nuevos secret set runs anthropic`. The card of
`claude-sonnet-5-5` gives the rest.

Everything written in the settings wins over the card. A private gateway in
front of the same model needs its own address and key, and nothing else:

```json
"runs": {
  "models": {
    "claude-sonnet-5-5": {
      "api_key_secret": "gateway",
      "base_url": "https://gateway.example.com/anthropic"
    }
  }
}
```

A model without a card needs its full settings. `protocol` defaults to
`openai-chat`, `base_url` is required, and `extra` adds members to every
request body:

```json
"runs": {
  "models": {
    "local-qwen": {
      "protocol": "openai-chat",
      "base_url": "http://127.0.0.1:8000/v1",
      "api_key_secret": "local",
      "model": "qwen3-32b",
      "context_window": 32768,
      "max_output_tokens": 4096,
      "extra": {"enable_thinking": false}
    }
  }
}
```

`qwen3-32b` has no card, so the entry names the protocol and the address. The
`extra` member is added to the body of every request to this model, as
`,"enable_thinking":false`.

### Settings of one model

| Setting | Default | Meaning |
| --- | --- | --- |
| `protocol` | the card's, else `openai-chat` | A registered protocol name: `openai-chat`, `openai-responses`, `anthropic`, or a provider's own name. An unknown name is refused with the list of names. |
| `base_url` | the card's | Provider base URL; required when there is no card. |
| `api_key_secret` | required | Name of a secret of the `runs` section that holds the API key. |
| `model` | the entry name | The provider's model name; it also finds the card. |
| `context_window` | the card's | Input limit in tokens. `0` turns history shortening off. |
| `compact_at` | 80% of `context_window` | Estimated prompt size above which older messages are replaced by a summary. It needs a `context_window` and must be smaller than it. |
| `max_output_tokens` | the card's | Output cap per model call. `anthropic` sends 8192 when nothing sets one. |
| `images` | the card's, else `false` | The model understands pictures. |
| `effort` | the card's | How hard the model should think: `minimal`, `low`, `medium`, `high`, `xhigh` or `max`. A provider sends the nearest level its model accepts. |
| `thinking` | the card's | `adaptive` or `off`. The plain `openai-chat` and `openai-responses` formats refuse it; a provider may refuse it for a model that cannot think. |
| `max_concurrent` | `0` (no limit) | Requests in flight to this model in one process; further calls wait. |
| `extra` | none | A JSON object whose members are added to every request body. A member the protocol writes itself (such as `messages`, `model` or `tools`) is refused when the settings are read. |

A model field that is not in this table is a mistake: the section is read
strictly. `runs.default_model` names the model of a run that names none, and
`runs.small_model` the model for titles and history summaries.

## 2. Providers that come with nuevos

| Directory | Protocol name | Wire format | Endpoint |
| --- | --- | --- | --- |
| `models/anthropic` | `claude` | `anthropic` | `https://api.anthropic.com` |
| `models/openai` | `openai` | `openai-responses` | `https://api.openai.com/v1` |
| `models/deepseek` | `deepseek` | `openai-chat` | `https://api.deepseek.com/v1` |
| `models/minimax` | `minimax` | `openai-chat` | `https://api.minimaxi.com/v1` |
| `models/qwen` | `qwen` | `openai-chat` | `https://dashscope.aliyuncs.com/compatible-mode/v1` |
| `models/doubao` | `doubao` | `openai-chat` | `https://ark.cn-beijing.volces.com/api/v3` |
| `models/glm` | `glm` | `openai-chat` | `https://open.bigmodel.cn/api/paas/v4` |
| `models/kimi` | `kimi` | `openai-chat` | `https://api.moonshot.cn/v1` |

The protocol name is what `protocol` in the settings takes; a provider that
registers its own name still speaks the wire format of its row, and the
endpoint is the `base_url` of its cards. A model name from a provider's
`models.json` finds its card, so an entry for it needs only `api_key_secret`.

Packages under `models/` import only `platform/...`; `TestLayout` in
`cmd/nuevos/main_test.go` checks it.

## 3. Adding a provider

A provider is one package in `models/<provider>/` with two files:

```
models/acme/
  acme.go
  models.json
```

`acme.go` registers the protocol, when the provider's API differs from a wire
format, and its cards:

```go
// Package acme knows the models of Acme and where its API differs
// from the OpenAI chat format.
package acme

import (
	_ "embed"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() {
	llm.Register("acme", Protocol{})
	llm.RegisterCards(cards)
}

// Protocol is the OpenAI chat format with what Acme does differently.
type Protocol struct{ llm.Chat }

// Acme takes its own thinking switch in the body.
func (Protocol) Check(llm.Model) error { return nil }

func (p Protocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	out := p.Chat.Build(m, r)
	if m.Thinking == "off" {
		out.Add(llm.Field("thinking", map[string]bool{"enabled": false}))
	}
	return out
}
```

Embedding the wire format gives every method of `Protocol`; override only what
differs. `llm.Register` makes the name available to `protocol` in the settings,
and a name can be registered once. `llm.RegisterCards` reads the embedded file
at startup; a mistake in it panics, because the file is part of the program.

`models.json` holds the cards of the provider:

```json
{
  "protocol": "acme",
  "base_url": "https://api.acme.example/v1",
  "models": [
    {"id": "acme-large", "released": "2026-10-01", "context_window": 200000, "max_output_tokens": 32768, "images": true},
    {"id": "acme-small", "released": "2026-09-01", "context_window": 64000, "max_output_tokens": 8192, "effort": "high"}
  ]
}
```

`protocol` and `base_url` at the top hold for every model that names none of
its own. A model needs `id`, `released` (`YYYY-MM-DD`), `context_window` and
`max_output_tokens`; `images`, `effort`, `thinking`, `protocol` and `base_url`
are optional.

Import the package for its effect in `models/models.go`:

```go
import _ "github.com/MarioJames/nuevos/models/acme"
```

Then check:

```sh
go test ./models/...
go test ./cmd/nuevos -run TestLayout
```

`TestCards` in `models/models_test.go` checks every card: its protocol is
registered, its `base_url` is https, its date and limits are sane, and it
builds a request for every effort. `TestLayout` lets packages under `models/`
import only `platform/...`.

Before a model is relied on, run a short agent loop against the real API:
two questions that each need a tool, a summary, a short helper call and one
call for every effort. `TestLive` in `models/live_test.go` does that for the
cards named in `NUEVOS_LIVE_MODELS` and takes each key from
`NUEVOS_LIVE_KEY_<PROTOCOL>`:

```sh
NUEVOS_LIVE_MODELS=acme-large NUEVOS_LIVE_KEY_ACME=sk-... go test ./models -run TestLive -v
```

## 4. Refreshing the model cards

The cards cover the models released in the last year. `scripts/model-cards.ts`
writes them from the model list of a LobeHub checkout:

```sh
bun scripts/model-cards.ts /path/to/lobehub
bun scripts/model-cards.ts /path/to/lobehub --since 2026-01-01
```

It reads `packages/model-bank/src/aiModels` of the checkout, keeps chat models
released on or after `--since` (one year before today by default) that have a
context window, and writes `models/<provider>/models.json` for each provider
in its list. The `protocol` and `base_url` of a file, and the `effort` and
`thinking` of a model, are kept from the existing file. A model that is not in
the cards still works with its full settings.

## 5. One model that is different

Often no package is needed:

- A member of the request body that no setting covers: `extra`, such as
  `{"extra": {"enable_thinking": false}}`. It works for any model and any
  protocol.
- One model of a provider with another protocol, address, effort or thinking
  mode: write it in the settings of that entry, or give the model its own
  `protocol`, `base_url`, `effort` or `thinking` in `models.json`.
- Another context window or output cap for one deployment: override it in the
  settings; the card stays right for everybody else.

Write a provider package when the API differs in more than the body: another
stream, another way to send tools or images, another error shape.
