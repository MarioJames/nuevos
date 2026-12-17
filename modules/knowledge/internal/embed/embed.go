// Package embed turns text into vectors through an OpenAI-compatible endpoint.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// Dimensions matches the vector column of the published index.
const Dimensions = 1024

const (
	batchSize = 32
	// A 32 MB file has about 20,000 chunks. One batch at a time would take too long.
	parallelBatches = 4
	maxAttempts     = 3
	maxErrorBytes   = 500
	// A batch holds at most batchSize vectors, so this is far above a
	// legitimate response and only guards against a runaway body.
	maxResponseBytes = 16 << 20
)

// One client for every request, so connections stay pooled across calls.
var httpClient = &http.Client{Timeout: 60 * time.Second}

// retryPauses are waited before the second and third attempt.
var retryPauses = []time.Duration{500 * time.Millisecond, 2 * time.Second}

type Client struct {
	BaseURL string
	APIKey  string
	Model   string
}

type embedRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	Dimensions     int      `json:"dimensions"`
	EncodingFormat string   `json:"encoding_format"`
}

type embedItem struct {
	// A pointer so a missing index errors instead of looking like index 0.
	Index     *int      `json:"index"`
	Embedding []float64 `json:"embedding"` // float64 first: oversized values must not wrap into a finite float32
}

type embedResponse struct {
	Data []embedItem `json:"data"`
}

// Embed returns one vector per text, in order.
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, len(texts))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(parallelBatches)
	for start := 0; start < len(texts); start += batchSize {
		group.Go(func() error {
			end := min(start+batchSize, len(texts))
			vecs, err := c.embedBatch(ctx, texts[start:end])
			copy(out[start:end], vecs)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) embedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	body, err := json.Marshal(embedRequest{
		Model:          c.Model,
		Input:          texts,
		Dimensions:     Dimensions,
		EncodingFormat: "float",
	})
	if err != nil {
		return nil, fmt.Errorf("encode embedding request: %w", err)
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/embeddings"
	pause := func(attempt int, retryAfter string) error {
		delay := retryPauses[attempt]
		if d, ok := retryAfterDelay(retryAfter); ok {
			delay = d
		}
		return wait(ctx, delay)
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("build embedding request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
		res, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt == maxAttempts-1 {
				return nil, fmt.Errorf("embedding request: %w", err)
			}
			if err := pause(attempt, ""); err != nil {
				return nil, err
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
		status, retryAfter := res.StatusCode, res.Header.Get("Retry-After")
		res.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt == maxAttempts-1 {
				return nil, fmt.Errorf("read embedding response: %w", readErr)
			}
			if err := pause(attempt, retryAfter); err != nil {
				return nil, err
			}
			continue
		}
		if status != http.StatusOK {
			err := statusError(status, data)
			retryable := (status == http.StatusTooManyRequests || status >= 500) && attempt < maxAttempts-1
			if !retryable {
				return nil, err
			}
			if err := pause(attempt, retryAfter); err != nil {
				return nil, err
			}
			continue
		}
		return parseResponse(data, len(texts))
	}
	return nil, errors.New("embedding request: attempts exhausted")
}

// statusError keeps the provider's body short enough for logs. The request
// headers, and with them the API key, never reach the error text.
func statusError(status int, body []byte) error {
	if len(body) > maxErrorBytes {
		body = body[:maxErrorBytes]
	}
	if text := strings.TrimSpace(string(body)); text != "" {
		return fmt.Errorf("embedding request: HTTP %d: %s", status, text)
	}
	return fmt.Errorf("embedding request: HTTP %d", status)
}

func parseResponse(data []byte, want int) ([][]float32, error) {
	var res embedResponse
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("decode embedding response: %w", err)
	}
	if len(res.Data) != want {
		return nil, fmt.Errorf("embedding response: got %d vectors for %d texts", len(res.Data), want)
	}
	out := make([][]float32, want)
	for _, item := range res.Data {
		if item.Index == nil {
			return nil, errors.New("embedding response: vector without an index")
		}
		idx := *item.Index
		if idx < 0 || idx >= want {
			return nil, fmt.Errorf("embedding response: index %d outside %d texts", idx, want)
		}
		if out[idx] != nil {
			return nil, fmt.Errorf("embedding response: duplicate index %d", idx)
		}
		if len(item.Embedding) != Dimensions {
			return nil, fmt.Errorf("embedding response: vector %d has %d dimensions, want %d", idx, len(item.Embedding), Dimensions)
		}
		vec := make([]float32, Dimensions)
		for i, v := range item.Embedding {
			f := float32(v)
			// A non-finite value would poison every score computed from this index.
			if math.IsNaN(v) || math.IsInf(v, 0) || math.IsInf(float64(f), 0) {
				return nil, fmt.Errorf("embedding response: vector %d holds a non-finite value", idx)
			}
			vec[i] = f
		}
		out[idx] = vec
	}
	return out, nil
}

func wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryAfterDelay reads a Retry-After header, capped so one header cannot
// hold a batch hostage. The second value is false for an unusable header.
func retryAfterDelay(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0, false
		}
		return min(time.Duration(secs)*time.Second, 10*time.Second), true
	}
	when, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	d := time.Until(when)
	if d < 0 {
		d = 0
	}
	return min(d, 10*time.Second), true
}
