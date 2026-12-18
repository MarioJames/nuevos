package a2ui

import (
	"context"
	"encoding/json"
	"errors"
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

func TestBuiltinWiresOnAction(t *testing.T) {
	b, ok := plugins.Lookup("a2ui")
	if !ok {
		t.Fatal("plugins.Lookup(\"a2ui\") not registered")
	}
	if b.OnAction == nil {
		t.Fatal("Builtin.OnAction is nil, want onAction wired")
	}
	var params struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(b.Tools()[0].Parameters, &params); err != nil {
		t.Fatalf("Parameters is not valid JSON: %v", err)
	}
	raw, ok := params.Properties["actions"]
	if !ok {
		t.Fatalf("Parameters lacks an actions property: %s", b.Tools()[0].Parameters)
	}
	var actionsSchema struct {
		Type                 string `json:"type"`
		AdditionalProperties struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"additionalProperties"`
	}
	if err := json.Unmarshal(raw, &actionsSchema); err != nil {
		t.Fatal(err)
	}
	if actionsSchema.Type != "object" {
		t.Errorf("actions schema type = %q, want object", actionsSchema.Type)
	}
	for _, field := range []string{"tool", "arguments", "prompt", "notice", "dataModel", "receipt"} {
		if _, ok := actionsSchema.AdditionalProperties.Properties[field]; !ok {
			t.Errorf("actions spec schema lacks %q", field)
		}
	}
}

func TestRenderActionsValidation(t *testing.T) {
	cases := []struct {
		name    string
		actions string
		want    string
	}{
		{"empty action name", `{"":{"tool":"t"}}`, "non-empty"},
		{"empty spec", `{"act":{}}`, "at least one of"},
		{"arguments without tool", `{"act":{"prompt":"hi","arguments":{"x":1}}}`, `requires "tool"`},
		{"dataModel array", `{"act":{"dataModel":[1,2]}}`, "dataModel must be a JSON object"},
		{"dataModel string", `{"act":{"dataModel":"nope"}}`, "dataModel must be a JSON object"},
		{"receipt bad style", `{"act":{"prompt":"hi","receipt":{"style":"fancy","title":"T"}}}`, "receipt.style"},
		{"receipt bad tone", `{"act":{"prompt":"hi","receipt":{"tone":"loud","title":"T"}}}`, "receipt.tone"},
		{"receipt empty title", `{"act":{"prompt":"hi","receipt":{"style":"stamp"}}}`, "receipt.title"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := fmt.Sprintf(`{"operations":%s,"actions":%s}`, validOpsJSON, tc.actions)
			_, err := callRender(t, args)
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

func TestValidateActionsInvalidArgumentsJSON(t *testing.T) {
	errs := validateActions(map[string]actionSpec{
		"act": {Tool: "t", Arguments: json.RawMessage(`{"x":`)},
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "arguments must be valid JSON") {
		t.Fatalf("validateActions = %v, want one invalid-JSON error", errs)
	}
	// Notice-only and dataModel-only specs are valid on their own.
	valid := map[string]actionSpec{
		"note":  {Notice: "hi"},
		"patch": {DataModel: json.RawMessage(`{"x":1}`)},
		"hybrid": {Tool: "t", Arguments: json.RawMessage(`{}`), Prompt: "p",
			Receipt: &plugins.ActionReceipt{Style: "compact", Tone: "info", Title: "T"}},
	}
	if errs := validateActions(valid); len(errs) != 0 {
		t.Fatalf("validateActions(valid) = %v, want no errors", errs)
	}
}

func TestRenderActionsPersisted(t *testing.T) {
	actions := `{"refresh":{"tool":"my_tool","arguments":{"id":"{{id}}"},"notice":"Done","dataModel":{"status":"ok"}},"choose":{"prompt":"Pick {{choice}}","receipt":{"style":"ticket","tone":"success","title":"Chosen"}}}`
	out, err := callRender(t, fmt.Sprintf(`{"operations":%s,"actions":%s}`, validOpsJSON, actions))
	if err != nil {
		t.Fatalf("render with actions failed: %v", err)
	}
	var v struct {
		Surface json.RawMessage       `json:"surface"`
		Actions map[string]actionSpec `json:"actions"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if len(v.Surface) == 0 {
		t.Fatal("output lacks surface")
	}
	refresh, ok := v.Actions["refresh"]
	if !ok || refresh.Tool != "my_tool" || string(refresh.Arguments) != `{"id":"{{id}}"}` || refresh.Notice != "Done" {
		t.Errorf("persisted refresh action = %+v (present %v)", refresh, ok)
	}
	choose := v.Actions["choose"]
	if choose.Prompt != "Pick {{choice}}" || choose.Receipt == nil || choose.Receipt.Style != "ticket" || choose.Receipt.Tone != "success" || choose.Receipt.Title != "Chosen" {
		t.Errorf("persisted choose action = %+v", choose)
	}
}

func TestRenderWithoutActionsUnchanged(t *testing.T) {
	out, err := callRender(t, renderArgs(validOpsJSON))
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &top); err != nil {
		t.Fatal(err)
	}
	if len(top) != 1 {
		t.Fatalf("output keys = %v, want exactly the surface key as before", top)
	}
	if _, ok := top["actions"]; ok {
		t.Fatalf("output without actions must not carry an actions key: %s", out)
	}
}

type fakeTool struct {
	result string
	err    error
	name   string
	args   string
	calls  int
}

func (f *fakeTool) call(_ context.Context, name, arguments string) (string, error) {
	f.calls++
	f.name = name
	f.args = arguments
	return f.result, f.err
}

type actionDataOut struct {
	ToolResult string                     `json:"toolResult"`
	DataModel  map[string]any             `json:"dataModel"`
	Raw        map[string]json.RawMessage `json:"-"`
}

func decodeActionData(t *testing.T, raw json.RawMessage) actionDataOut {
	t.Helper()
	var v actionDataOut
	if len(raw) == 0 {
		return v
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("action data is not valid JSON: %v (%s)", err, raw)
	}
	_ = json.Unmarshal(raw, &v.Raw)
	return v
}

func storedActions(actions string) string {
	return fmt.Sprintf(`{"surface":{},"actions":%s}`, actions)
}

func TestOnActionPureToolCallLiveDataModel(t *testing.T) {
	stored := storedActions(`{"refresh":{"tool":"my_tool","arguments":{"id":"{{id}}","n":"{{count}}"},"notice":"Done {{id}}","dataModel":{"status":"{{status}}","fromResult":"{{result}}","by":"{{action}}","count":"{{count}}"},"receipt":{"style":"stamp","title":"Hidden"}}}`)
	tool := &fakeTool{result: `{"answer":1}`}
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:   "refresh",
		Message:  "A2UI message that must be ignored for a declared action",
		Payload:  json.RawMessage(`{"context":{"id":"42","count":3,"status":"ok"}}`),
		Stored:   stored,
		CallTool: tool.call,
	})
	if !res.Success {
		t.Fatalf("result = %+v, want success", res)
	}
	if res.Prompt != "" {
		t.Errorf("Prompt = %q, want empty (pure tool call, 0 LLM turns)", res.Prompt)
	}
	if res.Notice != "Done 42" {
		t.Errorf("Notice = %q, want %q", res.Notice, "Done 42")
	}
	if res.Receipt != nil {
		t.Errorf("Receipt = %+v, want nil when prompt is empty", res.Receipt)
	}
	if res.Error != "" {
		t.Errorf("Error = %q, want empty", res.Error)
	}
	if tool.calls != 1 || tool.name != "my_tool" {
		t.Fatalf("tool calls = %d (%q), want one call to my_tool", tool.calls, tool.name)
	}
	var toolArgs map[string]any
	if err := json.Unmarshal([]byte(tool.args), &toolArgs); err != nil {
		t.Fatalf("tool arguments are not valid JSON: %v (%s)", err, tool.args)
	}
	if toolArgs["id"] != "42" || toolArgs["n"] != "3" {
		t.Errorf("tool arguments = %v, want id=42 n=\"3\" (number context via fmt.Sprint)", toolArgs)
	}
	data := decodeActionData(t, res.Data)
	if data.ToolResult != `{"answer":1}` {
		t.Errorf("data.toolResult = %q, want the raw tool result", data.ToolResult)
	}
	wantDM := map[string]any{"status": "ok", "fromResult": `{"answer":1}`, "by": "refresh", "count": "3"}
	if fmt.Sprint(data.DataModel) != fmt.Sprint(wantDM) {
		t.Errorf("data.dataModel = %v, want %v", data.DataModel, wantDM)
	}
}

