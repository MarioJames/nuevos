// Package a2ui provides the first-party A2UI card rendering plugin.
package a2ui

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/plugins"
)

var componentIDRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var templateRe = regexp.MustCompile(`\{\{\s*([^\s{}]+)\s*\}\}`)

// actionSpec is one declarative action declared at render time: what happens
// when a component sends the event whose name is the actions map key. At
// least one of tool, prompt, notice, or dataModel must be set.
type actionSpec struct {
	Tool      string                 `json:"tool,omitempty"`
	Arguments json.RawMessage        `json:"arguments,omitempty"`
	Prompt    string                 `json:"prompt,omitempty"`
	Notice    string                 `json:"notice,omitempty"`
	DataModel json.RawMessage        `json:"dataModel,omitempty"`
	Receipt   *plugins.ActionReceipt `json:"receipt,omitempty"`
}

const (
	defaultCatalogID = "https://lobehub.com/a2ui/catalog/v1"
	maxArgumentsSize = 128 << 10
	fixHint          = `Read plugins__skill(name: "a2ui:a2ui") for valid schemas and fix the operations.`
)

//go:embed plugin.json skills
var embeddedFS embed.FS

func init() {
	plugins.Register(plugins.Builtin{
		Name:           "a2ui",
		DefaultEnabled: false,
		Files:          plugins.ReadFS(embeddedFS),
		Tools:          tools,
		Call:           call,
		OnAction:       onAction,
	})
}

