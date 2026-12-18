package module

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/MarioJames/nuevos/server"
)

// ActionMetaField is one labeled key-value item shown on a structured action receipt.
type ActionMetaField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// ActionReceipt describes how a prompt-producing plugin action renders in the
// conversation stream instead of a plain user text bubble.
// Style may be "stamp", "callout", "ticket", "command", or "compact".
// Tone may be "neutral", "info", "success", "warning", or "danger".
type ActionReceipt struct {
	Style    string            `json:"style,omitempty"`
	Tone     string            `json:"tone,omitempty"`
	Title    string            `json:"title"`
	Subtitle string            `json:"subtitle,omitempty"`
	Badge    string            `json:"badge,omitempty"`
	Meta     []ActionMetaField `json:"meta,omitempty"`
}

// BlockActionRequest is passed to BuiltinPlugin.OnAction by the plugins proxy
// after verifying plugin state, run ownership, and call_id ownership.
type BlockActionRequest struct {
	By       server.Identity
	RunID    string
	CallID   string
	Action   string
	Message  string
	Payload  json.RawMessage
	Stored   string
	CallTool func(ctx context.Context, toolName, arguments string) (string, error)
}

// BlockActionResult is the unified return value of BuiltinPlugin.OnAction.
// When Success is true and Prompt is non-empty, the proxy delivers Prompt
// (with Receipt embedded when present) into the run and reports prompted: true.
// When Success is true and Prompt is empty, no LLM turn is started (prompted: false).
// When Success is false, Prompt is never sent and Error explains why.
type BlockActionResult struct {
	Success bool            `json:"success"`
	Prompt  string          `json:"prompt,omitempty"`
	Receipt *ActionReceipt  `json:"receipt,omitempty"`
	Notice  string          `json:"notice,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// BuiltinPlugin describes one first-party plugin compiled into the binary from
// the repository's top-level plugins/<name>/ directory.
type BuiltinPlugin struct {
	// Name must match plugin.json's "name".
	Name string
	// DefaultEnabled is the initial state before a company owner toggles it.
	// High-order plugins such as a2ui default to false (opt-in).
	DefaultEnabled bool
	// Files holds the plugin package files relative to plugins/<name>/ (excluding ui/).
	Files map[string][]byte
	// Tools returns the local tool definitions of this plugin (names without prefix;
	// modules/plugins exposes them as plugins__<plugin>__<tool>).
	Tools func() []Tool
	// Call executes one local tool of this plugin.
	Call func(ctx context.Context, scope Scope, tool, arguments string) (string, error)
	// OnAction handles interactive UI actions proxied through
	// POST /v1/plugins/items/{name}/block-action. When nil, the proxy forwards
	// req.Message as a prompt directly.
	OnAction func(ctx context.Context, req BlockActionRequest) BlockActionResult
}

var (
	builtinMu       sync.RWMutex
	builtinRegistry = map[string]BuiltinPlugin{}
)

// RegisterBuiltinPlugin adds a first-party builtin plugin during package init.
func RegisterBuiltinPlugin(b BuiltinPlugin) {
	if strings.TrimSpace(b.Name) == "" {
		panic("module: builtin plugin name is required")
	}
	builtinMu.Lock()
	defer builtinMu.Unlock()
	if _, exists := builtinRegistry[b.Name]; exists {
		panic(fmt.Sprintf("module: builtin plugin %q registered twice", b.Name))
	}
	builtinRegistry[b.Name] = b
}

// BuiltinPlugins returns all registered first-party builtin plugins sorted by name.
func BuiltinPlugins() []BuiltinPlugin {
	builtinMu.RLock()
	defer builtinMu.RUnlock()
	out := make([]BuiltinPlugin, 0, len(builtinRegistry))
	for _, b := range builtinRegistry {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LookupBuiltinPlugin returns a registered first-party builtin plugin by name.
func LookupBuiltinPlugin(name string) (BuiltinPlugin, bool) {
	builtinMu.RLock()
	defer builtinMu.RUnlock()
	b, ok := builtinRegistry[name]
	return b, ok
}

// ReadBuiltinFS reads all regular files from an embedded plugin filesystem
// (excluding ui/) into a slash-separated path map suitable for BuiltinPlugin.Files.
func ReadBuiltinFS(fsys fs.FS) map[string][]byte {
	out := map[string][]byte{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		clean := path.Clean(p)
		if clean == "ui" || strings.HasPrefix(clean, "ui/") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		out[clean] = slices.Clone(data)
		return nil
	})
	if err != nil {
		panic(fmt.Sprintf("module: read embedded plugin fs: %v", err))
	}
	return out
}
