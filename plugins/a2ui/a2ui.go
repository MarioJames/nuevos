// Package a2ui provides the first-party A2UI card rendering plugin.
package a2ui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/plugins"
)

var componentIDRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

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
	})
}

func tools() []module.Tool {
	return []module.Tool{
		{
			Name:        "render",
			Description: "Draw a visual or interactive A2UI 1.0 card in the conversation from operations (createSurface, updateComponents with root, optional updateDataModel). Read skill a2ui:a2ui via plugins__skill first when unsure about component props; invalid cards return errors to fix.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"operations":{"type":"array","description":"A2UI 1.0 operations: exactly one createSurface, at least one updateComponents with a root component, and optional updateDataModel messages, each with \"version\":\"1.0\"","items":{"type":"object"}},"title":{"type":"string","description":"Optional card title; defaults to createSurface.title"},"fallback":{"type":"string","description":"Optional plain-text fallback; defaults to title, then \"A2UI card\""}},"required":["operations"]}`),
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
		Operations json.RawMessage `json:"operations"`
		Title      string          `json:"title"`
		Fallback   string          `json:"fallback"`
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
		Surface any `json:"surface"`
	}{Surface: surface})
	if err != nil {
		return "", fmt.Errorf("encode surface: %v. %s", err, fixHint)
	}
	return string(out), nil
}
