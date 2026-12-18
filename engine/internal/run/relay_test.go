package run_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/relay"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// The instance that works on a run sends its text to the relay coalesced:
// another instance gets the same text in far fewer delta notes, all of them
// before the stored note of the turn. One piece is larger than a relay note
// on its own, so it must be split on rune boundaries.
func TestRelayCoalescesDeltas(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dbURL := testdb.New(t)
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	other := relay.New(pool)
	go other.Run(ctx)

	var want strings.Builder
	var pieces []string
	for i := range 2000 {
		piece := fmt.Sprintf("%d ", i)
		pieces = append(pieces, piece)
		want.WriteString(piece)
	}
	huge := strings.Repeat("界", 4000)
	pieces = append(pieces, huge)
	want.WriteString(huge)
	release := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		flush := http.NewResponseController(w)
		_ = flush.Flush()
		for i, piece := range pieces {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", piece)
			if i%50 == 0 {
				_ = flush.Flush()
			}
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		_ = flush.Flush()
	}))
	defer model.Close()

	// The other instance must be listening before the model starts streaming.
	waitListening(t, ctx, other)

	engine := run.NewEngine(st, run.Options{
		Models:  map[string]llm.Model{"m": {Protocol: llm.Chat{}, BaseURL: model.URL, APIKey: "k", Name: "m"}},
		Default: "m",
	})
	defer func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		engine.Close(cctx)
	}()

	id := run.NewID()
	feed := other.Subscribe(id)
	defer feed.Close()

	cfg := run.Config{
		By:       server.Identity{Tenant: "tenant-a", Subject: "tester"},
		Model:    "m",
		MaxTurns: 50,
	}
	if _, err := engine.Create(ctx, id, cfg, nil, []run.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	close(release)

	var text strings.Builder
	notes := 0
	var stored int64
	for stored == 0 {
		select {
		case note, ok := <-feed.C:
			if !ok {
				t.Fatal("the feed closed before the stored note")
			}
			if note.Stored > 0 {
				stored = note.Stored
				continue
			}
			if note.Live == nil || note.Live.Type != "delta" {
				t.Fatalf("note: %+v", note)
			}
			if len(note.Live.Data) > relay.MaxData {
				t.Fatalf("delta data of %d bytes, more than MaxData %d", len(note.Live.Data), relay.MaxData)
			}
			var d struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(note.Live.Data, &d); err != nil {
				t.Fatal(err)
			}
			text.WriteString(d.Text)
			notes++
		case <-time.After(20 * time.Second):
			t.Fatalf("no stored note: %d delta notes, %d characters", notes, text.Len())
		}
	}
	if text.String() != want.String() {
		t.Fatalf("streamed text: got %d characters, want %d", text.Len(), want.Len())
	}
	if notes >= len(pieces) || notes == 0 {
		t.Fatalf("%d delta notes for %d pieces", notes, len(pieces))
	}
	events, err := st.Events(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var assistant int64
	for _, ev := range events {
		if ev.Type == "assistant" {
			assistant = ev.Seq
		}
	}
	last := events[len(events)-1].Seq
	if assistant == 0 || stored <= assistant {
		t.Fatalf("stored note %d, assistant event at %d", stored, assistant)
	}
	// Consecutive stored events collapse to the last number, the status that
	// follows the assistant event, and it arrived after every delta note.
	if stored != last {
		t.Fatalf("stored note %d, want the last event %d", stored, last)
	}
}

// waitListening publishes probe notes on a run of its own until the relay of
// the other instance receives one, which proves that it is listening.
func waitListening(t *testing.T, ctx context.Context, other *relay.Relay) {
	t.Helper()
	probe := other.Subscribe("probe")
	defer probe.Close()
	data, _ := json.Marshal(map[string]string{"text": "probe"})
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := other.Publish(pctx, "probe", store.Event{Type: "delta", Data: json.RawMessage(data)})
		cancel()
		if err != nil {
			t.Logf("probe publish: %v", err)
			continue
		}
		select {
		case note, ok := <-probe.C:
			if ok && note.Live != nil && note.Live.Type == "delta" {
				return
			}
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Fatal("the second relay never started listening")
}
