package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type postedResult struct {
	id  string
	res callResult
}

type resultLog struct {
	mu    sync.Mutex
	posts []postedResult
}

func (r *resultLog) add(id string, res callResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.posts = append(r.posts, postedResult{id: id, res: res})
}

func (r *resultLog) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.posts {
		if p.id == id {
			n++
		}
	}
	return n
}

func (r *resultLog) first(id string) (callResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.posts {
		if p.id == id {
			return p.res, true
		}
	}
	return callResult{}, false
}

func (r *resultLog) wait(ctx context.Context, id string) bool {
	for {
		if r.count(id) > 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (r *resultLog) total() []postedResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]postedResult(nil), r.posts...)
}

func resultHandler(log *resultLog) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/devices/link/calls/")
		var res callResult
		if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		log.add(id, res)
		w.WriteHeader(http.StatusNoContent)
	}
}

func writeEvent(w http.ResponseWriter, event, data string) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func streamHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func mustCall(t *testing.T, id, kind string, input any) callMessage {
	t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return callMessage{ID: id, Kind: kind, Input: b}
}

func waitPosted(t *testing.T, log *resultLog, id string) callResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !log.wait(ctx, id) {
		t.Fatalf("no result posted for %s; posts so far: %+v", id, log.total())
	}
	res, _ := log.first(id)
	return res
}

type pairRequest struct {
	Code string `json:"code"`
	Name string `json:"name"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

func TestConnectAndServeAllKinds(t *testing.T) {
	t.Setenv("LANG", "en-US")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	work := t.TempDir()

	log := &resultLog{}
	var pairMu sync.Mutex
	var pair pairRequest
	calls := []callMessage{
		mustCall(t, "c-write", "write", map[string]any{"path": "note.txt", "content": "hello\nworld\n"}),
		mustCall(t, "c-read", "read", map[string]string{"path": "note.txt"}),
		mustCall(t, "c-edit", "edit", map[string]string{"path": "note.txt", "old": "world", "new": "nuevos"}),
		mustCall(t, "c-run", "run", map[string]any{"command": "echo out; echo err >&2; exit 3", "cwd": work}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/devices/link/pair", func(w http.ResponseWriter, r *http.Request) {
		var req pairRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		pairMu.Lock()
		pair = req
		pairMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"device":"d_test","token":"tok"}`)
	})
	mux.HandleFunc("/v1/devices/link/calls", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Device tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		streamHeaders(w)
		fmt.Fprint(w, "retry: 3000\n\n")
		writeEvent(w, "ready", "{}")
		for _, call := range calls {
			writeEvent(w, "call", string(mustJSON(call)))
			if !log.wait(r.Context(), call.ID) {
				return
			}
		}
		<-r.Context().Done()
	})
	mux.HandleFunc("/v1/devices/link/calls/", resultHandler(log))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	out := &syncBuffer{}
	errOut := &syncBuffer{}
	configFile := filepath.Join(t.TempDir(), "device.json")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- runCLI(ctx, []string{"connect", "--server", srv.URL, "--code", "abcd-efgh", "--name", "testbox", "--config", configFile}, out, errOut)
	}()

	notePath := filepath.Join(home, "note.txt")
	writeRes := waitPosted(t, log, "c-write")
	if want := fmt.Sprintf("Wrote 12 bytes to %s", notePath); writeRes.Output != want || writeRes.Error != "" {
		t.Errorf("write result = %+v, want output %q", writeRes, want)
	}
	readRes := waitPosted(t, log, "c-read")
	if want := "     1\thello\n     2\tworld\n"; readRes.Output != want {
		t.Errorf("read result = %+v, want output %q", readRes, want)
	}
	editRes := waitPosted(t, log, "c-edit")
	if want := fmt.Sprintf("Edited %s", notePath); editRes.Output != want {
		t.Errorf("edit result = %+v, want output %q", editRes, want)
	}
	runRes := waitPosted(t, log, "c-run")
	if !strings.Contains(runRes.Output, "out") || !strings.Contains(runRes.Output, "err") || !strings.Contains(runRes.Output, "[exit code 3]") {
		t.Errorf("run result = %+v, want out, err and exit code 3", runRes)
	}
	if data, err := os.ReadFile(notePath); err != nil || string(data) != "hello\nnuevos\n" {
		t.Errorf("note.txt = %q, err %v", data, err)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("connect exit code = %d, stderr: %s", code, errOut.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("client did not stop after cancel")
	}

	pairMu.Lock()
	gotPair := pair
	pairMu.Unlock()
	if gotPair.Code != "ABCDEFGH" || gotPair.Name != "testbox" || gotPair.OS != runtime.GOOS || gotPair.Arch != runtime.GOARCH {
		t.Errorf("pair request = %+v", gotPair)
	}
	cfg, err := loadConfig(configFile)
	if err != nil || cfg.Device != "d_test" || cfg.Token != "tok" || cfg.Server != srv.URL {
		t.Errorf("saved config = %+v, err %v", cfg, err)
	}
	if !strings.Contains(out.String(), "Connected to "+srv.URL+" as testbox") {
		t.Errorf("stdout = %q, want the connected message", out.String())
	}
	if strings.Contains(errOut.String(), "hello") || strings.Contains(errOut.String(), "echo out") {
		t.Errorf("stderr must not carry call contents: %q", errOut.String())
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestServeResendRunsOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	work := t.TempDir()
	countFile := filepath.Join(work, "count.txt")

	log := &resultLog{}
	call := mustCall(t, "c-once", "run", map[string]any{
		"command": "printf x >> count.txt",
		"cwd":     work,
	})
	var hits atomic.Int32
	second := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/devices/link/calls", func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		streamHeaders(w)
		writeEvent(w, "ready", "{}")
		writeEvent(w, "call", string(mustJSON(call)))
		if n == 1 {
			if !log.wait(r.Context(), call.ID) {
				return
			}
			return // Closing the stream forces a reconnect; the call comes again.
		}
		select {
		case second <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	})
	mux.HandleFunc("/v1/devices/link/calls/", resultHandler(log))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	out := &syncBuffer{}
	errOut := &syncBuffer{}
	c := newClient(deviceConfig{Server: srv.URL, Device: "d_test", Token: "tok"}, out, errOut)
	c.baseBackoff = 10 * time.Millisecond
	c.maxBackoff = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.serve(ctx) }()

	waitPosted(t, log, call.ID)
	select {
	case <-second:
	case <-time.After(10 * time.Second):
		t.Fatal("client did not reconnect")
	}
	// Give a wrongly repeated run time to show itself.
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve error = %v, stderr: %s", err, errOut.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if n := log.count(call.ID); n != 1 {
		t.Errorf("posts for %s = %d, stderr: %s", call.ID, n, errOut.String())
	}
	if data, err := os.ReadFile(countFile); err != nil || string(data) != "x" {
		t.Errorf("count.txt = %q, err %v, want one x (stderr: %s)", data, err, errOut.String())
	}
	if hits.Load() < 2 {
		t.Errorf("stream hits = %d, want at least 2", hits.Load())
	}
}

