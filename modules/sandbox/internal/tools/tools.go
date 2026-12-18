package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

const (
	toolRun    = "run"
	toolRead   = "read"
	toolWrite  = "write"
	toolEdit   = "edit"
	toolExport = "export"

	readyFile   = "/tmp/.ready"
	workDir     = "/work"
	outputLimit = 30_000

	goneNote = "The sandbox was created again, so files from earlier in this run are gone."
)

const where = "Files that the person sent are in /work. Files of plugins are in " + module.PluginRoot + ". " +
	"There is no internet and no internal network access, so nothing can be installed. " +
	"Installed: python3 with pandas, numpy, scipy, matplotlib (Chinese text renders), openpyxl, " +
	"xlsxwriter, python-docx, python-pptx, pypdf, pdfplumber, reportlab, Pillow, lxml and pytest; " +
	"node with pptxgenjs and tsx; LibreOffice (soffice --headless --convert-to pdf), pandoc, " +
	"poppler-utils (pdftotext, pdftoppm), git, gcc, make, rg, jq."

// deliver is the export contract: without it the model often saves a file
// and answers as if the person had it.
const deliver = "The person cannot see into /work: a file reaches them only through sandbox__export. " +
	"Any file created or modified for them must be exported via sandbox__export before the final answer, without asking first; " +
	"saving a file or printing a sandbox path gives them nothing."

const verify = "Match the requested filenames, sheet and slide titles, column and header names, and formats verbatim. " +
	"Before exporting a generated spreadsheet or document, recalculate formulas and inspect the evaluated or rendered result (for example LibreOffice `soffice --headless --convert-to xlsx/pdf` and openpyxl `data_only=True`) to confirm there are no `#NAME?`, `#REF!`, `#VALUE!`, `#DIV/0!`, or `#N/A` errors, and avoid Excel-365-only functions such as `FILTER` or `XLOOKUP` when classic Excel or LibreOffice formulas work."

var _ module.Briefer = (*Toolset)(nil)

// Toolset runs the tools of one run in that run's own sandbox session. The
// model may call tools in parallel, but a session takes one command at a
// time, so the calls of one run wait for each other.
type Toolset struct {
	Client *Client
	Offers *module.Offers

	mu       sync.Mutex
	sessions map[string]*session
}

type session struct {
	mu   sync.Mutex
	used time.Time
	have map[string]bool // files of the run that the sandbox got, nil before the first call here
}

// lock takes the session's turn and returns the way to give it back.
func (t *Toolset) lock(sessionID string) (*session, func()) {
	t.mu.Lock()
	if t.sessions == nil {
		t.sessions = map[string]*session{}
	}
	s := t.sessions[sessionID]
	if s == nil {
		s = &session{}
		t.sessions[sessionID] = s
	}
	s.used = time.Now()
	// No call takes this long, so nobody holds what is dropped here.
	maps.DeleteFunc(t.sessions, func(_ string, s *session) bool { return time.Since(s.used) > 24*time.Hour })
	t.mu.Unlock()
	s.mu.Lock()
	return s, s.mu.Unlock
}

func (t *Toolset) Brief(context.Context, module.Scope) (string, error) {
	return where + "\n\n" + deliver + "\n\n" + verify, nil
}

func (t *Toolset) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{
		{
			Name:        toolRun,
			Description: "Run a bash command in /work. Returns exit_code, stdout and stderr (each cut to 30,000 characters in the middle if longer). A timeout returns timed_out true and exit_code -1, not an error.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"command":{"type":"string","description":"The bash command to run in /work"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":600,"description":"How long the command may run, in seconds; 60 by default"}},"required":["command"]}`),
			Needs:       "write", Owned: true,
		},
		{
			Name:        toolRead,
			Description: "Read a text file with line numbers (paths relative to /work unless absolute; plugin files live under " + module.PluginRoot + "). Reports binary files instead of printing raw bytes.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string","description":"File to read, relative to /work or absolute"},"from_line":{"type":"integer","minimum":1,"description":"First line to read; 1 by default"},"lines":{"type":"integer","minimum":1,"description":"How many lines to read; 2000 by default"}},"required":["path"]}`),
			Needs:       "read", Repeatable: true,
		},
		{
			Name:        toolWrite,
			Description: "Write UTF-8 text to a file (relative to /work unless absolute), creating parent directories. Use run or python3 for binary files.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string","description":"File to write, relative to /work or absolute"},"content":{"type":"string","description":"The full text content"}},"required":["path","content"]}`),
			Needs:       "write", Owned: true,
		},
		{
			Name:        toolEdit,
			Description: "Replace exact text in a file (relative to /work unless absolute). By default old must match once; set all true to replace every match.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string","description":"File to edit, relative to /work or absolute"},"old":{"type":"string","description":"The exact text to replace"},"new":{"type":"string","description":"The text to put in its place"},"all":{"type":"boolean","description":"Replace every occurrence instead of requiring exactly one"}},"required":["path","old","new"]}`),
			Needs:       "write", Owned: true,
		},
		{
			Name:        toolExport,
			Description: "Deliver up to 10 files (each <= 20 MB) from /work or absolute sandbox paths to the person. Returns {\"files\":[{id,name,type,size}]}.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"paths":{"type":"array","items":{"type":"string"},"description":"Files in the sandbox, relative to /work or absolute; at most 10"}},"required":["paths"]}`),
			Needs:       "write", Owned: true,
		},
	}, nil
}

