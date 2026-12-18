package module

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
)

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
