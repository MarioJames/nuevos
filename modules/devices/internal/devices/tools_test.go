package devices

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/module"
)

func TestToolsAndBrief(t *testing.T) {
	ctx := context.Background()
	s := &Service{}

	t.Run("no subject", func(t *testing.T) {
		tools, err := s.Tools(ctx, module.Scope{})
		if err != nil {
			t.Fatal(err)
		}
		if len(tools) != 0 {
			t.Errorf("got %d tools without a subject, want none", len(tools))
		}
		brief, err := s.Brief(ctx, module.Scope{})
		if err != nil {
			t.Fatal(err)
		}
		if brief != "" {
			t.Errorf("brief without a subject: %q, want empty", brief)
		}
	})

	t.Run("with subject", func(t *testing.T) {
		sc := module.Scope{Subject: "ann"}
		tools, err := s.Tools(ctx, sc)
		if err != nil {
			t.Fatal(err)
		}
		if len(tools) != 5 {
			t.Fatalf("got %d tools, want 5", len(tools))
		}

		want := []struct {
			name       string
			needs      string
			owned      bool
			changes    bool
			repeatable bool
		}{
			{toolList, "read", true, false, true},
			{toolRun, "write", true, true, true},
			{toolRead, "read", true, false, true},
			{toolWrite, "write", true, true, true},
			{toolEdit, "write", true, true, true},
		}
		byName := map[string]module.Tool{}
		for _, tool := range tools {
			byName[tool.Name] = tool
			if tool.Description == "" {
				t.Errorf("%s: empty description", tool.Name)
			}
			// The brief carries the device boundary once, not every description.
			if strings.Contains(tool.Description, where) ||
				strings.Contains(tool.Description, "not a sandbox") ||
				strings.Contains(tool.Description, "person's own computer") {
				t.Errorf("%s: the description repeats the brief: %q", tool.Name, tool.Description)
			}
			if !json.Valid(tool.Parameters) {
				t.Errorf("%s: parameters are not valid JSON: %s", tool.Name, tool.Parameters)
			}
		}
		for _, w := range want {
			tool, ok := byName[w.name]
			if !ok {
				t.Errorf("tool %s is missing", w.name)
				continue
			}
			if tool.Needs != w.needs || tool.Owned != w.owned || tool.Changes != w.changes || tool.Repeatable != w.repeatable {
				t.Errorf("%s: got needs=%q owned=%v changes=%v repeatable=%v, want needs=%q owned=%v changes=%v repeatable=%v",
					w.name, tool.Needs, tool.Owned, tool.Changes, tool.Repeatable,
					w.needs, w.owned, w.changes, w.repeatable)
			}
		}

		brief, err := s.Brief(ctx, sc)
		if err != nil {
			t.Fatal(err)
		}
		if brief != where {
			t.Errorf("brief: got %q, want where", brief)
		}
		for _, part := range []string{
			"person's own computer, not in a sandbox",
			"person's own rights",
			"devices__list",
			"os/arch",
			"devices__read",
			"devices__write",
			"devices__edit",
			"devices__run",
		} {
			if !strings.Contains(brief, part) {
				t.Errorf("brief does not contain %q: %q", part, brief)
			}
		}
	})
}
