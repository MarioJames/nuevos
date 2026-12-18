package tools

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// The tests in this file run against the real Onlyboxes console named by
// NUEVOS_TEST_SANDBOX_URL (empty skips them). NUEVOS_TEST_SANDBOX_KEY names
// its signing key; the development console key is the default.
func testToolset(t *testing.T) (*Toolset, *fakeFiles) {
	t.Helper()
	url := os.Getenv("NUEVOS_TEST_SANDBOX_URL")
	if url == "" {
		t.Skip("NUEVOS_TEST_SANDBOX_URL is empty")
	}
	key := os.Getenv("NUEVOS_TEST_SANDBOX_KEY")
	if key == "" {
		key = "dev-only-jit-key-0123456789abcdef"
	}
	files := newFakeFiles()
	offers := &module.Offers{}
	offers.Add(files)
	offers.Add(fakePlugins{
		"demo/SKILL.md": []byte("Use the demo skill.\n"),
		"demo/tool.py":  []byte("print('skill tool')\n"),
	})
	return &Toolset{Client: &Client{BaseURL: url, Key: key}, Offers: offers}, files
}

func testScope(t *testing.T, subject string) module.Scope {
	t.Helper()
	b := make([]byte, 6)
	if _, err := cryptorand.Read(b); err != nil {
		t.Fatal(err)
	}
	return module.Scope{Tenant: "test-tenant", Subject: subject, RunID: "test-" + hex.EncodeToString(b), Grants: map[string]json.RawMessage{module.PluginsToolset: json.RawMessage(`{}`)}}
}

func call(t *testing.T, ts *Toolset, ctx context.Context, s module.Scope, name string, args any) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ts.Call(ctx, s, name, string(raw))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func callErr(t *testing.T, ts *Toolset, ctx context.Context, s module.Scope, name string, args any) error {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ts.Call(ctx, s, name, string(raw))
	if err == nil {
		t.Fatalf("%s succeeded, want an error", name)
	}
	return err
}

type runResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timed_out"`
}

func runCmd(t *testing.T, ts *Toolset, ctx context.Context, s module.Scope, command string) runResult {
	t.Helper()
	out := call(t, ts, ctx, s, "run", map[string]any{"command": command})
	var r runResult
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("run result is not JSON: %v (%s)", err, out)
	}
	return r
}