func TestServeStopsOnUnknownDevice(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"code":"unknown_device","message":"removed"}}`)
	}))
	defer srv.Close()

	c := newClient(deviceConfig{Server: srv.URL, Device: "d_test", Token: "tok"}, &syncBuffer{}, &syncBuffer{})
	c.baseBackoff = 10 * time.Millisecond
	c.maxBackoff = 50 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- c.serve(context.Background()) }()
	select {
	case err := <-done:
		if !errors.Is(err, errUnknownDevice) {
			t.Fatalf("serve error = %v, want unknown device", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop on 401")
	}
	time.Sleep(150 * time.Millisecond)
	if n := hits.Load(); n != 1 {
		t.Errorf("stream hits = %d, want 1 (no retry after 401)", n)
	}
}

func TestStatusCommand(t *testing.T) {
	t.Setenv("LANG", "en-US")
	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		streamHeaders(w)
		writeEvent(w, "ready", "{}")
	}))
	defer readySrv.Close()
	removedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"code":"unknown_device","message":"removed"}}`)
	}))
	defer removedSrv.Close()

	for _, tc := range []struct {
		name string
		url  string
		code int
		want string
	}{
		{"ready", readySrv.URL, 0, "accepts this device"},
		{"removed", removedSrv.URL, 1, "removed from your account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "device.json")
			if err := saveConfig(path, deviceConfig{Server: tc.url, Device: "d_test", Token: "tok"}); err != nil {
				t.Fatal(err)
			}
			out := &syncBuffer{}
			if code := runCLI(context.Background(), []string{"status", "--config", path}, out, &syncBuffer{}); code != tc.code {
				t.Errorf("status exit = %d, want %d (stdout %q)", code, tc.code, out.String())
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("status stdout = %q, want it to say %q", out.String(), tc.want)
			}
		})
	}
}

func TestServeShutdownKillsRunningCall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	log := &resultLog{}
	call := mustCall(t, "c-sleep", "run", map[string]string{"command": "printf ready; sleep 5 & wait"})
	streamed := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/devices/link/calls", func(w http.ResponseWriter, r *http.Request) {
		streamHeaders(w)
		writeEvent(w, "ready", "{}")
		writeEvent(w, "call", string(mustJSON(call)))
		select {
		case streamed <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	})
	mux.HandleFunc("/v1/devices/link/calls/", resultHandler(log))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newClient(deviceConfig{Server: srv.URL, Device: "d_test", Token: "tok"}, &syncBuffer{}, &syncBuffer{})
	c.baseBackoff = 10 * time.Millisecond
	c.maxBackoff = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.serve(ctx) }()
	select {
	case <-streamed:
	case <-time.After(10 * time.Second):
		t.Fatal("stream did not send the call")
	}
	time.Sleep(300 * time.Millisecond)
	cancel()
	res := waitPosted(t, log, call.ID)
	if !strings.Contains(res.Output, "ready") {
		t.Errorf("killed call result = %+v, want what it printed", res)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve after cancel = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop after cancel; the running call was not killed")
	}
}

