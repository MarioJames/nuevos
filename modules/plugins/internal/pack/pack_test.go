package pack

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/server"
)

func zipOf(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entries[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func skillMD(name, description string) []byte {
	if name == "" {
		return []byte(fmt.Sprintf("---\ndescription: %q\n---\nBody text.\n", description))
	}
	return []byte(fmt.Sprintf("---\nname: %s\ndescription: %q\n---\nBody text.\n", name, description))
}

func mustFind(t *testing.T, name string, files Files) []Found {
	t.Helper()
	found, err := Find(name, files)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	return found
}

func one(t *testing.T, name string, files Files) Found {
	t.Helper()
	found := mustFind(t, name, files)
	if len(found) != 1 {
		t.Fatalf("found %d plugins, want 1: %+v", len(found), found)
	}
	return found[0]
}

func assertCode(t *testing.T, err error, status int, code string) *server.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %d %s", status, code)
	}
	se, ok := err.(*server.Error)
	if !ok {
		t.Fatalf("error %T %v, want *server.Error %d %s", err, err, status, code)
	}
	if se.Status != status || se.Detail.Code != code {
		t.Fatalf("error %d %s (%q), want %d %s", se.Status, se.Detail.Code, se.Detail.Message, status, code)
	}
	return se
}

func hasSkipped(p Plugin, what, why string) bool {
	for _, s := range p.Skipped {
		if s.What == what && s.Why == why {
			return true
		}
	}
	return false
}

func skillNames(p Plugin) []string {
	out := []string{}
	for _, s := range p.Skills {
		out = append(out, s.Name)
	}
	return out
}

func TestUnzip(t *testing.T) {
	plugin := []byte(`{"name":"x"}`)
	t.Run("one root folder is removed", func(t *testing.T) {
		data := zipOf(t, map[string][]byte{
			"repo-main/plugin.json":         plugin,
			"repo-main/skills/a/SKILL.md":   skillMD("a", "A skill"),
			"repo-main/skills/a/script.txt": []byte("x"),
		})
		files, err := Unzip("pkg.zip", data)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"plugin.json", "skills/a/SKILL.md", "skills/a/script.txt"}
		got := make([]string, 0, len(files))
		for k := range files {
			got = append(got, k)
		}
		slices.Sort(got)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("paths %v, want %v", got, want)
		}
	})
	t.Run("a file beside the folder keeps it", func(t *testing.T) {
		data := zipOf(t, map[string][]byte{
			"README.md":        []byte("hi"),
			"plug/plugin.json": plugin,
		})
		files, err := Unzip("pkg.zip", data)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := files["plug/plugin.json"]; !ok {
			t.Fatalf("paths %v", files)
		}
	})
	t.Run("windows separators become slashes", func(t *testing.T) {
		data := zipOf(t, map[string][]byte{`a\plugin.json`: plugin, `a\skills\b\SKILL.md`: skillMD("b", "B")})
		files, err := Unzip("pkg.zip", data)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := files["plugin.json"]; !ok {
			t.Fatalf("paths %v", files)
		}
	})
	for name, entry := range map[string]string{
		"dotdot":   "../evil.txt",
		"nested":   "a/../../evil.txt",
		"absolute": "/evil.txt",
		"drive":    `C:\evil.txt`,
		"nul":      "a\x00b.txt",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			data := zipOf(t, map[string][]byte{entry: []byte("x"), "plugin.json": plugin})
			_, err := Unzip("pkg.zip", data)
			assertCode(t, err, 400, "bad_plugin")
		})
	}
	t.Run("ignored paths and symlinks are left out", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, content := range map[string]string{
			".git/config": "x", "plug/node_modules/dep/index.js": "x",
			"__MACOSX/._plugin.json": "x", ".DS_Store": "x", "plugin.json": string(plugin),
		} {
			w, _ := zw.Create(name)
			w.Write([]byte(content))
		}
		hdr := &zip.FileHeader{Name: "link", Method: zip.Deflate}
		hdr.SetMode(os.ModeSymlink | 0o777)
		w, _ := zw.CreateHeader(hdr)
		w.Write([]byte("/etc/passwd"))
		zw.Close()
		files, err := Unzip("pkg.zip", buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 {
			t.Fatalf("files %v", files)
		}
	})
	t.Run("a duplicated path refuses", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, n := range []string{"a/b.txt", "a//b.txt"} {
			w, _ := zw.Create(n)
			w.Write([]byte("x"))
		}
		zw.Close()
		_, err := Unzip("pkg.zip", buf.Bytes())
		assertCode(t, err, 400, "bad_plugin")
	})
	t.Run("a single SKILL.md", func(t *testing.T) {
		data := skillMD("solo", "Solo skill")
		for _, name := range []string{"SKILL.md", "anything"} {
			files, err := Unzip(name, data)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !bytes.Equal(files["SKILL.md"], data) {
				t.Fatalf("%s: files %v", name, files)
			}
		}
	})
	t.Run("other text is refused", func(t *testing.T) {
		_, err := Unzip("notes.txt", []byte("just prose\n"))
		assertCode(t, err, 400, "bad_plugin")
	})
	t.Run("more than 20 MB is too large", func(t *testing.T) {
		_, err := Unzip("pkg.zip", make([]byte, (20<<20)+1))
		assertCode(t, err, 413, "too_large")
	})
	t.Run("a broken zip is refused", func(t *testing.T) {
		_, err := Unzip("pkg.zip", []byte("PK\x03\x04not a zip"))
		assertCode(t, err, 400, "bad_plugin")
	})
}

func apPlugin(schemaVersion string, extra string) []byte {
	return []byte(`{"$schema":"https://agent-plugins.org/schemas/` + schemaVersion +
		`/plugin.schema.json","name":"applug"` + extra + `}`)
}

