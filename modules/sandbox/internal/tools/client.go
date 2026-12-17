// Package tools is the sandbox toolset: it runs commands and handles files
// inside an isolated Onlyboxes sandbox, one session per run.
package tools

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxCommand bounds every command sent to Onlyboxes. The worker passes the
// command as one exec argument, whose limit is about 128 KiB: 130,000 bytes
// went through, 140,000 failed with "argument list too long". Anything we
// send stays well below that.
const maxCommand = 100_000

const (
	busyRetryFor   = 5 * time.Second
	busyRetryEvery = 200 * time.Millisecond
	leaseTTL       = 900
)

// Client talks to the Onlyboxes console. Every request carries its own JIT
// token, so each person works in an account of their own there.
type Client struct {
	BaseURL string
	Key     string
	HTTP    *http.Client // nil means http.DefaultClient
}

// Result is one finished command. TimedOut means the console stopped the
// command; it is an answer, not an error.
type Result struct {
	Created         bool   `json:"created"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	ExitCode        int    `json:"exit_code"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	TimedOut        bool   `json:"-"`
}

// token makes the JIT token for one person: obx_jit_v1.<payload>.<signature>.
func token(key, tenant, subject string, expMs int64) string {
	payload, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}{Iss: "nuevos", Sub: tenant + "/" + subject, Exp: expMs})
	head := "obx_jit_v1." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(head))
	return head + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

type terminalRequest struct {
	Command         string `json:"command"`
	SessionID       string `json:"session_id"`
	CreateIfMissing bool   `json:"create_if_missing"`
	LeaseTTLSec     int    `json:"lease_ttl_sec"`
	TimeoutMS       int    `json:"timeout_ms"`
}

type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("sandbox: %s (status %d)", e.Msg, e.Status) }

// Run sends one command to the session, waiting out session_busy for a few
// seconds. timeoutMS is the command timeout given to the console.
func (c *Client) Run(ctx context.Context, tenant, subject, sessionID, command string, timeoutMS int) (Result, error) {
	if len(command) > maxCommand {
		return Result{}, fmt.Errorf("command is too long (%d bytes, at most %d); split it into smaller commands", len(command), maxCommand)
	}
	if timeoutMS <= 0 {
		timeoutMS = 60_000
	}
	body, err := json.Marshal(terminalRequest{
		Command: command, SessionID: sessionID, CreateIfMissing: true,
		LeaseTTLSec: leaseTTL, TimeoutMS: timeoutMS,
	})
	if err != nil {
		return Result{}, err
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	deadline := time.Now().Add(busyRetryFor)
	for {
		reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond+30*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost,
			strings.TrimSuffix(c.BaseURL, "/")+"/api/v1/commands/terminal", bytes.NewReader(body))
		if err != nil {
			cancel()
			return Result{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		// Fresh token per request: it carries its own expiry.
		req.Header.Set("Authorization", "Bearer "+token(c.Key, tenant, subject, time.Now().Add(10*time.Minute).UnixMilli()))
		resp, err := httpClient.Do(req)
		if err != nil {
			cancel()
			return Result{}, fmt.Errorf("sandbox: %w", err)
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		cancel()

		if resp.StatusCode == http.StatusOK {
			var r Result
			if err := json.Unmarshal(data, &r); err != nil {
				return Result{}, fmt.Errorf("sandbox: bad answer: %w", err)
			}
			return r, nil
		}
		msg := errorMessage(data)
		switch {
		case resp.StatusCode == http.StatusGatewayTimeout && strings.Contains(strings.ToLower(msg), "timed out"):
			return Result{ExitCode: -1, TimedOut: true}, nil
		case retryable(resp.StatusCode, msg) && time.Now().Before(deadline):
			if err := sleep(ctx, busyRetryEvery); err != nil {
				return Result{}, err
			}
		default:
			return Result{}, &apiError{Status: resp.StatusCode, Msg: msg}
		}
	}
}

// retryable reports the answers worth another try for a few seconds: the
// session is busy, or no worker is online right now (one reconnecting).
func retryable(status int, msg string) bool {
	if status == http.StatusConflict {
		return true
	}
	return status == http.StatusServiceUnavailable && strings.Contains(msg, "no online worker")
}

func errorMessage(data []byte) string {
	var body struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(data, &body); err == nil {
		switch {
		case body.Message != "":
			return body.Message
		case body.Error != "":
			return body.Error
		case body.Code != "":
			return body.Code
		}
	}
	if s := strings.TrimSpace(string(data)); s != "" {
		return s
	}
	return "unknown error"
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// cutText shortens s to at most limit characters: the middle is replaced by
// a note that says how much was left out.
func cutText(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	keep := limit/2 - 10 // head and tail; the note takes the rest
	note := fmt.Sprintf("\n... truncated %d characters ...\n", len(runes)-2*keep)
	keep = (limit - len([]rune(note))) / 2
	note = fmt.Sprintf("\n... truncated %d characters ...\n", len(runes)-2*keep)
	head, tail := runes[:keep], runes[len(runes)-keep:]
	return string(head) + note + string(tail)
}
