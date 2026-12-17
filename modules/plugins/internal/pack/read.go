package pack

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

func fallbackLabel(name string) string {
	if s := strings.TrimSpace(name); s != "" {
		return s
	}
	return "the package"
}

func rootLabel(root, name string) string {
	if root != "" {
		return path.Base(root)
	}
	if s := strings.TrimSpace(name); s != "" {
		return s
	}
	return "root"
}

func normalizeFiles(name string, all Files) (Files, error) {
	out := Files{}
	keys := make([]string, 0, len(all))
	for p := range all {
		keys = append(keys, p)
	}
	slices.Sort(keys)
	for _, raw := range keys {
		p, err := cleanArchivePath(raw)
		if err != nil {
			return nil, refused(fallbackLabel(name), "%v", err)
		}
		if p == "" || ignoredPath(p) {
			continue
		}
		out[p] = all[raw]
	}
	return out, nil
}

func subFiles(files Files, root string) Files {
	out := Files{}
	if root == "" {
		for p, data := range files {
			out[p] = data
		}
		return out
	}
	prefix := root + "/"
	for p, data := range files {
		if strings.HasPrefix(p, prefix) {
			out[strings.TrimPrefix(p, prefix)] = data
		}
	}
	return out
}

func checkPluginLimits(label string, files Files) error {
	if len(files) > maxPluginFiles {
		return tooLarge(fmt.Sprintf("plugin %q has more than %d files", label, maxPluginFiles))
	}
	var total int64
	for _, data := range files {
		total += int64(len(data))
	}
	if total > maxPluginBytes {
		return tooLarge(fmt.Sprintf("plugin %q is larger than 10 MB", label))
	}
	return nil
}

type candidate struct {
	root   string
	format string // agent-plugins, claude or codex
}

func apSchemaLooks(data []byte) bool {
	m, err := decodeObject(data)
	if err != nil {
		return false
	}
	s, ok := m["$schema"].(string)
	return ok && strings.HasPrefix(s, "https://agent-plugins.org/schemas/")
}

func manifestCandidates(files Files) []candidate {
	type found struct{ ap, claude, codex bool }
	byFolder := map[string]*found{}
	get := func(folder string) *found {
		f, ok := byFolder[folder]
		if !ok {
			f = &found{}
			byFolder[folder] = f
		}
		return f
	}
	for p, data := range files {
		switch {
		case p == ".claude-plugin/plugin.json" || strings.HasSuffix(p, "/.claude-plugin/plugin.json"):
			get(dirOf(dirOf(p))).claude = true
		case p == ".codex-plugin/plugin.json" || strings.HasSuffix(p, "/.codex-plugin/plugin.json"):
			get(dirOf(dirOf(p))).codex = true
		case p == "plugin.json" || strings.HasSuffix(p, "/plugin.json"):
			if apSchemaLooks(data) {
				get(dirOf(p)).ap = true
			}
		}
	}
	folders := make([]string, 0, len(byFolder))
	for folder := range byFolder {
		folders = append(folders, folder)
	}
	slices.SortFunc(folders, func(a, b string) int {
		da, db := 0, 0
		if a != "" {
			da = strings.Count(a, "/") + 1
		}
		if b != "" {
			db = strings.Count(b, "/") + 1
		}
		if da != db {
			return da - db
		}
		return strings.Compare(a, b)
	})
	var out []candidate
	for _, folder := range folders {
		f := byFolder[folder]
		format := "codex"
		if f.ap {
			format = "agent-plugins"
		} else if f.claude {
			format = "claude"
		}
		out = append(out, candidate{root: folder, format: format})
	}
	// A plugin inside the folder of another plugin belongs to the outer one.
	var selected []candidate
	for _, c := range out {
		inside := false
		for _, s := range selected {
			if s.root == "" || c.root == s.root || strings.HasPrefix(c.root, s.root+"/") {
				inside = true
				break
			}
		}
		if !inside {
			selected = append(selected, c)
		}
	}
	return selected
}

type marketEntry struct {
	folder      string
	name        string
	description string
	version     string
	fromClaude  bool
}

func marketplaceFolder(entry map[string]any) (string, bool) {
	switch source := entry["source"].(type) {
	case string:
		if strings.Contains(source, "://") {
			return "", false
		}
		return cleanManifestPath(source)
	case map[string]any:
		if strField(source, "source") != "local" {
			return "", false
		}
		p, ok := source["path"].(string)
		if !ok {
			return "", false
		}
		return cleanManifestPath(p)
	}
	return "", false
}

