package installed

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/MarioJames/nuevos/modules/plugins/internal/pack"
)

const (
	maxPluginFiles = 500
	maxPluginBytes = 10 << 20
)

var ignoredNames = map[string]bool{".git": true, "node_modules": true, "__MACOSX": true, ".DS_Store": true}

// Company reads the plugins in dir. Each must be named in allow, with the
// workspaces that may use it, or "*" for all.
func (s *Service) Company(dir string, allow map[string][]string) error {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("plugins folder: %w", err)
	}
	type item struct {
		folder string
		found  pack.Found
	}
	items := []item{}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() || ignoredNames[e.Name()] {
			continue
		}
		folder := filepath.Join(dir, e.Name())
		files, err := readFolder(folder)
		if err != nil {
			return fmt.Errorf("plugin folder %q: %w", folder, err)
		}
		found, err := pack.Find(e.Name(), files)
		if err != nil {
			return fmt.Errorf("plugin folder %q: %w", folder, err)
		}
		if len(found) != 1 {
			return fmt.Errorf("plugin folder %q: expected exactly one plugin, found %d", folder, len(found))
		}
		items = append(items, item{folder: folder, found: found[0]})
	}
	folders := map[string]string{}
	for _, it := range items {
		name := it.found.Plugin.Name
		if prev, ok := folders[name]; ok {
			return fmt.Errorf("plugin folder %q: plugin %q is already in folder %q", it.folder, name, prev)
		}
		folders[name] = it.folder
	}
	for name := range allow {
		if _, ok := folders[name]; !ok {
			return fmt.Errorf("plugins folder %q: allow names plugin %q, but no folder has it", dir, name)
		}
	}
	for _, it := range items {
		name := it.found.Plugin.Name
		list, ok := allow[name]
		if !ok {
			return fmt.Errorf("plugin folder %q: plugin %q is not named in allow", it.folder, name)
		}
		if slices.Contains(list, "*") && len(list) != 1 {
			return fmt.Errorf("plugin folder %q: \"*\" must be the only entry of the allow list of plugin %q", it.folder, name)
		}
	}
	s.company = make([]pack.Found, 0, len(items))
	for _, it := range items {
		s.company = append(s.company, it.found)
	}
	sort.SliceStable(s.company, func(i, j int) bool { return s.company[i].Plugin.Name < s.company[j].Plugin.Name })
	s.allow = make(map[string][]string, len(allow))
	for name, list := range allow {
		s.allow[name] = slices.Clone(list)
	}
	return nil
}

func readFolder(folder string) (pack.Files, error) {
	files := pack.Files{}
	count := 0
	total := 0
	err := filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == folder {
			return nil
		}
		if ignoredNames[d.Name()] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(folder, p)
		if err != nil {
			return err
		}
		count++
		if count > maxPluginFiles {
			return fmt.Errorf("it has more than %d files", maxPluginFiles)
		}
		remaining := maxPluginBytes - total
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, int64(remaining)+1))
		closeErr := f.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if len(data) > remaining {
			return fmt.Errorf("its files are larger than 10 MB")
		}
		total += len(data)
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func (s *Service) companyAllowedByName(tenant, name string) (pack.Found, bool) {
	for _, f := range s.company {
		if f.Plugin.Name == name && s.companyAllowed(f, tenant) {
			return f, true
		}
	}
	return pack.Found{}, false
}

func (s *Service) companyByName(name string) (pack.Found, bool) {
	for _, f := range s.company {
		if f.Plugin.Name == name {
			return f, true
		}
	}
	return pack.Found{}, false
}

func (s *Service) companyAllowed(f pack.Found, tenant string) bool {
	for _, workspace := range s.allow[f.Plugin.Name] {
		if workspace == "*" || workspace == tenant {
			return true
		}
	}
	return false
}
