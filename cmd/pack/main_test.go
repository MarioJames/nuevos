package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListIsCurrent(t *testing.T) {
	t.Chdir("../..")
	mods, err := found()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := source(mods)
	if have, _ := os.ReadFile(list); !bytes.Equal(have, want) {
		t.Fatal("the module list is out of date: run go run ./cmd/pack")
	}
}

func TestManifests(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		only  string
		want  string
	}{
		"missing requirement":    {map[string]string{"a": `{}`, "b": `{"requires":["a"]}`}, "b", `module "b" needs module "a"`},
		"fact nobody publishes":  {map[string]string{"a": `{"publishes":["gone"]}`, "b": `{"receives":["a.gonne"]}`}, "", `no module publishes "a.gonne"`},
		"misspelt field":         {map[string]string{"a": `{"require":["b"]}`}, "", `unknown field "require"`},
		"unknown module in list": {map[string]string{"a": `{}`}, "nope", `there is no module "nope"; found: a`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for m, body := range c.files {
				_ = os.MkdirAll(filepath.Join("modules", m), 0o755)
				_ = os.WriteFile(filepath.Join("modules", m, "module.json"), []byte(body), 0o644)
				_ = os.WriteFile(filepath.Join("modules", m, m+".go"), []byte("package "+m), 0o644)
			}
			if err := pack("out", c.only, ""); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatal(err)
			}
		})
	}
}
