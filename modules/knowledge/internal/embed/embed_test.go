package embed_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/modules/knowledge/internal/embed"
)

type request struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	Dimensions     int      `json:"dimensions"`
	EncodingFormat string   `json:"encoding_format"`
}

type recorder struct {
	mu     sync.Mutex
	auths  []string
	reqs   []request
	handle func(attempt int, w http.ResponseWriter, inputs []string)
}

func (r *recorder) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		var body request
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		r.auths = append(r.auths, req.Header.Get("Authorization"))
		r.reqs = append(r.reqs, body)
		attempt := len(r.reqs) - 1
		r.mu.Unlock()
		r.handle(attempt, w, body.Input)
	}
}

func (r *recorder) calls() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]request(nil), r.reqs...)
}

// markerVector puts the input position in the first element so a test can
// tell which text a returned vector belongs to.
func markerVector(pos int) []float32 {
	v := make([]float32, embed.Dimensions)
	v[0] = float32(pos + 1)
	return v
}

func writeVectors(w http.ResponseWriter, inputs []string, order []int) {
	type item struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	resp := struct {
		Data []item `json:"data"`
	}{}
	for _, pos := range order {
		resp.Data = append(resp.Data, item{pos, markerVector(pos)})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func newClient(t *testing.T, r *recorder) *embed.Client {
	t.Helper()
	srv := httptest.NewServer(r.handler())
	t.Cleanup(srv.Close)
	return &embed.Client{BaseURL: srv.URL, APIKey: "secret-key", Model: "embed-model"}
}

func identityOrder(n int) []int {
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	return order
}

func checkMarkers(t *testing.T, vecs [][]float32, want []float32) {
	t.Helper()
	if len(vecs) != len(want) {
		t.Fatalf("got %d vectors, want %d", len(vecs), len(want))
	}
	for i, vec := range vecs {
		if len(vec) != embed.Dimensions || vec[0] != want[i] {
			t.Errorf("vector %d: dimension %d, first value %v, want first value %v", i, len(vec), vec0(vec), want[i])
		}
	}
}

func vec0(v []float32) any {
	if len(v) == 0 {
		return nil
	}
	return v[0]
}

func TestEmbedHonoursIndexOrder(t *testing.T) {
	rec := &recorder{handle: func(_ int, w http.ResponseWriter, inputs []string) {
		writeVectors(w, inputs, []int{2, 1, 0})
	}}
	resp, err := newClient(t, rec).Embed(context.Background(), []string{"a", "bb", "ccc"})
	if err != nil {
		t.Fatal(err)
	}
	checkMarkers(t, resp, []float32{1, 2, 3})

	calls := rec.calls()
	if len(calls) != 1 {
		t.Fatalf("requests: got %d, want 1", len(calls))
	}
	got := calls[0]
	if got.Model != "embed-model" || got.Dimensions != embed.Dimensions || got.EncodingFormat != "float" {
		t.Errorf("request shape: %+v", got)
	}
	rec.mu.Lock()
	auth := rec.auths[0]
	rec.mu.Unlock()
	if auth != "Bearer secret-key" {
		t.Errorf("Authorization: got %q", auth)
	}
}

func TestEmbedBatchesOfThirtyTwo(t *testing.T) {
	rec := &recorder{handle: func(_ int, w http.ResponseWriter, inputs []string) {
		writeVectors(w, inputs, identityOrder(len(inputs)))
	}}
	client := newClient(t, rec)
	texts := make([]string, 33)
	want := make([]float32, 33)
	for i := range texts {
		texts[i] = fmt.Sprintf("text-%d", i)
		if i < 32 {
			want[i] = float32(i + 1)
		} else {
			want[i] = 1 // first text of the second batch
		}
	}
	resp, err := client.Embed(context.Background(), texts)
	if err != nil {
		t.Fatal(err)
	}
	checkMarkers(t, resp, want)

	calls := rec.calls() // the batches run in parallel
	slices.SortFunc(calls, func(a, b request) int { return len(b.Input) - len(a.Input) })
	if len(calls) != 2 || len(calls[0].Input) != 32 || len(calls[1].Input) != 1 {
		t.Fatalf("requests: %+v", calls)
	}
	if calls[0].Input[31] != texts[31] || calls[1].Input[0] != texts[32] {
		t.Errorf("batch boundaries: first %q, second %q", calls[0].Input, calls[1].Input)
	}
}

func TestEmbedRetriesAfter429(t *testing.T) {
	rec := &recorder{handle: func(attempt int, w http.ResponseWriter, inputs []string) {
		if attempt == 0 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "rate limited")
			return
		}
		writeVectors(w, inputs, identityOrder(len(inputs)))
	}}
	start := time.Now()
	resp, err := newClient(t, rec).Embed(context.Background(), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	checkMarkers(t, resp, []float32{1})
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Errorf("retry pause: elapsed %v, want at least the first 0.5s pause", elapsed)
	}
	if calls := rec.calls(); len(calls) != 2 {
		t.Errorf("requests: got %d, want 2", len(calls))
	}
}

func TestEmbedWrongDimensionFails(t *testing.T) {
	rec := &recorder{handle: func(_ int, w http.ResponseWriter, _ []string) {
		_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[1,2,3]}]}`)
	}}
	resp, err := newClient(t, rec).Embed(context.Background(), []string{"x"})
	if err == nil {
		t.Fatalf("got %v vectors, want an error", resp)
	}
	if resp != nil {
		t.Errorf("vectors on error: got %v, want nil", resp)
	}
	if calls := rec.calls(); len(calls) != 1 {
		t.Errorf("requests: got %d, want 1 (validation errors are not retried)", len(calls))
	}
}

func TestEmbedHTTPErrorIsTruncatedAndKeyFree(t *testing.T) {
	rec := &recorder{handle: func(_ int, w http.ResponseWriter, _ []string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, strings.Repeat("x", 600))
	}}
	_, err := newClient(t, rec).Embed(context.Background(), []string{"x"})
	if err == nil {
		t.Fatal("got no error for HTTP 400")
	}
	msg := err.Error()
	if !strings.Contains(msg, "400") {
		t.Errorf("error lacks the status: %q", msg)
	}
	if strings.Contains(msg, "secret-key") {
		t.Errorf("error leaks the API key: %q", msg)
	}
	if n := len("embedding request: HTTP 400: ") + 500; len(msg) > n {
		t.Errorf("error body not truncated to 500 bytes: %d bytes of message", len(msg))
	}
	if calls := rec.calls(); len(calls) != 1 {
		t.Errorf("requests: got %d, want 1 (400 is not retried)", len(calls))
	}
}

func TestEmbedStopsWhenContextEndsDuringPause(t *testing.T) {
	rec := &recorder{handle: func(_ int, w http.ResponseWriter, _ []string) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := newClient(t, rec).Embed(ctx, []string{"x"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the context deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("context end took %v to stop the retry pause", elapsed)
	}
	if calls := rec.calls(); len(calls) != 1 {
		t.Errorf("requests: got %d, want 1", len(calls))
	}
}

func TestEmbedEmptyInput(t *testing.T) {
	rec := &recorder{handle: func(_ int, w http.ResponseWriter, _ []string) {
		http.Error(w, "must not be called", http.StatusInternalServerError)
	}}
	resp, err := newClient(t, rec).Embed(context.Background(), nil)
	if err != nil || resp != nil {
		t.Fatalf("got %v, %v, want nil, nil", resp, err)
	}
	if calls := rec.calls(); len(calls) != 0 {
		t.Errorf("requests: got %d, want 0", len(calls))
	}
}
