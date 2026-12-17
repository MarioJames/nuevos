package pack

import (
	"encoding/json"
	"strings"
)

// Service is the plugin for one server that somebody names by address.
func Service(name, title, url string) (Found, error) {
	if !validPluginName(name) {
		return Found{}, refused(name, "the name %q is not a valid plugin name", name)
	}
	// The address follows the rules for servers.
	r := newReader(Files{})
	r.addServer(name, map[string]any{"type": "streamable-http", "url": url}, false)
	if len(r.plugin.Servers) == 0 {
		reason := "the address is not a valid service address: it must be https, or http to localhost or an IP address, without user information"
		if len(r.plugin.Skipped) > 0 {
			switch r.plugin.Skipped[0].Why {
			case "local":
				reason = "no server address was given"
			case "unsupported":
				reason = "the address holds a placeholder that cannot be used here"
			}
		}
		return Found{}, refused(name, "%s", reason)
	}
	server := r.plugin.Servers[0]

	manifest := struct {
		Schema      string `json:"$schema"`
		Name        string `json:"name"`
		DisplayName string `json:"displayName,omitempty"`
	}{
		Schema: "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json",
		Name:   name,
	}
	if t := strings.TrimSpace(title); t != "" {
		manifest.DisplayName = t
	}
	pluginJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return Found{}, refused(name, "%v", err)
	}
	mcp := struct {
		Schema  string `json:"$schema"`
		Servers map[string]struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"mcpServers"`
	}{
		Schema: "https://agent-plugins.org/schemas/1.1.0/mcp.schema.json",
		Servers: map[string]struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		}{name: {Type: "streamable-http", URL: server.URL}},
	}
	mcpJSON, err := json.MarshalIndent(mcp, "", "  ")
	if err != nil {
		return Found{}, refused(name, "%v", err)
	}
	files := Files{
		"plugin.json": append(pluginJSON, '\n'),
		"mcp.json":    append(mcpJSON, '\n'),
	}
	found, err := Find(name, files)
	if err != nil {
		return Found{}, err
	}
	return found[0], nil
}