func marketplaceEntries(files Files) []marketEntry {
	var out []marketEntry
	for _, sourceFile := range []string{".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json"} {
		data, ok := files[sourceFile]
		if !ok {
			continue
		}
		m, err := decodeObject(data)
		if err != nil {
			continue
		}
		list, isList := m["plugins"].([]any)
		if !isList {
			continue
		}
		fromClaude := strings.HasPrefix(sourceFile, ".claude-plugin/")
		for _, raw := range list {
			entry, isObj := raw.(map[string]any)
			if !isObj {
				continue
			}
			name := strField(entry, "name")
			if !validPluginName(name) {
				continue
			}
			folder, ok := marketplaceFolder(entry)
			if !ok {
				continue
			}
			out = append(out, marketEntry{
				folder: folder, name: name,
				description: strField(entry, "description"),
				version:     strField(entry, "version"),
				fromClaude:  fromClaude,
			})
		}
	}
	return out
}

// Find returns every plugin in an archive. name is for skills without a manifest.
func Find(name string, all Files) ([]Found, error) {
	files, err := normalizeFiles(name, all)
	if err != nil {
		return nil, err
	}
	selected := manifestCandidates(files)

	var eligible []marketEntry
	seenFolder := map[string]bool{}
	for _, e := range marketplaceEntries(files) {
		if seenFolder[e.folder] {
			continue
		}
		seenFolder[e.folder] = true
		claimed := false
		for _, s := range selected {
			if s.root == "" || e.folder == s.root || strings.HasPrefix(e.folder, s.root+"/") ||
				e.folder == "" || strings.HasPrefix(s.root, e.folder+"/") {
				claimed = true
				break
			}
		}
		if claimed {
			continue
		}
		if _, ok := files[joinPath(e.folder, "plugin.json")]; ok {
			continue
		}
		if _, ok := files[joinPath(e.folder, ".claude-plugin/plugin.json")]; ok {
			continue
		}
		if _, ok := files[joinPath(e.folder, ".codex-plugin/plugin.json")]; ok {
			continue
		}
		if e.folder != "" {
			exists := false
			for p := range files {
				if strings.HasPrefix(p, e.folder+"/") {
					exists = true
					break
				}
			}
			if !exists {
				continue
			}
		}
		eligible = append(eligible, e)
	}
	if len(selected)+len(eligible) > maxPlugins {
		return nil, tooLarge(fmt.Sprintf("the package holds more than %d plugins", maxPlugins))
	}

	var found []Found
	for _, c := range selected {
		sub := subFiles(files, c.root)
		label := rootLabel(c.root, name)
		if err := checkPluginLimits(label, sub); err != nil {
			return nil, err
		}
		var plugin Plugin
		var err error
		switch c.format {
		case "agent-plugins":
			plugin, err = readAP(sub, label)
		case "claude":
			plugin, err = readClaude(sub, label)
		default:
			plugin, err = readCodex(sub, label)
		}
		if err != nil {
			return nil, err
		}
		found = append(found, Found{Plugin: plugin, Files: sub})
	}
	for _, e := range eligible {
		sub := subFiles(files, e.folder)
		if err := checkPluginLimits(e.name, sub); err != nil {
			return nil, err
		}
		plugin := readMarketplace(sub, e.name, e.description, e.version, e.fromClaude)
		found = append(found, Found{Plugin: plugin, Files: sub})
	}

	// One plugin with every skill, when nothing else was found.
	if len(found) == 0 {
		var skillPaths []string
		for p := range files {
			if path.Base(p) == "SKILL.md" {
				skillPaths = append(skillPaths, p)
			}
		}
		if len(skillPaths) == 0 {
			return nil, refused(fallbackLabel(name), "no plugin was found in the package")
		}
		if err := checkPluginLimits(fallbackLabel(name), files); err != nil {
			return nil, err
		}
		r := newReader(files)
		r.plugin.Format = "skills"
		r.addSkills(skillPaths, false)
		r.addUnsupported(nil, false)
		plugin := r.finish()
		if len(plugin.Skills) == 1 {
			plugin.Name = plugin.Skills[0].Name
		} else {
			plugin.Name = pluginNameFrom(name)
		}
		plugin.Title = plugin.Name
		found = append(found, Found{Plugin: plugin, Files: files})
	}

	seen := map[string]bool{}
	unique := make([]Found, 0, len(found))
	for _, f := range found {
		if seen[f.Plugin.Name] {
			continue
		}
		seen[f.Plugin.Name] = true
		unique = append(unique, f)
	}
	slices.SortFunc(unique, func(a, b Found) int { return strings.Compare(a.Plugin.Name, b.Plugin.Name) })
	return unique, nil
}
