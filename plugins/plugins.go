// Package plugins registers first-party builtin plugins shipped under the
// repository's top-level plugins/ directory. The canonical types live in
// package module so modules/plugins stays decoupled from top-level plugins/.
package plugins

import (
	"io/fs"

	"github.com/MarioJames/nuevos/module"
)

// Builtin is an alias for module.BuiltinPlugin.
type Builtin = module.BuiltinPlugin

type ActionMetaField = module.ActionMetaField
type ActionReceipt = module.ActionReceipt
type BlockActionRequest = module.BlockActionRequest
type BlockActionResult = module.BlockActionResult

func Register(b Builtin)                  { module.RegisterBuiltinPlugin(b) }
func Builtins() []Builtin                 { return module.BuiltinPlugins() }
func Lookup(name string) (Builtin, bool)  { return module.LookupBuiltinPlugin(name) }
func ReadFS(fsys fs.FS) map[string][]byte { return module.ReadBuiltinFS(fsys) }
