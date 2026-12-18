package a2ui

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/plugins"
)

const fixSuffix = `Read plugins__skill(name: "a2ui:a2ui") for valid schemas and fix the operations.`

const validOpsJSON = `[
  {"version":"1.0","createSurface":{"surfaceId":"card-1","title":"Weekly trend","presentation":"inline"}},
  {"version":"1.0","updateComponents":{"surfaceId":"card-1","components":[
    {"id":"root","component":"Column","children":["head"]},
    {"id":"head","component":"Heading","text":"Weekly active users"}
  ]}},
  {"version":"1.0","updateDataModel":{"surfaceId":"card-1","value":{"x":1}}}
]`

func renderArgs(ops string) string {
	return fmt.Sprintf(`{"operations":%s}`, ops)
}

type surfaceOut struct {
	Surface struct {
		Version      string            `json:"version"`
		CatalogID    string            `json:"catalogId"`
		SurfaceID    string            `json:"surfaceId"`
		Title        string            `json:"title"`
		Fallback     string            `json:"fallback"`
		Presentation string            `json:"presentation"`
		Operations   []json.RawMessage `json:"operations"`
	} `json:"surface"`
}

func decodeSurface(t *testing.T, out string) surfaceOut {
	t.Helper()
	var v surfaceOut
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}
	if v.Surface.Version != "1.0" || v.Surface.SurfaceID == "" || len(v.Surface.Operations) == 0 {
		t.Fatalf("output lacks a surface: %+v", v.Surface)
	}
	return v
}

func callRender(t *testing.T, args string) (string, error) {
	t.Helper()
	b, ok := plugins.Lookup("a2ui")
	if !ok {
		t.Fatal("plugins.Lookup(\"a2ui\") not registered")
	}
	return b.Call(context.Background(), module.Scope{}, "render", args)
}

func TestBuiltinRegistered(t *testing.T) {
	b, ok := plugins.Lookup("a2ui")
	if !ok {
		t.Fatal("plugins.Lookup(\"a2ui\") not registered")
	}
	if b.DefaultEnabled {
		t.Error("DefaultEnabled = true, want false")
	}
	wantFiles := []string{
		"plugin.json",
		"skills/a2ui/SKILL.md",
		"skills/a2ui/references/layout.md",
		"skills/a2ui/references/data-display.md",
		"skills/a2ui/references/charts-media.md",
		"skills/a2ui/references/forms-actions.md",
	}
	for _, p := range wantFiles {
		data, ok := b.Files[p]
		if !ok || len(data) == 0 {
			t.Errorf("Files lacks %q", p)
		}
	}
	// Tools contract.
	ts := b.Tools()
	if len(ts) != 1 {
		t.Fatalf("Tools() = %d tools, want 1", len(ts))
	}
	tool := ts[0]
	if tool.Name != "render" || tool.Needs != "read" || !tool.Owned || !tool.Repeatable || tool.Changes {
		t.Errorf("tool = %+v, want render/read/owned/repeatable/no-changes", tool)
	}
	var params struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tool.Parameters, &params); err != nil {
		t.Fatalf("Parameters is not valid JSON: %v", err)
	}
	found := false
	for _, r := range params.Required {
		if r == "operations" {
			found = true
		}
	}
	if !found || params.Properties["operations"].Type != "array" ||
		params.Properties["title"].Type != "string" || params.Properties["fallback"].Type != "string" {
		t.Errorf("Parameters = %s, want required operations array + optional title/fallback strings", tool.Parameters)
	}
	if _, err := b.Call(context.Background(), module.Scope{}, "nope", `{}`); err == nil {
		t.Error("unknown tool was accepted, want an error")
	}
}

