package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The plugin package is read by modules/plugins/internal/pack, which Go
// keeps internal to that tree: this test cannot import it from here. It
// checks the same files that reader reads, in the shape it expects.
func pluginFiles(t *testing.T) map[string][]byte {
	t.Helper()
	root := filepath.Join("..", "plugin")
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func frontMatter(t *testing.T, path string, data []byte) (name, description, body string) {
	t.Helper()
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		t.Fatalf("%s: no front matter", path)
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		t.Fatalf("%s: the front matter has no closing ---", path)
	}
	for _, line := range lines[1:end] {
		key, value, _ := strings.Cut(line, ":")
		switch strings.TrimSpace(key) {
		case "name":
			name = strings.TrimSpace(value)
		case "description":
			description = strings.TrimSpace(value)
		}
	}
	body = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	return name, description, body
}

func TestPluginPackage(t *testing.T) {
	files := pluginFiles(t)

	want := []string{
		"plugin.json",
		"mcp.json",
		"skills/submit-expense/SKILL.md",
		"io.github.mariojames.nuevos/agents/finance-helper.md",
	}
	var got []string
	for path := range files {
		got = append(got, path)
	}
	// Sorted by the reader's rules in spirit: compare as sets.
	if len(got) != len(want) {
		t.Fatalf("the plugin folder holds %v, want %v", got, want)
	}
	for _, path := range want {
		if _, ok := files[path]; !ok {
			t.Fatalf("the plugin folder lacks %s (has %v)", path, got)
		}
	}

	var manifest struct {
		Schema      string `json:"$schema"`
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		Extension   struct {
			Permissions map[string]string `json:"permissions"`
			App         struct {
				URL  string `json:"url"`
				Icon string `json:"icon"`
				Area string `json:"area"`
			} `json:"app"`
		} `json:"extensions"`
	}
	// The extension key is the namespace the reader looks up.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(files["plugin.json"], &raw); err != nil {
		t.Fatal(err)
	}
	ext, hasExt := raw["extensions"]
	if !hasExt {
		t.Fatal("plugin.json has no extensions")
	}
	var extMap map[string]json.RawMessage
	if err := json.Unmarshal(ext, &extMap); err != nil {
		t.Fatal(err)
	}
	ns, ok := extMap["io.github.mariojames.nuevos"]
	if !ok {
		t.Fatalf("plugin.json extensions = %v, want the nuevos namespace", extMap)
	}
	if err := json.Unmarshal(files["plugin.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	var holder struct {
		Extension struct {
			Permissions map[string]string `json:"permissions"`
			App         struct {
				URL  string `json:"url"`
				Icon string `json:"icon"`
				Area string `json:"area"`
			} `json:"app"`
		} `json:"io.github.mariojames.nuevos"`
	}
	if err := json.Unmarshal(ns, &holder.Extension); err != nil {
		t.Fatal(err)
	}
	if manifest.Schema != "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json" {
		t.Errorf("$schema = %q, want the 1.1.0 plugin schema", manifest.Schema)
	}
	if manifest.Name != "expense" || manifest.DisplayName != "费用报销" {
		t.Errorf("name/displayName = %q/%q, want expense/费用报销", manifest.Name, manifest.DisplayName)
	}
	if wantPerms := map[string]string{"knowledge:read": "all", "knowledge:write": "own"}; !reflect.DeepEqual(holder.Extension.Permissions, wantPerms) {
		t.Errorf("permissions = %v, want %v", holder.Extension.Permissions, wantPerms)
	}
	app := holder.Extension.App
	if app.URL != "http://127.0.0.1:46390/page" || app.Icon != "Banknote" || app.Area != "app" {
		t.Errorf("app = %+v, want the page at 127.0.0.1:46390/page with the Banknote icon", app)
	}

	var mcp struct {
		Schema  string `json:"$schema"`
		Servers map[string]struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(files["mcp.json"], &mcp); err != nil {
		t.Fatal(err)
	}
	if mcp.Schema != "https://agent-plugins.org/schemas/1.1.0/mcp.schema.json" {
		t.Errorf("mcp.json $schema = %q, want the 1.1.0 MCP schema", mcp.Schema)
	}
	if len(mcp.Servers) != 1 {
		t.Fatalf("mcp.json servers = %v, want exactly one", mcp.Servers)
	}
	server, ok := mcp.Servers["expense"]
	if !ok || server.Type != "streamable-http" || server.URL != "http://127.0.0.1:46390/mcp" {
		t.Errorf("the expense server = %+v", mcp.Servers)
	}
	var mcpRaw struct {
		Servers map[string]map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(files["mcp.json"], &mcpRaw); err != nil {
		t.Fatal(err)
	}
	var serverExt map[string]map[string]bool
	if err := json.Unmarshal(mcpRaw.Servers["expense"]["extensions"], &serverExt); err != nil {
		t.Fatal(err)
	}
	if got := serverExt["io.github.mariojames.nuevos"]; !got["token"] {
		t.Errorf("the server extension = %v, want {\"token\": true}", serverExt)
	}

	skill := "skills/submit-expense/SKILL.md"
	name, desc, body := frontMatter(t, skill, files[skill])
	if name != "submit-expense" || desc == "" {
		t.Errorf("%s front matter: name %q, description %q", skill, name, desc)
	}
	for _, tool := range []string{"list_expenses", "submit_expense", "编号"} {
		if !strings.Contains(body, tool) {
			t.Errorf("%s does not mention %q", skill, tool)
		}
	}

	agent := "io.github.mariojames.nuevos/agents/finance-helper.md"
	name, desc, body = frontMatter(t, agent, files[agent])
	if name != "finance-helper" || desc == "" || body == "" {
		t.Errorf("%s: name %q, description %q, body %q", agent, name, desc, body)
	}
}
