package installed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
)

const maxSkillRunes = 100_000

type skillEntry struct {
	plugin string
	skill  pack.Skill
}

func (s *Service) availableSkills(ctx context.Context, tenant string, grant json.RawMessage) ([]skillEntry, error) {
	out := []skillEntry{}
	rows, err := s.dbPlugins(ctx, tenant, true)
	if err != nil {
		return nil, err
	}
	for _, p := range rows {
		if _, isBuiltin := s.builtinByName(p.Name); isBuiltin {
			continue
		}
		if !pack.Granted(grant, p.Name) {
			continue
		}
		for _, sk := range p.Contents.Skills {
			out = append(out, skillEntry{plugin: p.Name, skill: sk})
		}
	}
	for _, f := range s.company {
		if _, isBuiltin := s.builtinByName(f.Plugin.Name); isBuiltin {
			continue
		}
		if !s.companyAllowed(f, tenant) {
			continue
		}
		p := normalize(f.Plugin)
		if !pack.Granted(grant, p.Name) {
			continue
		}
		for _, sk := range p.Skills {
			out = append(out, skillEntry{plugin: p.Name, skill: sk})
		}
	}
	enabled, err := s.enabledBuiltins(ctx, tenant)
	if err != nil {
		return nil, err
	}
	for _, e := range enabled {
		if !pack.Granted(grant, e.def.Name) {
			continue
		}
		p := normalize(e.found.Plugin)
		for _, sk := range p.Skills {
			out = append(out, skillEntry{plugin: p.Name, skill: sk})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].plugin+":"+out[i].skill.Name < out[j].plugin+":"+out[j].skill.Name
	})
	return out, nil
}

func (s *Service) Tools(ctx context.Context, scope module.Scope) ([]module.Tool, error) {
	skills, err := s.availableSkills(ctx, scope.Tenant, scope.Grant)
	if err != nil {
		return nil, err
	}
	out := []module.Tool{}
	if len(skills) == 0 {
		return s.builtinTools(ctx, scope, out)
	}
	lines := make([]string, 0, len(skills))
	for _, e := range skills {
		lines = append(lines, e.plugin+":"+e.skill.Name+": "+strings.Join(strings.Fields(e.skill.Description), " "))
	}
	description := "Read an available skill: without path it returns the instructions and the list of its files, " +
		"with path it returns the text of that file. The files of each skill are in the sandbox under " +
		module.PluginRoot + "/<plugin>/ when a sandbox is available.\n\nAvailable skills:\n" + strings.Join(lines, "\n")
	out = append(out, module.Tool{
		Name:        Skill,
		Description: description,
		Parameters: json.RawMessage(`{"type":"object","properties":{` +
			`"name":{"type":"string","description":"Name of the skill as <plugin>:<skill>"},` +
			`"path":{"type":"string","description":"Path of a file in the skill; omit to read the instructions and list the files"}},` +
			`"required":["name"]}`),
		Needs:      "read",
		Repeatable: true,
	})
	return s.builtinTools(ctx, scope, out)
}