func TestOnActionPurePromptWithReceipt(t *testing.T) {
	stored := storedActions(`{"choose":{"prompt":"User picked {{choice}} ({{missing}})","receipt":{"style":"ticket","tone":"success","title":"Picked {{choice}}","subtitle":"via {{action}}","badge":"{{choice}}","meta":[{"label":"Choice {{action}}","value":"{{choice}}"}]}}}`)
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:  "choose",
		Message: "raw A2UI message",
		Payload: json.RawMessage(`{"context":{"choice":"second"}}`),
		Stored:  stored,
	})
	if !res.Success {
		t.Fatalf("result = %+v, want success", res)
	}
	if want := "User picked second ({{missing}})"; res.Prompt != want {
		t.Errorf("Prompt = %q, want %q (unknown placeholders stay intact)", res.Prompt, want)
	}
	if res.Receipt == nil {
		t.Fatal("Receipt is nil, want the rendered receipt")
	}
	r := res.Receipt
	if r.Style != "ticket" || r.Tone != "success" || r.Title != "Picked second" || r.Subtitle != "via choose" || r.Badge != "second" {
		t.Errorf("receipt = %+v, want substituted ticket/success receipt", r)
	}
	if len(r.Meta) != 1 || r.Meta[0].Label != "Choice choose" || r.Meta[0].Value != "second" {
		t.Errorf("receipt meta = %+v, want one substituted field", r.Meta)
	}
	if len(res.Data) != 0 {
		t.Errorf("Data = %s, want empty for a pure prompt", res.Data)
	}
}

