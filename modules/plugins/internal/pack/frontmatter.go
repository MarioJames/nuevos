package pack

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/MarioJames/nuevos/module"
)

type frontMatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

var (
	skillNameRule  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	looseNameRule  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	pluginNameRule = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,62}[a-z0-9])?$`)
)

func validPluginName(s string) bool {
	return pluginNameRule.MatchString(s) && !strings.Contains(s, "--") && !strings.Contains(s, "..")
}

// pluginNameFrom turns a file name or address part into a valid plugin name.
func pluginNameFrom(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	base = strings.TrimSuffix(base, ".zip")
	if base == "SKILL.md" {
		return "skill"
	}
	var b strings.Builder
	last := byte(0)
	for _, r := range strings.ToLower(base) {
		var c byte
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			c = byte(r)
		case r == '-' || r == '.':
			c = byte(r)
		default:
			c = '-'
		}
		if c == last && (c == '-' || c == '.') {
			continue
		}
		b.WriteByte(c)
		last = c
	}
	s := strings.Trim(b.String(), "-.")
	if len(s) > 64 {
		s = strings.Trim(s[:64], "-.")
	}
	if s == "" {
		return "plugin"
	}
	return s
}

func normalizedText(data []byte) string {
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// parseMarkdown reads the front matter of a Markdown file. Without a leading
// --- block the whole text is the body.
func parseMarkdown(data []byte) (frontMatter, string, bool, error) {
	var fm frontMatter
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return fm, "", false, errors.New("the file must be UTF-8 text without NUL characters")
	}
	text := normalizedText(data)
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return fm, strings.TrimSpace(text), false, nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return fm, "", true, errors.New("the front matter has no closing --- line")
	}
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &fm); err != nil {
		return fm, "", true, fmt.Errorf("the front matter is not valid YAML: %v", err)
	}
	fm.Name = strings.TrimSpace(fm.Name)
	fm.Description = strings.TrimSpace(fm.Description)
	return fm, strings.TrimSpace(strings.Join(lines[end+1:], "\n")), true, nil
}

func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}

// Instructions is the text of a skill or an agent for the model: without the
// front matter, and with the folder of the plugin filled in.
func Instructions(plugin string, data []byte) string {
	text := normalizedText(data)
	lines := strings.Split(text, "\n")
	body := text
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				body = strings.Join(lines[i+1:], "\n")
				break
			}
		}
	}
	body = strings.TrimSpace(body)
	root := module.PluginRoot + "/" + plugin
	body = strings.ReplaceAll(body, "${CLAUDE_PLUGIN_ROOT}", root)
	body = strings.ReplaceAll(body, "${PLUGIN_ROOT}", root)
	return body
}