func (t *Toolset) Call(ctx context.Context, s module.Scope, name, arguments string) (string, error) {
	if s.RunID == "" {
		return "", errors.New("sandbox tools need a run")
	}
	sess, unlock := t.lock("run-" + s.RunID)
	defer unlock()

	recreated, err := t.ensure(ctx, s, sess)
	if err != nil {
		return "", err
	}
	var out string
	switch name {
	case toolRun:
		out, err = t.runTool(ctx, s, arguments)
	case toolRead:
		out, err = t.readTool(ctx, s, arguments)
	case toolWrite:
		out, err = t.writeTool(ctx, s, arguments)
	case toolEdit:
		out, err = t.editTool(ctx, s, arguments)
	case toolExport:
		out, err = t.exportTool(ctx, s, sess, arguments)
	default:
		err = fmt.Errorf("there is no sandbox tool %q", name)
	}
	if err != nil {
		if recreated {
			return "", fmt.Errorf("%s %w", goneNote, err)
		}
		return "", err
	}
	if recreated {
		out = addNote(out)
	}
	return out, nil
}

// addNote puts the "created again" note into a JSON result, or in front of a
// plain text one.
func addNote(result string) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result), &obj); err == nil && obj != nil {
		note, _ := json.Marshal(goneNote)
		obj["note"] = note
		b, err := json.Marshal(obj)
		if err == nil {
			return string(b)
		}
	}
	return goneNote + "\n" + result
}

func identity(s module.Scope) server.Identity {
	return server.Identity{Tenant: s.Tenant, Subject: s.Subject}
}

func (t *Toolset) files() (module.Files, bool) {
	if t.Offers == nil {
		return nil, false
	}
	return module.Find[module.Files](t.Offers)
}

func (t *Toolset) plugins() (module.Plugins, bool) {
	if t.Offers == nil {
		return nil, false
	}
	return module.Find[module.Plugins](t.Offers)
}

// exec sends one command in the run's session.
func (t *Toolset) exec(ctx context.Context, s module.Scope, command string, timeoutMS int) (Result, error) {
	return t.Client.Run(ctx, s.Tenant, s.Subject, "run-"+s.RunID, command, timeoutMS)
}

// execOK sends one command and wants exit code 0 and no timeout.
func (t *Toolset) execOK(ctx context.Context, s module.Scope, command string, timeoutMS int) (Result, error) {
	r, err := t.exec(ctx, s, command, timeoutMS)
	if err != nil {
		return r, err
	}
	if r.TimedOut {
		return r, errors.New("the command timed out in the sandbox")
	}
	if r.ExitCode != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(r.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", r.ExitCode)
		}
		return r, errors.New(cutText(msg, 2000))
	}
	return r, nil
}

// want is one file the sandbox should hold before the model command runs.
type want struct {
	dest   string // absolute path in the sandbox
	fileID string // run file; empty for files of plugins
	data   []byte // content of a file of a plugin
}

// runFiles lists the files of the run, oldest first.
func (t *Toolset) runFiles(ctx context.Context, s module.Scope) ([]want, error) {
	var out []want
	if files, ok := t.files(); ok {
		list, err := files.OfRun(ctx, identity(s), s.RunID)
		if err != nil {
			return nil, fmt.Errorf("listing the files of the run: %w", err)
		}
		for _, f := range list {
			name := path.Base(strings.ReplaceAll(f.Name, "\\", "/"))
			if name == "." || name == ".." || name == "/" || name == "" {
				continue
			}
			out = append(out, want{dest: workDir + "/" + name, fileID: f.ID})
		}
	}
	return out, nil
}