func TestSandboxRunFilesAndTools(t *testing.T) {
	ts, files := testToolset(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	s := testScope(t, "ann")

	files.seed(s.RunID, "hello.txt", []byte("hello from the person\n"))
	blob := make([]byte, 3<<20)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < len(blob); i += 8 {
		v := rng.Uint64()
		for j := 0; j < 8 && i+j < len(blob); j++ {
			blob[i+j] = byte(v >> (8 * j))
		}
	}
	files.seed(s.RunID, "blob.bin", blob)

	// Files of the run and of the plugins arrive; the command runs in /work.
	r := runCmd(t, ts, ctx, s, "cat hello.txt; echo ---; cat /plugins/demo/SKILL.md; pwd")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "hello from the person") ||
		!strings.Contains(r.Stdout, "Use the demo skill.") || !strings.HasSuffix(strings.TrimSpace(r.Stdout), "/work") {
		t.Fatalf("first run: %+v", r)
	}

	// Long output is cut in the middle.
	r = runCmd(t, ts, ctx, s, `head -c 40000 /dev/zero | tr '\0' A`)
	if utf8.RuneCountInString(r.Stdout) > 30_000 || !strings.Contains(r.Stdout, "truncated") {
		t.Fatalf("long output not cut: %d characters", utf8.RuneCountInString(r.Stdout))
	}

	// A timeout is an answer.
	out := call(t, ts, ctx, s, "run", map[string]any{"command": "sleep 5", "timeout_seconds": 1})
	var timed runResult
	if err := json.Unmarshal([]byte(out), &timed); err != nil || !timed.TimedOut || timed.ExitCode != -1 {
		t.Fatalf("timeout not reported: %s (%v)", out, err)
	}

	// A path with spaces and Chinese characters, written and read back.
	name := "报告 表格.txt"
	call(t, ts, ctx, s, "write", map[string]any{"path": name, "content": "你好，世界\n第二行\n"})
	text := call(t, ts, ctx, s, "read", map[string]any{"path": name})
	if !strings.Contains(text, "1: 你好，世界") || !strings.Contains(text, "2: 第二行") {
		t.Fatalf("read back: %q", text)
	}
	if got := runCmd(t, ts, ctx, s, "cat '"+name+"'"); !strings.Contains(got.Stdout, "你好，世界") {
		t.Fatalf("cat spaced name: %+v", got)
	}

	// Edit: once, not found, ambiguous, and all.
	call(t, ts, ctx, s, "write", map[string]any{"path": "edit.txt", "content": "one two one\n"})
	call(t, ts, ctx, s, "edit", map[string]any{"path": "edit.txt", "old": "two", "new": "2"})
	if err := callErr(t, ts, ctx, s, "edit", map[string]any{"path": "edit.txt", "old": "missing", "new": "x"}); !strings.Contains(err.Error(), "occurs 0 times") {
		t.Fatalf("missing old: %v", err)
	}
	if err := callErr(t, ts, ctx, s, "edit", map[string]any{"path": "edit.txt", "old": "one", "new": "1"}); !strings.Contains(err.Error(), "occurs 2 times") {
		t.Fatalf("ambiguous old: %v", err)
	}
	call(t, ts, ctx, s, "edit", map[string]any{"path": "edit.txt", "old": "one", "new": "1", "all": true})
	if text := call(t, ts, ctx, s, "read", map[string]any{"path": "edit.txt"}); !strings.Contains(text, "1: 1 2 1") {
		t.Fatalf("after edit: %q", text)
	}

	// A binary file is named as such by read.
	if text := call(t, ts, ctx, s, "read", map[string]any{"path": "blob.bin"}); !strings.Contains(text, "binary file") {
		t.Fatalf("read binary: %q", text)
	}

	// The 3 MB binary survives the round trip unchanged.
	out = call(t, ts, ctx, s, "export", map[string]any{"paths": []string{"blob.bin", name}})
	var exported struct {
		Files []module.File `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &exported); err != nil || len(exported.Files) != 2 {
		t.Fatalf("export: %s (%v)", out, err)
	}
	for _, f := range exported.Files {
		data := files.stored(f.ID)
		switch f.Name {
		case "blob.bin":
			if sha256.Sum256(data) != sha256.Sum256(blob) {
				t.Fatal("blob changed on the round trip")
			}
		case name:
			if string(data) != "你好，世界\n第二行\n" {
				t.Fatalf("spaced file content: %q", data)
			}
			if f.Type != "text/plain" {
				t.Fatalf("spaced file type: %q", f.Type)
			}
		default:
			t.Fatalf("unexpected exported file %q", f.Name)
		}
	}
	if err := callErr(t, ts, ctx, s, "export", map[string]any{"paths": []string{"blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin", "blob.bin"}}); !strings.Contains(err.Error(), "at most 10") {
		t.Fatalf("export eleven: %v", err)
	}
	if err := callErr(t, ts, ctx, s, "export", map[string]any{"paths": []string{"missing.txt"}}); !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("export missing: %v", err)
	}

	// A file the person sends later arrives before the next command.
	files.seed(s.RunID, "later.txt", []byte("sent later\n"))
	if r := runCmd(t, ts, ctx, s, "cat later.txt"); !strings.Contains(r.Stdout, "sent later") {
		t.Fatalf("later file: %+v", r)
	}
}

func TestSandboxTwoPeopleDoNotSeeEachOther(t *testing.T) {
	ts, files := testToolset(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	ann := testScope(t, "ann")
	files.seed(ann.RunID, "ann-note.txt", []byte("ann seed\n"))
	call(t, ts, ctx, ann, "write", map[string]any{"path": "secret.txt", "content": "ann secret\n"})

	bob := testScope(t, "bob")
	files.seed(bob.RunID, "bob-note.txt", []byte("bob seed\n"))
	r := runCmd(t, ts, ctx, bob, "cat bob-note.txt; cat ann-note.txt 2>/dev/null || echo NO-ANN-FILE; test -f secret.txt && echo FOUND-SECRET || echo NO-SECRET")
	if !strings.Contains(r.Stdout, "bob seed") || !strings.Contains(r.Stdout, "NO-ANN-FILE") ||
		!strings.Contains(r.Stdout, "NO-SECRET") || strings.Contains(r.Stdout, "ann") {
		t.Fatalf("bob sees wrong files: %+v", r)
	}
}

func TestSandboxParallelCallsOfOneRun(t *testing.T) {
	ts, _ := testToolset(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s := testScope(t, "ann")

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, _ := json.Marshal(map[string]any{"command": fmt.Sprintf("echo %d >> log.txt", i)})
			if _, err := ts.Call(ctx, s, "run", string(raw)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("parallel call: %v", err)
	}
	r := runCmd(t, ts, ctx, s, "wc -l < log.txt")
	if !strings.Contains(r.Stdout, "8") {
		t.Fatalf("log lines: %+v", r)
	}
}

// fakeFiles is an in-memory module.Files for the tests.
type fakeFiles struct {
	mu      sync.Mutex
	counter int
	data    map[string][]byte
	files   map[string]module.File
	byRun   map[string][]string
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{data: map[string][]byte{}, files: map[string]module.File{}, byRun: map[string][]string{}}
}

func (f *fakeFiles) seed(runID, name string, data []byte) module.File {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counter++
	file := module.File{ID: fmt.Sprintf("file-%d", f.counter), Name: name, Type: "application/octet-stream", Size: int64(len(data))}
	f.data[file.ID] = append([]byte(nil), data...)
	f.files[file.ID] = file
	f.byRun[runID] = append(f.byRun[runID], file.ID)
	return file
}

func (f *fakeFiles) Put(_ context.Context, _ server.Identity, runID, name, mediaType string, data []byte) (module.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counter++
	file := module.File{ID: fmt.Sprintf("file-%d", f.counter), Name: name, Type: mediaType, Size: int64(len(data))}
	f.data[file.ID] = append([]byte(nil), data...)
	f.files[file.ID] = file
	f.byRun[runID] = append(f.byRun[runID], file.ID)
	return file, nil
}

func (f *fakeFiles) Get(_ context.Context, _ server.Identity, id string) (module.File, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[id]
	if !ok {
		return module.File{}, nil, fmt.Errorf("no file %q", id)
	}
	return file, append([]byte(nil), f.data[id]...), nil
}

func (f *fakeFiles) OfRun(_ context.Context, _ server.Identity, runID string) ([]module.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []module.File
	for _, id := range f.byRun[runID] {
		out = append(out, f.files[id])
	}
	return out, nil
}

func (f *fakeFiles) stored(id string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.data[id]...)
}

type fakePlugins map[string][]byte

func (s fakePlugins) PluginFiles(context.Context, string, json.RawMessage) (map[string][]byte, error) {
	out := map[string][]byte{}
	for k, v := range s {
		out[k] = v
	}
	return out, nil
}

func (fakePlugins) PluginAgents(context.Context, string) ([]module.PluginAgent, error) {
	return nil, nil
}

func TestPluginFilesOnlyForRunsWithPlugins(t *testing.T) {
	offers := &module.Offers{}
	offers.Add(fakePlugins{"a/x.txt": []byte("x")})
	ts := &Toolset{Offers: offers}
	if got, err := ts.pluginFiles(context.Background(), module.Scope{Tenant: "t"}); err != nil || len(got) != 0 {
		t.Fatalf("a run without plugins got plugin files: %v %v", got, err)
	}
	with := module.Scope{Tenant: "t", Grants: map[string]json.RawMessage{module.PluginsToolset: json.RawMessage(`{}`)}}
	if got, err := ts.pluginFiles(context.Background(), with); err != nil || len(got) != 1 || got[0].dest != module.PluginRoot+"/a/x.txt" {
		t.Fatalf("a run with plugins: %v %v", got, err)
	}
}