func tools() []module.Tool {
	return []module.Tool{
		{
			Name:        "render",
			Description: "Draw a visual or interactive A2UI 1.0 card in the conversation from operations (createSurface, updateComponents with root, optional updateDataModel). Read skill a2ui:a2ui via plugins__skill first when unsure about component props; invalid cards return errors to fix.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"operations":{"type":"array","description":"A2UI 1.0 operations: exactly one createSurface, at least one updateComponents with a root component, and optional updateDataModel messages, each with \"version\":\"1.0\"","items":{"type":"object"}},"title":{"type":"string","description":"Optional card title; defaults to createSurface.title"},"fallback":{"type":"string","description":"Optional plain-text fallback; defaults to title, then \"A2UI card\""},"actions":{"type":"object","description":"Optional declarative actions by event name, matching the name in a component action event. Each spec sets at least one of tool, prompt, notice or dataModel. Strings may use {{key}} templates from the action context, {{action}} for the event name, and {{result}} for the tool result.","additionalProperties":{"type":"object","additionalProperties":false,"properties":{"tool":{"type":"string","description":"Tool to run server-side when the event fires (no LLM turn by itself)"},"arguments":{"description":"JSON arguments for tool; {{key}} templates inside strings are substituted safely"},"prompt":{"type":"string","description":"Message sent as the next user turn; omit for a pure tool/notice/dataModel action with no LLM turn"},"notice":{"type":"string","description":"Toast shown to the person after a successful action"},"dataModel":{"type":"object","description":"JSON object patch merged into the card data model after the action, updating the card live"},"receipt":{"type":"object","additionalProperties":false,"description":"How the prompt renders in the conversation instead of a plain bubble; only used when prompt is non-empty","properties":{"style":{"type":"string","enum":["","stamp","callout","ticket","command","compact"]},"tone":{"type":"string","enum":["","neutral","info","success","warning","danger"]},"title":{"type":"string"},"subtitle":{"type":"string"},"badge":{"type":"string"},"meta":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["label","value"],"properties":{"label":{"type":"string"},"value":{"type":"string"}}}}}},"required":["title"]}}}},"required":["operations"]}`),
			Needs:       "read",
			Owned:       true,
			Repeatable:  true,
			Changes:     false,
		},
	}
}

func call(ctx context.Context, scope module.Scope, tool, arguments string) (string, error) {
	_ = ctx
	_ = scope
	if tool != "render" {
		return "", fmt.Errorf("unknown tool %q", tool)
	}
	if len(arguments) > maxArgumentsSize {
		return "", fmt.Errorf("arguments exceed the 128 KiB limit (%d bytes). %s", len(arguments), fixHint)
	}
	var args struct {
		Operations json.RawMessage       `json:"operations"`
		Title      string                `json:"title"`
		Fallback   string                `json:"fallback"`
		Actions    map[string]actionSpec `json:"actions,omitempty"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %v. %s", err, fixHint)
	}

	var errs []string
	addErr := func(format string, a ...any) {
		errs = append(errs, fmt.Sprintf(format, a...))
	}

	// operations may be an array of objects or a JSON-encoded string containing one.
	var rawOps []json.RawMessage
	if len(args.Operations) == 0 || string(args.Operations) == "null" {
		addErr("operations is required and must be a non-empty array of objects")
	} else {
		trimmed := strings.TrimSpace(string(args.Operations))
		var data []byte
		if strings.HasPrefix(trimmed, "\"") {
			var s string
			if err := json.Unmarshal(args.Operations, &s); err != nil {
				addErr("operations string is not valid JSON: %v", err)
			} else {
				data = []byte(s)
			}
		} else {
			data = args.Operations
		}
		if data != nil {
			if err := json.Unmarshal(data, &rawOps); err != nil {
				addErr("operations must be an array of objects: %v", err)
			}
		}
	}
	if len(errs) == 0 && len(rawOps) == 0 {
		addErr("operations must be non-empty")
	}

	type createInfo struct {
		surfaceID    string
		catalogID    string
		title        string
		presentation string
		opIndex      int
		ok           bool
	}
	type parsedOp struct {
		index         int
		outer         map[string]json.RawMessage
		kind          string // createSurface | updateComponents | updateDataModel | ""
		create        *createInfo
		componentsRaw []json.RawMessage
	}

	var parsed []parsedOp
	var createCount, updateComponentsCount int
	var canonical *createInfo
	hasRoot := false

	strField := func(m map[string]json.RawMessage, key string) (string, bool, bool) {
		raw, present := m[key]
		if !present {
			return "", false, false
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", true, false
		}
		return s, true, true
	}

	// First pass: parse each op, validate version/kind, collect createSurface.
	for i, raw := range rawOps {
		p := parsedOp{index: i}
		var outer map[string]json.RawMessage
		if err := json.Unmarshal(raw, &outer); err != nil || outer == nil {
			addErr("operations[%d] must be a JSON object", i)
			parsed = append(parsed, p)
			continue
		}
		p.outer = outer

		if v, present, isStr := strField(outer, "version"); !present {
			addErr("operations[%d] is missing \"version\"; it must be \"1.0\"", i)
		} else if !isStr {
			addErr("operations[%d] \"version\" must be the string \"1.0\"", i)
		} else if v != "1.0" {
			addErr("operations[%d] \"version\" must be \"1.0\", got %q", i, v)
		}

		kinds := []string{}
		for _, k := range []string{"createSurface", "updateComponents", "updateDataModel"} {
			if _, ok := outer[k]; ok {
				kinds = append(kinds, k)
			}
		}
		if len(kinds) == 0 {
			addErr("operations[%d] must have one of \"createSurface\", \"updateComponents\", or \"updateDataModel\"", i)
			parsed = append(parsed, p)
			continue
		}
		if len(kinds) > 1 {
			addErr("operations[%d] must have exactly one of \"createSurface\", \"updateComponents\", or \"updateDataModel\", found %s", i, strings.Join(kinds, ", "))
			parsed = append(parsed, p)
			continue
		}
		p.kind = kinds[0]

		var inner map[string]json.RawMessage
		if err := json.Unmarshal(outer[p.kind], &inner); err != nil || inner == nil {
			addErr("operations[%d].%s must be a JSON object", i, p.kind)
			parsed = append(parsed, p)
			continue
		}

		switch p.kind {
		case "createSurface":
			createCount++
			info := &createInfo{opIndex: i, ok: true}
			p.create = info
			sid, present, isStr := strField(inner, "surfaceId")
			if !present || !isStr || strings.TrimSpace(sid) == "" {
				addErr("operations[%d].createSurface.surfaceId must be a non-empty string", i)
				info.ok = false
			} else {
				info.surfaceID = sid
			}
			cid, present, isStr := strField(inner, "catalogId")
			if present && !isStr {
				addErr("operations[%d].createSurface.catalogId must be a string", i)
				info.ok = false
			} else if !present || strings.TrimSpace(cid) == "" {
				info.catalogID = defaultCatalogID
			} else {
				info.catalogID = cid
			}
			if t, present, isStr := strField(inner, "title"); present && isStr {
				info.title = t
			} else if present && !isStr {
				// title is optional; ignore non-string titles rather than failing the card.
				info.title = ""
			}
			if pr, present, isStr := strField(inner, "presentation"); present && isStr {
				info.presentation = pr
			}
			if canonical == nil && info.surfaceID != "" {
				canonical = info
			}
		case "updateComponents":
			updateComponentsCount++
			p.componentsRaw = nil // filled in second pass via outer
			_ = inner
		case "updateDataModel":
			// validated in second pass
			_ = inner
		}
		parsed = append(parsed, p)
	}

	if len(rawOps) > 0 {
		if createCount == 0 {
			addErr("operations must contain exactly one \"createSurface\" message")
		} else if createCount > 1 {
			addErr("operations must contain exactly one \"createSurface\" message, found %d", createCount)
		}
		if updateComponentsCount == 0 {
			addErr("operations must contain at least one \"updateComponents\" message")
		}
	}

	// Second pass: validate updateComponents / updateDataModel against canonical surfaceId.
	for _, p := range parsed {
		if p.outer == nil || p.kind == "" {
			continue
		}
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(p.outer[p.kind], &inner); err != nil || inner == nil {
			continue // already reported
		}
		sid, present, isStr := strField(inner, "surfaceId")
		switch p.kind {
		case "updateComponents":
			if !present || !isStr || strings.TrimSpace(sid) == "" {
				addErr("operations[%d].updateComponents.surfaceId must be a non-empty string matching createSurface.surfaceId", p.index)
			} else if canonical != nil && sid != canonical.surfaceID {
				addErr("operations[%d].updateComponents.surfaceId %q does not match createSurface.surfaceId %q", p.index, sid, canonical.surfaceID)
			}
			compRaw, ok := inner["components"]
			if !ok {
				addErr("operations[%d].updateComponents.components must be a non-empty array", p.index)
				continue
			}
			var comps []json.RawMessage
			if err := json.Unmarshal(compRaw, &comps); err != nil {
				addErr("operations[%d].updateComponents.components must be an array of objects", p.index)
				continue
			}
			if len(comps) == 0 {
				addErr("operations[%d].updateComponents.components must be non-empty", p.index)
				continue
			}
			seen := map[string]bool{}
			for j, craw := range comps {
				var comp map[string]json.RawMessage
				if err := json.Unmarshal(craw, &comp); err != nil || comp == nil {
					addErr("operations[%d].updateComponents.components[%d] must be a JSON object", p.index, j)
					continue
				}
				cid, cpresent, cisStr := strField(comp, "id")
				if !cpresent || !cisStr || strings.TrimSpace(cid) == "" {
					addErr("operations[%d].updateComponents.components[%d].id must be a non-empty string", p.index, j)
				} else if !componentIDRe.MatchString(cid) {
					addErr("operations[%d].updateComponents.components[%d].id %q must be a valid identifier (letters, digits and underscores only, no hyphens)", p.index, j, cid)
				} else {
					if seen[cid] {
						addErr("operations[%d].updateComponents duplicate component id %q", p.index, cid)
					}
					seen[cid] = true
					if cid == "root" {
						hasRoot = true
					}
				}
				ctype, tpresent, tisStr := strField(comp, "component")
				if !tpresent || !tisStr || strings.TrimSpace(ctype) == "" {
					label := cid
					if label == "" {
						label = fmt.Sprintf("[%d]", j)
					}
					addErr("operations[%d].updateComponents.components[%s].component must be a non-empty string", p.index, label)
				}
			}
		case "updateDataModel":
			if !present || !isStr || strings.TrimSpace(sid) == "" {
				addErr("operations[%d].updateDataModel.surfaceId must be a non-empty string matching createSurface.surfaceId", p.index)
			} else if canonical != nil && sid != canonical.surfaceID {
				addErr("operations[%d].updateDataModel.surfaceId %q does not match createSurface.surfaceId %q", p.index, sid, canonical.surfaceID)
			}
		}
	}

	if updateComponentsCount > 0 && !hasRoot {
		addErr("at least one component with id \"root\" is required across updateComponents messages")
	}

	errs = append(errs, validateActions(args.Actions)...)

	if len(errs) > 0 {
		return "", fmt.Errorf("%s. %s", strings.Join(errs, "; "), fixHint)
	}

	// Normalize: fill catalogId on the createSurface operation when empty/missing.
	normalized := make([]json.RawMessage, 0, len(parsed))
	for _, p := range parsed {
		outer := p.outer
		if p.kind == "createSurface" && p.create != nil {
			var inner map[string]json.RawMessage
			_ = json.Unmarshal(outer["createSurface"], &inner)
			if inner == nil {
				inner = map[string]json.RawMessage{}
			}
			cidRaw, _ := json.Marshal(p.create.catalogID)
			inner["catalogId"] = cidRaw
			delete(inner, "title")
			delete(inner, "presentation")
			innerRaw, _ := json.Marshal(inner)
			outer["createSurface"] = innerRaw
		}
		raw, _ := json.Marshal(outer)
		normalized = append(normalized, raw)
	}

	title := args.Title
	if strings.TrimSpace(title) == "" && canonical != nil {
		title = canonical.title
	}
	fallback := args.Fallback
	if fallback == "" {
		if title != "" {
			fallback = title
		} else {
			fallback = "A2UI card"
		}
	}
	catalogID := defaultCatalogID
	surfaceID := ""
	presentation := ""
	if canonical != nil {
		if canonical.catalogID != "" {
			catalogID = canonical.catalogID
		}
		surfaceID = canonical.surfaceID
		presentation = canonical.presentation
	}

	surface := struct {
		Version      string            `json:"version"`
		CatalogID    string            `json:"catalogId"`
		SurfaceID    string            `json:"surfaceId"`
		Title        string            `json:"title,omitempty"`
		Fallback     string            `json:"fallback"`
		Presentation string            `json:"presentation,omitempty"`
		Operations   []json.RawMessage `json:"operations"`
	}{
		Version:      "1.0",
		CatalogID:    catalogID,
		SurfaceID:    surfaceID,
		Title:        title,
		Fallback:     fallback,
		Presentation: presentation,
		Operations:   normalized,
	}
	out, err := json.Marshal(struct {
		Surface any                   `json:"surface"`
		Actions map[string]actionSpec `json:"actions,omitempty"`
	}{Surface: surface, Actions: args.Actions})
	if err != nil {
		return "", fmt.Errorf("encode surface: %v. %s", err, fixHint)
	}
	return string(out), nil
}