func TestOnActionToolPromptHybrid(t *testing.T) {
	stored := storedActions(`{"go":{"tool":"lookup","arguments":{"q":"{{q}}"},"prompt":"Lookup {{q}} gave {{result}}","receipt":{"style":"stamp","tone":"info","title":"Done: {{result}}","meta":[{"label":"Result","value":"{{result}}"}]}}}`)
	tool := &fakeTool{result: "R-123"}
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:   "go",
		Payload:  json.RawMessage(`{"context":{"q":"Ada"}}`),
		Stored:   stored,
		CallTool: tool.call,
	})
	if !res.Success {
		t.Fatalf("result = %+v, want success", res)
	}
	if want := "Lookup Ada gave R-123"; res.Prompt != want {
		t.Errorf("Prompt = %q, want %q", res.Prompt, want)
	}
	if res.Receipt == nil || res.Receipt.Title != "Done: R-123" || len(res.Receipt.Meta) != 1 || res.Receipt.Meta[0].Value != "R-123" {
		t.Errorf("receipt = %+v, want title/meta substituted with {{result}}", res.Receipt)
	}
	if data := decodeActionData(t, res.Data); data.ToolResult != "R-123" {
		t.Errorf("data.toolResult = %q, want R-123", data.ToolResult)
	}
}

func TestOnActionToolFailureNoPrompt(t *testing.T) {
	stored := storedActions(`{"go":{"tool":"lookup","prompt":"never sent {{result}}","notice":"never shown","receipt":{"title":"Never"}}}`)
	tool := &fakeTool{err: errors.New("boom")}
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:   "go",
		Payload:  json.RawMessage(`{"context":{}}`),
		Stored:   stored,
		CallTool: tool.call,
	})
	if res.Success {
		t.Fatalf("result = %+v, want failure", res)
	}
	if res.Error != "boom" {
		t.Errorf("Error = %q, want the tool error verbatim", res.Error)
	}
	if res.Prompt != "" || res.Receipt != nil || res.Notice != "" || len(res.Data) != 0 {
		t.Errorf("result = %+v, want no prompt/receipt/notice/data on tool failure", res)
	}
}

func TestOnActionToolUnavailable(t *testing.T) {
	stored := storedActions(`{"go":{"tool":"lookup","notice":"hi"}}`)
	res := onAction(context.Background(), plugins.BlockActionRequest{Action: "go", Stored: stored})
	if res.Success || res.Error != "tool execution is unavailable" {
		t.Fatalf("result = %+v, want unavailable-tool failure", res)
	}
}

func TestOnActionDataModelOnly(t *testing.T) {
	stored := storedActions(`{"bump":{"dataModel":{"count":"{{count}}","flag":true}}}`)
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:  "bump",
		Payload: json.RawMessage(`{"context":{"count":7}}`),
		Stored:  stored,
	})
	if !res.Success || res.Prompt != "" {
		t.Fatalf("result = %+v, want successful prompt-less dataModel update", res)
	}
	data := decodeActionData(t, res.Data)
	if data.DataModel["count"] != "7" || data.DataModel["flag"] != true {
		t.Errorf("data.dataModel = %v, want count \"7\" and flag true", data.DataModel)
	}
	if _, present := data.Raw["toolResult"]; present {
		t.Errorf("data = %s, want no toolResult without a tool", res.Data)
	}
}