func TestPostResult413PostsErrorInstead(t *testing.T) {
	var mu sync.Mutex
	var bodies []callResult
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var res callResult
		if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		n := len(bodies)
		bodies = append(bodies, res)
		mu.Unlock()
		if n == 0 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newClient(deviceConfig{Server: srv.URL, Device: "d_test", Token: "tok"}, &syncBuffer{}, &syncBuffer{})
	c.baseBackoff = 10 * time.Millisecond
	c.maxBackoff = 20 * time.Millisecond
	c.postResult(context.Background(), "c-big", callResult{Output: strings.Repeat("x", 300000)})

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("posts = %d, want the first and the error result instead", len(bodies))
	}
	if bodies[1].Output != "" || bodies[1].Error == "" {
		t.Errorf("fallback post = %+v, want an error result", bodies[1])
	}
}

func TestSaveAndLoadConfigModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are unix modes")
	}
	path := filepath.Join(t.TempDir(), "nested", "device.json")
	cfg := deviceConfig{Server: "https://nuevos.example.com", Device: "d_1", Token: "tok"}
	if err := saveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("directory mode = %v, err %v, want 0700", info, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, err %v, want 0600", info, err)
	}
	got, err := loadConfig(path)
	if err != nil || got != cfg {
		t.Errorf("loaded config = %+v, err %v, want %+v", got, err, cfg)
	}
}

func TestDefaultRunWithoutConfigFails(t *testing.T) {
	t.Setenv("LANG", "en-US")
	errOut := &syncBuffer{}
	code := runCLI(context.Background(), []string{"--config", filepath.Join(t.TempDir(), "missing.json")}, &syncBuffer{}, errOut)
	if code != 1 || !strings.Contains(errOut.String(), "connect --server") {
		t.Errorf("exit = %d, stderr = %q, want 1 and a connect hint", code, errOut.String())
	}
}

func TestForgetDeletesConfig(t *testing.T) {
	t.Setenv("LANG", "en-US")
	path := filepath.Join(t.TempDir(), "device.json")
	if err := saveConfig(path, deviceConfig{Server: "https://nuevos.example.com", Device: "d_1", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	code := runCLI(context.Background(), []string{"forget", "--config", path}, out, &syncBuffer{})
	if code != 0 {
		t.Fatalf("forget exit = %d, stdout %q", code, out.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("config still there after forget, stat err = %v", err)
	}
	if !strings.Contains(out.String(), "web page") {
		t.Errorf("forget message = %q, want it to mention the web page", out.String())
	}
}

func TestMessagesByLanguage(t *testing.T) {
	t.Setenv("LANG", "zh_CN.UTF-8")
	if got, want := removedMessage(), "这台电脑已从账号中移除，请在网页上重新连接。"; got != want {
		t.Errorf("zh removed message = %q, want %q", got, want)
	}
	if got := connectedMessage("https://nuevos.example.com", "mocha-ubuntu"); !strings.HasPrefix(got, "已连接到 https://nuevos.example.com，设备名称 mocha-ubuntu。") {
		t.Errorf("zh connected message = %q", got)
	}
	t.Setenv("LANG", "en_US.UTF-8")
	if got, want := removedMessage(), "This computer has been removed from your account. Please connect it again on the web page."; got != want {
		t.Errorf("en removed message = %q, want %q", got, want)
	}
}

func TestParseEvents(t *testing.T) {
	stream := ": keep\nretry: 3000\n\nevent: ready\ndata: {}\n\nevent: call\ndata: {\"id\":\"c1\",\ndata: \"kind\":\"read\",\"input\":{}}\n\n"
	var events [][2]string
	err := parseEvents(strings.NewReader(stream), func(event, data string) bool {
		events = append(events, [2]string{event, data})
		return false
	})
	if !errors.Is(err, io.EOF) {
		t.Errorf("parseEvents error = %v, want EOF at the end of the stream", err)
	}
	want := [][2]string{
		{"ready", "{}"},
		{"call", "{\"id\":\"c1\",\n\"kind\":\"read\",\"input\":{}}"},
	}
	if fmt.Sprint(events) != fmt.Sprint(want) {
		t.Errorf("events = %v, want %v", events, want)
	}
}