func TestAgentPlugins(t *testing.T) {
	t.Run("full manifest, skills and servers", func(t *testing.T) {
		files := Files{
			"plugin.json":                apPlugin("1.1.0", `,"displayName":"AP Plug","version":"1.2.3","description":"Does things","author":{"name":"Ann","email":"a@example.com"},"homepage":"https://example.com","unknownField":123`),
			"skills/alpha/SKILL.md":      skillMD("alpha", "Alpha skill"),
			"skills/alpha/deep/SKILL.md": skillMD("deep", "Deep skill"),
			"SKILL.md":                   skillMD("root", "Root skill"),
			"mcp.json": []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{
				"remote":{"type":"streamable-http","url":"https://example.com/mcp"},
				"legacy":{"type":"sse","url":"https://example.com/sse"},
				"local":{"type":"stdio","command":"./bin/x"}}}`),
			"hooks.json": []byte(`{}`),
		}
		f := one(t, "", files)
		p := f.Plugin
		if p.Format != "agent-plugins" || p.Title != "AP Plug" || p.Author != "Ann" ||
			p.Homepage != "https://example.com" || p.Version != "1.2.3" {
			t.Fatalf("plugin %+v", p)
		}
		if got := skillNames(p); !reflect.DeepEqual(got, []string{"alpha"}) {
			t.Fatalf("skills %v", got)
		}
		if len(p.Servers) != 2 || p.Servers[0].Name != "legacy" || !p.Servers[0].SSE ||
			p.Servers[1].Name != "remote" || p.Servers[1].SSE {
			t.Fatalf("servers %+v", p.Servers)
		}
		if !hasSkipped(p, "server", "local") || !hasSkipped(p, "hooks", "unsupported") {
			t.Fatalf("skipped %+v", p.Skipped)
		}
	})
	t.Run("title from the openai extension", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json": apPlugin("1.0.0", `,"extensions":{"com.openai":{"interface":{"displayName":"OpenAI Title"}}}`),
		})
		if f.Title != "OpenAI Title" {
			t.Fatalf("title %q", f.Title)
		}
	})
	t.Run("displayName over extension, name last", func(t *testing.T) {
		f := one(t, "", Files{"plugin.json": apPlugin("1.1.0", `,"extensions":{"com.openai":{"interface":{"displayName":"OpenAI Title"}}}`)})
		if f.Title != "OpenAI Title" {
			t.Fatal(f.Title)
		}
		f = one(t, "", Files{"plugin.json": apPlugin("1.1.0", `,"displayName":"  "`)})
		if f.Title != "applug" {
			t.Fatalf("title %q", f.Title)
		}
	})
	t.Run("mcp version must match", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json":       apPlugin("1.0.0", ""),
			"skills/a/SKILL.md": skillMD("a", "A skill"),
			"mcp.json":          []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{"r":{"type":"streamable-http","url":"https://example.com/mcp"}}}`),
		})
		if len(f.Servers) != 0 || len(f.Skills) != 1 || !hasSkipped(f.Plugin, "server", "invalid") {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
	t.Run("a bad mcp file disables servers only", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json":       apPlugin("1.1.0", ""),
			"skills/a/SKILL.md": skillMD("a", "A skill"),
			"mcp.json":          []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{},"extra":true}`),
		})
		if len(f.Servers) != 0 || len(f.Skills) != 1 {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
	for name, manifest := range map[string][]byte{
		"wrong type for version": apPlugin("1.1.0", `,"version":3`),
		"unsupported version":    []byte(`{"$schema":"https://agent-plugins.org/schemas/2.0.0/plugin.schema.json","name":"applug"}`),
		"bad name":               []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/plugin.schema.json","name":"Bad--Name"}`),
		"missing name":           []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/plugin.schema.json"}`),
		"author not an object":   apPlugin("1.1.0", `,"author":"Ann"`),
		"author extra field":     apPlugin("1.1.0", `,"author":{"name":"Ann","age":3}`),
		"extension not object":   apPlugin("1.1.0", `,"extensions":{"com.example":"x"}`),
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			_, err := Find("", Files{"plugin.json": manifest})
			se := assertCode(t, err, 400, "bad_plugin")
			if !strings.Contains(se.Detail.Message, "applug") && !strings.Contains(se.Detail.Message, "Bad--Name") &&
				!strings.Contains(se.Detail.Message, `"root"`) {
				t.Fatalf("message %q does not name the plugin", se.Detail.Message)
			}
		})
	}
	t.Run("a strict server with a foreign field is invalid", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json": apPlugin("1.1.0", ""),
			"mcp.json":    []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{"r":{"type":"streamable-http","url":"https://example.com/mcp","command":"x"}}}`),
		})
		if len(f.Servers) != 0 || !hasSkipped(f.Plugin, "server", "invalid") {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
}

func claudeFiles(manifest string, extra Files) Files {
	files := Files{".claude-plugin/plugin.json": []byte(manifest)}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

func TestClaude(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		f := one(t, "", claudeFiles(`{"name":"clplug","version":"0.1","description":"Claude plug","author":"Ann"}`, Files{
			"SKILL.md":             skillMD("rooty", "Root skill"),
			"skills/s1/SKILL.md":   skillMD("s1", "Skill one"),
			"commands/doit.md":     []byte("---\ndescription: Do it now\n---\nDo the thing.\n"),
			"commands/sub/more.md": []byte("Just prose first line\nRest.\n"),
			"agents/helper.md":     []byte("---\nname: helper\ndescription: Helps out\n---\nHelp.\n"),
			".mcp.json":            []byte(`{"srv":{"type":"http","url":"https://example.com/mcp"}}`),
		}))
		p := f.Plugin
		if p.Format != "claude" || p.Author != "Ann" || p.Title != "clplug" {
			t.Fatalf("plugin %+v", p)
		}
		want := []string{"doit", "more", "rooty", "s1"}
		if got := skillNames(p); !reflect.DeepEqual(got, want) {
			t.Fatalf("skills %v want %v (skipped %+v)", got, want, p.Skipped)
		}
		if len(p.Agents) != 1 || p.Agents[0].Name != "helper" {
			t.Fatalf("agents %+v", p.Agents)
		}
		if len(p.Servers) != 1 || p.Servers[0].Name != "srv" {
			t.Fatalf("servers %+v", p.Servers)
		}
		// The prose command takes its first line as the description.
		for _, s := range p.Skills {
			if s.Name == "more" && s.Description != "Just prose first line" {
				t.Fatalf("command description %q", s.Description)
			}
		}
	})
	t.Run("wrapper and bare mcp files", func(t *testing.T) {
		for _, body := range []string{
			`{"mcpServers":{"srv":{"type":"http","url":"https://example.com/mcp"}}}`,
			`{"srv":{"type":"http","url":"https://example.com/mcp"}}`,
		} {
			f := one(t, "", claudeFiles(`{"name":"clplug"}`, Files{".mcp.json": []byte(body)}))
			if len(f.Servers) != 1 {
				t.Fatalf("body %s servers %+v", body, f.Servers)
			}
		}
	})
	t.Run("explicit fields: skills adds, commands and agents replace", func(t *testing.T) {
		f := one(t, "", claudeFiles(
			`{"name":"clplug","skills":["./custom"],"commands":"./mycommands","agents":["./myagents"],"mcpServers":{"inline":{"type":"http","url":"https://example.com/mcp"}}}`,
			Files{
				"SKILL.md":            skillMD("rooty", "Root skill"),
				"skills/def/SKILL.md": skillMD("def", "Default skill"),
				"custom/cus/SKILL.md": skillMD("cus", "Custom skill"),
				"commands/defcmd.md":  []byte("Default command\n"),
				"mycommands/mine.md":  []byte("Mine command\n"),
				"agents/defagent.md":  []byte("---\nname: defagent\ndescription: Default agent\n---\nBody.\n"),
				"myagents/mine.md":    []byte("---\nname: mine\ndescription: My agent\n---\nBody.\n"),
				".mcp.json":           []byte(`{"def":{"type":"http","url":"https://default.example.com/mcp"}}`),
			}))
		p := f.Plugin
		want := []string{"cus", "def", "mine", "rooty"}
		if got := skillNames(p); !reflect.DeepEqual(got, want) {
			t.Fatalf("skills %v want %v", got, want)
		}
		if len(p.Agents) != 1 || p.Agents[0].Name != "mine" {
			t.Fatalf("agents %+v", p.Agents)
		}
		if len(p.Servers) != 1 || p.Servers[0].Name != "inline" {
			t.Fatalf("servers %+v", p.Servers)
		}
	})
	t.Run("mcpServers as a path", func(t *testing.T) {
		f := one(t, "", claudeFiles(`{"name":"clplug","mcpServers":"./servers.json"}`, Files{
			"servers.json": []byte(`{"mcpServers":{"s":{"url":"https://example.com/mcp"}}}`),
		}))
		if len(f.Servers) != 1 || f.Servers[0].SSE {
			t.Fatalf("servers %+v", f.Servers)
		}
	})
	t.Run("author as an object", func(t *testing.T) {
		f := one(t, "", claudeFiles(`{"name":"clplug","author":{"name":"Bob","email":"b@example.com"}}`, nil))
		if f.Author != "Bob" {
			t.Fatalf("author %q", f.Author)
		}
	})
	for name, manifest := range map[string]string{
		"missing name":  `{"version":"1"}`,
		"bad name":      `{"name":"Not Valid"}`,
		"not json":      `{broken`,
		"not an object": `[]`,
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			_, err := Find("", Files{".claude-plugin/plugin.json": []byte(manifest)})
			assertCode(t, err, 400, "bad_plugin")
		})
	}
	t.Run("user config becomes values, unused ones drop", func(t *testing.T) {
		f := one(t, "", claudeFiles(
			`{"name":"clplug","userConfig":{"api_key":{"type":"string","title":"API key","description":"Your key","sensitive":true,"required":true},"region":{"type":"string","title":"Region","default":"eu"},"unused":{"type":"string","title":"Unused","default":"x"}}}`,
			Files{".mcp.json": []byte(`{"srv":{"type":"http","url":"https://example.com/${user_config.region}/mcp","headers":{"Authorization":"Bearer ${user_config.api_key}"}}}`)}))
		p := f.Plugin
		if len(p.Servers) != 1 || p.Servers[0].URL != "https://example.com/${region}/mcp" ||
			p.Servers[0].Headers["Authorization"] != "Bearer ${api_key}" {
			t.Fatalf("servers %+v", p.Servers)
		}
		want := []Value{
			{Key: "api_key", Title: "API key", Description: "Your key", Secret: true, Required: true},
			{Key: "region", Title: "Region", Default: "eu"},
		}
		if !reflect.DeepEqual(p.Values, want) {
			t.Fatalf("values %+v want %+v", p.Values, want)
		}
	})
}

func TestCodex(t *testing.T) {
	t.Run("explicit paths and interface", func(t *testing.T) {
		f := one(t, "", Files{
			".codex-plugin/plugin.json": []byte(`{"name":"cxplug","version":"2","author":{"name":"Cat"},"skills":"./skills/","mcpServers":"./.mcp.json","apps":"./.app.json","interface":{"displayName":"CX Plug","shortDescription":"Short one"}}`),
			"skills/s1/SKILL.md":        skillMD("s1", "Skill one"),
			".mcp.json":                 []byte(`{"mcpServers":{"srv":{"type":"http","url":"https://example.com/mcp"}}}`),
			".app.json":                 []byte(`{}`),
		})
		p := f.Plugin
		if p.Format != "codex" || p.Title != "CX Plug" || p.Description != "Short one" || p.Author != "Cat" {
			t.Fatalf("plugin %+v", p)
		}
		if len(p.Skills) != 1 || len(p.Servers) != 1 {
			t.Fatalf("plugin %+v", p)
		}
		if !hasSkipped(p, "other", "unsupported") {
			t.Fatalf("apps not skipped: %+v", p.Skipped)
		}
	})
	t.Run("description wins over shortDescription", func(t *testing.T) {
		f := one(t, "", Files{
			".codex-plugin/plugin.json": []byte(`{"name":"cxplug","description":"Long description","interface":{"shortDescription":"Short one"}}`),
		})
		if f.Description != "Long description" {
			t.Fatalf("description %q", f.Description)
		}
	})
	t.Run("defaults when the fields are missing", func(t *testing.T) {
		f := one(t, "", Files{
			".codex-plugin/plugin.json": []byte(`{"name":"cxplug"}`),
			"skills/s1/SKILL.md":        skillMD("s1", "Skill one"),
			".mcp.json":                 []byte(`{"srv":{"type":"http","url":"https://example.com/mcp"}}`),
		})
		if len(f.Skills) != 1 || len(f.Servers) != 1 {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
}

func TestDiscovery(t *testing.T) {
	t.Run("several plugins sorted by name, folders stripped", func(t *testing.T) {
		files := Files{
			"zdir/.claude-plugin/plugin.json": []byte(`{"name":"aaa"}`),
			"zdir/skills/s/SKILL.md":          skillMD("s", "S skill"),
			"adir/.codex-plugin/plugin.json":  []byte(`{"name":"zzz"}`),
		}
		found := mustFind(t, "", files)
		if len(found) != 2 || found[0].Name != "aaa" || found[1].Name != "zzz" {
			t.Fatalf("found %+v", found)
		}
		if _, ok := found[0].Files["skills/s/SKILL.md"]; !ok {
			t.Fatalf("files %v", found[0].Files)
		}
		if _, ok := found[0].Files[".claude-plugin/plugin.json"]; !ok {
			t.Fatalf("files %v", found[0].Files)
		}
	})
	t.Run("a plugin inside another belongs to the outer one", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json":                      apPlugin("1.1.0", ""),
			"inner/.claude-plugin/plugin.json": []byte(`{"name":"inner"}`),
			"skills/s/SKILL.md":                skillMD("s", "S skill"),
		})
		if f.Name != "applug" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
	t.Run("several manifests in one folder: agent-plugins, claude, codex", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json":                apPlugin("1.1.0", ""),
			".claude-plugin/plugin.json": []byte(`{"name":"clplug"}`),
			".codex-plugin/plugin.json":  []byte(`{"name":"cxplug"}`),
		})
		if f.Name != "applug" {
			t.Fatalf("got %s", f.Name)
		}
		f = one(t, "", Files{
			"plugin.json":                []byte(`{"$schema":"https://example.com/other.json","name":"other"}`),
			".claude-plugin/plugin.json": []byte(`{"name":"clplug"}`),
			".codex-plugin/plugin.json":  []byte(`{"name":"cxplug"}`),
		})
		if f.Name != "clplug" {
			t.Fatalf("got %s", f.Name)
		}
		f = one(t, "", Files{
			".claude-plugin/plugin.json": []byte(`{"name":"clplug"}`),
			".codex-plugin/plugin.json":  []byte(`{"name":"cxplug"}`),
		})
		if f.Name != "clplug" {
			t.Fatalf("got %s", f.Name)
		}
	})
	t.Run("nothing found", func(t *testing.T) {
		_, err := Find("some-name", Files{"readme.md": []byte("hi")})
		se := assertCode(t, err, 400, "bad_plugin")
		if !strings.Contains(se.Detail.Message, "some-name") {
			t.Fatalf("message %q", se.Detail.Message)
		}
	})
	t.Run("51 plugins are too many", func(t *testing.T) {
		files := Files{}
		for i := 0; i < 51; i++ {
			files[fmt.Sprintf("p%02d/.claude-plugin/plugin.json", i)] = []byte(fmt.Sprintf(`{"name":"p%02d"}`, i))
		}
		_, err := Find("", files)
		assertCode(t, err, 413, "too_large")
	})
	t.Run("a plugin with 501 files is too large", func(t *testing.T) {
		files := Files{".claude-plugin/plugin.json": []byte(`{"name":"big"}`)}
		for i := 0; i < 500; i++ {
			files[fmt.Sprintf("f%03d.txt", i)] = []byte("x")
		}
		_, err := Find("", files)
		assertCode(t, err, 413, "too_large")
	})
	t.Run("a plugin larger than 10 MB is too large", func(t *testing.T) {
		files := Files{
			".claude-plugin/plugin.json": []byte(`{"name":"big"}`),
			"data.bin":                   make([]byte, (10<<20)+1),
		}
		_, err := Find("", files)
		assertCode(t, err, 413, "too_large")
	})
	t.Run("lists are never nil", func(t *testing.T) {
		f := one(t, "", Files{".claude-plugin/plugin.json": []byte(`{"name":"bare"}`)})
		if f.Skills == nil || f.Servers == nil || f.Agents == nil || f.Values == nil || f.Skipped == nil {
			t.Fatalf("plugin %+v", f.Plugin)
		}
		if f.Files == nil {
			t.Fatal("files nil")
		}
	})
}

func TestMarketplace(t *testing.T) {
	t.Run("claude marketplace entry without a manifest", func(t *testing.T) {
		files := Files{
			".claude-plugin/marketplace.json": []byte(`{"plugins":[{"name":"mplug","description":"Market plug","version":"3","source":"./plug"}]}`),
			"plug/skills/s/SKILL.md":          skillMD("s", "S skill"),
			"plug/.mcp.json":                  []byte(`{"srv":{"type":"http","url":"https://example.com/mcp"}}`),
		}
		f := one(t, "", files)
		if f.Name != "mplug" || f.Description != "Market plug" || f.Version != "3" || f.Format != "claude" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
		if len(f.Skills) != 1 || len(f.Servers) != 1 {
			t.Fatalf("plugin %+v", f.Plugin)
		}
		if _, ok := f.Files["skills/s/SKILL.md"]; !ok {
			t.Fatalf("files %v", f.Files)
		}
	})
	t.Run("agents marketplace local entry", func(t *testing.T) {
		files := Files{
			".agents/plugins/marketplace.json": []byte(`{"plugins":[{"name":"aplug","description":"Agents plug","version":"1","source":{"source":"local","path":"./plug"}}]}`),
			"plug/skills/s/SKILL.md":           skillMD("s", "S skill"),
			"plug/mcp.json":                    []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{"srv":{"type":"streamable-http","url":"https://example.com/mcp"}}}`),
		}
		f := one(t, "", files)
		if f.Format != "agent-plugins" || len(f.Skills) != 1 || len(f.Servers) != 1 {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
	t.Run("other sources and entries with a manifest are left out", func(t *testing.T) {
		files := Files{
			".claude-plugin/marketplace.json": []byte(`{"plugins":[
				{"name":"gitplug","source":{"source":"git-subdir","url":"https://github.com/x/y","path":"plug"}},
				{"name":"urlplug","source":"https://example.com/plug.zip"},
				{"name":"hasmanifest","source":"./plug2"},
				{"name":"gone","source":"./missing"}]}`),
			"plug/skills/s/SKILL.md":           skillMD("s", "S skill"),
			"plug2/.claude-plugin/plugin.json": []byte(`{"name":"realplug"}`),
		}
		found := mustFind(t, "", files)
		if len(found) != 1 || found[0].Name != "realplug" {
			t.Fatalf("found %+v", found)
		}
	})
	t.Run("marketplace and manifest plugins together", func(t *testing.T) {
		files := Files{
			".claude-plugin/marketplace.json":  []byte(`{"plugins":[{"name":"mplug","source":"./plug"}]}`),
			"plug/skills/s/SKILL.md":           skillMD("s", "S skill"),
			"other/.claude-plugin/plugin.json": []byte(`{"name":"aplug"}`),
		}
		found := mustFind(t, "", files)
		if len(found) != 2 || found[0].Name != "aplug" || found[1].Name != "mplug" {
			t.Fatalf("found %+v", found)
		}
	})
}

