package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	outputLimit  = 30000
	outputHead   = 22500
	outputTail   = 7500
	defaultLines = 2000
)

// cutMarker is the line put where the middle of a long output was left out.
func cutMarker(omitted int64) string {
	return fmt.Sprintf("\n[... %d bytes left out ...]\n", omitted)
}

// truncateOutput keeps the first and last parts of an output that is over
// the limit, with a marker between them saying how much was left out.
func truncateOutput(s string) string {
	if len(s) <= outputLimit {
		return s
	}
	omitted := int64(len(s) - outputLimit)
	return s[:outputHead] + cutMarker(omitted) + s[len(s)-outputTail:]
}

// cappedBuffer collects a command's output without keeping more than the
// part that can still be shown: the head of the output and its last bytes.
type cappedBuffer struct {
	mu    sync.Mutex
	total int64
	head  []byte
	tail  []byte
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	if len(b.head) < outputLimit {
		n := min(len(p), outputLimit-len(b.head))
		b.head = append(b.head, p[:n]...)
	}
	b.tail = append(b.tail, p...)
	if len(b.tail) > outputTail {
		b.tail = append([]byte(nil), b.tail[len(b.tail)-outputTail:]...)
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.total <= outputLimit {
		return string(b.head)
	}
	return string(b.head[:outputHead]) + cutMarker(b.total-outputLimit) + string(b.tail)
}

type runInput struct {
	Command   string `json:"command"`
	Cwd       string `json:"cwd"`
	TimeoutMS *int   `json:"timeout_ms"`
}

type readInput struct {
	Path   string `json:"path"`
	Offset *int   `json:"offset"`
	Limit  *int   `json:"limit"`
}

type writeInput struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

type editInput struct {
	Path string  `json:"path"`
	Old  *string `json:"old"`
	New  *string `json:"new"`
}

func errorResult(err error) callResult {
	return callResult{Error: err.Error()}
}

func decodeInput(input json.RawMessage, v any) error {
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	return json.Unmarshal(input, v)
}

// executeCall runs one call and turns what happens into its result text.
// A command that exits with a code is not an error here; the code is part
// of its output.
func executeCall(ctx context.Context, kind string, input json.RawMessage) callResult {
	switch kind {
	case "run":
		var in runInput
		if err := decodeInput(input, &in); err != nil {
			return errorResult(err)
		}
		return executeRun(ctx, in)
	case "read":
		var in readInput
		if err := decodeInput(input, &in); err != nil {
			return errorResult(err)
		}
		return executeRead(in)
	case "write":
		var in writeInput
		if err := decodeInput(input, &in); err != nil {
			return errorResult(err)
		}
		return executeWrite(in)
	case "edit":
		var in editInput
		if err := decodeInput(input, &in); err != nil {
			return errorResult(err)
		}
		return executeEdit(in)
	}
	return callResult{Error: fmt.Sprintf("unknown call kind %q", kind)}
}

func executeRun(ctx context.Context, in runInput) callResult {
	if strings.TrimSpace(in.Command) == "" {
		return errorResult(errors.New("command is required"))
	}
	dir, err := resolveCwd(in.Cwd)
	if err != nil {
		return errorResult(err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return callResult{Error: fmt.Sprintf("working directory does not exist: %s", dir)}
	}
	timeoutMS := 120000
	if in.TimeoutMS != nil && *in.TimeoutMS > 0 {
		timeoutMS = *in.TimeoutMS
	}
	if timeoutMS > 600000 {
		timeoutMS = 600000
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond

	cmd := shellCommand(in.Command)
	cmd.Dir = dir
	out := &cappedBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return errorResult(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	timedOut := false
	select {
	case <-done:
		timer.Stop()
	case <-timer.C:
		timedOut = true
		killProcessTree(cmd)
		<-done
	case <-ctx.Done():
		timer.Stop()
		killProcessTree(cmd)
		<-done
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	var b strings.Builder
	b.WriteString(out.String())
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	if timedOut {
		fmt.Fprintf(&b, "[stopped after %d ms]\n", timeoutMS)
	} else {
		fmt.Fprintf(&b, "[exit code %d]\n", code)
	}
	return callResult{Output: b.String()}
}

func executeRead(in readInput) callResult {
	path, err := resolvePath(in.Path)
	if err != nil {
		return errorResult(err)
	}
	offset := 1
	if in.Offset != nil && *in.Offset > 0 {
		offset = *in.Offset
	}
	limit := defaultLines
	if in.Limit != nil && *in.Limit > 0 {
		limit = *in.Limit
	}
	f, err := os.Open(path)
	if err != nil {
		return errorResult(err)
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.IsDir() {
		return callResult{Error: fmt.Sprintf("%s is a directory", path)}
	}
	reader := bufio.NewReader(f)
	var selected []string
	lineNo := 0
	reached := false
	for !reached {
		chunk, readErr := reader.ReadString('\n')
		if chunk != "" {
			lineNo++
			line := strings.TrimSuffix(chunk, "\n")
			line = strings.TrimSuffix(line, "\r")
			if !utf8.ValidString(line) || strings.ContainsRune(line, '\x00') {
				return callResult{Error: "not a text file"}
			}
			if lineNo >= offset && len(selected) < limit {
				selected = append(selected, line)
				if len(selected) >= limit {
					reached = true
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return errorResult(readErr)
		}
	}
	return callResult{Output: truncateOutput(numberLines(selected, offset))}
}

// numberLines prints lines the way cat -n does: the number right-aligned
// in a field six wide (wider when the number itself is), a tab, then the line.
func numberLines(lines []string, first int) string {
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, line := range lines {
		fmt.Fprintf(&b, "%6d\t%s\n", first+i, line)
	}
	return b.String()
}

func executeWrite(in writeInput) callResult {
	path, err := resolvePath(in.Path)
	if err != nil {
		return errorResult(err)
	}
	if in.Content == nil {
		return errorResult(errors.New("content is required"))
	}
	data := []byte(*in.Content)
	if err := writeFileAtomic(path, data); err != nil {
		return errorResult(err)
	}
	return callResult{Output: fmt.Sprintf("Wrote %d bytes to %s", len(data), path)}
}

func executeEdit(in editInput) callResult {
	path, err := resolvePath(in.Path)
	if err != nil {
		return errorResult(err)
	}
	if in.Old == nil || *in.Old == "" {
		return errorResult(errors.New("the text to replace is empty"))
	}
	if in.New == nil {
		return errorResult(errors.New("new is required"))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return errorResult(err)
	}
	if !utf8.Valid(data) {
		return callResult{Error: "not a text file"}
	}
	text := string(data)
	count := strings.Count(text, *in.Old)
	if count == 0 {
		return callResult{Error: "the text to replace was not found"}
	}
	if count > 1 {
		return callResult{Error: fmt.Sprintf("the text to replace occurs %d times", count)}
	}
	replaced := strings.Replace(text, *in.Old, *in.New, 1)
	if err := writeFileAtomic(path, []byte(replaced)); err != nil {
		return errorResult(err)
	}
	return callResult{Output: fmt.Sprintf("Edited %s", path)}
}

// writeFileAtomic writes through a temporary file in the same directory,
// so the file is never seen half written, and keeps the mode of a file
// that is already there.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s is a directory", path)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".nuevos-device-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return renameReplace(tmpName, path)
}

// resolvePath turns the path a call carries into a real one: absolute
// paths stay, ~ is the home directory, and a relative path is taken
// relative to the home directory.
func resolvePath(p string) (string, error) {
	if p == "" {
		return "", errors.New("path is required")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return resolveWithHome(p, home), nil
}

func resolveCwd(cwd string) (string, error) {
	if cwd == "" {
		return os.UserHomeDir()
	}
	return resolvePath(cwd)
}

func resolveWithHome(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(home, p[2:])
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(home, p)
}