// pack.Find lives in modules/plugins/internal/pack, which Go's internal rule
// keeps to the modules/plugins tree: this package (plugins/a2ui) cannot import
// it, exactly as docs/examples/expense/service/plugin_test.go notes. This test
// therefore checks the same files and rules pack.Find("a2ui", b.Files) applies
// on the Agent Plugins path (readAP + addSkill): supported $schema, valid
// plugin name, string manifest fields, author keys, and skills/<name>/SKILL.md
// files with valid front matter — with no component skipped.
func TestPackFindCleanParseEquivalent(t *testing.T) {
	b, ok := plugins.Lookup("a2ui")
	if !ok {
		t.Fatal("plugins.Lookup(\"a2ui\") not registered")
	}
	raw, ok := b.Files["plugin.json"]
	if !ok {
		t.Fatal("plugin.json missing")
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("plugin.json is not valid JSON: %v", err)
	}
	if m["$schema"] != "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json" {
		t.Errorf("$schema = %v, want the supported 1.1.0 schema", m["$schema"])
	}
	name, _ := m["name"].(string)
	pluginNameRule := regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,62}[a-z0-9])?$`)
	if name != "a2ui" || !pluginNameRule.MatchString(name) || strings.Contains(name, "--") || strings.Contains(name, "..") {
		t.Errorf("name = %q, want valid plugin name \"a2ui\"", name)
	}
	for key, want := range map[string]string{
		"version":     "1.0.0",
		"displayName": "A2UI 交互卡片",
		"description": "在对话中渲染 A2UI 1.0 可视化卡片、指标看板、图表、对比表与交互表单（默认关闭，按需开启）。",
	} {
		if m[key] != want {
			t.Errorf("%s = %v, want %q", key, m[key], want)
		}
	}
	author, isObj := m["author"].(map[string]any)
	if !isObj || author["name"] != "nuevos" {
		t.Errorf("author = %v, want {\"name\":\"nuevos\"}", m["author"])
	} else {
		for k := range author {
			if k != "name" && k != "email" && k != "url" {
				t.Errorf("author holds disallowed key %q", k)
			}
		}
	}

	// skillsIn("skills", false, false): skills/<one-dir>/SKILL.md only.
	var skillPaths []string
	for p := range b.Files {
		if !strings.HasPrefix(p, "skills/") || !strings.HasSuffix(p, "/SKILL.md") {
			continue
		}
		rel := strings.TrimPrefix(p, "skills/")
		if strings.Count(rel, "/") == 1 {
			skillPaths = append(skillPaths, p)
		}
	}
	if len(skillPaths) != 1 || skillPaths[0] != "skills/a2ui/SKILL.md" {
		t.Fatalf("skills discovered = %v, want exactly [skills/a2ui/SKILL.md]", skillPaths)
	}
	data := b.Files[skillPaths[0]]
	if !utf8.Valid(data) || strings.ContainsRune(string(data), '\x00') {
		t.Fatal("SKILL.md must be UTF-8 text without NUL")
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		t.Fatal("SKILL.md lacks opening front matter ---")
	}
	end := -1
	fm := map[string]string{}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
		k, v, has := strings.Cut(lines[i], ":")
		if has {
			fm[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if end < 0 {
		t.Fatal("SKILL.md lacks closing front matter ---")
	}
	skillNameRule := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	if !skillNameRule.MatchString(fm["name"]) || fm["name"] != "a2ui" {
		t.Errorf("skill name = %q, want \"a2ui\"", fm["name"])
	}
	if fm["description"] == "" || utf8.RuneCountInString(fm["description"]) > 1024 {
		t.Errorf("skill description missing or over 1024 runes")
	}
	// No skipped components is the condition checked above: manifest valid,
	// exactly one skill discovered with valid front matter.
}

func TestRenderValidArrayOperations(t *testing.T) {
	out, err := callRender(t, renderArgs(validOpsJSON))
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	v := decodeSurface(t, out)
	s := v.Surface
	if s.CatalogID != "https://lobehub.com/a2ui/catalog/v1" {
		t.Errorf("surface.catalogId = %q, want default catalog (filled)", s.CatalogID)
	}
	if s.SurfaceID != "card-1" || s.Title != "Weekly trend" || s.Fallback != "Weekly trend" || s.Presentation != "inline" {
		t.Errorf("surface = %+v, want title/fallback from createSurface.title and presentation inline", s)
	}
	// The createSurface operation itself must carry the filled catalogId.
	var created struct {
		CreateSurface struct {
			CatalogID string `json:"catalogId"`
		} `json:"createSurface"`
	}
	if err := json.Unmarshal(s.Operations[0], &created); err != nil {
		t.Fatalf("first operation does not parse: %v", err)
	}
	if created.CreateSurface.CatalogID != "https://lobehub.com/a2ui/catalog/v1" {
		t.Errorf("normalized createSurface.catalogId = %q, want default filled", created.CreateSurface.CatalogID)
	}
}

func TestRenderStringifiedOperations(t *testing.T) {
	var ops []json.RawMessage
	if err := json.Unmarshal([]byte(validOpsJSON), &ops); err != nil {
		t.Fatal(err)
	}
	opsStr, _ := json.Marshal(string(mustJSON(ops)))
	args := fmt.Sprintf(`{"operations":%s,"title":"Explicit","fallback":"Explicit fallback"}`, opsStr)
	out, err := callRender(t, args)
	if err != nil {
		t.Fatalf("render with stringified operations failed: %v", err)
	}
	v := decodeSurface(t, out)
	if v.Surface.SurfaceID != "card-1" || v.Surface.Title != "Explicit" || v.Surface.Fallback != "Explicit fallback" {
		t.Errorf("surface = %+v, want explicit title/fallback", v.Surface)
	}
	if v.Surface.CatalogID != "https://lobehub.com/a2ui/catalog/v1" || v.Surface.Presentation != "inline" {
		t.Errorf("surface = %+v, want filled catalogId and presentation", v.Surface)
	}
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func TestRenderRejectsInvalid(t *testing.T) {
	create := `{"version":"1.0","createSurface":{"surfaceId":"s1","catalogId":"https://lobehub.com/a2ui/catalog/v1"}}`
	update := func(surfaceID, comps string) string {
		return fmt.Sprintf(`{"version":"1.0","updateComponents":{"surfaceId":%q,"components":%s}}`, surfaceID, comps)
	}
	rootComps := `[{"id":"root","component":"Text","text":"hi"}]`
	cases := []struct {
		name string
		ops  string
		want string
	}{
		{"missing createSurface", `[` + update("s1", rootComps) + `]`, "createSurface"},
		{"missing root", `[` + create + `,` + update("s1", `[{"id":"t","component":"Text","text":"hi"}]`) + `]`, "root"},
		{"mismatched surfaceId", `[` + create + `,` + update("other", rootComps) + `]`, "does not match"},
		{"wrong version", `[{"version":"0.9","createSurface":{"surfaceId":"s1"}},` + update("s1", rootComps) + `]`, `"1.0"`},
		{"duplicate component id", `[` + create + `,` + update("s1", `[{"id":"root","component":"Text","text":"a"},{"id":"root","component":"Text","text":"b"}]`) + `]`, "duplicate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := callRender(t, renderArgs(tc.ops))
			if err == nil {
				t.Fatalf("render accepted %s, want error", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
			if !strings.HasSuffix(err.Error(), fixSuffix) {
				t.Errorf("error %q does not end with the fix hint %q", err, fixSuffix)
			}
		})
	}
}

func TestRenderRejectsOversized(t *testing.T) {
	big := strings.Repeat("x", (128<<10)+1)
	args := fmt.Sprintf(`{"operations":%s,"title":%q}`, validOpsJSON, big)
	_, err := callRender(t, args)
	if err == nil {
		t.Fatal("render accepted oversized arguments, want error")
	}
	if !strings.Contains(err.Error(), "128 KiB") {
		t.Errorf("error %q does not mention the 128 KiB limit", err)
	}
}
