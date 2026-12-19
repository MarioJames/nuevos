package models_test

import (
	"net/url"
	"testing"
	"time"

	_ "github.com/MarioJames/nuevos/models"
	"github.com/MarioJames/nuevos/platform/llm"
)

// Every card must be usable as it is: the settings add only a key.
func TestCards(t *testing.T) {
	cards := llm.Cards()
	if len(cards) == 0 {
		t.Fatal("no cards are registered")
	}
	for _, c := range cards {
		p, ok := llm.Named(c.Protocol)
		if !ok {
			t.Errorf("%s: protocol %q is not registered", c.ID, c.Protocol)
			continue
		}
		if u, err := url.Parse(c.BaseURL); err != nil || u.Scheme != "https" || u.Host == "" {
			t.Errorf("%s: base_url %q", c.ID, c.BaseURL)
		}
		if _, err := time.Parse(time.DateOnly, c.Released); err != nil {
			t.Errorf("%s: released %q", c.ID, c.Released)
		}
		if c.ContextWindow <= 0 || c.MaxOutputTokens <= 0 || c.MaxOutputTokens > c.ContextWindow {
			t.Errorf("%s: context_window %d, max_output_tokens %d", c.ID, c.ContextWindow, c.MaxOutputTokens)
		}
		m := llm.Model{Protocol: p, Name: c.ID, BaseURL: c.BaseURL, ContextWindow: c.ContextWindow, MaxOutputTokens: c.MaxOutputTokens, Images: c.Images, Effort: c.Effort, Thinking: c.Thinking}
		if err := p.Check(m); err != nil {
			t.Errorf("%s: %v", c.ID, err)
		}
		// Whatever effort a run asks for, and thinking off for short requests,
		// must build a request.
		for _, effort := range append([]string{""}, llm.Efforts...) {
			m.Effort, m.Thinking = effort, "off"
			if _, err := llm.BodyKeys(m); err != nil {
				t.Errorf("%s with effort %q: %v", c.ID, effort, err)
			}
		}
	}
}