// validateActions checks declared actions before a card is drawn, so a bad
// spec fails the render call instead of the person's click. Names are
// visited in sorted order to keep error messages deterministic.
func validateActions(actions map[string]actionSpec) []string {
	if len(actions) == 0 {
		return nil
	}
	names := make([]string, 0, len(actions))
	for name := range actions {
		names = append(names, name)
	}
	sort.Strings(names)

	var errs []string
	for _, name := range names {
		spec := actions[name]
		if strings.TrimSpace(name) == "" {
			errs = append(errs, `actions key must be a non-empty action name`)
			continue
		}
		if strings.TrimSpace(spec.Tool) == "" && strings.TrimSpace(spec.Prompt) == "" &&
			strings.TrimSpace(spec.Notice) == "" && len(spec.DataModel) == 0 {
			errs = append(errs, fmt.Sprintf(`actions[%q] must specify at least one of "tool", "prompt", "notice", or "dataModel"`, name))
		}
		if len(spec.Arguments) > 0 {
			if strings.TrimSpace(spec.Tool) == "" {
				errs = append(errs, fmt.Sprintf(`actions[%q].arguments requires "tool" to be set`, name))
			}
			if !json.Valid(spec.Arguments) {
				errs = append(errs, fmt.Sprintf(`actions[%q].arguments must be valid JSON`, name))
			}
		}
		if len(spec.DataModel) > 0 && !isJSONObject(spec.DataModel) {
			errs = append(errs, fmt.Sprintf(`actions[%q].dataModel must be a JSON object`, name))
		}
		if spec.Receipt != nil {
			switch spec.Receipt.Style {
			case "", "stamp", "callout", "ticket", "command", "compact":
			default:
				errs = append(errs, fmt.Sprintf(`actions[%q].receipt.style must be one of "", "stamp", "callout", "ticket", "command", "compact", got %q`, name, spec.Receipt.Style))
			}
			switch spec.Receipt.Tone {
			case "", "neutral", "info", "success", "warning", "danger":
			default:
				errs = append(errs, fmt.Sprintf(`actions[%q].receipt.tone must be one of "", "neutral", "info", "success", "warning", "danger", got %q`, name, spec.Receipt.Tone))
			}
			if strings.TrimSpace(spec.Receipt.Title) == "" {
				errs = append(errs, fmt.Sprintf(`actions[%q].receipt.title must be non-empty`, name))
			}
		}
	}
	return errs
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(trimmed, &obj) == nil && obj != nil
}

