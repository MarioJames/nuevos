// Package pack reads plugin packages. The format is Agent Plugins
// (https://agent-plugins.org). The folders that Claude Code and Codex use are
// read too. It knows no database and no person.
package pack

import (
	"encoding/json"
	"slices"

	"github.com/MarioJames/nuevos/server"
)

// Files are the files of a package by path, with slashes, from its root.
type Files map[string][]byte

// Plugin is what a package brings, whichever format it has.
type Plugin struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Author      string `json:"author"`
	Homepage    string `json:"homepage"`
	Format      string `json:"format" enum:"agent-plugins,claude,codex,skills"` // "skills": only skills, without a manifest

	Skills  []Skill  `json:"skills" nullable:"false"`
	Servers []Server `json:"servers" nullable:"false"`
	Agents  []Agent  `json:"agents" nullable:"false"`
	App     *App     `json:"app,omitempty"`
	// Permissions is what the plugin asks to do in nuevos, for its page and for
	// its servers alike. Somebody has to agree before any of it counts.
	Permissions server.Grants `json:"permissions,omitempty"`
	Values      []Value       `json:"values" nullable:"false"`
	Skipped     []Skipped     `json:"skipped" nullable:"false"`
}

// Skill is a SKILL.md, or a command of Claude Code, which is the same without files.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"` // of the file with the instructions
}

// Server is a remote MCP server. URL and headers may hold ${KEY}; Values lists
// these keys.
type Server struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	SSE     bool              `json:"sse"`
	Headers map[string]string `json:"headers" nullable:"false"`
	Values  []string          `json:"values" nullable:"false"`
	// Token asks for the plugin token of the person in every request (X-Nuevos-Token).
	Token bool `json:"token,omitempty"`
}

// Agent is an assistant: instructions with a name.
type Agent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// Extension is our name in "extensions" of plugin.json. Its value holds
// "app" and "permissions".
const Extension = "io.github.mariojames.nuevos"

// App is a web page that runs in a sandbox inside the interface.
type App struct {
	URL  string `json:"url"`
	Icon string `json:"icon"`
	Area string `json:"area" enum:"app,settings"`
}

// Value is something each person has to fill in before a server works.
type Value struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Default     string `json:"default"`
	Secret      bool   `json:"secret"`
	Required    bool   `json:"required"`
}

// Skipped is a part of the package that does not work here. The rest does.
type Skipped struct {
	What string `json:"what" enum:"skill,server,agent,app,permissions,hooks,other"`
	Name string `json:"name"`
	Why  string `json:"why" enum:"local,invalid,unsupported"` // local: it wants to start a program on the server
}

// Found is a plugin in an archive that may hold many.
type Found struct {
	Plugin
	Files Files
}

// Installed is a plugin that a workspace can use. Those of the company are in a
// folder next to the server; their ${KEY} can come from its environment.
type Installed struct {
	Plugin
	Company bool
}

// Granted tells whether the grant of a run includes a plugin. The grant is
// {"plugins":["name"]}; without the list it includes all.
func Granted(grant json.RawMessage, plugin string) bool {
	var g struct{ Plugins []string }
	return len(grant) == 0 || json.Unmarshal(grant, &g) == nil && (g.Plugins == nil || slices.Contains(g.Plugins, plugin))
}