func TestSkillsOnly(t *testing.T) {
	t.Run("all skills at any depth, name from the argument", func(t *testing.T) {
		f := one(t, "My Archive!", Files{
			"deep/a/SKILL.md": skillMD("a", "A skill"),
			"b/SKILL.md":      skillMD("b", "B skill"),
			"b/notes.txt":     []byte("notes"),
		})
		if f.Format != "skills" || f.Name != "my-archive" || f.Title != "my-archive" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
		if got := skillNames(f.Plugin); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("skills %v", got)
		}
		if _, ok := f.Files["b/notes.txt"]; !ok {
			t.Fatalf("files %v", f.Files)
		}
	})
	t.Run("one skill gives the name", func(t *testing.T) {
		f := one(t, "whatever", Files{"deep/only/SKILL.md": skillMD("only", "Only skill")})
		if f.Name != "only" {
			t.Fatalf("name %q", f.Name)
		}
	})
	t.Run("a single SKILL.md through Unzip and Find", func(t *testing.T) {
		files, err := Unzip("SKILL.md", skillMD("solo", "Solo skill"))
		if err != nil {
			t.Fatal(err)
		}
		f := one(t, "SKILL.md", files)
		if f.Name != "solo" || f.Format != "skills" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
}

func TestSkillAndAgentRules(t *testing.T) {
	skill := func(body []byte) Plugin {
		return one(t, "", claudeFiles(`{"name":"p"}`, Files{"skills/x/SKILL.md": body})).Plugin
	}
	t.Run("missing name is the folder", func(t *testing.T) {
		p := skill([]byte("---\ndescription: \"No name skill\"\n---\nBody.\n"))
		if len(p.Skills) != 1 || p.Skills[0].Name != "x" {
			t.Fatalf("skills %+v skipped %+v", p.Skills, p.Skipped)
		}
	})
	t.Run("missing name at the root is skill", func(t *testing.T) {
		p := one(t, "", claudeFiles(`{"name":"p"}`, Files{
			"SKILL.md": []byte("---\ndescription: \"Root one\"\n---\nBody.\n"),
		})).Plugin
		if len(p.Skills) != 1 || p.Skills[0].Name != "skill" {
			t.Fatalf("skills %+v", p.Skills)
		}
	})
	for name, body := range map[string][]byte{
		"no description":        []byte("---\nname: x\ndescription: \"\"\n---\nBody.\n"),
		"uppercase name":        skillMD("BadName", "A skill"),
		"space in name":         skillMD("has space", "A skill"),
		"no front matter":       []byte("Just text.\n"),
		"unclosed front matter": []byte("---\nname: x\ndescription: \"A skill\"\nBody.\n"),
		"bad yaml":              []byte("---\nname: [unclosed\ndescription: \"A skill\"\n---\nBody.\n"),
		"description too long":  skillMD("x", strings.Repeat("d", 1025)),
	} {
		t.Run("skill invalid: "+name, func(t *testing.T) {
			p := skill(body)
			if len(p.Skills) != 0 || !hasSkipped(p, "skill", "invalid") {
				t.Fatalf("plugin %+v", p)
			}
		})
	}
	t.Run("the first of two skills with one name stays", func(t *testing.T) {
		p := one(t, "", claudeFiles(`{"name":"p"}`, Files{
			"skills/a/SKILL.md": skillMD("dup", "First skill"),
			"skills/b/SKILL.md": skillMD("dup", "Second skill"),
		})).Plugin
		if len(p.Skills) != 1 || p.Skills[0].Description != "First skill" || p.Skills[0].Path != "skills/a/SKILL.md" {
			t.Fatalf("skills %+v skipped %+v", p.Skills, p.Skipped)
		}
	})
	t.Run("a command may lack name and description", func(t *testing.T) {
		p := one(t, "", claudeFiles(`{"name":"p"}`, Files{
			"commands/clean_gone.md": []byte("---\nargument-hint: \"[branch]\"\n---\nClean branches.\nMore.\n"),
		})).Plugin
		if len(p.Skills) != 1 || p.Skills[0].Name != "clean_gone" || p.Skills[0].Description != "Clean branches." {
			t.Fatalf("skills %+v skipped %+v", p.Skills, p.Skipped)
		}
	})
	agent := func(body []byte) Plugin {
		return one(t, "", claudeFiles(`{"name":"p"}`, Files{"agents/a.md": body})).Plugin
	}
	t.Run("agent without a description is invalid", func(t *testing.T) {
		p := agent([]byte("---\nname: a\n---\nBody.\n"))
		if len(p.Agents) != 0 || !hasSkipped(p, "agent", "invalid") {
			t.Fatalf("plugin %+v", p)
		}
	})
	t.Run("agent without text is invalid", func(t *testing.T) {
		p := agent([]byte("---\nname: a\ndescription: \"An agent\"\n---\n"))
		if len(p.Agents) != 0 || !hasSkipped(p, "agent", "invalid") {
			t.Fatalf("plugin %+v", p)
		}
	})
	t.Run("agent without a name takes the file name", func(t *testing.T) {
		p := agent([]byte("---\ndescription: \"An agent\"\n---\nBody.\n"))
		if len(p.Agents) != 1 || p.Agents[0].Name != "a" {
			t.Fatalf("agents %+v skipped %+v", p.Agents, p.Skipped)
		}
	})
}

func serverPlugin(t *testing.T, servers string) Plugin {
	t.Helper()
	return one(t, "", claudeFiles(`{"name":"p"}`, Files{
		".mcp.json": []byte(`{"mcpServers":{` + servers + `}}`),
	})).Plugin
}

func TestServerRules(t *testing.T) {
	t.Run("types", func(t *testing.T) {
		p := serverPlugin(t, `
			"a":{"type":"streamable-http","url":"https://example.com/1"},
			"b":{"type":"http","url":"https://example.com/2"},
			"c":{"type":"sse","url":"https://example.com/3"},
			"d":{"url":"https://example.com/4"},
			"e":{"type":"stdio","command":"x"},
			"f":{"type":"http"},
			"g":{"type":"ws","url":"https://example.com/7"},
			"h":{"type":"grpc","url":"https://example.com/8"}`)
		if len(p.Servers) != 4 {
			t.Fatalf("servers %+v skipped %+v", p.Servers, p.Skipped)
		}
		byName := map[string]Server{}
		for _, s := range p.Servers {
			byName[s.Name] = s
		}
		if byName["a"].SSE || byName["b"].SSE || !byName["c"].SSE || byName["d"].SSE {
			t.Fatalf("sse flags %+v", p.Servers)
		}
		count := func(why string) int {
			n := 0
			for _, s := range p.Skipped {
				if s.What == "server" && s.Why == why {
					n++
				}
			}
			return n
		}
		if count("local") != 2 || count("unsupported") != 2 {
			t.Fatalf("skipped %+v", p.Skipped)
		}
		if p.Servers[0].Headers == nil || p.Servers[0].Values == nil {
			t.Fatalf("server %+v", p.Servers[0])
		}
	})
	for urlText, want := range map[string]bool{
		"https://example.com/mcp":        true,
		"http://example.com/mcp":         false,
		"http://127.0.0.1:8080/mcp":      true,
		"http://10.1.2.3/mcp":            true,
		"http://localhost:3000/mcp":      true,
		"https://user:pass@example.com/": false,
		"https://example.com/mcp#frag":   false,
		"/relative":                      false,
		"ftp://example.com/mcp":          false,
	} {
		t.Run("url "+urlText, func(t *testing.T) {
			p := serverPlugin(t, fmt.Sprintf(`"s":{"type":"http","url":%q}`, urlText))
			if got := len(p.Servers) == 1; got != want {
				t.Fatalf("url %s servers %+v skipped %+v", urlText, p.Servers, p.Skipped)
			}
		})
	}
	t.Run("placeholders", func(t *testing.T) {
		p := serverPlugin(t, `"s":{"type":"http","url":"https://example.com/${MODE}/${user_config.TOKEN}","headers":{"Authorization":"Bearer ${TOKEN}","X-D":"${REGION:-eu}"}}`)
		if len(p.Servers) != 1 {
			t.Fatalf("servers %+v skipped %+v", p.Servers, p.Skipped)
		}
		s := p.Servers[0]
		if s.URL != "https://example.com/${MODE}/${TOKEN}" || s.Headers["Authorization"] != "Bearer ${TOKEN}" ||
			s.Headers["X-D"] != "${REGION}" {
			t.Fatalf("server %+v", s)
		}
		if !reflect.DeepEqual(s.Values, []string{"MODE", "REGION", "TOKEN"}) {
			t.Fatalf("values %v", s.Values)
		}
		byKey := map[string]Value{}
		for _, v := range p.Values {
			byKey[v.Key] = v
		}
		if byKey["REGION"].Default != "eu" || !byKey["TOKEN"].Secret || !byKey["TOKEN"].Required ||
			byKey["TOKEN"].Title != "TOKEN" {
			t.Fatalf("values %+v", p.Values)
		}
	})
	t.Run("root placeholders are unsupported", func(t *testing.T) {
		for _, ph := range []string{"${CLAUDE_PLUGIN_ROOT}", "${PLUGIN_ROOT}", "${PLUGIN_DATA}"} {
			p := serverPlugin(t, fmt.Sprintf(`"s":{"type":"http","url":"https://example.com/mcp","headers":{"X-R":%q}}`, ph+"/x"))
			if len(p.Servers) != 0 || !hasSkipped(p, "server", "unsupported") {
				t.Fatalf("%s: plugin %+v", ph, p)
			}
		}
	})
	t.Run("a placeholder in the host needs a declaration or a default", func(t *testing.T) {
		p := serverPlugin(t, `"s":{"type":"http","url":"https://${HOST}/mcp"}`)
		if len(p.Servers) != 0 || !hasSkipped(p, "server", "invalid") {
			t.Fatalf("servers %+v skipped %+v", p.Servers, p.Skipped)
		}
		p = serverPlugin(t, `"s":{"type":"http","url":"https://${HOST:-api.example.com}/mcp"}`)
		if len(p.Servers) != 1 || p.Values[0].Default != "api.example.com" {
			t.Fatalf("servers %+v values %+v skipped %+v", p.Servers, p.Values, p.Skipped)
		}
		p = serverPlugin(t, `"s":{"type":"http","url":"http://127.0.0.1:${PORT:-8080}/mcp"}`)
		if len(p.Servers) != 1 {
			t.Fatalf("servers %+v skipped %+v", p.Servers, p.Skipped)
		}
	})
	t.Run("a declared host placeholder is kept", func(t *testing.T) {
		f := one(t, "", claudeFiles(`{"name":"p","userConfig":{"HOST":{"type":"string","title":"Host","default":"api.example.com"}}}`, Files{
			".mcp.json": []byte(`{"s":{"type":"http","url":"https://${user_config.HOST}/mcp"}}`),
		}))
		if len(f.Servers) != 1 || len(f.Values) != 1 || f.Values[0].Default != "api.example.com" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
	t.Run("values of skipped servers drop", func(t *testing.T) {
		f := one(t, "", claudeFiles(`{"name":"p","userConfig":{"USED":{"type":"string","title":"Used","default":"u"},"ONLYLOCAL":{"type":"string","title":"L","default":"l"}}}`, Files{
			".mcp.json": []byte(`{"mcpServers":{"r":{"type":"http","url":"https://example.com/${user_config.USED}"},"l":{"type":"stdio","command":"x","headers":{"X":"${user_config.ONLYLOCAL}"}}}}`),
		}))
		if len(f.Servers) != 1 || len(f.Values) != 1 || f.Values[0].Key != "USED" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
	t.Run("a server that is not an object is invalid", func(t *testing.T) {
		p := serverPlugin(t, `"s":"nope"`)
		if len(p.Servers) != 0 || !hasSkipped(p, "server", "invalid") {
			t.Fatalf("plugin %+v", p)
		}
	})
	t.Run("extra fields are fine outside agent-plugins", func(t *testing.T) {
		p := serverPlugin(t, `"s":{"type":"http","url":"https://example.com/mcp","oauth":{"client_id":"x"},"command":"ignored"}`)
		if len(p.Servers) != 1 {
			t.Fatalf("servers %+v skipped %+v", p.Servers, p.Skipped)
		}
	})
}

func appPlugin(t *testing.T, app string) Plugin {
	t.Helper()
	manifest := `{"name":"p","extensions":{"io.github.mariojames.nuevos":` + app + `}}`
	return one(t, "", claudeFiles(manifest, nil)).Plugin
}

func hasSkippedName(p Plugin, what, name, why string) bool {
	for _, s := range p.Skipped {
		if s.What == what && s.Name == name && s.Why == why {
			return true
		}
	}
	return false
}

func TestApp(t *testing.T) {
	t.Run("a valid app", func(t *testing.T) {
		p := appPlugin(t, `{"app":{"url":"https://app.example.com/","icon":"AppWindow","area":"settings"}}`)
		if p.App == nil || p.App.Area != "settings" || p.App.Icon != "AppWindow" {
			t.Fatalf("app %+v skipped %+v", p.App, p.Skipped)
		}
	})
	t.Run("defaults", func(t *testing.T) {
		p := appPlugin(t, `{"app":{"url":"https://app.example.com/"}}`)
		if p.App == nil || p.App.Area != "app" {
			t.Fatalf("app %+v", p.App)
		}
	})
	for name, app := range map[string]string{
		"http public":       `{"app":{"url":"http://app.example.com/"}}`,
		"userinfo":          `{"app":{"url":"https://user@example.com/"}}`,
		"fragment":          `{"app":{"url":"https://app.example.com/#x"}}`,
		"bad icon":          `{"app":{"url":"https://app.example.com/","icon":"appWindow"}}`,
		"bad area":          `{"app":{"url":"https://app.example.com/","area":"elsewhere"}}`,
		"missing url":       `{"app":{}}`,
		"app not an object": `{"app":"yes"}`,
	} {
		t.Run("invalid: "+name, func(t *testing.T) {
			p := appPlugin(t, app)
			if p.App != nil || !hasSkipped(p, "app", "invalid") {
				t.Fatalf("plugin %+v", p)
			}
		})
	}
	t.Run("an app in an agent-plugins manifest", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json": apPlugin("1.1.0", `,"extensions":{"io.github.mariojames.nuevos":{"app":{"url":"https://app.example.com/"}}}`),
		})
		if f.App == nil {
			t.Fatalf("plugin %+v", f.Plugin)
		}
	})
}

func TestPluginPermissions(t *testing.T) {
	t.Run("valid permissions with and without an app", func(t *testing.T) {
		p := appPlugin(t, `{"permissions":{"knowledge:read":"own","knowledge:write":"all"},"app":{"url":"https://app.example.com/"}}`)
		if p.Permissions["knowledge:read"] != server.Own || p.Permissions["knowledge:write"] != server.All ||
			len(p.Permissions) != 2 || p.App == nil || hasSkipped(p, "permissions", "invalid") {
			t.Fatalf("plugin %+v skipped %+v", p, p.Skipped)
		}
		p = appPlugin(t, `{"permissions":{"knowledge:read":"all"}}`)
		if p.Permissions["knowledge:read"] != server.All || p.App != nil {
			t.Fatalf("plugin %+v skipped %+v", p, p.Skipped)
		}
		p = appPlugin(t, `{"permissions":{}}`)
		if len(p.Permissions) != 0 || hasSkipped(p, "permissions", "invalid") {
			t.Fatalf("empty permissions: plugin %+v skipped %+v", p, p.Skipped)
		}
	})
	for name, perms := range map[string]string{
		"wildcard":            `"permissions":{"*:read":"all"}`,
		"manage":              `"permissions":{"knowledge:manage":"all"}`,
		"other verb":          `"permissions":{"knowledge:delete":"all"}`,
		"access":              `"permissions":{"access:read":"all"}`,
		"plugins":             `"permissions":{"plugins:read":"all"}`,
		"system":              `"permissions":{"system:read":"all"}`,
		"bad permission name": `"permissions":{"9bad:read":"all"}`,
		"range none":          `"permissions":{"knowledge:read":"none"}`,
		"range bogus":         `"permissions":{"knowledge:read":"plenty"}`,
		"not an object":       `"permissions":"knowledge:read"`,
		"a list":              `"permissions":["knowledge:read"]`,
		"value not a string":  `"permissions":{"knowledge:read":1}`,
	} {
		t.Run("invalid: "+name, func(t *testing.T) {
			p := appPlugin(t, `{`+perms+`,"app":{"url":"https://app.example.com/"}}`)
			if len(p.Permissions) != 0 || p.App == nil ||
				!hasSkippedName(p, "permissions", "permissions", "invalid") {
				t.Fatalf("plugin %+v skipped %+v", p, p.Skipped)
			}
		})
	}
	t.Run("app.permissions is not read and the page stays", func(t *testing.T) {
		p := appPlugin(t, `{"app":{"url":"https://app.example.com/","permissions":{"knowledge:read":"own"}}}`)
		if p.App == nil || len(p.Permissions) != 0 ||
			!hasSkippedName(p, "permissions", "app.permissions", "invalid") {
			t.Fatalf("plugin %+v skipped %+v", p, p.Skipped)
		}
		p = appPlugin(t, `{"permissions":{"knowledge:write":"all"},"app":{"url":"https://app.example.com/","permissions":{"knowledge:read":"own"}}}`)
		if p.App == nil || len(p.Permissions) != 1 || p.Permissions["knowledge:write"] != server.All ||
			!hasSkippedName(p, "permissions", "app.permissions", "invalid") ||
			hasSkippedName(p, "permissions", "permissions", "invalid") {
			t.Fatalf("plugin %+v skipped %+v", p, p.Skipped)
		}
	})
	t.Run("in an agent-plugins manifest", func(t *testing.T) {
		f := one(t, "", Files{
			"plugin.json": apPlugin("1.1.0", `,"extensions":{"io.github.mariojames.nuevos":{"permissions":{"knowledge:read":"all"}}}`),
		})
		if f.Permissions["knowledge:read"] != server.All {
			t.Fatalf("plugin %+v skipped %+v", f.Plugin, f.Skipped)
		}
	})
	t.Run("in a codex manifest", func(t *testing.T) {
		f := one(t, "", Files{
			".codex-plugin/plugin.json": []byte(`{"name":"p","extensions":{"io.github.mariojames.nuevos":{"permissions":{"knowledge:write":"own"}}}}`),
		})
		if f.Permissions["knowledge:write"] != server.Own {
			t.Fatalf("plugin %+v skipped %+v", f.Plugin, f.Skipped)
		}
	})
}

func TestServerToken(t *testing.T) {
	ext := `"extensions":{"io.github.mariojames.nuevos":{"token":true}}`
	f := one(t, "", Files{
		"plugin.json": apPlugin("1.1.0", ""),
		"mcp.json":    []byte(`{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json","mcpServers":{"r":{"type":"streamable-http","url":"https://example.com/mcp",` + ext + `}}}`),
	})
	if len(f.Servers) != 1 || !f.Servers[0].Token {
		t.Fatalf("servers %+v skipped %+v", f.Servers, f.Skipped)
	}
	// The server lists of the other formats carry it too.
	p := one(t, "", claudeFiles(`{"name":"p"}`, Files{
		".mcp.json": []byte(`{"s":{"type":"http","url":"https://example.com/mcp",` + ext + `}}`),
	})).Plugin
	if len(p.Servers) != 1 || !p.Servers[0].Token {
		t.Fatalf("servers %+v skipped %+v", p.Servers, p.Skipped)
	}
	// Without it, and with token false, the server does not ask for a token.
	for _, body := range []string{
		`{"s":{"type":"http","url":"https://example.com/mcp"}}`,
		`{"s":{"type":"http","url":"https://example.com/mcp","extensions":{"io.github.mariojames.nuevos":{"token":false}}}}`,
		`{"s":{"type":"http","url":"https://example.com/mcp","extensions":{"com.example":{"token":true}}}}`,
	} {
		p := one(t, "", claudeFiles(`{"name":"p"}`, Files{".mcp.json": []byte(body)})).Plugin
		if len(p.Servers) != 1 || p.Servers[0].Token {
			t.Fatalf("body %s servers %+v skipped %+v", body, p.Servers, p.Skipped)
		}
	}
	// A token that is not a boolean makes the server invalid.
	for _, token := range []string{`"yes"`, `1`, `null`, `[]`} {
		p := one(t, "", claudeFiles(`{"name":"p"}`, Files{
			".mcp.json": []byte(`{"s":{"type":"http","url":"https://example.com/mcp","extensions":{"io.github.mariojames.nuevos":{"token":` + token + `}}}}`),
		})).Plugin
		if len(p.Servers) != 0 || !hasSkippedName(p, "server", "s", "invalid") {
			t.Fatalf("token %s servers %+v skipped %+v", token, p.Servers, p.Skipped)
		}
	}
}

func TestHooksAndOther(t *testing.T) {
	t.Run("claude hooks folder, lsp and output styles", func(t *testing.T) {
		p := one(t, "", claudeFiles(
			`{"name":"p","lspServers":{"gopls":{"command":"gopls"}},"outputStyles":{"fancy":{}}}`,
			Files{"hooks/hooks.json": []byte(`{}`)})).Plugin
		want := []Skipped{
			{What: "hooks", Name: "hooks", Why: "unsupported"},
			{What: "other", Name: "gopls", Why: "unsupported"},
			{What: "other", Name: "fancy", Why: "unsupported"},
		}
		for _, w := range want {
			found := false
			for _, s := range p.Skipped {
				if s == w {
					found = true
				}
			}
			if !found {
				t.Fatalf("skipped %+v lacks %+v", p.Skipped, w)
			}
		}
	})
	t.Run("hooks.json at the root", func(t *testing.T) {
		p := one(t, "", Files{
			"plugin.json":  apPlugin("1.1.0", ""),
			"hooks.json":   []byte(`{}`),
			"hooks/run.sh": []byte("x"),
		}).Plugin
		n := 0
		for _, s := range p.Skipped {
			if s.What == "hooks" {
				n++
			}
		}
		if n != 2 {
			t.Fatalf("skipped %+v", p.Skipped)
		}
	})
	t.Run("a hooks field without files", func(t *testing.T) {
		p := one(t, "", Files{
			".codex-plugin/plugin.json": []byte(`{"name":"p","hooks":{}}`),
		}).Plugin
		if !hasSkipped(p, "hooks", "unsupported") {
			t.Fatalf("skipped %+v", p.Skipped)
		}
	})
}

func TestService(t *testing.T) {
	t.Run("a generated ordinary plugin", func(t *testing.T) {
		f, err := Service("my-svc", "My Service", "https://example.com/mcp/${TOKEN}")
		if err != nil {
			t.Fatal(err)
		}
		if f.Format != "agent-plugins" || f.Name != "my-svc" || f.Title != "My Service" {
			t.Fatalf("plugin %+v", f.Plugin)
		}
		if len(f.Servers) != 1 || f.Servers[0].Name != "my-svc" ||
			f.Servers[0].URL != "https://example.com/mcp/${TOKEN}" {
			t.Fatalf("servers %+v", f.Servers)
		}
		if len(f.Values) != 1 || f.Values[0].Key != "TOKEN" || !f.Values[0].Secret || !f.Values[0].Required {
			t.Fatalf("values %+v", f.Values)
		}
		for _, path := range []string{"plugin.json", "mcp.json"} {
			if _, ok := f.Files[path]; !ok {
				t.Fatalf("files %v", f.Files)
			}
		}
		again := one(t, "", f.Files)
		if again.Name != "my-svc" || len(again.Servers) != 1 {
			t.Fatalf("reread %+v", again.Plugin)
		}
	})
	t.Run("no title takes the name", func(t *testing.T) {
		f, err := Service("svc", "", "http://127.0.0.1:8080/mcp")
		if err != nil {
			t.Fatal(err)
		}
		if f.Title != "svc" {
			t.Fatalf("title %q", f.Title)
		}
	})
	for name, args := range map[string][3]string{
		"bad name":         {"Bad Name", "T", "https://example.com/mcp"},
		"http public":      {"svc", "T", "http://example.com/mcp"},
		"userinfo":         {"svc", "T", "https://user@example.com/mcp"},
		"empty url":        {"svc", "T", ""},
		"root placeholder": {"svc", "T", "https://example.com/${PLUGIN_ROOT}/mcp"},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			_, err := Service(args[0], args[1], args[2])
			assertCode(t, err, 400, "bad_plugin")
		})
	}
}

