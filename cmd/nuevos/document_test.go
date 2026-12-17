package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
)

// openapi.json is what the web interface takes its types from.
// UPDATE=1 go test ./cmd/nuevos -run TestDocument writes it.
func TestDocument(t *testing.T) {
	h, err := host.New(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for _, m := range modules {
		if err := h.Open(context.Background(), m, example(t)[m.Name]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Start(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	doc, err := h.Server.Document()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	_ = json.Indent(&b, doc, "", "  ")
	b.WriteByte('\n')
	const file = "../../openapi.json"
	if os.Getenv("UPDATE") != "" {
		if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if have, _ := os.ReadFile(file); !bytes.Equal(have, b.Bytes()) {
		t.Fatal("openapi.json is out of date")
	}
}

var inEnvironment = regexp.MustCompile(`"[A-Z][A-Z0-9_]{3,}"`)

// stockPlugin is a folder with the plugin that the example names.
func stockPlugin(t *testing.T) string {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "stock"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "stock", "plugin.json"), []byte(manifestHead+`"name":"stock"}`), 0o644))
	return dir
}

// example is nuevos.example.json. It shows every module, so it must have a
// section for each, and the program must accept it.
func example(t *testing.T) (sections map[string]json.RawMessage) {
	t.Helper()
	b, err := os.ReadFile("../../nuevos.example.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range inEnvironment.FindAllString(string(b), -1) {
		t.Setenv(strings.Trim(name, `"`), "set")
	}
	if err := json.Unmarshal(b, &sections); err != nil {
		t.Fatal(err)
	}
	for _, m := range modules {
		if sections[m.Name] == nil {
			t.Fatalf("nuevos.example.json has no section for module %q", m.Name)
		}
	}
	// The folder of the example is not on this machine.
	sections["plugins"] = bytes.Replace(sections["plugins"], []byte("/etc/nuevos/plugins"), []byte(stockPlugin(t)), 1)
	return sections
}