// renderTemplate substitutes {{key}} placeholders whose key is present in
// vars; unknown placeholders are left untouched. It is a pure string
// substitution over one pass, never an evaluation.
func renderTemplate(s string, vars map[string]string) string {
	if s == "" || !strings.Contains(s, "{{") {
		return s
	}
	return templateRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := templateRe.FindStringSubmatch(match)
		if len(sub) != 2 {
			return match
		}
		if value, ok := vars[sub[1]]; ok {
			return value
		}
		return match
	})
}

// renderJSONTemplate substitutes {{key}} placeholders inside the JSON
// strings of raw and re-marshals the result. Decoding and re-encoding keeps
// substituted values from breaking out of their string (quotes, backslashes
// and control characters are escaped by the encoder), so a hostile context
// value cannot inject new JSON structure.
func renderJSONTemplate(raw json.RawMessage, vars map[string]string) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected trailing JSON data")
	}
	out, err := json.Marshal(renderJSONValue(value, vars))
	if err != nil {
		return nil, err
	}
	return out, nil
}

func renderJSONValue(value any, vars map[string]string) any {
	switch v := value.(type) {
	case string:
		return renderTemplate(v, vars)
	case []any:
		for i, item := range v {
			v[i] = renderJSONValue(item, vars)
		}
		return v
	case map[string]any:
		for key, item := range v {
			v[key] = renderJSONValue(item, vars)
		}
		return v
	default:
		return value
	}
}

