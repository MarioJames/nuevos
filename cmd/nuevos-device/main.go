// Command nuevos-device connects a person's own computer to Nuevos.
//
//	nuevos-device connect --server <url> --code <code> [--name <name>] [--config <path>]
//	nuevos-device run [--config <path>]
//	nuevos-device status [--config <path>]
//	nuevos-device forget [--config <path>]
//	nuevos-device help
//
// The command with no arguments is the same as run.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxConcurrentCalls = 4
	maxPostAttempts    = 10
	seenFor            = 24 * time.Hour
	statusWait         = 10 * time.Second
)

var errUnknownDevice = errors.New("unknown device")

const helpText = `nuevos-device connects this computer to Nuevos so assistants can run commands and work with files here.

Usage:
  nuevos-device connect --server <url> --code <code> [--name <name>] [--config <path>]
  nuevos-device run [--config <path>]
  nuevos-device status [--config <path>]
  nuevos-device forget [--config <path>]
  nuevos-device help

Commands:
  connect  Pair this computer and keep serving calls from Nuevos.
  run      Connect with the saved pairing and serve calls until stopped.
  status   Check whether the server still accepts this device.
  forget   Delete the saved pairing on this computer.

With no command, nuevos-device is the same as run. The --config <path>
option may be given with any command; without it the pairing is saved in
the nuevos folder of the operating system's config directory.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if code != 0 {
		os.Exit(code)
	}
}

func runCLI(ctx context.Context, args []string, out, errOut io.Writer) int {
	configPath, args, err := extractConfig(args)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if len(args) == 0 {
		return serveCommand(ctx, configPath, out, errOut)
	}
	// A help flag after a command shows the same help as the help command.
	if len(args) > 1 && (args[1] == "-h" || args[1] == "--help") {
		fmt.Fprint(out, helpText)
		return 0
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(out, helpText)
		return 0
	case "connect":
		return connectCommand(ctx, args[1:], configPath, out, errOut)
	case "run":
		if !parseOnlyFlags("run", args[1:], errOut) {
			return 1
		}
		return serveCommand(ctx, configPath, out, errOut)
	case "status":
		if !parseOnlyFlags("status", args[1:], errOut) {
			return 1
		}
		return statusCommand(ctx, configPath, out, errOut)
	case "forget":
		if !parseOnlyFlags("forget", args[1:], errOut) {
			return 1
		}
		return forgetCommand(configPath, out, errOut)
	}
	fmt.Fprintf(errOut, "unknown command %q\n\n%s", args[0], helpText)
	return 1
}

// extractConfig takes a --config option out wherever it stands, so every
// command accepts it in the same place.
func extractConfig(args []string) (string, []string, error) {
	var path string
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--config" || a == "-config":
			if i+1 >= len(args) {
				return "", nil, errors.New("--config needs a path")
			}
			path = args[i+1]
			i++
		case strings.HasPrefix(a, "--config="):
			path = strings.TrimPrefix(a, "--config=")
		case strings.HasPrefix(a, "-config="):
			path = strings.TrimPrefix(a, "-config=")
		default:
			rest = append(rest, a)
		}
	}
	return path, rest, nil
}

func parseOnlyFlags(name string, args []string, errOut io.Writer) bool {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(errOut, err)
		return false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "%s takes no arguments: %s\n", name, strings.Join(fs.Args(), " "))
		return false
	}
	return true
}

type deviceConfig struct {
	Server string `json:"server"`
	Device string `json:"device"`
	Token  string `json:"token"`
}

func configPath(custom string) (string, error) {
	if custom != "" {
		return filepath.Clean(custom), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "nuevos", "device.json"), nil
}

func loadConfig(path string) (deviceConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return deviceConfig{}, fmt.Errorf("%s; connect first with: nuevos-device connect --server <url> --code <code>", noConfigText(path))
		}
		return deviceConfig{}, err
	}
	var cfg deviceConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return deviceConfig{}, fmt.Errorf("the saved connection in %s cannot be read: %w", path, err)
	}
	cfg.Server = strings.TrimRight(strings.TrimSpace(cfg.Server), "/")
	if cfg.Server == "" || cfg.Device == "" || cfg.Token == "" {
		return deviceConfig{}, fmt.Errorf("the saved connection in %s is incomplete; connect again with: nuevos-device connect --server <url> --code <code>", path)
	}
	if err := checkServerURL(cfg.Server); err != nil {
		return deviceConfig{}, fmt.Errorf("the saved server address in %s is not usable: %w", path, err)
	}
	return cfg, nil
}

func checkServerURL(server string) error {
	u, err := url.Parse(server)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q is not an http or https address", server)
	}
	return nil
}

func saveConfig(path string, cfg deviceConfig) error {
	dir := filepath.Dir(path)
	_, statErr := os.Stat(dir)
	existed := statErr == nil
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if !existed {
		// A directory that was already there keeps its mode; a new one is private.
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func isZh() bool {
	return strings.HasPrefix(strings.ToLower(os.Getenv("LANG")), "zh")
}

func noConfigText(path string) string {
	if isZh() {
		return fmt.Sprintf("还没有保存连接配置（%s）", path)
	}
	return fmt.Sprintf("there is no saved connection at %s", path)
}

func connectedMessage(server, name string) string {
	if isZh() {
		return fmt.Sprintf("已连接到 %s，设备名称 %s。保持本程序运行，助理才能使用这台电脑。", server, name)
	}
	return fmt.Sprintf("Connected to %s as %s. Keep this program running so the assistant can use this computer.", server, name)
}

func removedMessage() string {
	if isZh() {
		return "这台电脑已从账号中移除，请在网页上重新连接。"
	}
	return "This computer has been removed from your account. Please connect it again on the web page."
}

func forgetMessage() string {
	if isZh() {
		return "本机连接配置已删除。请在网页上移除这台电脑。"
	}
	return "The saved connection on this computer has been deleted. Please also remove this device on the web page."
}

func statusAcceptedMessage() string {
	if isZh() {
		return "服务器接受这台设备。"
	}
	return "The server accepts this device."
}

func statusRejectedMessage() string {
	if isZh() {
		return "服务器未接受这台设备。"
	}
	return "The server did not accept this device."
}

func connectCommand(ctx context.Context, args []string, customPath string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	serverFlag := fs.String("server", "", "address of the Nuevos server")
	codeFlag := fs.String("code", "", "pairing code from the web page")
	nameFlag := fs.String("name", "", "name of this device")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "connect takes no arguments: %s\n", strings.Join(fs.Args(), " "))
		return 1
	}
	server := strings.TrimRight(strings.TrimSpace(*serverFlag), "/")
	code := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(*codeFlag), "-", ""))
	code = strings.ReplaceAll(code, " ", "")
	if server == "" {
		fmt.Fprintln(errOut, "connect needs --server <url>")
		return 1
	}
	if err := checkServerURL(server); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if code == "" {
		fmt.Fprintln(errOut, "connect needs --code <code>")
		return 1
	}
	name := strings.TrimSpace(*nameFlag)
	if name == "" {
		host, err := os.Hostname()
		if err == nil && strings.TrimSpace(host) != "" {
			name = strings.TrimSpace(host)
		} else {
			name = "nuevos-device"
		}
	}
	path, err := configPath(customPath)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	pairCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	paired, err := pairDevice(pairCtx, &http.Client{}, server, code, name)
	cancel()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	cfg := deviceConfig{Server: server, Device: paired.Device, Token: paired.Token}
	if err := saveConfig(path, cfg); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	fmt.Fprintln(out, connectedMessage(server, name))
	return serveLoaded(ctx, cfg, out, errOut)
}

type pairResponse struct {
	Device string `json:"device"`
	Token  string `json:"token"`
}

func pairDevice(ctx context.Context, client *http.Client, server, code, name string) (pairResponse, error) {
	body, err := json.Marshal(map[string]string{
		"code": code,
		"name": name,
		"os":   runtime.GOOS,
		"arch": runtime.GOARCH,
	})
	if err != nil {
		return pairResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/v1/devices/link/pair", strings.NewReader(string(body)))
	if err != nil {
		return pairResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return pairResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		code, message := readAPIError(resp.Body)
		if code != "" || message != "" {
			return pairResponse{}, fmt.Errorf("pairing failed with status %d (%s): %s", resp.StatusCode, code, message)
		}
		return pairResponse{}, fmt.Errorf("pairing failed with status %d", resp.StatusCode)
	}
	var paired pairResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&paired); err != nil {
		return pairResponse{}, fmt.Errorf("the pairing answer cannot be read: %w", err)
	}
	if paired.Device == "" || paired.Token == "" {
		return pairResponse{}, errors.New("the pairing answer has no device or token")
	}
	return paired, nil
}

func serveCommand(ctx context.Context, customPath string, out, errOut io.Writer) int {
	path, err := configPath(customPath)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	cfg, err := loadConfig(path)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return serveLoaded(ctx, cfg, out, errOut)
}

func serveLoaded(ctx context.Context, cfg deviceConfig, out, errOut io.Writer) int {
	c := newClient(cfg, out, errOut)
	err := c.serve(ctx)
	if errors.Is(err, errUnknownDevice) {
		fmt.Fprintln(out, removedMessage())
		return 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}

func statusCommand(ctx context.Context, customPath string, out, errOut io.Writer) int {
	path, err := configPath(customPath)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	cfg, err := loadConfig(path)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	c := newClient(cfg, out, errOut)
	err = c.status(ctx)
	if err == nil {
		fmt.Fprintln(out, statusAcceptedMessage())
		return 0
	}
	if errors.Is(err, errUnknownDevice) {
		fmt.Fprintln(out, removedMessage())
		return 1
	}
	fmt.Fprintln(out, statusRejectedMessage())
	fmt.Fprintln(errOut, err)
	return 1
}

func forgetCommand(customPath string, out, errOut io.Writer) int {
	path, err := configPath(customPath)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(errOut, "there is no saved connection at %s\n", path)
			return 1
		}
		fmt.Fprintln(errOut, err)
		return 1
	}
	fmt.Fprintln(out, forgetMessage())
	return 0
}

// readAPIError reads the {"error":{"code","message"}} shape the server uses.
func readAPIError(r io.Reader) (string, string) {
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&body); err != nil {
		return "", ""
	}
	return body.Error.Code, body.Error.Message
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// seenCalls remembers the calls that were started, so a call that the
// server sends again after a reconnect is never run twice.
type seenCalls struct {
	mu   sync.Mutex
	seen map[string]time.Time
	now  func() time.Time
}

func newSeenCalls() *seenCalls {
	return &seenCalls{seen: map[string]time.Time{}, now: time.Now}
}

// mark reports whether this is the first time the id is seen in time.
func (s *seenCalls) mark(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for seenID, until := range s.seen {
		if !now.Before(until) {
			delete(s.seen, seenID)
		}
	}
	if _, ok := s.seen[id]; ok {
		return false
	}
	s.seen[id] = now.Add(seenFor)
	return true
}

type callMessage struct {
	ID    string          `json:"id"`
	Kind  string          `json:"kind"`
	Input json.RawMessage `json:"input"`
}

type callResult struct {
	Output string `json:"output"`
	Error  string `json:"error"`
}

type client struct {
	cfg         deviceConfig
	httpClient  *http.Client
	out         io.Writer
	errOut      io.Writer
	writeMu     sync.Mutex
	seen        *seenCalls
	baseBackoff time.Duration
	maxBackoff  time.Duration
}

func newClient(cfg deviceConfig, out, errOut io.Writer) *client {
	return &client{
		cfg:         cfg,
		httpClient:  &http.Client{},
		out:         out,
		errOut:      errOut,
		seen:        newSeenCalls(),
		baseBackoff: time.Second,
		maxBackoff:  30 * time.Second,
	}
}

func (c *client) logLine(format string, args ...any) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	fmt.Fprintf(c.errOut, format+"\n", args...)
}

func (c *client) endpoint(path string) string {
	return strings.TrimRight(c.cfg.Server, "/") + path
}

func jitteredBackoff(base, max time.Duration) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if max <= 0 {
		max = 30 * time.Second
	}
	if base > max {
		base = max
	}
	extra := time.Duration(rand.Float64() * float64(base) / 4)
	d := base + extra
	if d > max {
		d = max
	}
	return d
}

func nextBackoff(current, max time.Duration) time.Duration {
	if max <= 0 {
		max = 30 * time.Second
	}
	next := current * 2
	if next <= 0 || next > max {
		return max
	}
	return next
}

// serve keeps the event stream open and runs the calls it brings. It
// returns nil when the context ends the run, and errUnknownDevice when
// the server no longer accepts this device.
func (c *client) serve(ctx context.Context) error {
	serverURL = strings.TrimRight(c.cfg.Server, "/")
	execCtx, cancelExec := context.WithCancel(ctx)
	postCtx, cancelPost := context.WithCancel(context.Background())
	defer cancelPost()
	turns := newAgentTurns(c, postCtx)
	sem := make(chan struct{}, maxConcurrentCalls)
	var wg sync.WaitGroup
	dispatch := func(msg callMessage) {
		if !c.seen.mark(msg.ID) {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-execCtx.Done():
				return
			}
			defer func() { <-sem }()
			if execCtx.Err() != nil {
				return
			}
			started := time.Now()
			res := executeCall(execCtx, msg.Kind, msg.Input)
			status := "ok"
			if res.Error != "" {
				status = "error: " + oneLine(res.Error)
			}
			c.logLine("call %s %s %s %s", msg.Kind, msg.ID, time.Since(started), status)
			c.postResult(postCtx, msg.ID, res)
		}()
	}

	backoff := c.baseBackoff
	unknown := false
loop:
	for {
		started := time.Now()
		err := c.stream(ctx, func(event, data string) bool {
			switch event {
			case "call":
				var msg callMessage
				if jsonErr := json.Unmarshal([]byte(data), &msg); jsonErr != nil || msg.ID == "" {
					c.logLine("ignoring a malformed call event")
					return false
				}
				if msg.Kind == "agent" {
					turns.start(execCtx, msg.ID, msg.Input)
					return false
				}
				dispatch(msg)
			case "decision":
				var d struct {
					Call    string `json:"call"`
					Request string `json:"request"`
					Allow   bool   `json:"allow"`
				}
				if jsonErr := json.Unmarshal([]byte(data), &d); jsonErr != nil {
					c.logLine("ignoring a malformed decision event")
					return false
				}
				turns.decide(d.Call, agentDecision{Request: d.Request, Allow: d.Allow})
			case "cancel":
				var d struct {
					Call string `json:"call"`
				}
				if jsonErr := json.Unmarshal([]byte(data), &d); jsonErr != nil {
					c.logLine("ignoring a malformed cancel event")
					return false
				}
				turns.cancel(d.Call)
			}
			return false
		})
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, errUnknownDevice) {
			unknown = true
			cancelExec()
			cancelPost()
			break
		}
		if err == nil {
			err = errors.New("the stream ended")
		}
		if time.Since(started) >= 60*time.Second {
			backoff = c.baseBackoff
		}
		wait := jitteredBackoff(backoff, c.maxBackoff)
		c.logLine("reconnecting in %s after error: %s", wait, oneLine(err.Error()))
		select {
		case <-ctx.Done():
			break loop
		case <-time.After(wait):
		}
		backoff = nextBackoff(backoff, c.maxBackoff)
	}
	// Stopped: running commands are killed through execCtx, and results
	// that are ready are still posted through postCtx. Agent turns are
	// cancelled the same way and get a grace period to upload their last
	// events before postCtx ends their uploads for good.
	cancelExec()
	wg.Wait()
	finished := turns.finished()
	select {
	case <-finished:
	case <-time.After(turnShutdownGrace):
		cancelPost()
		<-finished
	}
	if unknown {
		return errUnknownDevice
	}
	return nil
}

// status opens the stream once and reports whether a ready event arrives
// within the time a person is willing to wait.
func (c *client) status(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, statusWait)
	defer cancel()
	ready := false
	err := c.stream(ctx, func(event, data string) bool {
		if event == "ready" {
			ready = true
			return true
		}
		return false
	})
	if ready {
		return nil
	}
	if errors.Is(err, errUnknownDevice) {
		return err
	}
	if err == nil {
		return errors.New("the stream ended before the ready event")
	}
	if ctx.Err() != nil {
		return fmt.Errorf("no ready event within %s", statusWait)
	}
	return err
}

// stream reads one server-sent event stream. The handler returns true to
// stop reading, which makes stream return nil.
func (c *client) stream(ctx context.Context, onEvent func(event, data string) bool) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/v1/devices/link/calls"), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Device "+c.cfg.Token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			// The protocol answers an unknown or removed token this way.
			return errUnknownDevice
		}
		code, message := readAPIError(resp.Body)
		if message != "" && code != "" {
			return fmt.Errorf("the stream failed with status %d (%s): %s", resp.StatusCode, code, message)
		}
		if message != "" {
			return fmt.Errorf("the stream failed with status %d: %s", resp.StatusCode, message)
		}
		return fmt.Errorf("the stream failed with status %d", resp.StatusCode)
	}
	return parseEvents(resp.Body, onEvent)
}

// parseEvents reads server-sent events. Comments and the retry field are
// understood; only the event name and the joined data reach the handler.
func parseEvents(r io.Reader, onEvent func(event, data string) bool) error {
	reader := bufio.NewReader(r)
	var eventName, data strings.Builder
	dispatch := func() bool {
		name := eventName.String()
		body := strings.TrimSuffix(data.String(), "\n")
		eventName.Reset()
		data.Reset()
		if name == "" && body == "" {
			return false
		}
		if name == "" {
			name = "message"
		}
		return onEvent(name, body)
	}
	for {
		raw, readErr := reader.ReadString('\n')
		if raw != "" {
			line := strings.TrimSuffix(raw, "\n")
			line = strings.TrimSuffix(line, "\r")
			if line == "" {
				if dispatch() {
					return nil
				}
			} else if strings.HasPrefix(line, ":") {
				// A comment line; it only keeps proxies from closing the stream.
			} else {
				field, value := line, ""
				if i := strings.IndexByte(line, ':'); i >= 0 {
					field = line[:i]
					value = strings.TrimPrefix(line[i+1:], " ")
				}
				switch field {
				case "event":
					eventName.Reset()
					eventName.WriteString(value)
				case "data":
					data.WriteString(value)
					data.WriteString("\n")
				case "retry":
					if _, err := strconv.Atoi(strings.TrimSpace(value)); err != nil {
						// A retry value we cannot read does not change the backoff.
					}
				}
			}
		}
		if readErr != nil {
			if dispatch() {
				return nil
			}
			return readErr
		}
	}
}

// postResult sends one call result. The first answer wins on the server,
// so a result that was posted but whose answer was lost is sent again;
// 204, 404 and 413 end the attempts.
func (c *client) postResult(ctx context.Context, id string, res callResult) {
	backoff := c.baseBackoff
	fallback := false
	for attempt := 1; attempt <= maxPostAttempts; attempt++ {
		body, err := json.Marshal(res)
		if err != nil {
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, c.endpoint("/v1/devices/link/calls/"+url.PathEscape(id)), strings.NewReader(string(body)))
		if reqErr != nil {
			cancel()
			return
		}
		req.Header.Set("Authorization", "Device "+c.cfg.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := c.httpClient.Do(req)
		if doErr == nil {
			status := resp.StatusCode
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			cancel()
			switch status {
			case http.StatusNoContent, http.StatusNotFound:
				return
			case http.StatusRequestEntityTooLarge:
				if res.Error == "" && !fallback {
					res = callResult{Error: "result too large"}
					fallback = true
					continue
				}
				return
			}
		} else {
			cancel()
		}
		if ctx.Err() != nil || attempt == maxPostAttempts {
			return
		}
		wait := jitteredBackoff(backoff, c.maxBackoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = nextBackoff(backoff, c.maxBackoff)
	}
}
