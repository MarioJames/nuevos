package pack

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/MarioJames/nuevos/server"
)

const (
	maxPackageBytes = 20 << 20 // upload or download, as it arrives
	maxArchiveBytes = 20 << 20 // uncompressed files of an archive together
	maxPluginBytes  = 10 << 20
	maxPluginFiles  = 500
	maxPlugins      = 50
	maxArchiveFiles = 25000
)

func tooLarge(message string) *server.Error { return server.Fail(413, "too_large", message) }

func badPlugin(message string) *server.Error { return server.Fail(400, "bad_plugin", message) }

// refused names the plugin and says why it cannot be read.
func refused(label, format string, args ...any) *server.Error {
	if label == "" {
		label = "the package"
	}
	return badPlugin(fmt.Sprintf("plugin %q is refused: %s", label, fmt.Sprintf(format, args...)))
}

// cleanArchivePath turns a path from an archive or a manifest into a path
// below the package root. Empty and "." parts drop out.
func cleanArchivePath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("the path %q contains a NUL character", raw)
	}
	p := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(p, "/") || len(p) >= 2 && p[1] == ':' && (p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z') {
		return "", fmt.Errorf("the path %q is absolute", raw)
	}
	var parts []string
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("the path %q contains ..", raw)
		default:
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "/"), nil
}

func ignoredPath(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == "__MACOSX" || part == ".git" || part == "node_modules" || part == ".DS_Store" {
			return true
		}
	}
	return false
}

func looksLikeZip(data []byte) bool {
	return bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("PK\x05\x06")) ||
		bytes.HasPrefix(data, []byte("PK\x07\x08"))
}

// Unzip reads an archive, or a single SKILL.md, with limits on number and size.
func Unzip(name string, data []byte) (Files, error) {
	if len(data) > maxPackageBytes {
		return nil, tooLarge("the file is larger than 20 MB")
	}
	if looksLikeZip(data) || strings.HasSuffix(strings.ToLower(name), ".zip") {
		return unzipZip(data)
	}
	// A single SKILL.md: the name says so, or the text begins with front matter.
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if base == "SKILL.md" || bytes.HasPrefix(bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), []byte("---")) {
		return Files{"SKILL.md": data}, nil
	}
	return nil, badPlugin("the file must be a .zip archive or a SKILL.md file")
}

func unzipZip(data []byte) (Files, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, badPlugin(fmt.Sprintf("the file is not a valid zip archive: %v", err))
	}
	files := Files{}
	var total int64
	for _, f := range zr.File {
		p, err := cleanArchivePath(f.Name)
		if err != nil {
			return nil, badPlugin(err.Error())
		}
		if p == "" || ignoredPath(p) {
			continue
		}
		if strings.HasSuffix(f.Name, "/") || f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue // repositories have them, and a plugin can do without
		}
		if len(files) >= maxArchiveFiles {
			return nil, tooLarge("the archive holds too many files")
		}
		if _, dup := files[p]; dup {
			return nil, badPlugin(fmt.Sprintf("the path %q appears more than once in the archive", p))
		}
		rc, err := f.Open()
		if err != nil {
			return nil, badPlugin(fmt.Sprintf("could not read %q in the archive: %v", p, err))
		}
		content, err := io.ReadAll(io.LimitReader(rc, maxArchiveBytes+1))
		rc.Close()
		if err != nil {
			return nil, badPlugin(fmt.Sprintf("could not read %q in the archive: %v", p, err))
		}
		total += int64(len(content))
		if total > maxArchiveBytes {
			return nil, tooLarge("the files in the archive are larger than 20 MB together")
		}
		files[p] = content
	}
	return stripOneRoot(files), nil
}

// stripOneRoot removes the one folder that wraps a whole archive, as GitHub
// and many zip tools add around everything.
func stripOneRoot(files Files) Files {
	root, found := "", false
	for p := range files {
		head, rest, ok := strings.Cut(p, "/")
		if !ok || rest == "" {
			return files
		}
		if !found {
			root, found = head, true
		} else if head != root {
			return files
		}
	}
	if !found {
		return files
	}
	out := make(Files, len(files))
	for p, data := range files {
		out[strings.TrimPrefix(p, root+"/")] = data
	}
	return out
}
