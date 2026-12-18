package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func executeJSON(t *testing.T, kind string, input any) callResult {
	t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return executeCall(context.Background(), kind, b)
}

func TestTruncateOutput(t *testing.T) {
	if got := truncateOutput("short"); got != "short" {
		t.Errorf("short output changed: %q", got)
	}
	s := strings.Repeat("a", 22500) + strings.Repeat("b", 10000) + strings.Repeat("c", 7500)
	got := truncateOutput(s)
	marker := "\n[... 10000 bytes left out ...]\n"
	want := strings.Repeat("a", 22500) + marker + strings.Repeat("c", 7500)
	if got != want {
		t.Errorf("truncated output: len %d, want the first 22500 and last 7500 bytes around %q", len(got), marker)
	}
}

func TestCappedBuffer(t *testing.T) {
	var b cappedBuffer
	b.Write([]byte(strings.Repeat("a", 40000)))
	got := b.String()
	if !strings.HasPrefix(got, strings.Repeat("a", 22500)) || !strings.Contains(got, "[... 10000 bytes left out ...]") {
		t.Errorf("capped output head/marker wrong, len %d", len(got))
	}
}

func TestNumberLines(t *testing.T) {
	got := numberLines([]string{"one", "two"}, 1)
	if want := "     1\tone\n     2\ttwo\n"; got != want {
		t.Errorf("numberLines = %q, want %q", got, want)
	}
	got = numberLines([]string{"x", "y"}, 9)
	if want := "     9\tx\n    10\ty\n"; got != want {
		t.Errorf("numberLines at 9 = %q, want right-aligned %q", got, want)
	}
	if got := numberLines(nil, 5); got != "" {
		t.Errorf("numberLines of nothing = %q, want empty", got)
	}
}

func TestResolveWithHome(t *testing.T) {
	home := filepath.FromSlash("/home/mocha")
	cases := map[string]string{
		"~":          home,
		"~/note.txt": filepath.Join(home, "note.txt"),
		"note.txt":   filepath.Join(home, "note.txt"),
		"sub/note":   filepath.Join(home, "sub", "note"),
	}
	for in, want := range cases {
		if got := resolveWithHome(in, home); got != want {
			t.Errorf("resolveWithHome(%q) = %q, want %q", in, got, want)
		}
	}
	abs := filepath.Join(home, "abs.txt")
	if got := resolveWithHome(abs, home); got != abs {
		t.Errorf("resolveWithHome(%q) = %q, want unchanged", abs, got)
	}
}

func TestReadOffsetLimitAndBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.WriteFile(filepath.Join(home, "f.txt"), []byte("a\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := executeJSON(t, "read", map[string]any{"path": "f.txt", "offset": 2, "limit": 2})
	if want := "     2\tb\n     3\tc\n"; res.Output != want || res.Error != "" {
		t.Errorf("read offset/limit = %+v, want %q", res, want)
	}
	res = executeJSON(t, "read", map[string]string{"path": "~/f.txt"})
	if want := "     1\ta\n     2\tb\n     3\tc\n     4\td\n"; res.Output != want {
		t.Errorf("read with ~ = %+v, want %q", res, want)
	}
	if err := os.WriteFile(filepath.Join(home, "bin.dat"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	res = executeJSON(t, "read", map[string]string{"path": "bin.dat"})
	if res.Error != "not a text file" {
		t.Errorf("read binary = %+v, want error not a text file", res)
	}
}

func TestEditZeroOneAndTwoMatches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, "f.txt")
	if err := os.WriteFile(path, []byte("one and one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := executeJSON(t, "edit", map[string]string{"path": "f.txt", "old": "absent", "new": "x"})
	if res.Error != "the text to replace was not found" {
		t.Errorf("edit with 0 matches = %+v", res)
	}
	res = executeJSON(t, "edit", map[string]string{"path": "f.txt", "old": "one", "new": "x"})
	if res.Error != "the text to replace occurs 2 times" {
		t.Errorf("edit with 2 matches = %+v", res)
	}
	res = executeJSON(t, "edit", map[string]string{"path": "f.txt", "old": "one and one", "new": "only"})
	if want := fmt.Sprintf("Edited %s", path); res.Output != want || res.Error != "" {
		t.Errorf("edit with 1 match = %+v, want %q", res, want)
	}
	if data, _ := os.ReadFile(path); string(data) != "only\n" {
		t.Errorf("file after edit = %q, want %q", data, "only\n")
	}
}

func TestWriteCreatesParentsAndKeepsMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	res := executeJSON(t, "write", map[string]string{"path": "a/b/f.txt", "content": "hi"})
	path := filepath.Join(home, "a", "b", "f.txt")
	if want := fmt.Sprintf("Wrote 2 bytes to %s", path); res.Output != want {
		t.Errorf("write result = %+v, want %q", res, want)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "hi" {
		t.Errorf("written file = %q, err %v", data, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		res = executeJSON(t, "write", map[string]string{"path": "a/b/f.txt", "content": "bye!"})
		if res.Error != "" {
			t.Fatalf("second write = %+v", res)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode after rewrite = %v, err %v, want 0600 kept", info, err)
		}
	}
}

func TestRunUnknownDirectory(t *testing.T) {
	res := executeJSON(t, "run", map[string]any{"command": "echo hi", "cwd": filepath.Join(t.TempDir(), "missing")})
	if res.Error == "" || !strings.Contains(res.Error, "working directory") {
		t.Errorf("run in a missing directory = %+v, want an error result", res)
	}
}

func TestRunBasicOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command is a unix shell command")
	}
	res := executeJSON(t, "run", map[string]any{"command": "printf hi", "cwd": t.TempDir()})
	if want := "hi\n[exit code 0]\n"; res.Output != want || res.Error != "" {
		t.Errorf("run result = %+v, want output %q", res, want)
	}
}
