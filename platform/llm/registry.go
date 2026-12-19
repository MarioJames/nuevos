package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// The registry is filled by the init functions of the packages that are
// compiled in: the wire formats here and the providers under models/.
var (
	registryMu sync.RWMutex
	protocols  = map[string]Protocol{}
	cards      = map[string]Card{}
)

func init() { Register("openai-chat", Chat{}) }

// Register makes a protocol available to the settings under name. A provider
// registers the wire format with its differences under its own name, such as
// "deepseek". A name can be registered once.
func Register(name string, p Protocol) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := protocols[name]; dup || name == "" {
		panic(fmt.Sprintf("llm: protocol %q is registered twice or has no name", name))
	}
	protocols[name] = p
}

// Named returns the protocol registered under name.
func Named(name string) (Protocol, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	p, ok := protocols[name]
	return p, ok
}

// Protocols returns the registered names in order.
func Protocols() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return slices.Sorted(maps.Keys(protocols))
}

// Card is what is known about a model before anybody configures it. The
// settings of a model need to say only what differs from its card.
type Card struct {
	ID       string `json:"id"`       // the name the provider's API takes
	Released string `json:"released"` // YYYY-MM-DD
	Protocol string `json:"protocol"` // a registered name
	BaseURL  string `json:"base_url"`
	// The remaining fields mean what they mean in Model.
	ContextWindow   int64  `json:"context_window"`
	MaxOutputTokens int64  `json:"max_output_tokens"`
	Images          bool   `json:"images,omitempty"`
	Effort          string `json:"effort,omitempty"`
	Thinking        string `json:"thinking,omitempty"`
}

// RegisterCards adds the models of one provider from a file such as
// models/deepseek/models.json:
//
//	{"protocol": "deepseek", "base_url": "https://api.deepseek.com/v1", "models": [
//	  {"id": "deepseek-flash", "released": "2026-09-10", "context_window": 1000000, "max_output_tokens": 393216, "images": true}
//	]}
//
// protocol and base_url at the top hold for every model that names none of
// its own. A model can be registered once; a mistake in the file panics,
// because the file is part of the program.
func RegisterCards(file []byte) {
	var f struct {
		Protocol string `json:"protocol"`
		BaseURL  string `json:"base_url"`
		Models   []Card `json:"models"`
	}
	dec := json.NewDecoder(bytes.NewReader(file))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		panic(fmt.Sprintf("llm: model cards: %v", err))
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, c := range f.Models {
		if c.Protocol == "" {
			c.Protocol = f.Protocol
		}
		if c.BaseURL == "" {
			c.BaseURL = f.BaseURL
		}
		if _, dup := cards[c.ID]; dup || c.ID == "" {
			panic(fmt.Sprintf("llm: model card %q is registered twice or has no id", c.ID))
		}
		cards[c.ID] = c
	}
}

// CardOf returns the card of the model that a provider calls id.
func CardOf(id string) (Card, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	c, ok := cards[id]
	return c, ok
}

// Cards returns every registered card, ordered by id.
func Cards() []Card {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := slices.Collect(maps.Values(cards))
	slices.SortFunc(out, func(a, b Card) int { return bytes.Compare([]byte(a.ID), []byte(b.ID)) })
	return out
}

// BodyKeys returns the names of the members that the protocol of m writes
// into a request body, so that Model.Extra can be kept from repeating one.
// It builds a request that uses everything a request can carry.
func BodyKeys(m Model) ([]string, error) {
	m.Extra = nil
	if m.Effort == "" {
		m.Effort = "high"
	}
	p := m.Protocol
	out := p.Build(m, Request{
		System:          "s",
		Messages:        []Encoded{p.Encode(Message{Role: "user", Content: "u"})},
		Tools:           p.EncodeTools([]Tool{{Name: "t"}}),
		NoTools:         true,
		MaxOutputTokens: 1,
	})
	var body map[string]json.RawMessage
	if err := json.Unmarshal(bytes.Join(out.Body, nil), &body); err != nil {
		return nil, fmt.Errorf("the protocol builds a body that is not a JSON object: %w", err)
	}
	return slices.Sorted(maps.Keys(body)), nil
}

// ExtraMembers renders the settings' extra members for Model.Extra, in the
// order of their names so that the request stays the same from call to call.
func ExtraMembers(extra map[string]json.RawMessage) []byte {
	var out []byte
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		out = append(out, Field(k, extra[k])...)
	}
	return out
}