// pluginFiles lists the files of the plugins that this run may use. A run
// without plugins gets none.
func (t *Toolset) pluginFiles(ctx context.Context, s module.Scope) ([]want, error) {
	var out []want
	grant, given := s.Grants[module.PluginsToolset]
	if plugins, ok := t.plugins(); ok && given {
		all, err := plugins.PluginFiles(ctx, s.Tenant, grant)
		if err != nil {
			return nil, fmt.Errorf("listing the files of the plugins: %w", err)
		}
		for _, k := range slices.Sorted(maps.Keys(all)) {
			rel := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(k, "\\", "/")), "/")
			if rel == "" || rel == "." {
				continue
			}
			out = append(out, want{dest: module.PluginRoot + "/" + rel, data: all[k]})
		}
	}
	return out, nil
}

// ensure prepares the sandbox when it is new, and copies files that the person
// sent since the last call. It reports whether the sandbox had to be made again
// for a run that already had one.
func (t *Toolset) ensure(ctx context.Context, s module.Scope, sess *session) (recreated bool, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("preparing the sandbox: %w", err)
		}
	}()
	probe, err := t.exec(ctx, s, "test -f "+readyFile, 30_000)
	if err != nil {
		return false, err
	}
	if probe.TimedOut {
		return false, errors.New("timed out")
	}
	wanted, err := t.runFiles(ctx, s)
	if err != nil {
		return false, err
	}
	have := sess.have
	ready := probe.ExitCode == 0
	switch {
	case !ready:
		recreated, have = have != nil, map[string]bool{}
		if _, err := t.execOK(ctx, s, "mkdir -p "+workDir+" "+module.PluginRoot, 30_000); err != nil {
			return recreated, err
		}
		plugins, err := t.pluginFiles(ctx, s)
		if err != nil {
			return recreated, err
		}
		if err := t.upload(ctx, s, plugins); err != nil {
			return recreated, err
		}
	case have == nil: // another process prepared it
		have = map[string]bool{}
		there, err := t.existing(ctx, s, wanted)
		if err != nil {
			return false, err
		}
		for _, w := range wanted {
			have[w.fileID] = there[w.dest]
		}
	}
	missing := slices.DeleteFunc(wanted, func(w want) bool { return have[w.fileID] })
	if err := t.upload(ctx, s, missing); err != nil {
		return recreated, err
	}
	for _, w := range missing {
		have[w.fileID] = true
	}
	if !ready {
		if _, err := t.execOK(ctx, s, "touch "+readyFile, 30_000); err != nil {
			return recreated, err
		}
	}
	sess.have = have
	return recreated, nil
}

// resolve turns a path of the model into an absolute path in the sandbox:
// relative paths live in /work.
func resolve(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if path.IsAbs(p) {
		return path.Clean(p)
	}
	return path.Clean(workDir + "/" + p)
}

// runTool is sandbox__run.
func (t *Toolset) runTool(ctx context.Context, s module.Scope, arguments string) (string, error) {
	var args struct {
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return "", fmt.Errorf("command must be a string and timeout_seconds a whole number: %w", err)
	}
	if strings.TrimSpace(args.Command) == "" {
		return "", errors.New("command is required")
	}
	seconds := args.TimeoutSeconds
	if seconds <= 0 {
		seconds = 60
	}
	if seconds > 600 {
		seconds = 600
	}
	r, err := t.exec(ctx, s, "cd "+workDir+" && exec bash -c "+shQuote(args.Command), seconds*1000)
	if err != nil {
		return "", err
	}
	out := struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		TimedOut bool   `json:"timed_out,omitempty"`
	}{ExitCode: r.ExitCode, Stdout: cutText(r.Stdout, outputLimit),
		Stderr: cutText(r.Stderr, outputLimit), TimedOut: r.TimedOut}
	return mustJSON(out), nil
}

