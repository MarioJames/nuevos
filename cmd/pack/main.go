// Command pack finds the modules under modules/ and builds the program and the
// web interface from them.
//
//	go run ./cmd/pack                                write cmd/nuevos/modules_gen.go
//	go run ./cmd/pack -o dist [-modules a,b]         build only these modules
//	                -theme colours.css               with the colours of one deployment
//	                -extra /path/to/crm,/path/to/x   add modules from outside this repository (needs -o)
//	                -devices=false                   skip the nuevos-device downloads
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/MarioJames/nuevos/module"
)

const list = "cmd/nuevos/modules_gen.go"

func main() {
	out := flag.String("o", "", "build into this directory")
	only := flag.String("modules", "", "comma-separated; all when empty")
	theme := flag.String("theme", "", "style sheet with the colours of this deployment")
	extra := flag.String("extra", "", "comma-separated directories of modules outside this repository; needs -o")
	devices := flag.Bool("devices", true, "also build the nuevos-device downloads")
	flag.Parse()
	if err := pack(*out, *only, *theme, *extra, *devices); err != nil {
		fmt.Fprintln(os.Stderr, "pack:", err)
		os.Exit(1)
	}
}

type mod struct {
	name  string
	dir   string // modules/<name>, or the absolute directory of an extra module
	imp   string // import path of the package
	root  string // root of its Go module; empty for modules of this repository
	extra bool
	module.Manifest
}

func manifest(m *mod, dir string) error {
	f := filepath.Join(dir, "module.json")
	b, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&m.Manifest); err != nil {
		return fmt.Errorf("%s: %w", f, err)
	}
	if _, err := os.Stat(filepath.Join(dir, m.name+".go")); err != nil {
		return fmt.Errorf("%s: %w", filepath.Join(dir, m.name+".go"), err)
	}
	return nil
}

// field returns the value of the first "<name> <value>" line of a go.mod.
func field(file, name string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == name {
			return f[1]
		}
	}
	return ""
}

// requires returns the module and version of every require in a go.mod.
func requires(file string) [][2]string {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var out [][2]string
	block := false
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if block {
			if len(f) > 0 && f[0] == ")" {
				block = false
			} else if len(f) >= 2 {
				out = append(out, [2]string{f[0], f[1]})
			}
		} else if len(f) >= 3 && f[0] == "require" && f[1] == "(" {
			block = true
		} else if len(f) >= 3 && f[0] == "require" {
			out = append(out, [2]string{f[1], f[2]})
		}
	}
	return out
}