func TestOnActionContextValueKinds(t *testing.T) {
	stored := storedActions(`{"show":{"prompt":"{{obj}}|{{arr}}|{{flag}}|{{count}}|{{ratio}}"}}`)
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:  "show",
		Payload: json.RawMessage(`{"context":{"obj":{"a":1},"arr":[1,"x"],"flag":true,"count":3,"ratio":1.5}}`),
		Stored:  stored,
	})
	if want := `{"a":1}|[1,"x"]|true|3|1.5`; res.Prompt != want {
		t.Errorf("Prompt = %q, want %q", res.Prompt, want)
	}
}

func TestRenderJSONTemplateInjectionSafety(t *testing.T) {
	evil := "a\", \"injected\": true, \"b\":\"\\ \nsecond line"
	raw := json.RawMessage(`{"q":"{{q}}","n":42,"nested":["{{q}}",{"deep":"x{{q}}y"}]}`)
	rendered, err := renderJSONTemplate(raw, map[string]string{"q": evil})
	if err != nil {
		t.Fatalf("renderJSONTemplate failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rendered, &decoded); err != nil {
		t.Fatalf("rendered JSON does not parse: %v (%s)", err, rendered)
	}
	if len(decoded) != 3 {
		t.Fatalf("decoded keys = %v, want exactly q/n/nested (no injection)", decoded)
	}
	if decoded["q"] != evil {
		t.Errorf("q = %q, want the value verbatim %q", decoded["q"], evil)
	}
	nested, _ := decoded["nested"].([]any)
	if len(nested) != 2 || nested[0] != evil {
		t.Errorf("nested = %v, want the value verbatim in the array", nested)
	}
	if decoded["n"] != float64(42) {
		t.Errorf("n = %v, want number 42 preserved", decoded["n"])
	}
}

func TestOnActionArgumentsInjectionSafety(t *testing.T) {
	evil := `x", "injected": [1,2], "y":"`
	payload, err := json.Marshal(map[string]any{"context": map[string]any{"q": evil}})
	if err != nil {
		t.Fatal(err)
	}
	stored := storedActions(`{"go":{"tool":"lookup","arguments":{"q":"{{q}}"}}}`)
	tool := &fakeTool{result: "ok"}
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:   "go",
		Payload:  payload,
		Stored:   stored,
		CallTool: tool.call,
	})
	if !res.Success {
		t.Fatalf("result = %+v, want success", res)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(tool.args), &args); err != nil {
		t.Fatalf("tool arguments do not parse: %v (%s)", err, tool.args)
	}
	if len(args) != 1 || args["q"] != evil {
		t.Errorf("tool arguments = %v, want only q with the verbatim value", args)
	}
}

func TestOnActionFallbackUndeclared(t *testing.T) {
	stored := storedActions(`{"other":{"notice":"hi"}}`)
	cases := []struct {
		name    string
		stored  string
		message string
		action  string
		wantOK  bool
	}{
		{"message forwarded when action undeclared", stored, "Please do the thing", "nope", true},
		{"empty message rejected", stored, "   ", "nope", false},
		{"legacy stored result forwards message", "", "legacy prompt", "anything", true},
		{"invalid stored JSON with no message rejected", "not json", "", "anything", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := onAction(context.Background(), plugins.BlockActionRequest{
				Action:  tc.action,
				Message: tc.message,
				Stored:  tc.stored,
			})
			if res.Success != tc.wantOK {
				t.Fatalf("result = %+v, want Success=%v", res, tc.wantOK)
			}
			if tc.wantOK && res.Prompt != tc.message {
				t.Errorf("Prompt = %q, want the message forwarded verbatim", res.Prompt)
			}
			if !tc.wantOK {
				want := fmt.Sprintf("unknown action %q", tc.action)
				if res.Error != want || res.Prompt != "" {
					t.Errorf("result = %+v, want Error=%q and no prompt", res, want)
				}
			}
		})
	}
}

func TestOnActionStoredFromRenderRoundTrip(t *testing.T) {
	actions := `{"go":{"tool":"lookup","arguments":{"q":"{{q}}"},"prompt":"For {{q}}: {{result}}"}}`
	out, err := callRender(t, fmt.Sprintf(`{"operations":%s,"actions":%s}`, validOpsJSON, actions))
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	tool := &fakeTool{result: "found"}
	res := onAction(context.Background(), plugins.BlockActionRequest{
		Action:   "go",
		Message:  "ignored A2UI message",
		Payload:  json.RawMessage(`{"context":{"q":"Ada"}}`),
		Stored:   out,
		CallTool: tool.call,
	})
	if !res.Success || res.Prompt != "For Ada: found" {
		t.Fatalf("result = %+v, want hybrid prompt from the rendered stored actions", res)
	}
}
