package pack

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

func decodeObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("the JSON value is not an object")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("there is more than one JSON value")
		}
		return nil, err
	}
	return m, nil
}

func strField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func objField(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

func cleanManifestPath(p string) (string, bool) {
	if strings.Contains(p, "://") {
		return "", false
	}
	cleaned, err := cleanArchivePath(p)
	return cleaned, err == nil
}

// pathList reads a manifest field that is one path or a list of paths.
func pathList(m map[string]any, key string) (paths []string, invalid []string, present bool) {
	v, present := m[key]
	if !present {
		return nil, nil, false
	}
	add := func(s string) {
		if cleaned, ok := cleanManifestPath(s); ok {
			paths = append(paths, cleaned)
		} else {
			invalid = append(invalid, s)
		}
	}
	switch t := v.(type) {
	case string:
		add(t)
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				add(s)
			} else {
				invalid = append(invalid, key)
			}
		}
	default:
		invalid = append(invalid, key)
	}
	return paths, invalid, true
}

func (r *reader) existsDir(dir string) bool {
	if dir == "" {
		return len(r.files) > 0
	}
	for p := range r.files {
		if strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

func dedupPaths(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func authorOf(m map[string]any) string {
	switch a := m["author"].(type) {
	case string:
		return a
	case map[string]any:
		return strField(a, "name")
	}
	return ""
}

// --- Agent Plugins ---

var apVersions = map[string]string{
	"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json": "1.0.0",
	"https://agent-plugins.org/schemas/1.1.0/plugin.schema.json": "1.1.0",
}

func readAP(files Files, label string) (Plugin, error) {
	m, err := decodeObject(files["plugin.json"])
	if err != nil {
		return Plugin{}, refused(label, "plugin.json is not valid JSON: %v", err)
	}
	if n, isStr := m["name"].(string); isStr && strings.TrimSpace(n) != "" {
		label = n
	}
	schemaRaw, hasSchema := m["$schema"]
	schema, isStr := schemaRaw.(string)
	if !hasSchema || !isStr {
		return Plugin{}, refused(label, "the $schema field is required and must be a string")
	}
	version, supported := apVersions[schema]
	if !supported {
		return Plugin{}, refused(label, "the $schema %q is not a supported Agent Plugins version", schema)
	}
	nameRaw, hasName := m["name"]
	name, isStr := nameRaw.(string)
	if !hasName || !isStr {
		return Plugin{}, refused(label, "the name field is required and must be a string")
	}
	if !validPluginName(name) {
		return Plugin{}, refused(name, "the name %q is not a valid plugin name", name)
	}
	stringFields := []string{"version", "displayName", "description", "homepage", "repository",
		"license", "privacyPolicyUrl", "termsOfServiceUrl"}
	for _, key := range stringFields {
		if v, present := m[key]; present {
			if _, isStr := v.(string); !isStr {
				return Plugin{}, refused(name, "the field %q must be a string", key)
			}
		}
	}
	if v, present := m["author"]; present {
		author, isObj := v.(map[string]any)
		if !isObj {
			return Plugin{}, refused(name, "the author field must be an object")
		}
		for key, val := range author {
			if key != "name" && key != "email" && key != "url" {
				return Plugin{}, refused(name, "the author field holds %q, which is not allowed", key)
			}
			if _, isStr := val.(string); !isStr {
				return Plugin{}, refused(name, "the author field %q must be a string", key)
			}
		}
	}
	if v, present := m["keywords"]; present {
		list, isList := v.([]any)
		if !isList {
			return Plugin{}, refused(name, "the keywords field must be a list of strings")
		}
		for _, e := range list {
			if _, isStr := e.(string); !isStr {
				return Plugin{}, refused(name, "the keywords field must be a list of strings")
			}
		}
	}
	if v, present := m["extensions"]; present {
		ext, isObj := v.(map[string]any)
		if !isObj {
			return Plugin{}, refused(name, "the extensions field must be an object")
		}
		for key, val := range ext {
			if _, isObj := val.(map[string]any); !isObj {
				return Plugin{}, refused(name, "the extension %q must be an object", key)
			}
		}
	}

	r := newReader(files)
	r.plugin.Name = name
	r.plugin.Format = "agent-plugins"
	r.plugin.Version = strField(m, "version")
	r.plugin.Description = strField(m, "description")
	r.plugin.Author = strField(objField(m, "author"), "name")
	r.plugin.Homepage = strField(m, "homepage")
	r.plugin.Title = strings.TrimSpace(strField(m, "displayName"))
	if r.plugin.Title == "" {
		r.plugin.Title = openAIDisplayName(m)
	}
	if r.plugin.Title == "" {
		r.plugin.Title = name
	}

	if _, isFile := files["skills"]; isFile {
		r.skip("skill", "skills", "invalid")
	} else {
		r.addSkills(r.skillsIn("skills", false, false), false)
	}
	if data, ok := files["mcp.json"]; ok {
		if entries, valid := apMCPEntries(data, version); valid {
			r.addServers(entries, true)
		} else {
			r.skip("server", "mcp.json", "invalid")
		}
	}
	// The format has no agents of its own. Extensions keep their files in a
	// folder with their name.
	r.addAgents(r.mdFilesIn(Extension+"/agents", false))
	r.addApp(m, name)
	r.addPermissions(m)
	r.addUnsupported(nil, false)
	return r.finish(), nil
}

func openAIDisplayName(m map[string]any) string {
	ext := objField(m, "extensions")
	iface := objField(objField(ext, "com.openai"), "interface")
	return strings.TrimSpace(strField(iface, "displayName"))
}

func apMCPEntries(data []byte, version string) (map[string]any, bool) {
	m, err := decodeObject(data)
	if err != nil {
		return nil, false
	}
	for key := range m {
		if key != "$schema" && key != "mcpServers" {
			return nil, false
		}
	}
	if strField(m, "$schema") != "https://agent-plugins.org/schemas/"+version+"/mcp.schema.json" {
		return nil, false
	}
	servers, ok := m["mcpServers"].(map[string]any)
	return servers, ok
}

// tolerantMCPEntries reads a server file with the {"mcpServers": …} wrapper
// or the servers directly. A $schema for another version refuses the file.
func tolerantMCPEntries(data []byte) (map[string]any, bool) {
	m, err := decodeObject(data)
	if err != nil {
		return nil, false
	}
	_, hasSchema := m["$schema"]
	if hasSchema {
		s := strField(m, "$schema")
		support := s == "https://agent-plugins.org/schemas/1.0.0/mcp.schema.json" ||
			s == "https://agent-plugins.org/schemas/1.1.0/mcp.schema.json"
		if !support {
			return nil, false
		}
		servers, ok := m["mcpServers"].(map[string]any)
		return servers, ok
	}
	if v, present := m["mcpServers"]; present {
		servers, ok := v.(map[string]any)
		return servers, ok
	}
	return m, true
}

// --- Claude Code ---

func claudeName(m map[string]any, label string) (string, error) {
	raw, present := m["name"]
	name, isStr := raw.(string)
	if !present || !isStr || strings.TrimSpace(name) == "" {
		return "", refused(label, "the name field is required")
	}
	if !validPluginName(name) {
		return "", refused(name, "the name %q is not a valid plugin name", name)
	}
	return name, nil
}

func readClaude(files Files, label string) (Plugin, error) {
	m, err := decodeObject(files[".claude-plugin/plugin.json"])
	if err != nil {
		return Plugin{}, refused(label, "the manifest is not valid JSON: %v", err)
	}
	name, err := claudeName(m, label)
	if err != nil {
		return Plugin{}, err
	}
	r := newReader(files)
	r.plugin.Name = name
	r.plugin.Format = "claude"
	r.plugin.Version = strField(m, "version")
	r.plugin.Description = strField(m, "description")
	r.plugin.Author = authorOf(m)
	r.plugin.Homepage = strField(m, "homepage")
	r.plugin.Title = strings.TrimSpace(strField(m, "displayName"))
	if r.plugin.Title == "" {
		r.plugin.Title = name
	}
	parseUserConfig(m, r)

	// Skills: the field adds to the default place. A root SKILL.md is a skill.
	var skillPaths []string
	if _, ok := files["SKILL.md"]; ok {
		skillPaths = append(skillPaths, "SKILL.md")
	}
	if _, isFile := files["skills"]; isFile {
		r.skip("skill", "skills", "invalid")
	} else {
		skillPaths = append(skillPaths, r.skillsIn("skills", false, false)...)
	}
	paths, invalid, present := pathList(m, "skills")
	if present {
		for _, p := range paths {
			found := r.skillsIn(p, false, true)
			if len(found) == 0 {
				skipName := p
				if skipName == "" {
					skipName = "skills"
				}
				r.skip("skill", skipName, "invalid")
			}
			skillPaths = append(skillPaths, found...)
		}
		for _, bad := range invalid {
			r.skip("skill", bad, "invalid")
		}
	}
	r.addSkills(dedupPaths(skillPaths), false)

	// Commands replace the default place.
	paths, invalid, present = pathList(m, "commands")
	var cmdPaths []string
	if present {
		for _, p := range paths {
			if _, isFile := files[p]; isFile && p != "" {
				if strings.HasSuffix(strings.ToLower(p), ".md") {
					cmdPaths = append(cmdPaths, p)
				} else {
					r.skip("skill", p, "invalid")
				}
				continue
			}
			found := r.mdFilesIn(p, true)
			if len(found) == 0 && !r.existsDir(p) {
				r.skip("skill", p, "invalid")
			}
			cmdPaths = append(cmdPaths, found...)
		}
		for _, bad := range invalid {
			r.skip("skill", bad, "invalid")
		}
	} else {
		cmdPaths = r.mdFilesIn("commands", true)
	}
	r.addSkills(dedupPaths(cmdPaths), true)

	// Agents replace the default place.
	paths, invalid, present = pathList(m, "agents")
	var agentPaths []string
	if present {
		for _, p := range paths {
			if _, isFile := files[p]; isFile && p != "" {
				if strings.HasSuffix(strings.ToLower(p), ".md") {
					agentPaths = append(agentPaths, p)
				} else {
					r.skip("agent", p, "invalid")
				}
				continue
			}
			found := r.mdFilesIn(p, false)
			if len(found) == 0 && !r.existsDir(p) {
				r.skip("agent", p, "invalid")
			}
			agentPaths = append(agentPaths, found...)
		}
		for _, bad := range invalid {
			r.skip("agent", bad, "invalid")
		}
	} else {
		agentPaths = r.mdFilesIn("agents", false)
	}
	r.addAgents(dedupPaths(agentPaths))

	// Servers.
	if raw, has := m["mcpServers"]; has && raw != nil {
		switch t := raw.(type) {
		case map[string]any:
			r.addServers(t, false)
		case string:
			r.claudeServerFiles([]string{t})
		case []any:
			for _, e := range t {
				switch e := e.(type) {
				case string:
					r.claudeServerFiles([]string{e})
				case map[string]any:
					r.addServers(e, false)
				default:
					r.skip("server", "mcpServers", "invalid")
				}
			}
		default:
			r.skip("server", "mcpServers", "invalid")
		}
	} else if data, ok := files[".mcp.json"]; ok {
		if entries, valid := tolerantMCPEntries(data); valid {
			r.addServers(entries, false)
		} else {
			r.skip("server", ".mcp.json", "invalid")
		}
	}
	r.addApp(m, name)
	r.addPermissions(m)
	r.addUnsupported(m, true)
	return r.finish(), nil
}

func (r *reader) claudeServerFiles(rawPaths []string) {
	for _, raw := range rawPaths {
		p, ok := cleanManifestPath(raw)
		if !ok || p == "" {
			r.skip("server", raw, "invalid")
			continue
		}
		data, exists := r.files[p]
		if !exists {
			r.skip("server", p, "invalid")
			continue
		}
		if entries, valid := tolerantMCPEntries(data); valid {
			r.addServers(entries, false)
		} else {
			r.skip("server", p, "invalid")
		}
	}
}

// --- Codex ---

func readCodex(files Files, label string) (Plugin, error) {
	m, err := decodeObject(files[".codex-plugin/plugin.json"])
	if err != nil {
		return Plugin{}, refused(label, "the manifest is not valid JSON: %v", err)
	}
	name, err := claudeName(m, label)
	if err != nil {
		return Plugin{}, err
	}
	r := newReader(files)
	r.plugin.Name = name
	r.plugin.Format = "codex"
	r.plugin.Version = strField(m, "version")
	r.plugin.Description = strField(m, "description")
	r.plugin.Author = authorOf(m)
	r.plugin.Homepage = strField(m, "homepage")
	iface := objField(m, "interface")
	r.plugin.Title = strings.TrimSpace(strField(iface, "displayName"))
	if r.plugin.Title == "" {
		r.plugin.Title = name
	}
	if r.plugin.Description == "" {
		r.plugin.Description = strField(iface, "shortDescription")
	}

	paths, invalid, present := pathList(m, "skills")
	var skillPaths []string
	if present {
		for _, p := range paths {
			found := r.skillsIn(p, true, true)
			if len(found) == 0 {
				skipName := p
				if skipName == "" {
					skipName = "skills"
				}
				r.skip("skill", skipName, "invalid")
			}
			skillPaths = append(skillPaths, found...)
		}
		for _, bad := range invalid {
			r.skip("skill", bad, "invalid")
		}
	} else {
		skillPaths = r.skillsIn("skills", true, false)
	}
	r.addSkills(dedupPaths(skillPaths), false)

	if raw, has := m["mcpServers"]; has && raw != nil {
		switch t := raw.(type) {
		case string:
			r.claudeServerFiles([]string{t})
		case []any:
			for _, e := range t {
				if s, isStr := e.(string); isStr {
					r.claudeServerFiles([]string{s})
				} else {
					r.skip("server", "mcpServers", "invalid")
				}
			}
		default:
			r.skip("server", "mcpServers", "invalid")
		}
	} else if data, ok := files[".mcp.json"]; ok {
		if entries, valid := tolerantMCPEntries(data); valid {
			r.addServers(entries, false)
		} else {
			r.skip("server", ".mcp.json", "invalid")
		}
	}
	if _, has := m["apps"]; has {
		r.skip("other", "apps", "unsupported")
	}
	r.addApp(m, name)
	r.addPermissions(m)
	r.addUnsupported(m, true)
	return r.finish(), nil
}

// --- marketplace entries without a manifest ---

func readMarketplace(files Files, name, description, version string, fromClaude bool) Plugin {
	r := newReader(files)
	r.plugin.Name = name
	r.plugin.Title = name
	r.plugin.Description = description
	r.plugin.Version = version
	if fromClaude {
		r.plugin.Format = "claude"
		var skillPaths []string
		if _, ok := files["SKILL.md"]; ok {
			skillPaths = append(skillPaths, "SKILL.md")
		}
		skillPaths = append(skillPaths, r.skillsIn("skills", false, false)...)
		r.addSkills(dedupPaths(skillPaths), false)
		r.addSkills(dedupPaths(r.mdFilesIn("commands", true)), true)
		r.addAgents(r.mdFilesIn("agents", false))
		if data, ok := files[".mcp.json"]; ok {
			if entries, valid := tolerantMCPEntries(data); valid {
				r.addServers(entries, false)
			} else {
				r.skip("server", ".mcp.json", "invalid")
			}
		} else if data, ok := files["mcp.json"]; ok {
			if entries, valid := tolerantMCPEntries(data); valid {
				r.addServers(entries, false)
			} else {
				r.skip("server", "mcp.json", "invalid")
			}
		}
	} else {
		r.plugin.Format = "agent-plugins"
		r.addSkills(r.skillsIn("skills", false, false), false)
		if data, ok := files["mcp.json"]; ok {
			if entries, valid := tolerantMCPEntries(data); valid {
				r.addServers(entries, false)
			} else {
				r.skip("server", "mcp.json", "invalid")
			}
		} else if data, ok := files[".mcp.json"]; ok {
			if entries, valid := tolerantMCPEntries(data); valid {
				r.addServers(entries, false)
			} else {
				r.skip("server", ".mcp.json", "invalid")
			}
		}
	}
	r.addUnsupported(nil, false)
	return r.finish()
}