func TestInstructions(t *testing.T) {
	data := []byte("---\nname: x\ndescription: \"X\"\n---\nRun ${CLAUDE_PLUGIN_ROOT}/bin/tool and ${PLUGIN_ROOT}/data.\nKeep ${PLUGIN_DATA}/state.\n")
	want := "Run /plugins/myplug/bin/tool and /plugins/myplug/data.\nKeep ${PLUGIN_DATA}/state."
	if got := Instructions("myplug", data); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	got := Instructions("myplug", []byte("No front matter ${PLUGIN_ROOT}/x\n"))
	if got != "No front matter /plugins/myplug/x" {
		t.Fatalf("got %q", got)
	}
	got = Instructions("myplug", []byte("---\r\nname: x\r\n---\r\nBody\r\n"))
	if got != "Body" {
		t.Fatalf("got %q", got)
	}
}

func TestFetchAddresses(t *testing.T) {
	for _, address := range []string{
		"http://example.com/pkg.zip",
		"https://user@example.com/pkg.zip",
		"https://github.com/onlyowner",
		"https://github.com/owner/repo/releases",
		"https://github.com/owner/repo/blob/main/readme.md",
		"ftp://example.com/pkg.zip",
		"not a url",
		"https://",
	} {
		t.Run("bad address "+address, func(t *testing.T) {
			_, err := Fetch(context.Background(), nil, address)
			assertCode(t, err, 400, "bad_address")
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		allow := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
		_, err := Fetch(context.Background(), allow, "https://127.0.0.1:59999/pkg.zip")
		assertCode(t, err, 400, "download_failed")
	})
}

func TestParseGitHub(t *testing.T) {
	cases := []struct {
		address string
		code    string
		folder  string
		file    string
	}{
		{"https://github.com/Owner/Repo", "https://codeload.github.com/Owner/Repo/zip/HEAD", "", ""},
		{"https://github.com/Owner/Repo.git", "https://codeload.github.com/Owner/Repo/zip/HEAD", "", ""},
		{"https://github.com/o/r/tree/v1.2/plugins/foo", "https://codeload.github.com/o/r/zip/v1.2", "plugins/foo", ""},
		{"https://github.com/o/r/blob/main/skills/x/SKILL.md", "https://codeload.github.com/o/r/zip/main", "", "skills/x/SKILL.md"},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.address)
		target, github, err := parseGitHub(u)
		if err != nil || !github {
			t.Fatalf("%s: github=%v err=%v", c.address, github, err)
		}
		if target.codeload != c.code || target.folder != c.folder || target.file != c.file {
			t.Fatalf("%s: %+v", c.address, target)
		}
	}
	t.Run("a folder keeps only its files, relative", func(t *testing.T) {
		files := Files{
			"plug/a.txt":      []byte("a"),
			"plug/s/SKILL.md": skillMD("s", "S skill"),
			"other.txt":       []byte("o"),
		}
		got := keepGitHubPart(files, &githubTarget{folder: "plug"})
		if len(got) != 2 {
			t.Fatalf("files %v", got)
		}
		got = keepGitHubPart(files, &githubTarget{file: "plug/s/SKILL.md"})
		if len(got) != 1 {
			t.Fatalf("files %v", got)
		}
		if _, ok := got["SKILL.md"]; !ok {
			t.Fatalf("files %v", got)
		}
	})
}

