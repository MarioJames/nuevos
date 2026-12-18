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
	mods, err := found(nil)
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
			if err := pack("out", c.only, "", "", true); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatal(err)
			}
		})
	}
}

func put(t *testing.T, file, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExtraModules(t *testing.T) {
	t.Chdir(t.TempDir())
	root := filepath.Join(t.TempDir(), "acme")
	hello := filepath.Join(root, "modules", "hello")
	put(t, filepath.Join(root, "go.mod"), "module example.com/acme\n\ngo 1.27\n\nrequire github.com/MarioJames/nuevos v0.0.0\nrequire github.com/MarioJames/nuevos/server v0.0.0\n")
	put(t, filepath.Join(hello, "module.json"), `{}`)
	put(t, filepath.Join(hello, "hello.go"), "package hello\n")

	mods, err := found([]string{hello})
	if err != nil {
		t.Fatal(err)
	}
	src, err := source(mods)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `"example.com/acme/modules/hello"`) || !strings.Contains(string(src), "hello.Open") {
		t.Fatalf("the generated list does not name the extra module:\n%s", src)
	}
}

func TestExtraErrors(t *testing.T) {
	base := t.TempDir()
	good := func(parent, name, body string) string {
		dir := filepath.Join(parent, name)
		put(t, filepath.Join(parent, "go.mod"), "module example.com/acme\n\ngo 1.27\n")
		put(t, filepath.Join(dir, "module.json"), body)
		put(t, filepath.Join(dir, name+".go"), "package "+name+"\n")
		return dir
	}
	for name, c := range map[string]struct {
		setup func(t *testing.T) (internal map[string]string, extra []string)
		want  string
	}{
		"not a directory": {func(t *testing.T) (map[string]string, []string) {
			f := filepath.Join(base, "file")
			put(t, f, "")
			return nil, []string{f}
		}, "not a directory"},
		"no module.json": {func(t *testing.T) (map[string]string, []string) {
			d := filepath.Join(base, "nomanifest", "hello")
			put(t, filepath.Join(base, "nomanifest", "go.mod"), "module example.com/acme\n")
			put(t, filepath.Join(d, "hello.go"), "package hello\n")
			return nil, []string{d}
		}, "there is no module.json"},
		"no go file": {func(t *testing.T) (map[string]string, []string) {
			d := filepath.Join(base, "nogo", "hello")
			put(t, filepath.Join(base, "nogo", "go.mod"), "module example.com/acme\n")
			put(t, filepath.Join(d, "module.json"), `{}`)
			return nil, []string{d}
		}, "hello.go"},
		"no go.mod": {func(t *testing.T) (map[string]string, []string) {
			d := filepath.Join(base, "lonely", "hello")
			put(t, filepath.Join(d, "module.json"), `{}`)
			put(t, filepath.Join(d, "hello.go"), "package hello\n")
			return nil, []string{d}
		}, "no go.mod found"},
		"name of a module in modules": {func(t *testing.T) (map[string]string, []string) {
			return map[string]string{"hello": `{}`}, []string{good(filepath.Join(base, "clash"), "hello", `{}`)}
		}, `the name "hello" is already used`},
		"name of another extra": {func(t *testing.T) (map[string]string, []string) {
			return nil, []string{good(filepath.Join(base, "one"), "hello", `{}`), good(filepath.Join(base, "two"), "hello", `{}`)}
		}, `the name "hello" is already used`},
		"extra needs a module that is not in the build": {func(t *testing.T) (map[string]string, []string) {
			return nil, []string{good(filepath.Join(base, "needs"), "hello", `{"requires":["a"]}`)}
		}, `module "hello" needs module "a"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			internal, extra := c.setup(t)
			for m, body := range internal {
				put(t, filepath.Join("modules", m, "module.json"), body)
				put(t, filepath.Join("modules", m, m+".go"), "package "+m+"\n")
			}
			// The require check runs in pack after -modules filtering, so a
			// build directory is named to reach it; every other error comes first.
			only := ""
			if strings.Contains(c.want, "needs module") {
				only = "hello"
			}
			if err := pack("out", only, "", strings.Join(extra, ","), true); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatal(err)
			}
		})
	}

	t.Run("extra without -o", func(t *testing.T) {
		if err := pack("", "", "", "/nonexistent/hello", true); err == nil || !strings.Contains(err.Error(), "-extra needs -o") {
			t.Fatal(err)
		}
	})
}

func TestExtraReceives(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "modules/a/module.json", `{"publishes":["gone"]}`)
	put(t, "modules/a/a.go", "package a\n")
	root := filepath.Join(t.TempDir(), "acme")
	hello := filepath.Join(root, "modules", "hello")
	put(t, filepath.Join(root, "go.mod"), "module example.com/acme\n\ngo 1.27\n")
	put(t, filepath.Join(hello, "module.json"), `{"receives":["a.gone"]}`)
	put(t, filepath.Join(hello, "hello.go"), "package hello\n")
	if _, err := found([]string{hello}); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(hello, "module.json"), `{"receives":["a.gonne"]}`)
	if _, err := found([]string{hello}); err == nil || !strings.Contains(err.Error(), `no module publishes "a.gonne"`) {
		t.Fatal(err)
	}
}