// templateVars extracts substitution variables for an action: the action
// name itself plus the flat payload.context object the client sent (strings
// verbatim, numbers and bools via fmt.Sprint, objects and arrays as compact
// JSON).
func templateVars(req plugins.BlockActionRequest) map[string]string {
	vars := map[string]string{"action": req.Action}
	if len(bytes.TrimSpace(req.Payload)) == 0 {
		return vars
	}
	var payload struct {
		Context map[string]any `json:"context"`
	}
	if err := json.Unmarshal(req.Payload, &payload); err != nil {
		return vars
	}
	for key, value := range payload.Context {
		vars[key] = contextValueString(value)
	}
	return vars
}

func contextValueString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case nil:
		return "null"
	case []any, map[string]any:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(raw)
	default:
		return fmt.Sprint(v)
	}
}

// onAction executes a declared action from the server-stored render result
// (req.Stored). Tool names, arguments, prompts, and receipts always come
// from that stored spec, never from the client payload.
func onAction(ctx context.Context, req plugins.BlockActionRequest) plugins.BlockActionResult {
	var stored struct {
		Actions map[string]actionSpec `json:"actions"`
	}
	if strings.TrimSpace(req.Stored) != "" {
		_ = json.Unmarshal([]byte(req.Stored), &stored)
	}
	spec, ok := stored.Actions[req.Action]
	if !ok {
		// Backward-compatible fallback for cards drawn before declarative
		// actions existed: forward the A2UI message as the prompt.
		if strings.TrimSpace(req.Message) != "" {
			return plugins.BlockActionResult{Success: true, Prompt: req.Message}
		}
		return plugins.BlockActionResult{Success: false, Error: fmt.Sprintf("unknown action %q", req.Action)}
	}

	vars := templateVars(req)

	var toolResult string
	if spec.Tool != "" {
		if req.CallTool == nil {
			return plugins.BlockActionResult{Success: false, Error: "tool execution is unavailable"}
		}
		argsRaw := spec.Arguments
		if len(argsRaw) == 0 {
			argsRaw = json.RawMessage("{}")
		}
		renderedArgs, err := renderJSONTemplate(argsRaw, vars)
		if err != nil {
			return plugins.BlockActionResult{Success: false, Error: fmt.Sprintf("invalid tool arguments: %v", err)}
		}
		toolResult, err = req.CallTool(ctx, spec.Tool, string(renderedArgs))
		if err != nil {
			return plugins.BlockActionResult{Success: false, Error: err.Error()}
		}
		vars["result"] = toolResult
	}

	dataMap := map[string]any{}
	if spec.Tool != "" {
		dataMap["toolResult"] = toolResult
	}
	if len(spec.DataModel) > 0 {
		renderedDM, err := renderJSONTemplate(spec.DataModel, vars)
		if err != nil {
			return plugins.BlockActionResult{Success: false, Error: fmt.Sprintf("invalid dataModel: %v", err)}
		}
		dataMap["dataModel"] = json.RawMessage(renderedDM)
	}

	notice := renderTemplate(spec.Notice, vars)
	prompt := renderTemplate(spec.Prompt, vars)

	var renderedReceipt *plugins.ActionReceipt
	if spec.Receipt != nil && strings.TrimSpace(prompt) != "" {
		clone := *spec.Receipt
		clone.Title = renderTemplate(spec.Receipt.Title, vars)
		clone.Subtitle = renderTemplate(spec.Receipt.Subtitle, vars)
		clone.Badge = renderTemplate(spec.Receipt.Badge, vars)
		if spec.Receipt.Meta != nil {
			clone.Meta = make([]plugins.ActionMetaField, len(spec.Receipt.Meta))
			for i, field := range spec.Receipt.Meta {
				clone.Meta[i] = plugins.ActionMetaField{
					Label: renderTemplate(field.Label, vars),
					Value: renderTemplate(field.Value, vars),
				}
			}
		}
		renderedReceipt = &clone
	}

	var dataRaw json.RawMessage
	if len(dataMap) > 0 {
		raw, err := json.Marshal(dataMap)
		if err != nil {
			return plugins.BlockActionResult{Success: false, Error: fmt.Sprintf("encode action data: %v", err)}
		}
		dataRaw = raw
	}

	return plugins.BlockActionResult{
		Success: true,
		Prompt:  prompt,
		Receipt: renderedReceipt,
		Notice:  notice,
		Data:    dataRaw,
	}
}