// realFolderFiles reads a folder without following symbolic links.
func realFolderFiles(dir string) (Files, error) {
	files := Files{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if ignoredPath(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	return files, err
}

func TestRealFolders(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	roots := []struct {
		path   string
		format string
	}{
		{filepath.Join(home, ".codex/.tmp/plugins/plugins"), "codex"},
		{filepath.Join(home, ".claude/plugins/marketplaces/claude-plugins-official/plugins"), "claude"},
		{filepath.Join(home, ".claude/plugins/marketplaces/claude-plugins-official/external_plugins"), "claude"},
	}
	existing := 0
	for _, root := range roots {
		entries, err := os.ReadDir(root.path)
		if err != nil {
			continue
		}
		existing++
		stats := map[string]int{}
		skippedBy := map[string]int{}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			stats["folders"]++
			files, err := realFolderFiles(filepath.Join(root.path, entry.Name()))
			if err != nil {
				t.Fatalf("%s: %v", entry.Name(), err)
			}
			found, err := Find(entry.Name(), files)
			if err != nil {
				se, ok := err.(*server.Error)
				if !ok {
					t.Fatalf("%s: error %T %v", entry.Name(), err, err)
				}
				stats[se.Detail.Code]++
				t.Logf("%s/%s: %s: %s", root.format, entry.Name(), se.Detail.Code, se.Detail.Message)
				if se.Detail.Code == "too_large" {
					var total int64
					for _, data := range files {
						total += int64(len(data))
					}
					if len(files) <= maxPluginFiles && total <= maxPluginBytes {
						t.Errorf("%s: too_large is not justified by %d files and %d bytes", entry.Name(), len(files), total)
					}
				} else if se.Detail.Code != "bad_plugin" {
					t.Errorf("%s: unexpected error code %s", entry.Name(), se.Detail.Code)
				}
				continue
			}
			stats["ok"]++
			if len(found) != 1 {
				t.Errorf("%s: found %d plugins, want 1", entry.Name(), len(found))
				continue
			}
			if found[0].Format != root.format {
				t.Logf("%s/%s: format %s", root.format, entry.Name(), found[0].Format)
			}
			for _, s := range found[0].Skipped {
				skippedBy[s.What+"/"+s.Why]++
			}
		}
		keys := make([]string, 0, len(skippedBy))
		for k := range skippedBy {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, skippedBy[k]))
		}
		t.Logf("root %s (%s): folders=%d ok=%d bad_plugin=%d too_large=%d skipped[%s]",
			root.path, root.format, stats["folders"], stats["ok"], stats["bad_plugin"], stats["too_large"], strings.Join(parts, " "))
		if stats["folders"] == 0 {
			t.Errorf("%s: no folders found", root.path)
		}
	}
	if existing == 0 {
		t.Skip("no real plugin folders on this machine")
	}
}