// readTool is sandbox__read.
func (t *Toolset) readTool(ctx context.Context, s module.Scope, arguments string) (string, error) {
	var args struct {
		Path     string `json:"path"`
		FromLine int    `json:"from_line"`
		Lines    int    `json:"lines"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || strings.TrimSpace(args.Path) == "" {
		return "", errors.New("path is required, and from_line and lines must be whole numbers")
	}
	from := max(args.FromLine, 1)
	lines := args.Lines
	if lines <= 0 {
		lines = 2000
	}
	r, err := t.python(ctx, s, readScript, map[string]any{
		"path": resolve(args.Path), "from_line": from, "lines": lines,
	}, 120_000)
	if err != nil {
		return "", err
	}
	text := strings.TrimSuffix(r.Stdout, "\n")
	var bin struct {
		Binary bool  `json:"binary"`
		Size   int64 `json:"size"`
	}
	if json.Unmarshal([]byte(text), &bin) == nil && bin.Binary {
		return fmt.Sprintf("%s is a binary file (%d bytes), not text. Use run to inspect it, or export to give it to the person.", resolve(args.Path), bin.Size), nil
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Sprintf("No text in %s from line %d.", resolve(args.Path), from), nil
	}
	if r.StdoutTruncated || r.StderrTruncated {
		text += "\n... output was truncated; read a smaller range with from_line and lines"
	}
	return text, nil
}

// writeTool is sandbox__write. Long content goes in chunks, one command each.
func (t *Toolset) writeTool(ctx context.Context, s module.Scope, arguments string) (string, error) {
	var args struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || strings.TrimSpace(args.Path) == "" || args.Content == nil {
		return "", errors.New("path and content are required")
	}
	dest := resolve(args.Path)
	content := *args.Content
	chunks := chunkRunes(content, 30_000)
	if len(chunks) == 0 {
		chunks = []string{""}
	}
	var last Result
	for i, chunk := range chunks {
		mode := "w"
		if i > 0 {
			mode = "a"
		}
		r, err := t.python(ctx, s, writeScript, map[string]any{
			"path": dest, "content": chunk, "mode": mode,
		}, 60_000)
		if err != nil {
			return "", err
		}
		last = r
	}
	// Name the file as the model named it, in the answer.
	out := strings.TrimSpace(last.Stdout)
	var parsed map[string]any
	if json.Unmarshal([]byte(out), &parsed) == nil {
		parsed["path"] = dest
		if b, err := json.Marshal(parsed); err == nil {
			return string(b), nil
		}
	}
	return out, nil
}

// editTool is sandbox__edit.
func (t *Toolset) editTool(ctx context.Context, s module.Scope, arguments string) (string, error) {
	var args struct {
		Path string  `json:"path"`
		Old  *string `json:"old"`
		New  *string `json:"new"`
		All  bool    `json:"all"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || strings.TrimSpace(args.Path) == "" || args.Old == nil || args.New == nil {
		return "", errors.New("path, old and new are required")
	}
	if *args.Old == "" {
		return "", errors.New("old must not be empty")
	}
	r, err := t.python(ctx, s, editScript, map[string]any{
		"path": resolve(args.Path), "old": *args.Old, "new": *args.New, "all": args.All,
	}, 60_000)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(r.Stdout), nil
}

// exportTool is sandbox__export.
func (t *Toolset) exportTool(ctx context.Context, s module.Scope, sess *session, arguments string) (string, error) {
	var args struct {
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return "", fmt.Errorf("paths is required: %w", err)
	}
	if len(args.Paths) == 0 {
		return "", errors.New("paths is required: name at least one file to export")
	}
	if len(args.Paths) > 10 {
		return "", fmt.Errorf("at most 10 files can be exported at once; got %d", len(args.Paths))
	}
	files, ok := t.files()
	if !ok {
		return "", errors.New("files are not available")
	}
	dests := make([]string, len(args.Paths))
	for i, p := range args.Paths {
		if strings.TrimSpace(p) == "" {
			return "", errors.New("paths must not contain empty names")
		}
		dests[i] = resolve(p)
	}
	stats, err := t.stat(ctx, s, dests)
	if err != nil {
		return "", err
	}
	out := make([]module.File, 0, len(dests))
	for _, dest := range dests {
		st := stats[dest]
		if !st.Exists {
			return "", fmt.Errorf("no such file in the sandbox: %s; files the person sent are in /work and files of plugins are in "+module.PluginRoot, dest)
		}
		if st.IsDir {
			return "", fmt.Errorf("%s is a directory; export files, not folders", dest)
		}
		if st.Size > module.MaxFile {
			return "", fmt.Errorf("%s is %d bytes; at most %d bytes (20 MB) can be exported", dest, st.Size, module.MaxFile)
		}
		data, err := t.download(ctx, s, dest, st.Size)
		if err != nil {
			return "", err
		}
		name := path.Base(dest)
		file, err := files.Put(ctx, identity(s), s.RunID, name, mediaType(name), data)
		if err != nil {
			return "", fmt.Errorf("saving %s for the person: %w", name, err)
		}
		out = append(out, file)
		sess.have[file.ID] = true // it came from there
	}
	return mustJSON(struct {
		Files []module.File `json:"files"`
	}{Files: out}), nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// chunkRunes splits s into pieces of at most n bytes, on rune boundaries.
func chunkRunes(s string, n int) []string {
	var out []string
	start := 0
	for i := range s {
		if i-start >= n {
			out = append(out, s[start:i])
			start = i
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// mediaType names the type of a file by its extension, with fixed entries
// for the office formats the generic table does not know.
func mediaType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".csv":
		return "text/csv"
	case ".md":
		return "text/markdown"
	}
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); t != "" {
		if t, _, found := strings.Cut(t, ";"); found {
			return strings.TrimSpace(t)
		}
		return t
	}
	return "application/octet-stream"
}