// extraMod reads one module outside this repository. Its directory has the
// layout of modules/<name> and lies in a Go module of its own.
func extraMod(path string, taken map[string]string) (mod, error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return mod{}, err
	}
	m := mod{name: filepath.Base(dir), dir: dir, extra: true}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return mod{}, fmt.Errorf("extra module %s: not a directory", dir)
	}
	if where, ok := taken[m.name]; ok {
		return mod{}, fmt.Errorf("extra module %s: the name %q is already used by %s", dir, m.name, where)
	}
	if _, err := os.Stat(filepath.Join(dir, "module.json")); err != nil {
		return mod{}, fmt.Errorf("extra module %s: there is no module.json", dir)
	}
	if err := manifest(&m, dir); err != nil {
		return mod{}, err
	}
	for d := dir; ; d = filepath.Dir(d) {
		if p := field(filepath.Join(d, "go.mod"), "module"); p != "" {
			m.root, m.imp = d, p
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if m.root == "" {
		return mod{}, fmt.Errorf("extra module %s: no go.mod found in it or above it", dir)
	}
	if rel, err := filepath.Rel(m.root, dir); err != nil {
		return mod{}, err
	} else if rel != "." {
		m.imp += "/" + filepath.ToSlash(rel)
	}
	return m, nil
}

// found reads modules/<name>/module.json, then the extra directories, and
// checks that the modules fit together.
func found(extra []string) ([]mod, error) {
	files, err := filepath.Glob("modules/*/module.json")
	if err != nil {
		return nil, err
	}
	var mods []mod
	facts := map[string]bool{}
	for _, f := range module.EngineFacts {
		facts[f] = true
	}
	taken := map[string]string{}
	add := func(m mod) {
		taken[m.name] = m.dir
		for _, p := range m.Publishes {
			facts[m.name+"."+p] = true
		}
		mods = append(mods, m)
	}
	for _, f := range files {
		m := mod{name: filepath.Base(filepath.Dir(f)), dir: filepath.Dir(f), imp: "github.com/MarioJames/nuevos/modules/" + filepath.Base(filepath.Dir(f))}
		if err := manifest(&m, m.dir); err != nil {
			return nil, err
		}
		add(m)
	}
	for _, path := range extra {
		m, err := extraMod(path, taken)
		if err != nil {
			return nil, err
		}
		add(m)
	}
	for _, m := range mods {
		for _, r := range m.Receives {
			if !facts[r] {
				return nil, fmt.Errorf("%s: no module publishes %q", filepath.Join(m.dir, "module.json"), r)
			}
		}
	}
	return mods, nil
}

func source(mods []mod) ([]byte, error) {
	var b strings.Builder
	b.WriteString("// Code generated by cmd/pack from modules/*/module.json; DO NOT EDIT.\n\npackage main\n\nimport (\n\t\"github.com/MarioJames/nuevos/module\"\n")
	for _, m := range mods {
		fmt.Fprintf(&b, "\t%q\n", m.imp)
	}
	b.WriteString(")\n\nvar modules = []module.Definition{")
	for _, m := range mods {
		fmt.Fprintf(&b, "\n\t{Name: %q, Manifest: %#v, Open: %s.Open},", m.name, m.Manifest, m.name)
	}
	b.WriteString("\n}\n")
	return format.Source([]byte(b.String()))
}

func pack(out, only, theme, extra string, devices bool) error {
	var paths []string
	for _, p := range strings.Split(extra, ",") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) > 0 && out == "" {
		// The checkout never names a module from outside the repository.
		return fmt.Errorf("-extra needs -o: an extra module is only in this build, never in %s", list)
	}
	mods, err := found(paths)
	if err != nil {
		return err
	}
	if only != "" {
		all, want := names(mods), strings.Split(only, ",")
		for _, n := range want {
			if !slices.Contains(all, n) {
				return fmt.Errorf("there is no module %q; found: %s", n, strings.Join(all, ", "))
			}
		}
		mods = slices.DeleteFunc(mods, func(m mod) bool { return !slices.Contains(want, m.name) })
	}
	for _, m := range mods {
		for _, r := range m.Requires {
			if !slices.Contains(names(mods), r) {
				return fmt.Errorf("module %q needs module %q, which is not in this build", m.name, r)
			}
		}
	}
	src, err := source(mods)
	if err != nil {
		return err
	}
	if out == "" {
		return os.WriteFile(list, src, 0o644)
	}
	// The overlay replaces the list for this build only. The checkout stays as it is.
	tmp, err := os.MkdirTemp("", "pack")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	gen, overlay := filepath.Join(tmp, "list.go"), filepath.Join(tmp, "overlay.json")
	abs, _ := filepath.Abs(list)
	o, _ := json.Marshal(map[string]map[string]string{"Replace": {abs: gen}})
	if err := os.WriteFile(gen, src, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(overlay, o, 0o644); err != nil {
		return err
	}
	var dirs []string
	for _, m := range mods {
		if m.extra {
			dirs = append(dirs, m.dir)
		}
	}
	var build []string
	if len(dirs) > 0 {
		// A workspace for this build only, in the directory of the overlay:
		// this repository, its server module and the Go module of every extra
		// module. Nothing in the checkout or in the extra directories changes.
		repo, _ := filepath.Abs(".")
		var b strings.Builder
		fmt.Fprintf(&b, "go %s\n\nuse %q\nuse %q\n", field(filepath.Join(repo, "go.mod"), "go"), repo, filepath.Join(repo, "server"))
		var roots []string
		for _, m := range mods {
			if m.extra && !slices.Contains(roots, m.root) {
				roots = append(roots, m.root)
			}
		}
		for _, r := range roots {
			fmt.Fprintf(&b, "use %q\n", r)
		}
		// The module graph of an extra module names this repository (and
		// possibly another extra module) at a version; without a replace for
		// that version the go command would try to download its go.mod before
		// the use lines above apply. The replace goes in this temporary
		// go.work only, so the go.mod of an extra module stays as it is.
		local := map[string]string{
			"github.com/MarioJames/nuevos":        repo,
			"github.com/MarioJames/nuevos/server": repo + "/server",
		}
		for _, r := range roots {
			local[field(filepath.Join(r, "go.mod"), "module")] = r
		}
		var from []string
		from = append(from, filepath.Join(repo, "go.mod"))
		for _, r := range roots {
			from = append(from, filepath.Join(r, "go.mod"))
		}
		seen := map[string]bool{}
		for _, file := range from {
			for _, req := range requires(file) {
				to, ok := local[req[0]]
				key := req[0] + " " + req[1]
				if ok && !seen[key] {
					seen[key] = true
					fmt.Fprintf(&b, "replace %s %s => %q\n", req[0], req[1], to)
				}
			}
		}
		work := filepath.Join(tmp, "go.work")
		if err := os.WriteFile(work, []byte(b.String()), 0o644); err != nil {
			return err
		}
		build = append(build, "GOWORK="+work)
	}
	bin, _ := filepath.Abs(filepath.Join(out, "nuevos"))
	if err := run(build, "go", "build", "-trimpath", "-ldflags=-s -w", "-overlay", overlay, "-o", bin, "./cmd/nuevos"); err != nil {
		return err
	}
	web, _ := filepath.Abs(filepath.Join(out, "web"))
	env := []string{"NUEVOS_MODULES=" + strings.Join(names(mods), ",")}
	if len(dirs) > 0 {
		env = append(env, "NUEVOS_EXTRA="+strings.Join(dirs, ","))
	}
	if theme != "" {
		file, err := filepath.Abs(theme)
		if err == nil {
			_, err = os.Stat(file)
		}
		if err != nil {
			return err
		}
		env = append(env, "NUEVOS_THEME="+file)
	}
	if err := run(env, "node_modules/.bin/vite", "build", "ui", "--outDir", web, "--emptyOutDir", "--logLevel", "warn"); err != nil {
		return err
	}
	// After the web build: it empties its output directory.
	if devices {
		return buildDevices(web, build)
	}
	return nil
}

// buildDevices cross-compiles the device client for every supported system
// into web/downloads, for the settings page to link to. The builds run in
// parallel and each prints its size when it is done.
func buildDevices(web string, build []string) error {
	targets := [][2]string{
		{"linux", "amd64"},
		{"linux", "arm64"},
		{"darwin", "amd64"},
		{"darwin", "arm64"},
		{"windows", "amd64"},
		{"windows", "arm64"},
	}
	dir := filepath.Join(web, "downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for _, target := range targets {
		wg.Add(1)
		go func(goos, goarch string) {
			defer wg.Done()
			file := "nuevos-device-" + goos + "-" + goarch
			if goos == "windows" {
				file += ".exe"
			}
			out := filepath.Join(dir, file)
			env := append(slices.Clone(build), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
			if err := run(env, "go", "build", "-trimpath", "-ldflags=-s -w", "-o", out, "./cmd/nuevos-device"); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("nuevos-device %s/%s: %w", goos, goarch, err)
				}
				mu.Unlock()
				return
			}
			info, err := os.Stat(out)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			fmt.Printf("%s %d bytes\n", out, info.Size())
			mu.Unlock()
		}(target[0], target[1])
	}
	wg.Wait()
	return firstErr
}

func names(mods []mod) (all []string) {
	for _, m := range mods {
		all = append(all, m.name)
	}
	return all
}

func run(env []string, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Env, c.Stdout, c.Stderr = append(os.Environ(), env...), os.Stdout, os.Stderr
	return c.Run()
}