// builtinTools appends the local tools of the builtin plugins that are
// enabled and granted for the scope. The engine prefixes them with the
// module name, so they arrive as plugins__<plugin>__<tool>.
func (s *Service) builtinTools(ctx context.Context, scope module.Scope, out []module.Tool) ([]module.Tool, error) {
	enabled, err := s.enabledBuiltins(ctx, scope.Tenant)
	if err != nil {
		return nil, err
	}
	for _, e := range enabled {
		if e.def.Tools == nil || !pack.Granted(scope.Grant, e.def.Name) {
			continue
		}
		for _, t := range e.def.Tools() {
			t.Name = e.def.Name + "__" + t.Name
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Service) Call(ctx context.Context, scope module.Scope, name, arguments string) (string, error) {
	if name != Skill {
		if e, tool, ok := s.parseBuiltinTool(name); ok {
			if !pack.Granted(scope.Grant, e.def.Name) {
				return "", fmt.Errorf("there is no tool %q", name)
			}
			enabled, isBuiltin, err := s.builtinEnabled(ctx, scope.Tenant, e.def.Name)
			if err != nil {
				return "", err
			}
			if !isBuiltin || !enabled || e.def.Call == nil {
				return "", fmt.Errorf("there is no tool %q", name)
			}
			return e.def.Call(ctx, scope, tool, arguments)
		}
		return "", fmt.Errorf("unknown tool %q", name)
	}
	var args struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || strings.TrimSpace(args.Name) == "" {
		return "", errors.New("name is required")
	}
	args.Name = strings.TrimSpace(args.Name)
	pluginName, skillName, ok := strings.Cut(args.Name, ":")
	if !ok || pluginName == "" || skillName == "" {
		return "", fmt.Errorf("skill name %q must look like <plugin>:<skill>", args.Name)
	}
	if !pack.Granted(scope.Grant, pluginName) {
		return "", fmt.Errorf("there is no skill named %q", args.Name)
	}
	plugin, files, ok, err := s.toolPlugin(ctx, scope.Tenant, pluginName)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("there is no skill named %q", args.Name)
	}
	var skill pack.Skill
	found := false
	for _, sk := range plugin.Skills {
		if sk.Name == skillName {
			skill = sk
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("there is no skill named %q", args.Name)
	}
	if args.Path == "" {
		folder := module.PluginRoot + "/" + pluginName
		relDir := path.Dir(skill.Path)
		if relDir != "." && relDir != "" {
			folder = path.Join(module.PluginRoot, pluginName, relDir)
		}
		list := []string{}
		for p := range files {
			var rel string
			switch {
			case relDir == "." || relDir == "":
				rel = p
			case strings.HasPrefix(p, relDir+"/"):
				rel = strings.TrimPrefix(p, relDir+"/")
			default:
				continue
			}
			if p == skill.Path {
				continue
			}
			list = append(list, rel)
		}
		sort.Strings(list)
		out, err := json.Marshal(struct {
			Name         string   `json:"name"`
			Description  string   `json:"description"`
			Instructions string   `json:"instructions"`
			Folder       string   `json:"folder"`
			Files        []string `json:"files"`
		}{
			Name: pluginName + ":" + skill.Name, Description: skill.Description,
			Instructions: pack.Instructions(pluginName, files[skill.Path]), Folder: folder, Files: list,
		})
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	rel, err := resolveSkillFile(pluginName, skill.Path, args.Path)
	if err != nil {
		return "", err
	}
	data, ok := files[rel]
	if !ok {
		return "", fmt.Errorf("skill %q has no file %q", args.Name, args.Path)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("file %q of skill %q is binary and cannot be read as text", args.Path, args.Name)
	}
	text := string(data)
	if runes := []rune(text); len(runes) > maxSkillRunes {
		text = string(runes[:maxSkillRunes])
	}
	return text, nil
}

func resolveSkillFile(plugin, skillPath, requested string) (string, error) {
	if strings.ContainsRune(requested, 0) {
		return "", errors.New("path is not valid")
	}
	if strings.HasPrefix(requested, "/") {
		clean := path.Clean(requested)
		prefix := module.PluginRoot + "/" + plugin + "/"
		if !strings.HasPrefix(clean, prefix) {
			return "", fmt.Errorf("path %q is not below %s/%s/", requested, module.PluginRoot, plugin)
		}
		rel := strings.TrimPrefix(clean, prefix)
		if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", fmt.Errorf("path %q is not below %s/%s/", requested, module.PluginRoot, plugin)
		}
		return rel, nil
	}
	clean := path.Clean(requested)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q is not inside the skill folder", requested)
	}
	base := path.Dir(skillPath)
	if base == "." || base == "" {
		return clean, nil
	}
	return path.Join(base, clean), nil
}

func (s *Service) toolPlugin(ctx context.Context, tenant, name string) (pack.Plugin, pack.Files, bool, error) {
	if e, isBuiltin := s.builtinByName(name); isBuiltin {
		enabled, _, err := s.builtinEnabled(ctx, tenant, name)
		if err != nil {
			return pack.Plugin{}, nil, false, err
		}
		if !enabled {
			return pack.Plugin{}, nil, false, nil
		}
		return normalize(e.found.Plugin), e.found.Files, true, nil
	}
	p, ok, err := s.dbPlugin(ctx, tenant, name)
	if err != nil {
		return pack.Plugin{}, nil, false, err
	}
	if ok {
		if !p.Enabled {
			return pack.Plugin{}, nil, false, nil
		}
		files, err := s.dbFiles(ctx, tenant, name)
		if err != nil {
			return pack.Plugin{}, nil, false, err
		}
		return p.Contents, files, true, nil
	}
	if f, allowed := s.companyAllowedByName(tenant, name); allowed {
		return normalize(f.Plugin), f.Files, true, nil
	}
	return pack.Plugin{}, nil, false, nil
}

func (s *Service) dbFiles(ctx context.Context, tenant, plugin string) (pack.Files, error) {
	files := pack.Files{}
	rows, err := s.DB.Query(ctx, `SELECT path, data FROM plugins.files WHERE tenant = $1 AND plugin = $2 ORDER BY path`, tenant, plugin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var data []byte
		if err := rows.Scan(&path, &data); err != nil {
			return nil, err
		}
		if data == nil {
			data = []byte{}
		}
		files[path] = data
	}
	return files, rows.Err()
}
